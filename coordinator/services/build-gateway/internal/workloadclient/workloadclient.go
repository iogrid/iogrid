// Package workloadclient is the build-gateway's adapter onto workloads-svc.
//
// The gateway never talks to providers directly — it asks workloads-svc to
// dispatch a build to a provider that can do it, and learns about
// progress from the same service via the events stream.
//
// In production this is a Connect-Go client against
// iogrid.workloads.v1.WorkloadSubmissionService. The Dispatcher interface
// here is the seam — tests use the InMemory implementation which captures
// submissions in a slice and lets the test loop drive status updates.
package workloadclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"sync"
	"time"

	"connectrpc.com/connect"

	commonv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/common/v1"
	workloadsv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/workloads/v1"
	"github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/workloads/v1/workloadsv1connect"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/xcode"
)

// SubmitRequest is the build-gateway-shaped dispatch payload. We don't pass
// the proto type around so the rest of the service stays free of a hard
// dependency on the generated pb code.
type SubmitRequest struct {
	// BuildID is the gateway's id for the build, reused as the workload
	// id once the proto crosses the wire.
	BuildID string
	// WorkspaceID owns the build.
	WorkspaceID string
	// SubmittedByUserID is the customer user who fired the submission.
	// May be empty for service-tier keys.
	SubmittedByUserID string
	// TartImage is the Cirrus Labs macOS image slug the provider must
	// spawn (e.g. "ghcr.io/cirruslabs/macos-sequoia-xcode:16.2"). Empty for Android.
	TartImage string
	// AnyOf is what a build may run with that names no version, the image above first. nil: that
	// one alone.
	AnyOf []xcode.Image
	// Android is the machine of a build for Android, nil for one for the iPhone.
	Android *Machine
	// GitURL and GitRef are what the VM clones and checks out. Empty with Upload.
	GitURL string
	GitRef string
	// BuildCommand is the command the VM runs in the project folder.
	BuildCommand string
	// Upload: the customer has sent the source, the Mac fetches it from us.
	Upload bool
	// NeedsTrustedMac: only a Mac that an administrator marked may get the build.
	NeedsTrustedMac bool
	// NeedsVM: not even the owner of a Mac may run the build there without a VM.
	NeedsVM bool
	// HasSecrets: what the Mac says about the build may hold one, so workloads-svc
	// must not keep it.
	HasSecrets bool
	// Demo: the build is the machine of a demo (ADR 0006), which lets builds go first.
	Demo bool
	// TimeoutSecs is builds.Job.TimeoutSecs.
	TimeoutSecs int
}

// Machine is what a build for Android gets.
type Machine struct {
	Image          string
	CPU, MemoryMiB uint32
}

// SubmitResponse carries back the workloads-svc-assigned attempt id.
type SubmitResponse struct {
	// AttemptID is per-attempt, not per-workload. Retries on a different
	// provider get a fresh AttemptID.
	AttemptID string
	// Understood: workloads-svc observes what the build needs. One from before
	// ADR 0003 would give it to any Mac.
	Understood bool
}

// State is what workloads-svc has on record for a build.
type State struct {
	// Status is the workloads-svc slug; the values equal builds.Status.
	Status string
	// ProviderID is the provider of the latest attempt, "" if there is none.
	ProviderID string
	Note       string
	ExitCode   int32
	// StartedAt / FinishedAt are zero until the build started / ended.
	StartedAt  time.Time
	FinishedAt time.Time
	// Abandoned: workloads-svc gave the build up, no provider reported it.
	Abandoned bool
	// QueuePosition is 1 for the build that is next, and 0 for one that a Mac has.
	QueuePosition int
	// WaitingReason says in words what a queued build waits for.
	WaitingReason string
	// BuildsBefore is for the machine of a demo: how many builds go before it, and
	// BuildsBeforeNext how many go before the one of a demo that is ordered after it. nil:
	// nobody knows.
	BuildsBefore, BuildsBeforeNext *int
	// NoneCan: it waits, and no connected Mac can run it. CouldRun says what kind of computer could, in words; "": none of
	// that kind was here lately.
	NoneCan  bool
	CouldRun string
	// MacRenews is for the machine of a demo that runs: the owner of its Mac has changed something
	// there, and his Mac waits until nothing runs on it.
	MacRenews bool
	// GivenBack counts the Macs that had the build before the one that has it now, or
	// gets it next, whether they had begun or not. StartedAt belongs to the last one.
	GivenBack int
	// LastSeen is when the Mac that has it now was last heard of, and LeftAt the same of the last Mac that had
	// begun and has it no more. Zero: there is none, or workloads-svc is older than that.
	LastSeen, LeftAt time.Time
	// Failure and Measured are what the Mac says with its final report: one word for who
	// failed, and JSON. Both are empty if its program, or workloads-svc, is older than that.
	Failure  string
	Measured string
	// XcodeVersion is what the build runs with, or ran with, if it did not name one itself.
	XcodeVersion string
}

// Dispatcher is the seam against workloads-svc.
type Dispatcher interface {
	// Submit dispatches the build to workloads-svc. Returns the
	// attempt-id assigned for the first attempt. Submitting a build
	// workloads-svc already has is harmless: it keeps its attempt.
	Submit(ctx context.Context, req SubmitRequest) (SubmitResponse, error)
	// Cancel asks workloads-svc to terminate the build. Returns nil if
	// the request was accepted (the build will then transition through
	// Cancelled once the provider acks), ErrAlreadyTerminal if it has ended,
	// and ErrUnknownBuild if there is nothing to terminate, because
	// workloads-svc never got the build.
	Cancel(ctx context.Context, buildID, reason string) error
	// Lookup reads the build's state from workloads-svc, which keeps it in
	// its database. ErrUnknownBuild means workloads-svc never got the build
	// (or got it before build and workload shared one id, #843).
	Lookup(ctx context.Context, buildID string) (State, error)
}

// ErrRefused is what Submit returns if workloads-svc has read the build and does not
// want it. After any other error it may have arrived, or can be submitted later.
var ErrRefused = errors.New("workloadclient: refused by workloads-svc")

// ErrUnknownBuild is what Lookup and Cancel return for a build workloads-svc
// has no record of.
var ErrUnknownBuild = errors.New("workloadclient: build unknown to workloads-svc")

// ErrAlreadyTerminal is what Cancel returns if the build has already
// reached a terminal status by the time the request lands. The HTTP layer
// translates it to 409.
var ErrAlreadyTerminal = errors.New("workloadclient: build already terminal")

// --- InMemory implementation ------------------------------------------------

// InMemory captures dispatch calls in-process. Suitable for unit tests and
// integration tests that run the gateway against a synthetic dispatcher.
type InMemory struct {
	mu          sync.Mutex
	submissions []SubmitRequest
	cancels     []string
	// nextAttemptID is incremented monotonically so each submission gets
	// a unique id without pulling in uuid.
	nextAttemptID int
	// now is the clock source for synthesised attempt ids.
	now func() time.Time
	// onSubmit, if set, runs after each successful Submit — used by
	// tests to drive the build through subsequent state transitions.
	onSubmit func(req SubmitRequest, attemptID string)
	// shouldFail, if set, makes the next Submit fail with this error.
	shouldFail error
	outdated   bool
	// states is what Lookup answers per build id; lookupErr overrides it.
	states    map[string]State
	lookupErr error
}

// NewInMemory builds an empty dispatcher.
func NewInMemory(now func() time.Time) *InMemory {
	if now == nil {
		now = time.Now
	}
	return &InMemory{now: now}
}

// OnSubmit installs a callback fired after every successful Submit. Useful
// for test code that wants to immediately mark the build running /
// succeeded.
func (m *InMemory) OnSubmit(fn func(req SubmitRequest, attemptID string)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.onSubmit = fn
}

// FailNextSubmit makes the NEXT Submit return err. Used to test error paths.
func (m *InMemory) FailNextSubmit(err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.shouldFail = err
}

// Outdate makes it behave like a workloads-svc from before ADR 0003.
func (m *InMemory) Outdate() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.outdated = true
}

// SetState makes Lookup return st for the build.
func (m *InMemory) SetState(buildID string, st State) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.states == nil {
		m.states = map[string]State{}
	}
	m.states[buildID] = st
}

// FailLookups makes every Lookup return err until it is called with nil.
func (m *InMemory) FailLookups(err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.lookupErr = err
}

// Lookup implements Dispatcher.
func (m *InMemory) Lookup(_ context.Context, buildID string) (State, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.lookupErr != nil {
		return State{}, m.lookupErr
	}
	st, ok := m.states[buildID]
	if !ok {
		return State{}, ErrUnknownBuild
	}
	return st, nil
}

// Submissions returns a defensive copy of all captured submissions.
func (m *InMemory) Submissions() []SubmitRequest {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]SubmitRequest, len(m.submissions))
	copy(out, m.submissions)
	return out
}

// Cancels returns the build ids that had Cancel called.
func (m *InMemory) Cancels() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]string, len(m.cancels))
	copy(out, m.cancels)
	return out
}

// Submit implements Dispatcher.
func (m *InMemory) Submit(_ context.Context, req SubmitRequest) (SubmitResponse, error) {
	m.mu.Lock()
	if m.shouldFail != nil {
		err := m.shouldFail
		m.shouldFail = nil
		m.mu.Unlock()
		return SubmitResponse{}, err
	}
	m.nextAttemptID++
	attemptID := "attempt-stub-" + m.now().UTC().Format("20060102150405")
	// Append a monotonically-rising counter so attempt ids are unique
	// even when two submissions land in the same wallclock second.
	attemptID += "-" + strconv.Itoa(m.nextAttemptID)
	m.submissions = append(m.submissions, req)
	cb, understood := m.onSubmit, !m.outdated
	m.mu.Unlock()
	if cb != nil {
		cb(req, attemptID)
	}
	return SubmitResponse{AttemptID: attemptID, Understood: understood}, nil
}

// Cancel implements Dispatcher. It knows the builds that were submitted and
// those SetState was called for.
func (m *InMemory) Cancel(_ context.Context, buildID, _ string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.cancels = append(m.cancels, buildID)
	if _, ok := m.states[buildID]; ok {
		return nil
	}
	for _, sub := range m.submissions {
		if sub.BuildID == buildID {
			return nil
		}
	}
	return ErrUnknownBuild
}

// --- ConnectClient implementation -------------------------------------------

// ConnectClient is the production Dispatcher: it submits builds to
// workloads-svc over Connect-Go (iogrid.workloads.v1.WorkloadSubmissionService)
// as an IosBuildRequest or AndroidBuildRequest, and asks workloads-svc to cancel them.
//
// The seam between the gateway's build id and the workloads-svc workload id is
// the "build_id" label: we stamp it on every submitted Workload so that when
// workloads-svc later forwards a daemon status update back to the gateway it
// can name the build directly (see workloads-svc dispatch.go forwarder).
type ConnectClient struct {
	client  workloadsv1connect.WorkloadSubmissionServiceClient
	timeout time.Duration
}

// NewConnect dials workloads-svc at baseURL. httpClient may be nil (a 30s
// client is used by default — iOS build submission is a fast enqueue call,
// but we leave generous headroom for a cold workloads-svc).
func NewConnect(baseURL string, httpClient connect.HTTPClient) *ConnectClient {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 30 * time.Second}
	}
	return &ConnectClient{
		client:  workloadsv1connect.NewWorkloadSubmissionServiceClient(httpClient, baseURL),
		timeout: 30 * time.Second,
	}
}

// Submit implements Dispatcher: translates the build-shaped SubmitRequest into
// a workload and submits it to workloads-svc. The returned
// AttemptID is read from the dispatched_attempt_id label workloads-svc stamps
// on the response Workload after the scheduler picks a provider.
func (c *ConnectClient) Submit(ctx context.Context, req SubmitRequest) (SubmitResponse, error) {
	if c == nil || c.client == nil {
		return SubmitResponse{}, errors.New("workloadclient: connect client not initialised")
	}
	if c.timeout > 0 {
		cc, cancel := context.WithTimeout(ctx, c.timeout)
		defer cancel()
		ctx = cc
	}

	wl := iosWorkload(req)
	if req.Android != nil {
		wl = androidWorkload(req)
	}
	// The build id is also the workload id (#843): a second Submit finds
	// the first one, and Lookup and Cancel can name the workload.
	wl.Id = &commonv1.UUID{Value: workloadID(req.BuildID)}
	wl.Priority = workloadsv1.WorkloadPriority_WORKLOAD_PRIORITY_NORMAL
	if req.WorkspaceID != "" {
		wl.WorkspaceId = &commonv1.UUID{Value: req.WorkspaceID}
	}
	if req.SubmittedByUserID != "" {
		wl.SubmittedByUserId = &commonv1.UUID{Value: req.SubmittedByUserID}
	}

	resp, err := c.client.SubmitWorkload(ctx, connect.NewRequest(&workloadsv1.SubmitWorkloadRequest{Workload: wl}))
	if connect.CodeOf(err) == connect.CodeInvalidArgument {
		return SubmitResponse{}, fmt.Errorf("%w: %w", ErrRefused, err)
	}
	if err != nil {
		return SubmitResponse{}, fmt.Errorf("workloadclient: submit to workloads-svc: %w", err)
	}
	out := resp.Msg.GetWorkload()
	if out == nil {
		return SubmitResponse{}, errors.New("workloadclient: workloads-svc returned empty workload")
	}
	attemptID := ""
	if out.Labels != nil {
		attemptID = out.Labels["dispatched_attempt_id"]
	}
	if attemptID == "" {
		// Scheduler accepted the workload but no provider attempt was bound
		// yet (no eligible Mac connected). Surface the workload id so the
		// status forwarder can still correlate; the build stays dispatched
		// and the daemon attempt id arrives with the first status update.
		if out.Id != nil {
			attemptID = out.Id.Value
		}
	}
	return SubmitResponse{AttemptID: attemptID, Understood: out.Labels["understands_protocol"] == "2"}, nil
}

func iosWorkload(req SubmitRequest) *workloadsv1.Workload {
	labels := map[string]string{
		// build_id is the routing key for the status forwarder.
		"build_id": req.BuildID,
		// workloads-svc ends a build whose Mac does not.
		"timeout_secs": strconv.Itoa(req.TimeoutSecs),
	}
	if req.Upload {
		labels["source"] = "upload"
	}
	if req.NeedsTrustedMac {
		labels["needs_trusted_mac"] = "true"
	}
	if req.NeedsVM {
		labels["needs_vm"] = "true"
	}
	if req.HasSecrets {
		labels["has_secrets"] = "true"
	}
	if req.Demo {
		labels["demo"] = "true"
	}
	if len(req.AnyOf) > 1 {
		if images, err := json.Marshal(req.AnyOf); err == nil {
			labels["any_of"] = string(images)
		}
	}
	return &workloadsv1.Workload{
		Type:   commonv1.WorkloadType_WORKLOAD_TYPE_IOS_BUILD,
		Labels: labels,
		Payload: &workloadsv1.Workload_IosBuild{
			IosBuild: &workloadsv1.IosBuildRequest{
				TartImage:     req.TartImage,
				BuildCommands: []string{req.BuildCommand},
				RepoUrl:       req.GitURL,
				GitRef:        req.GitRef,
				BuildCommand:  req.BuildCommand,
			},
		},
	}
}

// androidWorkload says in fields what iosWorkload says in labels.
func androidWorkload(req SubmitRequest) *workloadsv1.Workload {
	b := &workloadsv1.AndroidBuildRequest{
		Source: workloadsv1.BuildSource_BUILD_SOURCE_GIT, RepoUrl: req.GitURL, GitRef: req.GitRef, BuildCommand: req.BuildCommand,
		Image: req.Android.Image, Cpu: req.Android.CPU, MemoryMib: req.Android.MemoryMiB,
		TimeoutSecs: uint32(req.TimeoutSecs), AnyOwner: !req.NeedsTrustedMac, Demo: req.Demo,
	}
	if req.Upload {
		b.Source = workloadsv1.BuildSource_BUILD_SOURCE_UPLOAD
	}
	return &workloadsv1.Workload{
		Type:    commonv1.WorkloadType_WORKLOAD_TYPE_ANDROID_BUILD,
		Labels:  map[string]string{"build_id": req.BuildID},
		Payload: &workloadsv1.Workload_AndroidBuild{AndroidBuild: b},
	}
}

// workloadID is the build id in the canonical UUID form workloads-svc stores.
// Build ids are 32 hex digits (builds.randomHexID); anything else is passed on
// unchanged.
func workloadID(buildID string) string {
	if len(buildID) != 32 {
		return buildID
	}
	return buildID[:8] + "-" + buildID[8:12] + "-" + buildID[12:16] + "-" + buildID[16:20] + "-" + buildID[20:]
}

// Lookup implements Dispatcher.
func (c *ConnectClient) Lookup(ctx context.Context, buildID string) (State, error) {
	if c == nil || c.client == nil {
		return State{}, errors.New("workloadclient: connect client not initialised")
	}
	if c.timeout > 0 {
		cc, cancel := context.WithTimeout(ctx, c.timeout)
		defer cancel()
		ctx = cc
	}
	resp, err := c.client.GetWorkload(ctx, connect.NewRequest(&workloadsv1.GetWorkloadRequest{
		Id: &commonv1.UUID{Value: workloadID(buildID)},
	}))
	if connect.CodeOf(err) == connect.CodeNotFound {
		return State{}, ErrUnknownBuild
	}
	if err != nil {
		return State{}, fmt.Errorf("workloadclient: get workload: %w", err)
	}
	w := resp.Msg.GetWorkload()
	st := State{
		Status:     w.GetStatus(),
		ProviderID: w.GetLabels()["dispatched_provider_id"],
		Note:       w.GetLabels()["result_note"],
		ExitCode:   resp.Msg.GetResult().GetExitCode(),
		Abandoned:  w.GetLabels()["result_abandoned"] == "true",

		WaitingReason: w.GetLabels()["waiting_reason"],
		MacRenews:     w.GetLabels()["mac_renews"] == "true",
		NoneCan:       w.GetLabels()["none_can"] == "true",
		CouldRun:      w.GetLabels()["could_run"],
		Failure:       w.GetLabels()["result_failure"],
		Measured:      w.GetLabels()["result_measured"],
		XcodeVersion:  w.GetLabels()["xcode_version"],
	}
	// Both are left out when they are 0, and by a workloads-svc from before ADR 0003.
	st.QueuePosition, _ = strconv.Atoi(w.GetLabels()["queue_position"])
	st.GivenBack, _ = strconv.Atoi(w.GetLabels()["given_back"])
	st.LastSeen, _ = time.Parse(time.RFC3339Nano, w.GetLabels()["last_seen_at"])
	st.LeftAt, _ = time.Parse(time.RFC3339Nano, w.GetLabels()["left_at"])
	for name, to := range map[string]**int{"builds_before": &st.BuildsBefore, "builds_before_next": &st.BuildsBeforeNext} {
		if n, err := strconv.Atoi(w.GetLabels()[name]); err == nil {
			*to = &n
		}
	}
	if t := w.GetStartedAt(); t != nil {
		st.StartedAt = t.AsTime()
	}
	if t := w.GetFinishedAt(); t != nil {
		st.FinishedAt = t.AsTime()
	}
	return st, nil
}

// Cancel implements Dispatcher: asks workloads-svc to cancel the build's
// workload, which also stops it from being handed to a provider. The gateway
// learns the Cancelled status from its next reconcile.
func (c *ConnectClient) Cancel(ctx context.Context, buildID, reason string) error {
	if c == nil || c.client == nil {
		return errors.New("workloadclient: connect client not initialised")
	}
	if c.timeout > 0 {
		cc, cancel := context.WithTimeout(ctx, c.timeout)
		defer cancel()
		ctx = cc
	}
	_, err := c.client.CancelWorkload(ctx, connect.NewRequest(&workloadsv1.CancelWorkloadRequest{
		Id:     &commonv1.UUID{Value: workloadID(buildID)},
		Reason: reason,
	}))
	if err != nil {
		// Nothing there to stop. The caller has to know: a build that is still
		// queued in the gateway would otherwise be submitted later on.
		if connect.CodeOf(err) == connect.CodeNotFound {
			return ErrUnknownBuild
		}
		// Ended under the caller's feet: the next reconcile brings the outcome.
		if connect.CodeOf(err) == connect.CodeFailedPrecondition {
			return ErrAlreadyTerminal
		}
		return fmt.Errorf("workloadclient: cancel workload: %w", err)
	}
	return nil
}
