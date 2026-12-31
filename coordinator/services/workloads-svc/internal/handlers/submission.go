package handlers

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strconv"
	"strings"
	"time"

	"connectrpc.com/connect"

	commonv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/common/v1"
	workloadsv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/workloads/v1"
	"github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/workloads/v1/workloadsv1connect"
	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/dispatcher"
	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/server"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// SubmissionHandler implements the WorkloadSubmissionService Connect-Go
// interface. Submission validates the request shape, persists the
// workload as QUEUED, then hands it to the dispatcher; if the dispatcher
// finds a candidate the workload moves to DISPATCHED.
type SubmissionHandler struct {
	workloadsv1connect.UnimplementedWorkloadSubmissionServiceHandler
	Store      store.Store
	Dispatcher *dispatcher.D
	Log        *slog.Logger
}

// NewSubmissionHandler wires the dependencies. Dispatcher may be nil for
// pure-store unit tests; in that case submitted workloads stay QUEUED.
func NewSubmissionHandler(s store.Store, d *dispatcher.D, log *slog.Logger) *SubmissionHandler {
	if log == nil {
		log = slog.Default()
	}
	return &SubmissionHandler{Store: s, Dispatcher: d, Log: log}
}

func (h *SubmissionHandler) SubmitWorkload(
	ctx context.Context,
	req *connect.Request[workloadsv1.SubmitWorkloadRequest],
) (*connect.Response[workloadsv1.SubmitWorkloadResponse], error) {
	in := req.Msg.GetWorkload()
	if in == nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("workload required"))
	}
	w := workloadFromProto(in)
	if w == nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("workload required"))
	}
	if w.Type == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("workload.type required"))
	}
	if err := validateWorkload(w); err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err)
	}
	if err := cmp.Or(validateAndroidBuild(w, in.GetAndroidBuild()), validateProgram(w, in.GetProgram())); err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err)
	}
	w.Status = store.StatusQueued
	if err := h.Store.CreateWorkload(ctx, w); err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	_ = h.Store.AppendEvent(ctx, store.Event{
		WorkloadID: w.ID,
		NewStatus:  string(store.StatusQueued),
		Note:       "submitted",
	})

	// Best-effort dispatch attempt. If no candidates are available the
	// dispatcher updates the workload to REJECTED but submission is still
	// reported as successful — the caller already has the id and can
	// resubmit when capacity returns. A build stays QUEUED until a Mac
	// fetches it; submitting the same build id again changes nothing (#843).
	var attempt *dispatcher.Assignment
	if h.Dispatcher != nil && !w.IsBuild() {
		a, err := h.Dispatcher.TryAssign(ctx, w)
		if err != nil {
			h.Log.Info("dispatcher could not place workload yet",
				slog.String("workload_id", w.ID),
				slog.String("error", err.Error()))
		} else {
			attempt = a
		}
	}
	// Refresh from store so the returned status reflects post-dispatch.
	if got, err := h.Store.GetWorkload(ctx, w.ID); err == nil {
		w = got
	}
	out := workloadToProto(w)
	if w.IsBuild() {
		// The build-gateway has to know that what it demands of the Mac is observed
		// (ADR 0003).
		if out.Labels == nil {
			out.Labels = map[string]string{}
		}
		out.Labels["understands_protocol"] = "2"
	}
	// When dispatch picked a provider, mirror the choice onto the
	// response Workload.Labels map — proxy-gateway's ConnectDispatcher
	// reads these keys to build the *dispatch.Assignment* it returns to
	// the SOCKS5 / HTTP-CONNECT acceptor. Without this contract the
	// proxy sees an empty assignment and falls back to ErrNoEligibleProvider.
	if attempt != nil {
		if out.Labels == nil {
			out.Labels = map[string]string{}
		}
		out.Labels["dispatched_provider_id"] = attempt.ProviderID
		out.Labels["dispatched_attempt_id"] = attempt.ID
		if attempt.Endpoint != "" {
			out.Labels["dispatched_provider_endpoint"] = attempt.Endpoint
		}
		if attempt.SessionToken != "" {
			out.Labels["dispatched_session_token"] = attempt.SessionToken
		}
	}
	return connect.NewResponse(&workloadsv1.SubmitWorkloadResponse{Workload: out}), nil
}

func (h *SubmissionHandler) GetWorkload(
	ctx context.Context,
	req *connect.Request[workloadsv1.GetWorkloadRequest],
) (*connect.Response[workloadsv1.GetWorkloadResponse], error) {
	id := uuidString(req.Msg.GetId())
	if id == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("id required"))
	}
	w, err := h.Store.GetWorkload(ctx, id)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	if w.IsBuild() {
		out, err := h.buildState(ctx, w)
		if err != nil {
			return nil, mapStoreErr(err)
		}
		return connect.NewResponse(out), nil
	}
	return connect.NewResponse(&workloadsv1.GetWorkloadResponse{
		Workload: workloadToProto(w),
		Result:   resultToProto(w),
	}), nil
}

// lastSigns says when the Mac that has the build was last heard of, and the same of the last one that had begun
// it and has it no more: build-gateway charges a phone until then.
func lastSigns(attempts []*store.Assignment, labels map[string]string) {
	for _, a := range attempts { // the newest is the last
		if !a.Accepted || a.LastSeenAt.IsZero() {
			continue // it has not begun
		}
		name := "last_seen_at"
		if a.LatestStatus == store.StatusRejected { // it had begun, and the build came back (store.BuildAttempt.Began)
			name = "left_at"
		}
		labels[name] = a.LastSeenAt.UTC().Format(time.RFC3339Nano)
	}
}

// buildState is GetWorkload for a build: what the build-gateway, its only
// caller, needs to bring its own record up to date (#843), and nothing else. So
// no source, no command, no customer, and no attempt id, with which a provider
// reports its result. The provider is named once the build is over and can be
// paid. What the proto has no field for travels as labels; the provider's key is
// the one from SubmitWorkload.
func (h *SubmissionHandler) buildState(ctx context.Context, w *store.Workload) (*workloadsv1.GetWorkloadResponse, error) {
	full := workloadToProto(w)
	out := &workloadsv1.GetWorkloadResponse{Workload: &workloadsv1.Workload{
		Id: full.Id, Type: full.Type, Status: full.Status,
		SubmittedAt: full.SubmittedAt, StartedAt: full.StartedAt, FinishedAt: full.FinishedAt,
		Labels: map[string]string{},
	}}
	if n := w.Round(); n > 0 {
		out.Workload.Labels["given_back"] = strconv.Itoa(n)
	}
	if w.Program != nil {
		if err := h.programState(ctx, w, out.Workload.Labels); err != nil {
			return nil, err
		}
	}
	if w.Status == store.StatusQueued && h.Dispatcher != nil {
		place, reason, err := h.Dispatcher.Waiting(ctx, w)
		if err != nil {
			return nil, err
		}
		out.Workload.Labels["queue_position"], out.Workload.Labels["waiting_reason"] = strconv.Itoa(place), reason
		if w.Program == nil {
			if err := h.noneCan(ctx, w, out.Workload.Labels); err != nil {
				return nil, err
			}
		}
	}
	var attempts []*store.Assignment
	if w.Status != store.StatusQueued || w.GivenBack > 0 {
		var err error
		if attempts, err = h.Store.AssignmentsForWorkload(ctx, w.ID); err != nil {
			return nil, err
		}
	}
	if w.Program == nil { // of a program programState has said it
		lastSigns(attempts, out.Workload.Labels)
	}
	if n := len(attempts); n > 0 && w.Status != store.StatusQueued {
		if version := w.VersionOf(attempts[n-1].Image); version != "" {
			out.Workload.Labels["xcode_version"] = version
		}
	}
	if !w.Status.Terminal() {
		// Also while its Mac has it: the next visitor in the line reads what waits then.
		if w.Demo() && h.Dispatcher != nil {
			before, next, err := h.Dispatcher.BuildsBefore(ctx, w)
			if err != nil {
				return nil, err
			}
			out.Workload.Labels["builds_before"], out.Workload.Labels["builds_before_next"] = strconv.Itoa(before), strconv.Itoa(next)
		}
		if w.Demo() && w.Status == store.StatusRunning {
			renews, err := h.macRenews(ctx, w)
			if err != nil {
				return nil, err
			}
			if renews {
				out.Workload.Labels["mac_renews"] = "true"
			}
		}
		return out, nil
	}
	if n := len(attempts); n > 0 {
		out.Workload.Labels["dispatched_provider_id"] = attempts[n-1].ProviderID
	}
	if w.Result != nil {
		out.Result = &workloadsv1.WorkloadResult{TerminalStatus: w.Result.TerminalStatus, ExitCode: w.Result.ExitCode}
		out.Workload.Labels["result_note"] = w.Result.Note
		if w.Result.Abandoned {
			out.Workload.Labels["result_abandoned"] = "true"
		}
		if w.Result.Failure != "" {
			out.Workload.Labels["result_failure"] = w.Result.Failure
		}
		if w.Result.Measured != "" {
			out.Workload.Labels["result_measured"] = w.Result.Measured
		}
	}
	return out, nil
}

// noneCan says of an order that waits when no connected computer can run it, and what kind of one could.
func (h *SubmissionHandler) noneCan(ctx context.Context, w *store.Workload, labels map[string]string) error {
	none, err := h.Dispatcher.NoneCan(ctx, w)
	if err != nil || !none {
		return err
	}
	labels["none_can"] = "true"
	kind, err := h.Dispatcher.KindThatCould(ctx, w)
	if err == nil && kind != "" {
		labels["could_run"] = kind
	}
	return err
}

// macRenews: the owner of the Mac that has w has changed what it does for others. The Mac waits
// until nothing runs there, and a phone may run for weeks.
func (h *SubmissionHandler) macRenews(ctx context.Context, w *store.Workload) (bool, error) {
	attempts, err := h.Store.AssignmentsForWorkload(ctx, w.ID)
	if err != nil || len(attempts) == 0 {
		return false, err
	}
	m, err := h.Store.Mac(ctx, attempts[len(attempts)-1].ProviderID)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	return m.Renews, err
}

func (h *SubmissionHandler) ListWorkloads(
	ctx context.Context,
	req *connect.Request[workloadsv1.ListWorkloadsRequest],
) (*connect.Response[workloadsv1.ListWorkloadsResponse], error) {
	opts := store.ListOptions{
		WorkspaceID: uuidString(req.Msg.GetWorkspaceId()),
		Type:        workloadTypeSlug(req.Msg.GetTypeFilter()),
		Status:      store.Status(req.Msg.GetStatusFilter()),
	}
	if p := req.Msg.GetPage(); p != nil {
		opts.PageSize = int(p.GetPageSize())
		opts.PageToken = p.GetPageToken()
	}
	if w := req.Msg.GetSubmittedWindow(); w != nil {
		opts.From = tsOrZero(w.GetStart())
		opts.To = tsOrZero(w.GetEnd())
	}
	ws, next, err := h.Store.ListWorkloads(ctx, opts)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	out := &workloadsv1.ListWorkloadsResponse{
		Workloads: make([]*workloadsv1.Workload, 0, len(ws)),
		Page:      &commonv1.PageResponse{NextPageToken: next},
	}
	for _, w := range ws {
		out.Workloads = append(out.Workloads, workloadToProto(w))
	}
	return connect.NewResponse(out), nil
}

func (h *SubmissionHandler) CancelWorkload(
	ctx context.Context,
	req *connect.Request[workloadsv1.CancelWorkloadRequest],
) (*connect.Response[workloadsv1.CancelWorkloadResponse], error) {
	id := uuidString(req.Msg.GetId())
	if id == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("id required"))
	}
	if err := h.Store.CancelWorkload(ctx, id, req.Msg.GetReason()); err != nil {
		return nil, mapStoreErr(err)
	}
	w, err := h.Store.GetWorkload(ctx, id)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	return connect.NewResponse(&workloadsv1.CancelWorkloadResponse{Workload: workloadToProto(w)}), nil
}

// StreamWorkloadEvents replays every status transition for one workload.
// The first frame is synthesised from the workload's current status so
// late subscribers always get a baseline.
func (h *SubmissionHandler) StreamWorkloadEvents(
	ctx context.Context,
	req *connect.Request[workloadsv1.StreamWorkloadEventsRequest],
	stream *connect.ServerStream[workloadsv1.WorkloadEvent],
) error {
	id := uuidString(req.Msg.GetId())
	if id == "" {
		return connect.NewError(connect.CodeInvalidArgument, errors.New("id required"))
	}
	w, err := h.Store.GetWorkload(ctx, id)
	if err != nil {
		return mapStoreErr(err)
	}
	if err := stream.Send(&workloadsv1.WorkloadEvent{
		WorkloadId: uuidProto(id),
		NewStatus:  string(w.Status),
		OccurredAt: timestamppb.New(time.Now().UTC()),
		Note:       "baseline",
	}); err != nil {
		return err
	}

	ctx, stop := server.UntilStop(ctx)
	defer stop()
	sub, cancel := h.Store.SubscribeWorkloadEvents(id)
	defer cancel()

	for {
		select {
		case <-ctx.Done():
			return nil
		case e, ok := <-sub:
			if !ok {
				return nil
			}
			if err := stream.Send(&workloadsv1.WorkloadEvent{
				WorkloadId: uuidProto(e.WorkloadID),
				NewStatus:  e.NewStatus,
				OccurredAt: timestamppb.New(e.OccurredAt),
				Note:       e.Note,
			}); err != nil {
				return err
			}
		}
	}
}

// validateWorkload enforces the minimal "exactly one spec set" invariant
// + per-type sanity bounds. The full schema is enforced by the proto
// definitions; this is the last-line server-side check.
func validateWorkload(w *store.Workload) error {
	specs := 0
	if w.Bandwidth != nil {
		specs++
	}
	if w.Docker != nil {
		specs++
	}
	if w.GPU != nil {
		specs++
	}
	if w.IOSBuild != nil {
		specs++
	}
	if w.AndroidBuild != nil {
		specs++
	}
	if w.Program != nil {
		specs++
	}
	if specs != 1 {
		return errors.New("exactly one of bandwidth|docker|gpu|ios_build|android_build|program payloads must be set")
	}
	switch w.Type {
	case store.TypeBandwidth:
		if w.Bandwidth == nil {
			return errors.New("workload.type=bandwidth requires bandwidth payload")
		}
		if w.Bandwidth.TargetURL == "" {
			return errors.New("bandwidth.target_url required")
		}
	case store.TypeDocker:
		// The provider program has no runner for either (#864): a job that was
		// accepted would never run. TypeProgram is what runs one.
		return errors.New("containers cannot be ordered yet, see https://iogrid.org/compute")
	case store.TypeGPU:
		return errors.New("GPU jobs cannot be ordered yet, see https://iogrid.org/gpu")
	case store.TypeIOSBuild:
		if w.IOSBuild == nil {
			return errors.New("workload.type=ios_build requires ios_build payload")
		}
		// Source modes: git-based (repo_url), legacy tarball
		// (source_tarball_s3_key), or uploaded to the build-gateway, which
		// says so with a label.
		uploaded := w.Labels["source"] == "upload" && w.Labels["build_id"] != ""
		if w.IOSBuild.RepoURL == "" && w.IOSBuild.SourceTarballS3Key == "" && !uploaded {
			return errors.New("ios_build requires either repo_url or source_tarball_s3_key")
		}
		if w.IOSBuild.RepoURL != "" && w.IOSBuild.BuildCommand == "" && len(w.IOSBuild.BuildCommands) == 0 {
			return errors.New("ios_build.build_command required when repo_url is set")
		}
	case store.TypeAndroidBuild:
		if w.AndroidBuild == nil {
			return errors.New("workload.type=android_build requires android_build payload")
		}
	case store.TypeProgram:
		if w.Program == nil {
			return errors.New("workload.type=program requires program payload")
		}
	default:
		return errors.New("unknown workload.type")
	}
	return nil
}

// validateAndroidBuild refuses what docs/contracts/builds-v1 refuses. Each of these would
// else end at a Mac, or bring private code to one that is not trusted.
func validateAndroidBuild(w *store.Workload, in *workloadsv1.AndroidBuildRequest) error {
	if w.Type != store.TypeAndroidBuild {
		return nil
	}
	switch in.GetSource() {
	case workloadsv1.BuildSource_BUILD_SOURCE_GIT:
		u, err := url.Parse(in.GetRepoUrl())
		if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
			return errors.New("android_build.repo_url must be an https:// address without a login")
		}
	case workloadsv1.BuildSource_BUILD_SOURCE_UPLOAD:
		if in.GetRepoUrl() != "" {
			return errors.New("android_build has an uploaded source and a repo_url")
		}
		if in.GetAnyOwner() {
			return errors.New("android_build: an uploaded source is private, it is for trusted providers only")
		}
	default:
		return errors.New("android_build.source required")
	}
	switch {
	case in.GetBuildCommand() == "":
		return errors.New("android_build.build_command required")
	case in.GetImage() == "":
		return errors.New("android_build.image required")
	case in.GetCpu() == 0 || in.GetMemoryMib() == 0 || in.GetTimeoutSecs() == 0:
		return errors.New("android_build.cpu, memory_mib and timeout_secs required")
	case in.GetMemoryMib() > maxMachineMiB, in.GetTimeoutSecs() > maxBuildSecs && !in.GetDemo(), in.GetTimeoutSecs() > maxDemoSecs:
		return errors.New("android_build: more memory or time than a machine can have")
	case w.Labels["build_id"] == "":
		return errors.New("android_build needs the label build_id")
	}
	return nil
}

// validateProgram refuses an order that leaves something open, or that could be read in two ways.
// build-gateway has asked the registry and the customer's balance.
func validateProgram(w *store.Workload, in *workloadsv1.ProgramRequest) error {
	p := w.Program
	_, digest, pinned := strings.Cut(in.GetImage(), "@sha256:")
	model, ours := strings.CutPrefix(in.GetImage(), store.OwnAI)
	switch {
	case w.Type != store.TypeProgram:
		return nil
	case p.ProgramID == "" || w.Labels["build_id"] == "":
		return errors.New("program.program_id and the label build_id required")
	case p.Copy == 0 || p.Copy > p.Copies || p.Copies > maxCopies:
		return fmt.Errorf("program.copy must be one of its copies, at most %d", maxCopies)
	case ours && (model == "" || strings.Trim(model, "abcdefghijklmnopqrstuvwxyz0123456789.-") != ""):
		return errors.New("program.image must have the name of a model")
	case !ours && (!pinned || len(digest) != 64 || strings.Trim(digest, "0123456789abcdef") != ""):
		return errors.New("program.image must have its digest")
	case p.Processor == "" && in.GetProcessor() != workloadsv1.Processor_PROCESSOR_UNSPECIFIED:
		return errors.New("program.processor is not known")
	case ours && p.Processor == "":
		return errors.New("program.processor required for a model")
	case p.CPUs == 0 || p.MemoryMiB == 0:
		return errors.New("program.cpus and memory_mib required")
	case p.MemoryMiB > maxMachineMiB || p.CardMemoryMiB > maxMachineMiB || p.EndsAfterSecs > maxBuildSecs:
		return errors.New("program: more memory or time than a computer can give")
	case in.GetStays() == (p.EndsAfterSecs > 0):
		return errors.New("program: exactly one of ends_after_secs and stays required")
	case p.Port > 65535:
		return errors.New("program.port is no port")
	case p.Ready != "" && (p.Port == 0 || !strings.HasPrefix(p.Ready, "/")):
		return errors.New("program.ready must be a path, and needs a port")
	case p.Country != "" && (len(p.Country) != 2 || strings.Trim(p.Country, "ABCDEFGHIJKLMNOPQRSTUVWXYZ") != ""):
		return errors.New("program.country must be two capital letters")
	}
	return nil
}

// maxCopies of one program.
const maxCopies = 10

// Far above what build-gateway orders. A number beyond them is a mistake, and could turn
// into a negative one where it is added up.
const (
	maxMachineMiB = 1 << 20
	maxBuildSecs  = 24 * 60 * 60
	// maxDemoSecs is builds.NoTimeLimit of build-gateway: a phone in the browser runs until
	// somebody ends it. As a duration it is far from an overflow.
	maxDemoSecs = 2 * 365 * 24 * 60 * 60
)

func mapStoreErr(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, store.ErrNotFound):
		return connect.NewError(connect.CodeNotFound, err)
	case errors.Is(err, store.ErrInvalidState):
		return connect.NewError(connect.CodeFailedPrecondition, err)
	default:
		return connect.NewError(connect.CodeInternal, err)
	}
}
