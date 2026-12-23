// Build orchestration layer for the build-gateway.
//
// The Service struct ties together the store, the workloads-svc dispatcher,
// the artifact storage, the webhook dispatcher, and the metering emitter.
// HTTP handlers in internal/server hold a Service instance and call its
// methods — they do NOT poke at the underlying interfaces directly.
//
// Keeping the orchestration here (rather than scattered through handlers)
// makes the lifecycle testable end-to-end without an HTTP server, and lets
// the dispatch / status-update path be driven from a non-HTTP source
// (workloads-svc stream listener) without duplicating logic.
package builds

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"strings"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/gridsettle"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/metering"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/s3artifact"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/webhook"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/workloadclient"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/xcode"
)

// Store is the persistence contract — implemented by internal/store. Defined
// here as a narrow interface to avoid an import cycle. Adapter is in
// internal/store via the StoreAdapter helper.
type Store interface {
	Create(ctx context.Context, b *Build) error
	Get(ctx context.Context, workspaceID, id string) (*Build, error)
	GetByIDInternal(ctx context.Context, id string) (*Build, error)
	Update(ctx context.Context, id string, mutator func(*Build) error) (*Build, error)
	List(ctx context.Context, workspaceID string, status Status, limit int) ([]*Build, error)
	// ListOpen returns every build (across all workspaces) that is not finished
	// with: its status is not terminal — i.e. still queued/dispatched/running —
	// or it has ended and still has SettleDue or WithdrawDue set (#843). The
	// stale-build reaper (#811) consults this to find rows stuck past their TTL
	// with no daemon heartbeat so it can fail them rather than leak the slot
	// forever.
	ListOpen(ctx context.Context) ([]*Build, error)
}

// ListFilter is the public, handler-facing list filter. The Service
// flattens it into the Store.List signature so the persistence layer stays
// free of build-domain types.
type ListFilter struct {
	WorkspaceID string
	Status      Status
	Limit       int
}

// ErrValidation is the umbrella type for input validation failures. The
// HTTP layer maps it to 400 with the embedded message.
type ErrValidation struct {
	Field   string
	Message string
}

// Error implements error.
func (e *ErrValidation) Error() string {
	if e.Field == "" {
		return e.Message
	}
	return fmt.Sprintf("%s: %s", e.Field, e.Message)
}

// SubmitRequest is the customer-supplied submission payload, post-decode.
type SubmitRequest struct {
	GitURL        string
	GitRef        string
	XcodeVersion  string
	BuildCommand  string
	SigningTeamID string
	EnvVars       map[string]string
	// WebhookURL and WebhookSecret are optional; if either is set the
	// other must also be set (we'll refuse partial config).
	WebhookURL    string
	WebhookSecret string
}

// Service ties the building blocks together.
type Service struct {
	store      Store
	dispatcher workloadclient.Dispatcher
	storage    s3artifact.Storage
	webhooks   webhook.Dispatcher
	metering   metering.Emitter
	gridSettle gridsettle.Settler
	wallets    gridsettle.WalletResolver
	// providerWallets resolves a build's provider_id to the provider owner's
	// $GRID payout wallet so settlement pays the provider on-chain (#748).
	providerWallets gridsettle.ProviderWalletResolver
	logs            *LogHub
	logger          *slog.Logger
	now             func() time.Time
	// idGen produces a new opaque build id. Defaults to a 16-byte random
	// hex string; overridden in tests for deterministic ids.
	idGen func() string
	// presignTTL is how long pre-signed artifact GET URLs live.
	presignTTL time.Duration
}

// Options bundles dependencies for NewService.
type Options struct {
	Store           Store
	Dispatcher      workloadclient.Dispatcher
	Storage         s3artifact.Storage
	Webhooks        webhook.Dispatcher
	Metering        metering.Emitter
	GridSettle      gridsettle.Settler
	Wallets         gridsettle.WalletResolver
	ProviderWallets gridsettle.ProviderWalletResolver
	Logs            *LogHub
	Logger          *slog.Logger
	Now             func() time.Time
	IDGen           func() string
	PresignTTL      time.Duration
}

// NewService builds a Service. All required dependencies (store, dispatcher,
// storage) MUST be non-nil — NewService panics otherwise to fail fast.
func NewService(opts Options) *Service {
	if opts.Store == nil || opts.Dispatcher == nil || opts.Storage == nil {
		panic("builds.NewService: store, dispatcher, and storage are required")
	}
	if opts.Webhooks == nil {
		opts.Webhooks = webhook.Noop{}
	}
	if opts.Metering == nil {
		opts.Metering = metering.NewInMemory()
	}
	if opts.GridSettle == nil {
		opts.GridSettle = gridsettle.Noop{}
	}
	if opts.Wallets == nil {
		opts.Wallets = gridsettle.NoopWalletResolver{}
	}
	if opts.ProviderWallets == nil {
		opts.ProviderWallets = gridsettle.NoopProviderWalletResolver{}
	}
	if opts.Logs == nil {
		opts.Logs = NewLogHub(0)
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.IDGen == nil {
		opts.IDGen = randomHexID
	}
	if opts.PresignTTL <= 0 {
		opts.PresignTTL = 15 * time.Minute
	}
	return &Service{
		store:           opts.Store,
		dispatcher:      opts.Dispatcher,
		storage:         opts.Storage,
		webhooks:        opts.Webhooks,
		metering:        opts.Metering,
		gridSettle:      opts.GridSettle,
		wallets:         opts.Wallets,
		providerWallets: opts.ProviderWallets,
		logs:            opts.Logs,
		logger:          opts.Logger,
		now:             opts.Now,
		idGen:           opts.IDGen,
		presignTTL:      opts.PresignTTL,
	}
}

// rejectTimeout bounds what Submit still does for a build workloads-svc did not
// take: record that, and withdraw it. ReapStale repeats the withdrawal.
const rejectTimeout = 10 * time.Second

// Submit validates the request, creates a Build, dispatches to workloads-svc,
// and returns the persisted Build with status set to queued (or dispatched
// once the synchronous Submit call returns).
func (s *Service) Submit(ctx context.Context, workspaceID, userID, plan string, req SubmitRequest) (*Build, error) {
	if err := validateSubmit(req); err != nil {
		return nil, err
	}
	if workspaceID == "" {
		return nil, &ErrValidation{Field: "workspace_id", Message: "missing workspace context"}
	}

	tartImage, _ := xcode.TartImage(req.XcodeVersion)
	if tartImage == "" {
		// Caller passed an empty version — apply the default.
		req.XcodeVersion = xcode.DefaultVersion
		tartImage, _ = xcode.TartImage(req.XcodeVersion)
	}

	bucket, err := s.storage.EnsureWorkspaceBucket(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("ensure bucket: %w", err)
	}
	id := s.idGen()
	artifactBucket, artifactPrefix := s.storage.ArtifactPrefixFor(workspaceID, id)
	_ = bucket // reserved for future per-workspace overrides

	b := &Build{
		ID:                id,
		WorkspaceID:       workspaceID,
		SubmittedByUserID: userID,
		GitURL:            req.GitURL,
		GitRef:            req.GitRef,
		XcodeVersion:      req.XcodeVersion,
		BuildCommand:      req.BuildCommand,
		SigningTeamID:     req.SigningTeamID,
		EnvVars:           req.EnvVars,
		Status:            StatusQueued,
		ArtifactBucket:    artifactBucket,
		ArtifactPrefix:    artifactPrefix,
		SubmittedAt:       s.now(),
	}
	if req.WebhookURL != "" {
		b.Webhook = &Webhook{URL: req.WebhookURL, Secret: req.WebhookSecret}
	}
	// Resolve the customer's $GRID wallet so the finished build can settle
	// the provider's earnings (#718). Best-effort: an empty wallet (no
	// binding / resolver error) just makes settlement a no-op later.
	if s.wallets != nil && userID != "" {
		if wallet, werr := s.wallets.ResolveWallet(ctx, userID); werr != nil {
			s.logger.Warn("wallet resolve failed; build will not settle",
				slog.String("build_id", id), slog.String("error", werr.Error()))
		} else {
			b.CustomerWallet = wallet
		}
	}
	if err := s.store.Create(ctx, b); err != nil {
		return nil, err
	}

	// Submission to workloads-svc — failure here transitions the build
	// straight to rejected so the customer learns about it on the next
	// GET. We deliberately return success to the caller (the build was
	// persisted) and surface the rejection in the status field. This
	// also matches the proxy-gateway pattern: 202-on-record, then status
	// reveals dispatch outcome.
	resp, err := s.dispatcher.Submit(ctx, s.dispatchRequest(b, tartImage))
	if err != nil {
		s.logger.Warn("submit: dispatcher rejected",
			slog.String("build_id", id),
			slog.String("error", err.Error()),
		)
		// The error may also be that the customer's connection has ended. That
		// ends ctx, but the build must end all the same: left queued, it would
		// be submitted by the next reconcile, run and be charged (#843).
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), rejectTimeout)
		defer cancel()
		updated, uerr := s.store.Update(ctx, id, func(curr *Build) error {
			if curr.Status != StatusQueued {
				return ErrInvalidTransition // it did arrive and is under way
			}
			curr.Status = StatusRejected
			curr.StatusNote = "dispatcher rejected: " + err.Error()
			now := s.now()
			curr.FinishedAt = &now
			// The error may hide a submission that did arrive (a timeout, a
			// restarting workloads-svc): do not let a provider run it (#843).
			curr.WithdrawDue = true
			return nil
		})
		if errors.Is(uerr, ErrInvalidTransition) {
			return s.store.GetByIDInternal(ctx, id)
		}
		if uerr != nil {
			return nil, uerr // still queued: the next reconcile takes it on
		}
		s.withdraw(ctx, updated)
		s.fireWebhook(ctx, updated, "")
		return updated, nil
	}

	updated, err := s.markDispatched(ctx, id, resp.AttemptID)
	if err != nil {
		return nil, err
	}
	_ = plan // plan-based webhook gating is enforced by the handler
	return updated, nil
}

// dispatchRequest is the workloads-svc submission for b. It is built from the
// stored record, so a gateway that restarted can send it again.
func (s *Service) dispatchRequest(b *Build, tartImage string) workloadclient.SubmitRequest {
	sourceBucket, sourceKey := s.storage.SourcePrefixFor(b.WorkspaceID, b.ID)
	return workloadclient.SubmitRequest{
		BuildID:           b.ID,
		WorkspaceID:       b.WorkspaceID,
		SubmittedByUserID: b.SubmittedByUserID,
		TartImage:         tartImage,
		BuildCommands:     []string{b.BuildCommand},
		// git-based dispatch (preferred — drives the daemon Tart driver).
		GitURL:         b.GitURL,
		GitRef:         b.GitRef,
		BuildCommand:   b.BuildCommand,
		SourceBucket:   sourceBucket,
		SourceKey:      sourceKey,
		ArtifactBucket: b.ArtifactBucket,
		ArtifactPrefix: b.ArtifactPrefix,
		EnvVars:        b.EnvVars,
		SigningTeamID:  b.SigningTeamID,
	}
}

// markDispatched records that workloads-svc has the build. Status updates from
// the provider (running / terminal) arrive on a separate channel and drive
// subsequent transitions; one that was faster than this call stays. So does a
// cancellation, and then workloads-svc must drop what it has just got.
func (s *Service) markDispatched(ctx context.Context, id, attemptID string) (*Build, error) {
	var advanced bool
	updated, err := s.store.Update(ctx, id, func(curr *Build) error {
		if curr.ProviderAttemptID == "" {
			curr.ProviderAttemptID = attemptID
		}
		if advanced = curr.Status == StatusQueued; advanced {
			curr.Status = StatusDispatched
		}
		return nil
	})
	if err == nil && advanced {
		s.fireWebhook(ctx, updated, "dispatched to workloads-svc")
	}
	if err == nil && updated.WithdrawDue {
		s.withdraw(ctx, updated)
	}
	return updated, err
}

// withdraw tells workloads-svc to drop a build the gateway has ended on its own.
// WithdrawDue stays set, and ReapStale repeats this, until that is certain.
func (s *Service) withdraw(ctx context.Context, b *Build) {
	err := s.dispatcher.Cancel(ctx, b.ID, "ended by build-gateway")
	if errors.Is(err, workloadclient.ErrUnknownBuild) {
		if b.FinishedAt != nil && s.now().Sub(*b.FinishedAt) < resubmitAfter {
			return // a Submit that was under way when it ended may still arrive
		}
		err = nil
	}
	if err == nil || errors.Is(err, workloadclient.ErrAlreadyTerminal) {
		_, err = s.store.Update(ctx, b.ID, func(curr *Build) error {
			curr.WithdrawDue = false
			return nil
		})
	}
	if err != nil {
		s.logger.Warn("withdraw from workloads-svc failed, will be tried again",
			slog.String("build_id", b.ID), slog.String("error", err.Error()))
	}
}

// Get returns the build, scoped to workspaceID.
func (s *Service) Get(ctx context.Context, workspaceID, id string) (*Build, error) {
	return s.store.Get(ctx, workspaceID, id)
}

// List returns recent builds for the workspace.
func (s *Service) List(ctx context.Context, f ListFilter) ([]*Build, error) {
	return s.store.List(ctx, f.WorkspaceID, f.Status, f.Limit)
}

// Cancel asks workloads-svc to stop the build and records the request.
// The actual Cancelled transition arrives later via UpdateStatus from the
// dispatcher stream; we set StatusNote here so the customer sees the
// "cancel requested" intent immediately. A build that workloads-svc never got
// ends right here, or ReapStale would submit it (#843).
func (s *Service) Cancel(ctx context.Context, workspaceID, id, reason string) (*Build, error) {
	b, err := s.store.Get(ctx, workspaceID, id)
	if err != nil {
		return nil, err
	}
	if b.Status.Terminal() {
		return nil, workloadclient.ErrAlreadyTerminal
	}
	err = s.dispatcher.Cancel(ctx, id, reason)
	if errors.Is(err, workloadclient.ErrUnknownBuild) {
		if b.Status == StatusQueued {
			updated, err := s.applyStatus(ctx, id, statusUpdate{
				next: StatusCancelled, note: "cancelled: " + reason, exitCode: -1, withdraw: true,
			})
			if err == nil {
				s.withdraw(ctx, updated) // a Submit may have arrived just now
			}
			return updated, err
		}
		err = nil // dispatched by the previous release, under another id
	}
	if err != nil {
		return nil, err
	}
	updated, err := s.store.Update(ctx, id, func(curr *Build) error {
		// Mark optimistically — the canonical Cancelled lands on the
		// next status update from the provider.
		if !curr.Status.Terminal() {
			curr.StatusNote = "cancel requested: " + reason
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return updated, nil
}

// statusUpdate is one transition for applyStatus.
type statusUpdate struct {
	next       Status
	note       string
	providerID string
	exitCode   int32
	// startedAt / finishedAt are used where the record has none yet; zero
	// means now (startedAt only when the build goes running).
	startedAt, finishedAt time.Time
	// abandoned: no provider reported this outcome (see paysProvider).
	abandoned bool
	// withdraw: the gateway ended the build on its own, so workloads-svc has to
	// be told.
	withdraw bool
}

// paysProvider is the payout policy: whether a build that has just ended is
// metered and settled, i.e. whether its provider is paid (and its customer
// charged) for the time from StartedAt to FinishedAt.
//
// OWNER DECISION (#843): a build nobody reported the end of is not paid for.
// That is a build workloads-svc gave up (its provider silent for 15 minutes, or
// no result 75 minutes after the start) or ReapStale failed: nobody knows
// whether, or for how long, it really ran. Before #843 the provider was paid for
// the whole time until the reaping. To return to that, drop the condition on
// abandoned here.
func paysProvider(b *Build, abandoned bool) bool {
	return !abandoned && b.StartedAt != nil
}

// UpdateStatus applies a provider-reported status transition. Called by the
// workloads-svc stream listener; exposed here so tests can drive the
// lifecycle directly. workspaceID is OPTIONAL — passing "" skips the
// tenancy check so the dispatcher (which doesn't know the workspace) can
// hand us updates. An error does not lose the update: workloads-svc has stored
// it, and ReapStale reads it back.
func (s *Service) UpdateStatus(ctx context.Context, id string, next Status, note, providerID string, exitCode int32) (*Build, error) {
	if !next.Valid() {
		return nil, &ErrValidation{Field: "status", Message: "unknown status " + string(next)}
	}
	u := statusUpdate{next: next, note: note, providerID: providerID, exitCode: exitCode}
	if next.Terminal() && next != StatusRejected { // a rejected build never started
		// The "running" report may have been lost in a restart. workloads-svc
		// knows when the build started; without that it could not be billed. If it
		// cannot be asked now, the build stays open: the outcome is stored there,
		// and ReapStale reads it back together with the start (#843).
		b, err := s.store.GetByIDInternal(ctx, id)
		if err != nil {
			return nil, err
		}
		if !b.Status.Terminal() && b.StartedAt == nil {
			st, err := s.dispatcher.Lookup(ctx, id)
			if err != nil && !errors.Is(err, workloadclient.ErrUnknownBuild) {
				return nil, fmt.Errorf("start time of the build: %w", err)
			}
			u.startedAt = st.StartedAt
		}
	}
	return s.applyStatus(ctx, id, u)
}

func (s *Service) applyStatus(ctx context.Context, id string, u statusUpdate) (*Build, error) {
	next, note := u.next, u.note
	// dropped flags the #811 split-brain case: a stream-origin scheduler_paused
	// rejection that arrived while the poll path already advanced this build to
	// running/dispatched. We must NOT downgrade it to rejected, and we must NOT
	// 409 the caller (workloads-svc forwards best-effort and would just log the
	// error). We silently keep the advanced status and warn. The mutator sets
	// this flag and returns nil so the store leaves the record untouched.
	var dropped, repeated bool
	updated, err := s.store.Update(ctx, id, func(curr *Build) error {
		// The first final status ends the build, once: its repetition (a retry,
		// or another replica reading the same outcome) must not meter, settle
		// or notify again (#843).
		if curr.Status == next && next.Terminal() {
			repeated = true
			return nil
		}
		allowed, downgrade := AllowStatusUpdate(curr.Status, next, note)
		if downgrade {
			dropped = true
			return nil
		}
		if !allowed {
			return ErrInvalidTransition
		}
		curr.Status = next
		curr.StatusNote = note
		curr.ExitCode = u.exitCode
		// Record the running provider (atomic with the status write so the
		// terminal emitMetering below sees it). Don't clobber a known id with
		// an empty one if a later callback omits it (#744).
		if u.providerID != "" {
			curr.ProviderID = u.providerID
		}
		now := s.now()
		if curr.StartedAt == nil {
			if started := u.startedAt; !started.IsZero() {
				curr.StartedAt = &started
			} else if next == StatusRunning {
				curr.StartedAt = &now
			}
		}
		if next.Terminal() && curr.FinishedAt == nil {
			finished := u.finishedAt
			if finished.IsZero() {
				finished = now
			}
			curr.FinishedAt = &finished
		}
		if u.withdraw {
			curr.WithdrawDue = true
		}
		if next.Terminal() && paysProvider(curr, u.abandoned) {
			due := now.Add(settleRetry)
			curr.SettleDue = &due
			// billing-svc keeps one settlement per build and attempt id, so the
			// attempt id must not change any more. It is unknown if the gateway
			// stopped right after dispatching; a build is settled only once, so
			// its own id serves as well.
			if curr.ProviderAttemptID == "" {
				curr.ProviderAttemptID = curr.ID
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if repeated {
		return updated, nil
	}
	if dropped {
		s.logger.Warn("dropped non-authoritative stream rejection (split-brain #811)",
			slog.String("build_id", id),
			slog.String("current_status", string(updated.Status)),
			slog.String("rejected_status", string(next)),
			slog.String("note", note),
		)
		// Return the unchanged build; no webhook/metering/settle — nothing
		// transitioned. The poll path remains authoritative for the terminal.
		return updated, nil
	}
	s.fireWebhook(ctx, updated, note)
	if next.Terminal() {
		if updated.SettleDue != nil {
			s.settle(ctx, updated)
		}
		// Keep log buffer alive briefly so late tails can still read.
		// Production has a reaper goroutine; tests use Drop() directly.
		go func(id string) {
			t := time.NewTimer(30 * time.Second)
			defer t.Stop()
			<-t.C
			if hub := s.logs; hub != nil {
				hub.Drop(id)
			}
		}(id)
	}
	return updated, nil
}

// DefaultStaleTTL is how long a build workloads-svc has no record of may sit in
// a non-terminal state before the reaper fails it. An Expo SDK 54 / Xcode 26 iOS
// build is the longest workload the gateway dispatches; 60m is comfortably past
// a real cold build (clone + pod install + xcodebuild) so a still-running build
// is never reaped, but a daemon that died mid-build (or a poll assignment that
// was never picked up) no longer leaks the slot forever (#811).
const DefaultStaleTTL = 60 * time.Minute

// trackedTTLFactor stretches the TTL for builds workloads-svc does have on
// record, or while it cannot be asked. It ends its builds itself (30m to place
// one plus 75m to run it), so this only catches it failing to.
const trackedTTLFactor = 3

// resubmitAfter is how old a build must be, still queued here, before it is
// submitted again: by then the Submit call that created it is gone.
const resubmitAfter = time.Minute

// settleRetry is the pause between two attempts to settle a build, and the most
// one of them may take, so that they do not overlap.
const settleRetry = time.Minute

// ReapStale brings every non-terminal build up to date with workloads-svc and
// fails the ones nothing will ever finish. Returns the ids it failed. For builds
// that have ended it repeats what did not succeed at that moment (finishEnded).
//
// This is what carries builds over a restart (#843). Status pushes from
// workloads-svc are best-effort and are lost while the gateway is away, so the
// state workloads-svc keeps in its database is read back here:
//
//   - it has a final outcome (or the build is running): record that, with its
//     own timestamps;
//   - it still works on the build: leave it alone;
//   - the build is still queued here (the gateway stopped before it had
//     dispatched it, or before it had noted that it did): submit it again,
//     which changes nothing if workloads-svc has it already;
//   - anything else that made no progress for ttl, measured from StartedAt or
//     SubmittedAt, is failed. Nobody reported those, so nobody is paid.
//
// Idempotent and safe on several replicas at once: the store decides which one
// makes a transition, and only that one fires metering/settle/webhook.
//
// Production wires a goroutine that calls this on a ticker (see
// cmd/build-gateway/main.go); tests call it directly with a frozen clock.
func (s *Service) ReapStale(ctx context.Context, ttl time.Duration) ([]string, error) {
	if ttl <= 0 {
		ttl = DefaultStaleTTL
	}
	open, err := s.store.ListOpen(ctx)
	if err != nil {
		return nil, err
	}
	now := s.now()
	var reaped []string
	var ended []*Build
	var lookupErr error
	for _, b := range open {
		if b.Status.Terminal() {
			ended = append(ended, b)
			continue
		}
		var st workloadclient.State
		err := lookupErr // once workloads-svc is down, don't wait for it per build
		if err == nil {
			st, err = s.dispatcher.Lookup(ctx, b.ID)
		}
		// last-progress marker: a running build is timed from when it started;
		// a build that never started is timed from submission.
		last := b.SubmittedAt
		if b.StartedAt != nil {
			last = *b.StartedAt
		}
		limit := ttl
		switch {
		case err == nil:
			if s.adopt(ctx, b, st) {
				continue
			}
			limit = ttl * trackedTTLFactor
		case errors.Is(err, workloadclient.ErrUnknownBuild):
		default:
			if lookupErr == nil {
				s.logger.Warn("reconcile: workloads-svc lookup failed", slog.String("error", err.Error()))
			}
			lookupErr = err
			limit = ttl * trackedTTLFactor
		}
		if now.Sub(last) < limit {
			if b.Status == StatusQueued && now.Sub(last) >= resubmitAfter && lookupErr == nil {
				s.resubmit(ctx, b)
			}
			continue
		}
		updated, uerr := s.applyStatus(ctx, b.ID, statusUpdate{
			next: StatusFailed, exitCode: -1, abandoned: true, withdraw: true,
			note: "reaped: no provider heartbeat within " + limit.String(),
		})
		if uerr != nil {
			// A concurrent terminal transition (ErrInvalidTransition) just
			// means the build finished under us — not an error for the reaper.
			s.logger.Warn("reap: skip build (transitioned concurrently)",
				slog.String("build_id", b.ID),
				slog.String("error", uerr.Error()))
			continue
		}
		s.withdraw(ctx, updated)
		reaped = append(reaped, updated.ID)
	}
	s.finishEnded(ctx, ended, lookupErr == nil)
	if len(reaped) > 0 {
		s.logger.Info("reaped stale builds",
			slog.Int("count", len(reaped)),
			slog.String("ttl", ttl.String()))
	}
	return reaped, nil
}

// finishEnded repeats, for builds that have ended, the withdrawal from
// workloads-svc and the settlement until they succeed. One that does not answer
// must not hold up the next round of ReapStale, so there is a limit for all.
func (s *Service) finishEnded(ctx context.Context, ended []*Build, workloadsUp bool) {
	ctx, cancel := context.WithTimeout(ctx, settleRetry)
	defer cancel()
	for _, b := range ended {
		if ctx.Err() != nil {
			return
		}
		if b.WithdrawDue && workloadsUp {
			s.withdraw(ctx, b)
		}
		if b.SettleDue == nil {
			continue
		}
		// Moving SettleDue on claims the attempt, so that of several replicas
		// only one makes it.
		claimed, err := s.store.Update(ctx, b.ID, func(curr *Build) error {
			now := s.now()
			if curr.SettleDue == nil || now.Before(*curr.SettleDue) {
				return errNotDue
			}
			due := now.Add(settleRetry)
			curr.SettleDue = &due
			return nil
		})
		if err == nil {
			s.settle(ctx, claimed)
		} else if !errors.Is(err, errNotDue) {
			s.logger.Warn("reconcile: settlement not retried",
				slog.String("build_id", b.ID), slog.String("error", err.Error()))
		}
	}
}

var errNotDue = errors.New("builds: settlement not due")

// adopt records the state workloads-svc has for b, if it is ahead of ours.
func (s *Service) adopt(ctx context.Context, b *Build, st workloadclient.State) bool {
	next := Status(st.Status)
	if !next.Terminal() && (next != StatusRunning || b.Status == StatusRunning) {
		return false
	}
	updated, err := s.applyStatus(ctx, b.ID, statusUpdate{
		next: next, note: st.Note, providerID: st.ProviderID, exitCode: st.ExitCode,
		startedAt: st.StartedAt, finishedAt: st.FinishedAt, abandoned: st.Abandoned,
	})
	if err != nil {
		s.logger.Warn("reconcile: status from workloads-svc not applied",
			slog.String("build_id", b.ID),
			slog.String("status", st.Status),
			slog.String("error", err.Error()))
	}
	return err == nil && updated.Status == next
}

// resubmit dispatches a stored build again. A failure is left to the next round.
func (s *Service) resubmit(ctx context.Context, b *Build) {
	// b was read at the start of the round; it may have been cancelled since.
	b, err := s.store.GetByIDInternal(ctx, b.ID)
	if err != nil || b.Status != StatusQueued {
		return
	}
	tartImage, _ := xcode.TartImage(b.XcodeVersion)
	resp, err := s.dispatcher.Submit(ctx, s.dispatchRequest(b, tartImage))
	if err == nil {
		_, err = s.markDispatched(ctx, b.ID, resp.AttemptID)
	}
	if err != nil {
		s.logger.Warn("reconcile: resubmit failed",
			slog.String("build_id", b.ID), slog.String("error", err.Error()))
	}
}

// AppendLog records a single line from a running build's stdout/stderr.
// Used by the workloads-svc stream listener and the internal upload path.
func (s *Service) AppendLog(buildID, stream, text string) uint64 {
	return s.logs.For(buildID).Append(stream, text, s.now())
}

// Heartbeat is the runner-liveness hook. The Mac provider's runner POSTs here
// periodically while a build is in flight; the gateway uses it to (a) confirm
// the build is still tracked (returns ErrNotFound otherwise so the runner can
// abort a build the gateway already cancelled), and (b) keep a last-seen
// timestamp the stale-build reaper consults. Returns the current Build so the
// runner can detect a server-side cancel (Status == cancelled).
//
// This is intentionally metering-adjacent rather than a status transition: a
// heartbeat never advances the state machine, it only proves the provider is
// alive. workspaceID is skipped — the dispatch-token / mTLS already proved
// authority for the internal caller.
func (s *Service) Heartbeat(ctx context.Context, buildID string) (*Build, error) {
	updated, err := s.store.Update(ctx, buildID, func(curr *Build) error {
		// No state change — touch only the in-process last-seen marker via
		// the log hub so a future reaper can tell "provider went silent"
		// from "build never dispatched". We keep the record untouched so we
		// don't churn the persisted row on every heartbeat.
		return nil
	})
	if err != nil {
		return nil, err
	}
	return updated, nil
}

// RegisterArtifact records an artifact upload completed by a Mac provider
// and returns the resulting Build. Idempotent on (BuildID, Name) — repeat
// uploads of the same name overwrite the prior entry.
func (s *Service) RegisterArtifact(ctx context.Context, buildID string, art Artifact) (*Build, error) {
	if art.Name == "" {
		return nil, &ErrValidation{Field: "name", Message: "artifact name required"}
	}
	updated, err := s.store.Update(ctx, buildID, func(curr *Build) error {
		// Replace any prior artifact with the same name; otherwise
		// append.
		for i, existing := range curr.Artifacts {
			if existing.Name == art.Name {
				art.UploadedAt = s.now()
				curr.Artifacts[i] = art
				return nil
			}
		}
		art.UploadedAt = s.now()
		curr.Artifacts = append(curr.Artifacts, art)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return updated, nil
}

// UploadArtifact handles the provider-side artifact PUT: reads body, writes
// to S3, records the resulting Artifact on the build. Returns the stored
// object so the caller can verify size/etag.
func (s *Service) UploadArtifact(ctx context.Context, buildID, name, contentType string, body io.Reader) (*Build, s3artifact.Object, error) {
	b, err := s.store.GetByIDInternal(ctx, buildID)
	if err != nil {
		return nil, s3artifact.Object{}, err
	}
	// We accept uploads on any non-cancelled build — the provider may
	// still be uploading at the moment the workloads-svc stream emits
	// the terminal Succeeded.
	if b.Status == StatusCancelled || b.Status == StatusRejected {
		return nil, s3artifact.Object{}, errors.New("build no longer accepts uploads")
	}
	key := b.ArtifactPrefix + name
	obj, err := s.storage.Put(ctx, b.ArtifactBucket, key, contentType, body)
	if err != nil {
		return nil, s3artifact.Object{}, err
	}
	updated, err := s.RegisterArtifact(ctx, buildID, Artifact{
		Name:        name,
		SizeBytes:   obj.Size,
		S3Key:       obj.Key,
		ContentType: obj.ContentType,
	})
	if err != nil {
		return nil, s3artifact.Object{}, err
	}
	return updated, obj, nil
}

// PresignArtifact returns a pre-signed download URL for the named artifact
// on the given build (scoped to workspaceID for tenancy).
func (s *Service) PresignArtifact(ctx context.Context, workspaceID, buildID, name string) (string, error) {
	b, err := s.store.Get(ctx, workspaceID, buildID)
	if err != nil {
		return "", err
	}
	for _, a := range b.Artifacts {
		if a.Name == name {
			return s.storage.PresignGet(ctx, b.ArtifactBucket, a.S3Key, s.presignTTL)
		}
	}
	return "", &ErrValidation{Field: "name", Message: "artifact not found"}
}

// LogHub returns the underlying log hub so handlers can subscribe.
func (s *Service) LogHub() *LogHub {
	return s.logs
}

// --- internal helpers -------------------------------------------------------

func (s *Service) fireWebhook(ctx context.Context, b *Build, note string) {
	if b == nil || b.Webhook == nil {
		return
	}
	ev := webhook.Event{
		EventID:     randomHexID(),
		BuildID:     b.ID,
		WorkspaceID: b.WorkspaceID,
		Status:      string(b.Status),
		Note:        note,
		OccurredAt:  s.now(),
		AttemptID:   b.ProviderAttemptID,
	}
	s.webhooks.Enqueue(ctx, b.Webhook.URL, b.Webhook.Secret, ev)
}

// settle meters and settles a finished build, and records that once billing has
// accepted both. If anything fails, SettleDue stays set and ReapStale tries again
// (#843). Repeating it does not pay twice: billing-svc keeps one usage event per
// build, and one settlement per build and attempt id.
func (s *Service) settle(ctx context.Context, b *Build) {
	ctx, cancel := context.WithTimeout(ctx, settleRetry)
	defer cancel()
	err := errors.Join(s.emitMetering(ctx, b), s.settleGrid(ctx, b))
	if err == nil {
		_, err = s.store.Update(ctx, b.ID, func(curr *Build) error {
			now := s.now()
			curr.SettleDue, curr.SettledAt = nil, &now
			return nil
		})
	}
	if err != nil {
		s.logger.Warn("build not settled yet, will be tried again",
			slog.String("build_id", b.ID), slog.String("error", err.Error()))
	}
}

// settleGrid pays the provider's devnet $GRID for a finished build (#700/
// #712). It computes consumed = billable-minutes × rate and POSTs it to
// billing-svc. The customer wallet isn't resolvable from a build yet (it
// carries a WorkspaceID, not a wallet) — the HTTPSettler treats an empty
// wallet as a no-op, so this is wired + exercised ahead of the
// workspace→wallet binding + build escrow tracked in #718.
func (s *Service) settleGrid(ctx context.Context, b *Build) error {
	if s.gridSettle == nil || b == nil || b.StartedAt == nil || b.FinishedAt == nil {
		return nil
	}
	// identity-svc may have been away when the build was submitted.
	customerWallet := b.CustomerWallet
	if customerWallet == "" && b.SubmittedByUserID != "" {
		w, err := s.wallets.ResolveWallet(ctx, b.SubmittedByUserID)
		if err != nil {
			return fmt.Errorf("customer wallet: %w", err)
		}
		customerWallet = w
	}
	consumed := gridsettle.BillableToAtomic(b.BillableMinutes(s.now()), gridsettle.DefaultRatePerMinuteAtomic)
	// Resolve the provider's payout wallet (provider_id → owner user → bound
	// $GRID wallet) so the settlement row carries a non-empty provider_wallet.
	// The settlement-worker only drains rows WHERE provider_wallet <> '', so
	// without this the provider is never paid on-chain (#748). An owner without
	// a wallet stays empty and settlement still records the row for later
	// reconciliation. A failed lookup is not that: the row can be written only
	// once, so without the wallet it would cost the provider the payout.
	var providerWallet string
	if s.providerWallets != nil && b.ProviderID != "" {
		w, err := s.providerWallets.ResolveProviderWallet(ctx, b.ProviderID)
		if err != nil {
			return fmt.Errorf("provider wallet: %w", err)
		}
		providerWallet = w
	}
	in := gridsettle.BuildSettleInput{
		BuildID:        b.ID,
		AttemptID:      b.ProviderAttemptID,
		CustomerWallet: customerWallet, // empty until #718 — no-op then
		ProviderWallet: providerWallet,
		ProviderID:     b.ProviderID,
		EscrowedAtomic: consumed,
		ConsumedAtomic: consumed,
	}
	if err := s.gridSettle.SettleBuild(ctx, in); err != nil {
		return fmt.Errorf("grid settle: %w", err)
	}
	return nil
}

func (s *Service) emitMetering(ctx context.Context, b *Build) error {
	if b == nil || b.StartedAt == nil || b.FinishedAt == nil {
		return nil
	}
	ev := metering.Event{
		BuildID:         b.ID,
		WorkspaceID:     b.WorkspaceID,
		AttemptID:       b.ProviderAttemptID,
		ProviderID:      b.ProviderID,
		TerminalStatus:  string(b.Status),
		StartedAt:       *b.StartedAt,
		FinishedAt:      *b.FinishedAt,
		BillableMinutes: b.BillableMinutes(s.now()),
	}
	if err := s.metering.Emit(ctx, ev); err != nil {
		return fmt.Errorf("metering: %w", err)
	}
	return nil
}

func validateSubmit(req SubmitRequest) error {
	if strings.TrimSpace(req.GitURL) == "" {
		return &ErrValidation{Field: "git_url", Message: "required"}
	}
	if !validGitURL(req.GitURL) {
		return &ErrValidation{Field: "git_url", Message: "must be https:// or ssh://git@host:org/repo.git"}
	}
	if strings.TrimSpace(req.GitRef) == "" {
		return &ErrValidation{Field: "git_ref", Message: "required (branch / tag / commit)"}
	}
	if strings.TrimSpace(req.BuildCommand) == "" {
		return &ErrValidation{Field: "build_command", Message: "required"}
	}
	if len(req.BuildCommand) > 8192 {
		return &ErrValidation{Field: "build_command", Message: "exceeds 8192 char limit"}
	}
	if req.XcodeVersion != "" && !xcode.IsApproved(req.XcodeVersion) {
		return &ErrValidation{Field: "xcode_version",
			Message: "not in approved list; see GET /v1/xcode-versions"}
	}
	if (req.WebhookURL == "") != (req.WebhookSecret == "") {
		return &ErrValidation{Field: "webhook", Message: "url and secret must both be set"}
	}
	if req.WebhookURL != "" {
		u, err := url.Parse(req.WebhookURL)
		if err != nil || u.Scheme != "https" || u.Host == "" {
			return &ErrValidation{Field: "webhook_url", Message: "must be https://..."}
		}
		if len(req.WebhookSecret) < 16 {
			return &ErrValidation{Field: "webhook_secret", Message: "min 16 chars"}
		}
	}
	for k := range req.EnvVars {
		if k == "" {
			return &ErrValidation{Field: "env_vars", Message: "blank key"}
		}
		if strings.HasPrefix(k, "IOGRID_") {
			return &ErrValidation{Field: "env_vars",
				Message: "IOGRID_-prefixed names are reserved"}
		}
	}
	return nil
}

func validGitURL(u string) bool {
	if strings.HasPrefix(u, "https://") {
		return true
	}
	// Accept "git@host:org/repo.git" and "ssh://git@host/...".
	if strings.HasPrefix(u, "ssh://") {
		return true
	}
	if strings.HasPrefix(u, "git@") && strings.Contains(u, ":") {
		return true
	}
	return false
}

func randomHexID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		// crypto/rand can only fail if the system entropy source is
		// borked; falling back to time gives us something unique-ish so
		// the request doesn't 500.
		return hex.EncodeToString([]byte(time.Now().UTC().Format("20060102150405000000")))
	}
	return hex.EncodeToString(b[:])
}
