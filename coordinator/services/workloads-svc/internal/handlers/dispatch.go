package handlers

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"

	workloadsv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/workloads/v1"
	"github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/workloads/v1/workloadsv1connect"
	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/dispatcher"
	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/scheduler"
	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/providerauth"
	"github.com/iogrid/iogrid/coordinator/shared/server"
	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// DispatchHandler implements the WorkloadDispatchService Connect-Go
// interface. The bidi stream is the canonical production path: daemons
// open the stream, identify themselves with a DaemonHello, and the
// coordinator pushes WorkloadAssignment frames over the same channel.
type DispatchHandler struct {
	workloadsv1connect.UnimplementedWorkloadDispatchServiceHandler
	Store      store.Store
	Dispatcher *dispatcher.D
	Log        *slog.Logger
	// ProviderEndpointTemplate is the host:port the proxy-gateway dials
	// to forward customer bytes to *any* daemon connected via this
	// workloads-svc replica. In the Phase 0 NAT-bound layout every
	// daemon's traffic is tunnelled through this single workloads-svc
	// listener (the TCP-over-DispatchFrame forwarder); the per-daemon
	// stream is selected internally by attempt id.
	//
	// Wired from the WORKLOADS_SVC_PROVIDER_ENDPOINT env var by the
	// service's main.go. Empty == "no provider endpoint advertised";
	// proxy-gateway will then fall back to its DEV_PROVIDER_ENDPOINT
	// static pool.
	ProviderEndpointTemplate string

	// BuildGateway forwards the status updates of builds to the build-gateway's
	// internal callback API. nil == not configured (no BUILD_GATEWAY_INTERNAL_URL);
	// status updates are then only persisted locally and never reach the
	// customer-facing build record. Set in main.go from
	// BUILD_GATEWAY_INTERNAL_URL + BUILD_GATEWAY_DISPATCH_TOKEN.
	BuildGateway BuildGatewayForwarder

	// Keys are asked again and again whether the credential that has opened a stream still counts. nil: nobody asks.
	Keys providerauth.KeyFunc
}

// pingInterval is how often a daemon hears from us on an idle stream. The daemon
// counts on two pings in ten seconds (SILENT_AFTER in
// daemon/crates/routing/src/egress.rs).
const pingInterval = 5 * time.Second

// pingsPerCheck: once a minute an open stream asks whether the machine may still have it.
const pingsPerCheck = 12

// errNotAllowed ends the stream of one that may not, see dispatcher.D.Allowed. Its program then
// tries again ever more rarely.
var errNotAllowed = connect.NewError(connect.CodeUnauthenticated,
	errors.New("its owner has removed this machine from his account or set it up again, or it needs a newer version of this program"))

// StopTime is for how long the service goes on after it was told to stop: for
// calls that still come here, and for the open tunnels. A home without a tunnel
// does not wait for it.
const StopTime = 5 * time.Second

// lastReports is how long a home has to tell the bytes of its last tunnel, which
// it does when it hears that the tunnel has ended.
const lastReports = 500 * time.Millisecond

// NewDispatchHandler wires the deps.
func NewDispatchHandler(s store.Store, d *dispatcher.D, log *slog.Logger) *DispatchHandler {
	if log == nil {
		log = slog.Default()
	}
	return &DispatchHandler{Store: s, Dispatcher: d, Log: log}
}

// Dispatch is the long-lived bidi stream. The handler:
//
//  1. Waits for a DaemonHello, registers the daemon in the dispatcher.
//  2. Sends a CoordinatorHello ack.
//  3. Forwards every Assignment the dispatcher pushes onto the stream.
//  4. Persists every WorkloadStatusUpdate the daemon sends back, and takes
//     over a changed offer from a further DaemonHello.
//  5. On error / EOF / drain, unregisters the daemon cleanly.
//  6. When the service is told to stop, ends the stream itself, so that the daemon
//     comes back to a pod that stays: at once, or after its open tunnels. The end
//     is a clean one, which makes the daemon wait for its shortest time (0.5 to 1 s,
//     run_with_reconnect in daemon/crates/transport/src/lib.rs).
func (h *DispatchHandler) Dispatch(
	ctx context.Context,
	stream *connect.BidiStream[workloadsv1.DispatchFrame, workloadsv1.DispatchFrame],
) error {
	// #271: surface the lifecycle of every bidi stream so we can tell
	// apart "daemon never sent a frame" (edge dropped the request body)
	// from "DaemonHello arrived but registration failed" (handler bug).
	remote := server.ClientIP(stream.RequestHeader(), stream.Peer().Addr)
	h.Log.Info("dispatch stream opened",
		slog.String("remote_addr", remote),
		slog.String("user_agent", stream.RequestHeader().Get("User-Agent")),
	)
	defer h.Log.Info("dispatch stream closing",
		slog.String("remote_addr", remote),
	)

	// Reception loop runs in this goroutine; sending lives on the
	// `outbox` channel populated by the dispatcher Send hook.
	hello, err := stream.Receive()
	if err != nil {
		if errors.Is(err, io.EOF) {
			h.Log.Warn("dispatch stream: client EOF before DaemonHello — edge dropped the request body or client gave up",
				slog.String("remote_addr", remote),
			)
			return nil
		}
		h.Log.Warn("dispatch stream: recv error before DaemonHello",
			slog.String("remote_addr", remote),
			slog.String("error", err.Error()),
		)
		return err
	}
	dh := hello.GetDaemonHello()
	if dh == nil {
		h.Log.Warn("dispatch stream: first frame was not DaemonHello",
			slog.String("remote_addr", remote),
		)
		return connect.NewError(connect.CodeInvalidArgument, errors.New("first frame must be daemon_hello"))
	}
	providerID := uuidString(dh.GetProviderId())
	if providerID == "" {
		h.Log.Warn("dispatch stream: DaemonHello.provider_id was empty",
			slog.String("remote_addr", remote),
		)
		return connect.NewError(connect.CodeInvalidArgument, errors.New("daemon_hello.provider_id required"))
	}
	h.Log.Info("daemon hello received",
		slog.String("provider_id", providerID),
		slog.String("remote_addr", remote),
		slog.Int("eligible_types", len(dh.GetEligibleTypes())),
		slog.Int("max_concurrent", int(dh.GetMaxConcurrent())),
	)

	// The key may count for a minute more, see providerauth.RemoteKeys.
	stays, takesNew := h.Dispatcher.Allowed(ctx, providerID)
	if !stays {
		return errNotAllowed
	}

	// Send back a coordinator-hello so the daemon knows we adopted it. Only then is
	// it registered: the daemon ends a stream whose first frame is another one, and
	// an order could be faster. What the daemon sends meanwhile waits in the stream.
	if err := stream.Send(&workloadsv1.DispatchFrame{
		Frame: &workloadsv1.DispatchFrame_CoordinatorHello{
			CoordinatorHello: &workloadsv1.CoordinatorHello{
				ProviderId: uuidProto(providerID),
				AcceptedAt: timestamppb.New(time.Now().UTC()),
			},
		},
	}); err != nil {
		return err
	}

	// Register with the dispatcher. The Send hook converts the
	// dispatcher's internal Assignment struct into the wire frame.
	var sendMu sync.Mutex
	over := false // a write after the end of the handler panics, and tunnels can outlive it
	defer func() {
		sendMu.Lock()
		over = true
		sendMu.Unlock()
	}()
	sendFrame := func(f *workloadsv1.DispatchFrame) error {
		sendMu.Lock()
		defer sendMu.Unlock()
		if over {
			return errors.New("the dispatch stream has ended")
		}
		return stream.Send(f)
	}
	conn := &dispatcher.Connection{
		ProviderID:   providerID,
		EndpointHint: h.ProviderEndpointTemplate,
		Snapshot:     snapshotFromHello(providerID, dh),
		NothingNew:   !takesNew,
		Limit:        h.Dispatcher.LimitNow(ctx, providerID),
		Counts: func(ctx context.Context) bool {
			if h.Keys == nil {
				return true
			}
			_, err := providerauth.Verify(providerauth.Newest(ctx), svcauth.Bearer(stream.RequestHeader()), h.Keys)
			return !errors.Is(err, providerauth.ErrInvalid)
		},
		Send: func(a *dispatcher.Assignment) error {
			w, err := h.Store.GetWorkload(ctx, a.WorkloadID)
			if err != nil {
				return err
			}
			return sendFrame(&workloadsv1.DispatchFrame{
				Frame: &workloadsv1.DispatchFrame_Assignment{
					Assignment: &workloadsv1.WorkloadAssignment{
						Workload:  workloadToProto(w),
						AttemptId: uuidProto(a.ID),
						Deadline:  timestamppb.New(a.Deadline),
					},
				},
			})
		},
		SendTunnelOpen: func(attemptID, targetHostPort string) error {
			return sendFrame(&workloadsv1.DispatchFrame{
				Frame: &workloadsv1.DispatchFrame_TunnelOpen{
					TunnelOpen: &workloadsv1.TunnelOpen{
						AttemptId:      uuidProto(attemptID),
						TargetHostPort: targetHostPort,
					},
				},
			})
		},
		SendTunnelData: func(attemptID string, payload []byte) error {
			return sendFrame(&workloadsv1.DispatchFrame{
				Frame: &workloadsv1.DispatchFrame_TunnelData{
					TunnelData: &workloadsv1.TunnelData{
						AttemptId: uuidProto(attemptID),
						Payload:   payload,
					},
				},
			})
		},
		SendTunnelClose: func(attemptID, reason string) error {
			return sendFrame(&workloadsv1.DispatchFrame{
				Frame: &workloadsv1.DispatchFrame_TunnelClose{
					TunnelClose: &workloadsv1.TunnelClose{
						AttemptId: uuidProto(attemptID),
						Error:     reason,
					},
				},
			})
		},
	}
	h.Dispatcher.Register(conn)
	if v := conn.Snapshot.HostMacosVersion; v > 0 {
		// For the poll, which may reach another replica and does not tell it.
		if err := h.Store.SetMacOS(ctx, providerID, v); err != nil {
			h.Log.Warn("macOS version not recorded",
				slog.String("provider_id", providerID), slog.String("error", err.Error()))
		}
	}
	// Identity-safe teardown: when this provider holds two concurrent
	// dispatch streams (e.g. a Mac advertising bandwidth on one and
	// bandwidth+IOS_BUILD on another, #806), this stream's deferred
	// teardown must not evict the OTHER, still-live connection.
	defer h.Dispatcher.UnregisterConn(conn)

	// #705: keep the SERVER→CLIENT half of the dispatch stream warm with a
	// periodic ping. The daemon already pings client→server, but
	// nothing flowed server→client between the CoordinatorHello (at open)
	// and the first Assignment — so for a REMOTE daemon the idle reverse
	// half went stale at the Traefik edge and the Assignment frame was
	// never delivered (proven in-cluster-fine by the #708 bisect; the bug
	// is the idle edge). No h2 PING does this: the daemon's own keepalive was
	// removed in #273's reconnect-loop fix, and Traefik's goes to this service
	// only. So we keep the reverse half alive at the APPLICATION layer.
	//
	// The daemon also takes a ping as a sign that its line still has the
	// address the stream was opened from. After two missing ones it asks
	// for its address again (GET /api/v1/providers/address).
	pingCtx, cancelPing := context.WithCancel(ctx)
	defer cancelPing()
	go func() {
		t := time.NewTicker(pingInterval)
		defer t.Stop()
		for n := 1; ; n++ {
			select {
			case <-pingCtx.Done():
				return
			case <-t.C:
				if err := sendFrame(&workloadsv1.DispatchFrame{
					Frame: &workloadsv1.DispatchFrame_Ping{Ping: timestamppb.New(time.Now().UTC())},
				}); err != nil {
					return // stream gone; the receive loop will also exit
				}
				// Release ends the stream at once; this is for when that call got lost.
				if n%pingsPerCheck == 0 && !h.Dispatcher.Check(pingCtx, conn) {
					return
				}
			}
		}
	}()

	stop, forget := server.UntilStop(ctx)
	defer forget()
	ended := make(chan error, 1)
	go func() {
		defer func() { // outside the handler nobody else catches it, and every home would be gone
			if p := recover(); p != nil {
				h.Log.Error("dispatch stream: panic", slog.Any("panic", p), slog.String("stack", string(debug.Stack())))
				ended <- connect.NewError(connect.CodeInternal, errors.New("internal error"))
			}
		}()
		ended <- h.receive(ctx, stream, conn)
	}()
	select {
	case err := <-ended:
		return err
	case <-conn.Dropped():
		h.Dispatcher.Leave(conn, 0)
		return errNotAllowed
	case <-stop.Done():
		if ctx.Err() != nil { // the daemon has gone, not this pod
			return <-ended
		}
	}
	if h.Dispatcher.Leave(conn, StopTime) {
		select {
		case <-ended:
		case <-time.After(lastReports):
		}
	}
	return nil
}

// receive takes the frames of the daemon until its stream ends.
func (h *DispatchHandler) receive(
	ctx context.Context,
	stream *connect.BidiStream[workloadsv1.DispatchFrame, workloadsv1.DispatchFrame],
	conn *dispatcher.Connection,
) error {
	providerID := conn.ProviderID
	for {
		f, err := stream.Receive()
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		switch {
		case f.GetUpdate() != nil:
			u := f.GetUpdate()
			wid := uuidString(u.GetWorkloadId())
			if wid == "" {
				continue
			}
			s := statusFromProto(u.GetStatus())
			result := &store.Result{
				TerminalStatus: string(s),
				ExitCode:       u.GetExitCode(),
				LogsS3Key:      u.GetLogsS3Key(),
				BytesIn:        u.GetBytesIn(),
				BytesOut:       u.GetBytesOut(),
				ArtifactS3Keys: append([]string(nil), u.GetArtifactS3Keys()...),
				CompletedAt:    time.Now().UTC(),
			}
			w, err := h.Store.GetWorkload(ctx, wid)
			if err != nil {
				// It could be a build, and those are changed only by reportBuild.
				h.Log.Warn("workload status from the stream not recorded",
					slog.String("workload_id", wid),
					slog.String("status", string(s)),
					slog.String("error", err.Error()))
				continue
			}
			if w.IsBuild() {
				if !h.reportBuild(ctx, wid, uuidString(u.GetAttemptId()), providerID, s, u.GetNote(), result) {
					continue
				}
			} else if w.Type != store.TypeBandwidth {
				// Every program out there answers the order of a proxy connection with "rejected" and carries it all
				// the same. When one began and ended says the pod that has its bytes (package forwarder), and nobody
				// at whose home it goes out.
				_ = h.Store.UpdateWorkloadStatus(ctx, wid, s, u.GetNote())
				if isTerminal(s) {
					_ = h.Store.SetWorkloadResult(ctx, wid, result)
				}
			}
			// Forward the status updates of builds to the build-gateway so the
			// customer-facing build record advances (running/succeeded/...).
			// The build_id label is stamped on submission by the gateway;
			// non-build workloads (bandwidth/docker/gpu) carry no build_id
			// and are skipped. Best-effort: a forwarding error never breaks
			// the daemon's stream.
			if h.BuildGateway != nil {
				if buildID := buildIDFromWorkload(w); buildID != "" {
					if ferr := h.BuildGateway.ForwardStatus(ctx, buildID, providerID, string(s), u.GetNote(), u.GetExitCode()); ferr != nil {
						h.Log.Warn("build-gateway status forward failed",
							slog.String("build_id", buildID),
							slog.String("workload_id", wid),
							slog.String("status", string(s)),
							slog.String("error", ferr.Error()))
					}
				}
			}
		case f.GetDaemonHello() != nil:
			// The daemon offers something else from now on.
			next := snapshotFromHello(providerID, f.GetDaemonHello())
			h.Log.Info("daemon changed its offer",
				slog.String("provider_id", providerID),
				slog.Any("eligible_types", next.SupportedTypes))
			h.Dispatcher.UpdateSnapshot(conn, next)
		case f.GetPing() != nil:
			// daemon liveness — no-op (otelhttp records the rtt).
		case f.GetTunnelData() != nil:
			td := f.GetTunnelData()
			aid := uuidString(td.GetAttemptId())
			if aid == "" {
				continue
			}
			if !h.Dispatcher.DeliverTunnelData(aid, td.GetPayload()) {
				// No live forwarder bound — the proxy-gateway side
				// already closed. Drop the bytes (the daemon will
				// see TunnelClose on its next read attempt).
				h.Log.Debug("tunnel_data for unknown attempt",
					slog.String("attempt_id", aid))
			}
		case f.GetTunnelClose() != nil:
			tc := f.GetTunnelClose()
			aid := uuidString(tc.GetAttemptId())
			if aid == "" {
				continue
			}
			h.Dispatcher.DeliverTunnelClose(aid, tc.GetError())
		case f.GetDrain():
			h.Log.Info("daemon requested drain",
				slog.String("provider_id", providerID))
			return nil
		}
	}
}

// reportBuild records what the stream says about an iOS build and tells whether
// it counts. Builds are driven by the poll path; a daemon's stream may still
// decline one with scheduler_paused while its poller runs it (#811). Stored,
// that would end the build here, now that this record is what the build-gateway
// reads back after a restart (#843).
func (h *DispatchHandler) reportBuild(ctx context.Context, workloadID, attemptID, providerID string, s store.Status, note string, result *store.Result) bool {
	if s != store.StatusRunning && !s.Terminal() ||
		s == store.StatusRejected && strings.Contains(note, "scheduler_paused") {
		return false
	}
	a, err := h.Store.GetAssignment(ctx, attemptID)
	if err == nil && (a.WorkloadID != workloadID || a.ProviderID != providerID) {
		err = store.ErrNotFound
	}
	if err == nil {
		err = h.Dispatcher.Report(ctx, workloadID, attemptID, s, note, result)
	}
	if err != nil {
		h.Log.Warn("build status from the stream not recorded",
			slog.String("workload_id", workloadID),
			slog.String("attempt_id", attemptID),
			slog.String("status", string(s)),
			slog.String("error", err.Error()))
	}
	return err == nil
}

// AckAssignment is the side-band path for replay / debug tooling — the
// production path is the bidi Update frame above.
func (h *DispatchHandler) AckAssignment(
	ctx context.Context,
	req *connect.Request[workloadsv1.AckAssignmentRequest],
) (*connect.Response[workloadsv1.AckAssignmentResponse], error) {
	id := uuidString(req.Msg.GetAttemptId())
	if id == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("attempt_id required"))
	}
	a, err := h.Store.GetAssignment(ctx, id)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	w, err := h.Store.GetWorkload(ctx, a.WorkloadID)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	if w.IsBuild() {
		// Same rules as for any other report on a build (#843): not after it has
		// ended, and declining it ends it instead of freeing it for another Mac.
		st := store.StatusRunning
		if !req.Msg.GetAccepted() {
			st = store.StatusRejected
		}
		if err := h.Dispatcher.Report(ctx, w.ID, id, st, req.Msg.GetRejectionReason(), nil); err != nil {
			return nil, mapStoreErr(err)
		}
		return connect.NewResponse(&workloadsv1.AckAssignmentResponse{}), nil
	}
	if w.Type == store.TypeBandwidth { // as in receive
		return connect.NewResponse(&workloadsv1.AckAssignmentResponse{}), nil
	}
	a.Accepted = req.Msg.GetAccepted()
	if !a.Accepted {
		a.LatestStatus = store.StatusRejected
		a.RejectionReason = req.Msg.GetRejectionReason()
	} else {
		a.LatestStatus = store.StatusRunning
	}
	if err := h.Store.UpdateAssignment(ctx, a); err != nil {
		return nil, mapStoreErr(err)
	}
	return connect.NewResponse(&workloadsv1.AckAssignmentResponse{}), nil
}

func (h *DispatchHandler) GetAssignment(
	ctx context.Context,
	req *connect.Request[workloadsv1.GetAssignmentRequest],
) (*connect.Response[workloadsv1.GetAssignmentResponse], error) {
	id := uuidString(req.Msg.GetAttemptId())
	if id == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("attempt_id required"))
	}
	a, err := h.Store.GetAssignment(ctx, id)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	w, err := h.Store.GetWorkload(ctx, a.WorkloadID)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	return connect.NewResponse(&workloadsv1.GetAssignmentResponse{
		Assignment: &workloadsv1.WorkloadAssignment{
			Workload:  workloadToProto(w),
			AttemptId: uuidProto(a.ID),
			Deadline:  timestamppb.New(a.Deadline),
		},
		LatestStatus: statusToProto(a.LatestStatus),
	}), nil
}

// snapshotFromHello builds the scheduler ProviderSnapshot from a
// DaemonHello. The hello carries only the eligible-type slugs, not the
// host platform or per-capability flags the scheduler's MatchCapability
// gates on, so we infer them from the advertised types: a daemon only
// ever advertises IOS_BUILD on a macOS host (the daemon's
// eligible_workload_types gate adds IOS_BUILD only on macOS with a usable
// Xcode/Tart toolchain), and GPU on a GPU-enabled host. Without this
// inference an IOS_BUILD-capable Mac is filtered out as "no eligible
// provider" because Platform=="" and IOSBuildEnabled==false.
func snapshotFromHello(providerID string, dh *workloadsv1.DaemonHello) scheduler.ProviderSnapshot {
	supportedTypes := capabilityTypesFromHello(dh)
	iosBuild := slices.Contains(supportedTypes, store.TypeIOSBuild)
	platform := ""
	if iosBuild {
		platform = "macos"
	}
	return scheduler.ProviderSnapshot{
		ID:              providerID,
		Status:          "active",
		State:           "SCHEDULER_STATE_ACTIVE",
		SupportedTypes:  supportedTypes,
		Platform:        platform,
		IOSBuildEnabled: iosBuild,
		GPUEnabled:      slices.Contains(supportedTypes, store.TypeGPU),
		// #737: carry the host macOS version the daemon advertised so the
		// scheduler can route iOS-build jobs by required Xcode/guest-macOS.
		HostMacosVersion: dh.GetHostMacosVersion(),
	}
}

// capabilityTypesFromHello extracts the slug list the dispatcher needs
// from the DaemonHello frame.
func capabilityTypesFromHello(dh *workloadsv1.DaemonHello) []string {
	out := make([]string, 0, len(dh.GetEligibleTypes()))
	for _, t := range dh.GetEligibleTypes() {
		if s := workloadTypeSlug(t); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func isTerminal(s store.Status) bool { return s.Terminal() }
