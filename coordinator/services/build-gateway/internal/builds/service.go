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
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit"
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
	// Create stores a new build, unless its workspace has maxOpen builds already that have
	// not ended: then it returns ErrTooManyBuilds. If b has an Order whose key the
	// workspace has used within KeyLife, it stores nothing and returns an *OrderedBefore.
	Create(ctx context.Context, b *Build, maxOpen int) error
	// Ordered returns what the workspace ordered with this key within KeyLife, or nil.
	Ordered(ctx context.Context, workspaceID, key string) (*OrderedBefore, error)
	// ForgetOrders deletes the keys that are older than KeyLife.
	ForgetOrders(ctx context.Context) error
	// CountOpen says how many builds of the workspace have not ended and return something.
	CountOpen(ctx context.Context, workspaceID string) (int, error)
	// AwayBefore sums up Hold.AwaySeconds of the workspace's orders that ended between two moments, without those on
	// its own Macs, which are free anyway.
	AwayBefore(ctx context.Context, workspaceID string, from, to time.Time) (time.Duration, error)
	Get(ctx context.Context, workspaceID, id string) (*Build, error)
	GetByIDInternal(ctx context.Context, id string) (*Build, error)
	// Update frees the Idempotency-Key of a build that goes from awaiting_credit to rejected:
	// it was never ordered.
	Update(ctx context.Context, id string, mutator func(*Build) error) (*Build, error)
	// RemoveUnpaid removes a build that still waits for its credit, with its key and its
	// secrets. Any other one stays as it is.
	RemoveUnpaid(ctx context.Context, id string) error
	// List returns the newest builds first. They have no EnvVars: that can be 256 KiB for
	// each one.
	// An app that somebody has sent from his device is in no such list, see SourceDevice.
	List(ctx context.Context, workspaceID string, status Status, limit int) ([]*Build, error)
	// ListForKeys is List without the openings of phones, see Build.OpensPhone.
	ListForKeys(ctx context.Context, workspaceID string, status Status, limit int) ([]*Build, error)
	// ListReturned returns the newest builds of a workspace that have succeeded and whose results are
	// still there, without the machines of demos and with the apps from devices. They have no EnvVars.
	ListReturned(ctx context.Context, workspaceID string, limit int) ([]*Build, error)
	// ListOrdered returns the newest builds of a workspace that somebody has ordered: no phone in the browser, and nothing from
	// SourceDevice.
	ListOrdered(ctx context.Context, workspaceID string, limit int) ([]*Build, error)
	// Holds returns what these builds of a workspace hold or have cost, by their ids. One that took no credit is left out.
	Holds(ctx context.Context, workspaceID string, ids []string) (map[string]*Hold, error)
	// PhoneHolds returns what the openings of the workspace's phones (Build.OpensPhone) have cost whose paid time has ended after since, by
	// the ids of their builds. One that still holds credit is left out.
	PhoneHolds(ctx context.Context, workspaceID string, since time.Time) (map[string]*Hold, error)
	// ListRunningOn returns what runs on these Macs, of all workspaces, the newest first. They have no EnvVars.
	ListRunningOn(ctx context.Context, providerIDs []string) ([]*Build, error)
	// ListOpen returns every build (across all workspaces) that is not finished
	// with: its status is not terminal, or it has ended and still has SettleDue
	// or WithdrawDue (#843) or a SourceKey set, or HoldsCredit. The stale-build reaper (#811)
	// consults this to find rows stuck past their TTL with no daemon heartbeat so
	// it can fail them rather than leak the slot forever. They have no EnvVars.
	ListOpen(ctx context.Context) ([]*Build, error)
	// ListExpired returns up to limit builds that ended before the given time and
	// have no PurgedAt, unless they still hold credit. They have no EnvVars.
	// Of a workspace that was closed they are due as soon as they have ended.
	ListExpired(ctx context.Context, before time.Time, limit int) ([]*Build, error)
	// Close marks the workspace for good and deletes the keys of its orders. After it Create
	// returns ErrWorkspaceClosed for it, whatever the order.
	Close(ctx context.Context, workspaceID string) error
	Closed(ctx context.Context, workspaceID string) (bool, error)
	// ListUnclosed returns up to limit builds of the workspace that CloseWorkspace has not
	// marked yet. They have no EnvVars.
	ListUnclosed(ctx context.Context, workspaceID string, limit int) ([]*Build, error)
	// ListLiveOf returns the builds that this person has ordered, in whatever workspace, and that are
	// not over yet. Without the orders for the machine of a phone: whoever ends the phone ends those,
	// after the data of the phone is saved. They have no EnvVars.
	ListLiveOf(ctx context.Context, person string) ([]*Build, error)
	// Secrets returns the SealedSecrets that Create got, nil if there are none (any
	// more). Update deletes them in the step in which a build becomes terminal.
	Secrets(ctx context.Context, id string) ([]byte, error)
	// AppendLogs adds lines to the log of a build, numbers them, and returns the
	// number of the last one.
	AppendLogs(ctx context.Context, id string, lines []LogLine) (uint64, error)
	// Logs returns the lines that come after the line with number after: up to LogPage of
	// them, and of LogPageBytes if that is more than one line.
	Logs(ctx context.Context, id string, after uint64) ([]LogLine, error)
	// LogTail returns the last n lines, in their order. It begins later if LogTailBytes come after a line.
	LogTail(ctx context.Context, id string, n int) ([]LogLine, error)
	DeleteLogs(ctx context.Context, id string) error
	// Reserve counts a file of the object store, or changes its size. may gets the sums
	// with it and without earlier tries of it, and an error of may refuses it. Nobody else
	// reserves while may runs, so two files do not both get the last room.
	Reserve(ctx context.Context, f StoredFile, may func(with Usage) error) error
	// Touch says that the file is still on its way.
	Touch(ctx context.Context, key string) error
	// Release forgets the files whose keys begin with prefix.
	Release(ctx context.Context, prefix string) error
	Usage(ctx context.Context, workspaceID string) (Usage, error)
	// Unclaimed returns up to limit keys that no build has as its source or as a result,
	// and that were last reserved or touched before the given time.
	Unclaimed(ctx context.Context, before time.Time, limit int) ([]string, error)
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

// SubmitRequest is the customer-supplied submission payload, post-decode. As JSON it has no
// field that is not set, see fingerprint.
type SubmitRequest struct {
	// Platform is PlatformIOS (also if empty) or PlatformAndroid.
	Platform string `json:",omitzero"`
	// Source is SourceGit (also if empty) or SourceUpload.
	Source        string            `json:",omitzero"`
	GitURL        string            `json:",omitzero"`
	GitRef        string            `json:",omitzero"`
	XcodeVersion  string            `json:",omitzero"`
	BuildCommand  string            `json:",omitzero"`
	SigningTeamID string            `json:",omitzero"`
	EnvVars       map[string]string `json:",omitzero"`
	// Secrets are given to the Mac and to nobody else.
	Secrets map[string]string `json:",omitzero"`
	// ArtifactPaths are the patterns of the results. nil means that the customer
	// said nothing about them, an empty list that they want none.
	ArtifactPaths []string `json:",omitzero"`
	// ArtifactPathsOnFailure, see Job. Without them nothing comes back of a failed build, on
	// either platform: the customer pays for the time that it takes and has to have asked for it.
	ArtifactPathsOnFailure []string `json:",omitzero"`
	// TimeoutSecs limits the build, see Job; 0 for DefaultTimeoutSecs.
	TimeoutSecs int `json:",omitzero"`
	// LeaseSecs, see Job; 0 for none.
	LeaseSecs int `json:",omitzero"`
	// Nonce, see Job; may be empty.
	Nonce string `json:",omitzero"`
	// DemoID is Job.DemoID. No customer can set it.
	DemoID string `json:",omitzero"`
	// PhoneID is the phone of "My phones" that this opens, see credit.Order. No customer can set it.
	PhoneID string `json:",omitzero"`
	// WebhookURL and WebhookSecret are optional; if either is set the
	// other must also be set (we'll refuse partial config).
	WebhookURL    string `json:",omitzero"`
	WebhookSecret string `json:",omitzero"`
	// Key makes it safe to send the order again, see Order; empty for none.
	Key string `json:"-"`
	// APIKey is the name of the API key that the order came with, never the key itself: its
	// limits apply, and once it is revoked the build does not start.
	APIKey string `json:"-"`
}

// Service ties the building blocks together.
type Service struct {
	store      Store
	dispatcher workloadclient.Dispatcher
	storage    s3artifact.Storage
	webhooks   webhook.Dispatcher
	metering   metering.Emitter
	credit     Credit
	owner      func(ctx context.Context, providerID string) (string, error)
	sealer     *Sealer
	logger     *slog.Logger
	now        func() time.Time
	// idGen produces a new opaque build id. Defaults to a 16-byte random
	// hex string; overridden in tests for deterministic ids.
	idGen     func() string
	limits    Limits
	retention time.Duration
	android   bool
	// sources are the uploads of customers, results those of Macs. All are counted by
	// workspace.
	sources, results, logReaders slots
	// demoSources are those that we send ourselves, for demos: a customer who uploads slowly
	// must not keep them waiting.
	demoSources              slots
	fromDevices              slots         // apps that people send from their own devices
	checks                   chan struct{} // see parallelChecks
	onTheirWay               sync.Map      // the keys of the files that this process takes in, see begin
	leases                   leases
	notAnew                  func(ctx context.Context, id string) (bool, error)
	phones                   Phones
	ends                     []func(ctx context.Context, workspaceID string) error // see EndsWith
	personEnds               []func(ctx context.Context, person string) error      // see EndsWithPerson
	endsLast, personEndsLast func(ctx context.Context, id string) error            // see EndsLast
}

// NotAnew is for builds that cannot begin a second time: no Mac gets one for which this says yes. It has to be
// set before the first request.
func (s *Service) NotAnew(used func(ctx context.Context, id string) (bool, error)) { s.notAnew = used }

// Phones knows what whoever opened a phone had of it (package demos). Nobody pays for the rest.
type Phones interface {
	// Shown says when the phone with this order was there for him, which is its first picture, and since when it is
	// not any more. Until nil: he still has it. From nil: he has not seen it, or nobody knows it.
	Shown(ctx context.Context, order string) (from, until *time.Time, err error)
	// Away is how much of the time between two moments its machine had no line. It runs on then.
	Away(ctx context.Context, order string, from, to time.Time) (time.Duration, error)
}

// AskAboutPhones has to be called before the first request. Without it a phone is paid from the begin of its machine.
func (s *Service) AskAboutPhones(p Phones) { s.phones = p }

// Options bundles dependencies for NewService.
type Options struct {
	Store      Store
	Dispatcher workloadclient.Dispatcher
	// Storage may be nil: then builds that need one are refused.
	Storage  s3artifact.Storage
	Webhooks webhook.Dispatcher
	Metering metering.Emitter
	// Credit is where the builds are paid from. There is no way to do without it.
	Credit Credit
	// Owner says whose Mac it is: the id of a user, or "" for a Mac that does not exist.
	// Without it no owner is ever named.
	Owner func(ctx context.Context, providerID string) (string, error)
	// Sealer may be nil: then builds with secrets are refused.
	Sealer *Sealer
	Logger *slog.Logger
	Now    func() time.Time
	IDGen  func() string
	Limits Limits
	// Retention is how long results and logs are kept, 0 for DefaultRetention.
	Retention time.Duration
	// Android: orders for Android are taken. Those that we have go on without it.
	Android bool
}

// NewService builds a Service. Store, dispatcher and credit MUST be non-nil — NewService
// panics otherwise to fail fast.
func NewService(opts Options) *Service {
	if opts.Store == nil || opts.Dispatcher == nil || opts.Credit == nil {
		panic("builds.NewService: store, dispatcher and credit are required")
	}
	if opts.Webhooks == nil {
		opts.Webhooks = webhook.Noop{}
	}
	if opts.Owner == nil {
		opts.Owner = func(context.Context, string) (string, error) { return "", nil }
	}
	if opts.Metering == nil {
		opts.Metering = metering.NewInMemory()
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
	if opts.Retention <= 0 {
		opts.Retention = DefaultRetention
	}
	limits := opts.Limits.orDefaults()
	return &Service{
		store:       opts.Store,
		dispatcher:  opts.Dispatcher,
		storage:     opts.Storage,
		webhooks:    opts.Webhooks,
		metering:    opts.Metering,
		credit:      opts.Credit,
		owner:       opts.Owner,
		sealer:      opts.Sealer,
		logger:      opts.Logger,
		now:         opts.Now,
		idGen:       opts.IDGen,
		limits:      limits,
		retention:   opts.Retention,
		android:     opts.Android,
		sources:     slots{most: parallelUploads, each: uploadsPerOwner},
		demoSources: slots{most: parallelUploads, each: uploadsPerOwner},
		fromDevices: slots{most: parallelUploads, each: uploadsPerOwner},
		results:     slots{most: parallelUploads, each: uploadsPerOwner},
		logReaders:  slots{most: parallelLogReaders, each: limits.LogReaders},
		checks:      make(chan struct{}, parallelChecks),
	}
}

// rejectTimeout bounds what Submit still does for a build workloads-svc did not
// take: record that, and withdraw it. ReapStale repeats the withdrawal.
const rejectTimeout = 10 * time.Second

// ErrPlatformOff: this server takes no builds for Android.
var ErrPlatformOff = errors.New("builds for Android are not switched on here")

// The machine of an Android build, see docs/contracts/builds-v1. It has one set of tools, and
// a project names its versions itself. The name of the image is that of this machine and no
// version: with another one no provider would get an order until its program knows it.
const (
	androidImage         = "iogrid-android:1"
	androidCPU           = 4
	androidMemoryMiB     = 12288
	androidDemoMemoryMiB = 4096 // it only runs a phone
)

// Submit validates the request, creates a Build and reserves what it may cost at most. One
// that needs no source from the customer then goes to workloads-svc at once. A *credit.Refusal
// says why there is no credit for it.
func (s *Service) Submit(ctx context.Context, workspaceID, userID, plan string, req SubmitRequest) (*Build, error) {
	if err := validateSubmit(&req); err != nil {
		return nil, err
	}
	if workspaceID == "" {
		return nil, &ErrValidation{Field: "workspace_id", Message: "missing workspace context"}
	}
	var order *Order
	if req.Key != "" {
		order = &Order{Key: req.Key, Fingerprint: s.fingerprint(&req)}
		// Before all limits: the build that the customer asks for is there already.
		before, err := s.store.Ordered(ctx, workspaceID, req.Key)
		if err != nil {
			return nil, err
		}
		if before != nil {
			b, err := s.sameOrder(ctx, workspaceID, order, before)
			if !errors.Is(err, ErrNotFound) {
				return b, err
			}
			// Refused for lack of credit just now: this one is a new order.
		}
	}
	platform, version := cmp.Or(req.Platform, PlatformIOS), ""
	if platform == PlatformIOS {
		version, _, _ = xcode.Resolve(req.XcodeVersion)
	} else if !s.android {
		return nil, ErrPlatformOff
	}
	now := s.now()
	b := &Build{
		ID:                s.idGen(),
		WorkspaceID:       workspaceID,
		SubmittedByUserID: userID,
		GitURL:            req.GitURL,
		GitRef:            req.GitRef,
		XcodeVersion:      version,
		BuildCommand:      req.BuildCommand,
		SigningTeamID:     req.SigningTeamID,
		EnvVars:           req.EnvVars,
		Status:            StatusAwaitingCredit,
		SubmittedAt:       now,
		Hold:              &Hold{Open: true, Hold: credit.Hold{PhoneID: req.PhoneID}, APIKey: req.APIKey, AskedAt: now},
		Job: Job{Platform: platform, Source: req.Source, TimeoutSecs: req.TimeoutSecs, LeaseSecs: req.LeaseSecs, Nonce: req.Nonce,
			ArtifactPaths: req.ArtifactPaths, ArtifactPathsOnFailure: req.ArtifactPathsOnFailure, Order: order},
	}
	b.DemoID, b.NeedsVM = req.DemoID, req.DemoID != ""
	b.AnyXcode = platform == PlatformIOS && !xcode.Named(req.XcodeVersion)
	if req.ArtifactPaths == nil {
		if s.storage != nil {
			b.ArtifactPaths = defaultArtifactPaths[platform]
		} else {
			b.ResultsNote = ErrNoObjectStore.Error()
		}
	}
	if s.storage == nil && (b.Source == SourceUpload || b.Returns()) {
		return nil, ErrNoObjectStore
	}
	if b.Source == SourceUpload || len(b.ArtifactPaths) > 0 {
		// Better now than after an hour on a Mac: there has to be room for one result.
		u, err := s.store.Usage(ctx, workspaceID)
		if err == nil {
			err = s.room(Usage{Customer: u.Customer + s.limits.Result, All: u.All + s.limits.Result})
		}
		if err != nil {
			return nil, err
		}
	}
	if len(req.Secrets) > 0 {
		if s.sealer == nil {
			return nil, ErrNoSecretsKey
		}
		sealed, err := s.sealer.seal(b.ID, req.Secrets)
		if err != nil {
			return nil, err
		}
		b.HasSecrets, b.SealedSecrets = true, sealed
		b.NeedsVM = b.NeedsVM || req.Secrets["IOS_CERTIFICATE_P12"] != "" || req.Secrets["IOS_PROVISIONING_PROFILE"] != ""
	}
	if req.WebhookURL != "" {
		b.Webhook = &Webhook{URL: req.WebhookURL, Secret: req.WebhookSecret}
	}
	err := s.store.Create(ctx, b, s.limits.OpenBuilds)
	var before *OrderedBefore
	if errors.As(err, &before) { // sent twice at the same time
		b, err := s.sameOrder(ctx, workspaceID, order, before)
		if errors.Is(err, ErrNotFound) { // and the other one was refused in between
			err = ErrBillingUnavailable
		}
		return b, err
	}
	if errors.Is(err, ErrTooManyBuilds) {
		return nil, fmt.Errorf("%w, at most %d at a time; wait for one of them, or cancel it", ErrTooManyBuilds, s.limits.OpenBuilds)
	}
	if err != nil {
		return nil, err
	}
	b.SealedSecrets, b.Order = nil, nil
	_ = plan // plan-based webhook gating is enforced by the handler
	if order != nil {
		// Whoever has hung up sends the order again and gets this build.
		ctx = context.WithoutCancel(ctx)
	}
	return s.takeCredit(ctx, b, order != nil)
}

// errOldDispatcher: a workloads-svc from before ADR 0003 has taken the build and
// would give it to any Mac.
var errOldDispatcher = errors.New("the coordinator is being updated; submit the build again in a few minutes")

// submit gives the build to workloads-svc. The request is made from the stored
// record, so a gateway that restarted can send it again.
func (s *Service) submit(ctx context.Context, b *Build) (workloadclient.SubmitResponse, error) {
	req := workloadclient.SubmitRequest{
		BuildID:           b.ID,
		WorkspaceID:       b.WorkspaceID,
		SubmittedByUserID: b.SubmittedByUserID,
		GitURL:            b.GitURL,
		GitRef:            b.GitRef,
		BuildCommand:      b.BuildCommand,
		Upload:            b.Source == SourceUpload,
		NeedsTrustedMac:   b.NeedsTrustedMac(),
		NeedsVM:           b.NeedsVM,
		HasSecrets:        b.HasSecrets,
		Demo:              b.DemoID != "",
		TimeoutSecs:       cmp.Or(b.TimeoutSecs, DefaultTimeoutSecs),
	}
	if b.Platform == PlatformAndroid {
		req.Android = &workloadclient.Machine{Image: androidImage, CPU: androidCPU, MemoryMiB: androidMemoryMiB}
		if req.Demo {
			req.Android.MemoryMiB = androidDemoMemoryMiB
		}
	} else {
		_, req.TartImage, _ = xcode.Resolve(b.ordered())
		if b.AnyXcode {
			req.AnyOf = xcode.ForNone()
		}
	}
	resp, err := s.dispatcher.Submit(ctx, req)
	if err == nil && !resp.Understood {
		err = errOldDispatcher
	}
	return resp, err
}

// ordered is the version that workloads-svc and the Mac are told. For a build that named none
// workloads-svc puts another one in its place where the Mac runs it with another image.
func (b *Build) ordered() string {
	if b.AnyXcode {
		return xcode.DefaultVersion
	}
	return b.XcodeVersion
}

// dispatch submits a queued build to workloads-svc. If that does not want it, the
// build is rejected: we deliberately return success to the caller (the build was
// persisted) and surface the rejection in the status field. This also matches the
// proxy-gateway pattern: 202-on-record, then status reveals dispatch outcome. If
// workloads-svc only cannot be reached, the build stays queued. ReapStale submits it
// again, which changes nothing if it has arrived after all.
func (s *Service) dispatch(ctx context.Context, b *Build) (*Build, error) {
	resp, err := s.submit(ctx, b)
	if err == nil {
		return s.markDispatched(ctx, b.ID, resp.AttemptID)
	}
	why := refusal(err)
	if ctx.Err() != nil {
		// The customer has hung up and does not know the id of the build. Left queued it
		// would run and be charged, besides the one that they submit next (#843).
		why = "the connection ended before the build was handed over; submit it again"
	}
	if why != "" {
		return s.reject(ctx, b.ID, why, err)
	}
	s.logger.Warn("submit: not handed over yet, will be tried again",
		slog.String("build_id", b.ID), slog.String("error", err.Error()))
	return b, nil
}

// refusal is what the customer reads if workloads-svc does not want the build, and ""
// if it only could not be reached. The error itself may name hosts of ours: it is for
// our log.
func refusal(err error) string {
	switch {
	case errors.Is(err, errOldDispatcher):
		return errOldDispatcher.Error()
	case errors.Is(err, workloadclient.ErrRefused):
		return "the coordinator does not accept this build"
	}
	return ""
}

// reject ends a queued build that workloads-svc is not to have.
func (s *Service) reject(ctx context.Context, id, why string, cause error) (*Build, error) {
	s.logger.Warn("submit: dispatcher rejected",
		slog.String("build_id", id),
		slog.String("error", cause.Error()),
	)
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), rejectTimeout)
	defer cancel()
	failure := FailureMachine // the same order may do later
	if errors.Is(cause, workloadclient.ErrRefused) {
		failure = FailureRefused
	}
	updated, err := s.applyStatus(ctx, id, statusUpdate{
		next: StatusRejected, note: why, onlyFrom: StatusQueued, failure: failure,
		// The error may hide a submission that did arrive (a timeout, a
		// restarting workloads-svc): do not let a provider run it (#843).
		withdraw: true,
	})
	if errors.Is(err, ErrInvalidTransition) {
		return s.store.GetByIDInternal(ctx, id) // it did arrive and is under way
	}
	if err != nil {
		return nil, err // still queued: the next reconcile takes it on
	}
	s.withdraw(ctx, updated)
	return updated, nil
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

// Get returns the build, scoped to workspaceID. For a request of the customer it is Ask.
func (s *Service) Get(ctx context.Context, workspaceID, id string) (*Build, error) {
	return s.store.Get(ctx, workspaceID, id)
}

// List returns recent builds for the workspace, at most Limits.List, as a key of it sees them: the openings of phones are not there.
func (s *Service) List(ctx context.Context, f ListFilter) ([]*Build, error) {
	return s.store.ListForKeys(ctx, f.WorkspaceID, f.Status, min(cmp.Or(f.Limit, s.limits.List), s.limits.List))
}

// Returned are the newest builds of a workspace whose results somebody can still use.
func (s *Service) Returned(ctx context.Context, workspaceID string) ([]*Build, error) {
	return s.store.ListReturned(ctx, workspaceID, s.limits.List)
}

// View is a build as the customer sees it.
type View struct {
	*Build
	// QueuePosition is 1 for the build that is next.
	QueuePosition int `json:"queue_position,omitempty"`
	// WaitingReason says why the build does not run yet.
	WaitingReason string `json:"waiting_reason,omitempty"`
	// NoneCan and CouldRun are workloadclient.State's: with NoneCan it stands in no line, whatever QueuePosition says.
	NoneCan  bool   `json:"none_can,omitempty"`
	CouldRun string `json:"could_run,omitempty"`
	// ExpiresAt is when results and log are deleted.
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
	// StatementNote says that nobody has signed the files.
	StatementNote string `json:"statement_note,omitempty"`
	// BuildsBefore and BuildsBeforeNext are workloadclient.State's, for the visitors of a demo.
	BuildsBefore, BuildsBeforeNext *int `json:"-"`
	// MacRenews is workloadclient.State's too.
	MacRenews bool `json:"-"`
}

// viewTimeout bounds what an answer waits for workloads-svc.
const viewTimeout = 5 * time.Second

// Views adds what only workloads-svc knows: whether a build still waits, and why.
// Without an answer from there a build is shown as it was last seen.
func (s *Service) Views(ctx context.Context, bs ...*Build) []*View {
	ctx, cancel := context.WithTimeout(ctx, viewTimeout)
	defer cancel()
	away := false
	out := make([]*View, len(bs))
	for i, b := range bs {
		c := *b
		v := &View{Build: &c}
		out[i] = v
		if !b.Status.Terminal() {
			c.Errors = nil // the command may still end well
		}
		switch {
		case b.Status == StatusAwaitingCredit:
			v.WaitingReason = "nobody knows yet whether your credit is enough; send the same order again"
		case b.Status == StatusAwaitingSource:
			v.WaitingReason = "the source has not been sent yet"
		case b.Status.Terminal():
			if b.FinishedAt != nil && b.PurgedAt == nil {
				t := b.FinishedAt.Add(s.retention)
				if b.KeepUntil != nil && b.KeepUntil.After(t) {
					t = *b.KeepUntil
				}
				if !t.Equal(KeepForGood) { // no day to name
					v.ExpiresAt = &t
				}
			}
		case !away:
			st, err := s.dispatcher.Lookup(ctx, b.ID)
			away = err != nil && !errors.Is(err, workloadclient.ErrUnknownBuild)
			v.BuildsBefore, v.BuildsBeforeNext, v.MacRenews = st.BuildsBefore, st.BuildsBeforeNext, st.MacRenews
			if err == nil && Status(st.Status) == StatusQueued {
				c.Status, c.StartedAt = StatusQueued, nil
				v.QueuePosition, v.WaitingReason, v.NoneCan, v.CouldRun = st.QueuePosition, st.WaitingReason, st.NoneCan, st.CouldRun
			} else if err != nil && b.Status == StatusQueued {
				v.WaitingReason = "it could not be handed over yet; that is tried again until it works"
			}
		}
	}
	return out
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
	reason = shortened(reason, maxReason)
	err = s.dispatcher.Cancel(ctx, id, reason)
	if errors.Is(err, workloadclient.ErrUnknownBuild) {
		if b.Status == StatusQueued || b.Status == StatusAwaitingSource || b.Status == StatusAwaitingCredit {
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
	// startedAt is zero for a build that has not begun. A finishedAt of zero means now.
	startedAt, finishedAt time.Time
	// abandoned: no provider reported this outcome (see charged).
	abandoned bool
	// failure is who failed in the word of whoever ended the build, "" if they did not say
	// it (see failureOf). measured is what the Mac says about itself.
	failure  Failure
	measured *Measured
	// xcode is the version that it runs with, if it did not name one itself.
	xcode string
	// withdraw: the gateway ended the build on its own, so workloads-svc has to
	// be told.
	withdraw bool
	// onlyFrom, if set, is the only status the update applies to.
	onlyFrom Status
	// end is what becomes of the credit of a build that ends free, "" for EndFree.
	end HoldEnd
}

// charged reports whether the customer pays for a build that has just ended, for the time
// from StartedAt to FinishedAt: every build that has begun, whatever its exit code says, for
// the command of the customer can bring about each of them.
// docs/how-to/submit-ios-build.md tells it to the customer.
//
// Not so a build that was given up (OWNER DECISION, #843): its Mac was silent for 15
// minutes or stopped its program, for the second time, or ReapStale failed the build.
// Nobody knows whether, or for how long, it really ran. And not one that failed because
// our store was full or away.
func charged(b *Build, abandoned bool) bool {
	return !abandoned && b.StartedAt != nil && !endedByStore(b)
}

func endedByStore(b *Build) bool { return len(b.StoreFailed) > 0 && b.Status != StatusSucceeded }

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
	b, err := s.store.GetByIDInternal(ctx, id)
	if err != nil {
		return nil, err
	}
	u := statusUpdate{next: next, note: s.maskNote(ctx, b, note), providerID: providerID, exitCode: exitCode}
	// A rejected build never started. For the others workloads-svc knows when the
	// Mac started and ended, also if the "running" report was lost in a restart, whether
	// it is still the first Mac, and whether it gave up; what the customer pays depends
	// on that. If it cannot be asked now, the build stays open: the report is stored
	// there, and ReapStale reads it back together with the times (#843).
	if !b.Status.Terminal() && (next == StatusRunning || next.Terminal() && next != StatusRejected) {
		st, err := s.dispatcher.Lookup(ctx, id)
		if err != nil && !errors.Is(err, workloadclient.ErrUnknownBuild) {
			return nil, fmt.Errorf("start time of the build: %w", err)
		}
		if st.GivenBack > b.GivenBack {
			if _, err := s.takeBack(ctx, b, st.GivenBack); err != nil {
				return nil, err
			}
		}
		u.startedAt, u.xcode = st.StartedAt, st.XcodeVersion
		u.providerID = cmp.Or(u.providerID, st.ProviderID) // no charge without the one who earned it
		if err != nil && next == StatusRunning {
			u.startedAt = s.now() // not known there: then this report is all there is
		}
		if Status(st.Status) == next {
			u.finishedAt, u.abandoned = st.FinishedAt, st.Abandoned
			u.failure, u.measured = Failure(st.Failure), readMeasured(st.Measured)
		}
	}
	return s.applyStatus(ctx, id, u)
}

func (s *Service) applyStatus(ctx context.Context, id string, u statusUpdate) (*Build, error) {
	next, note := u.next, shortened(u.note, maxNote)
	// dropped flags the #811 split-brain case: a stream-origin scheduler_paused
	// rejection that arrived while the poll path already advanced this build to
	// running/dispatched. We must NOT downgrade it to rejected, and we must NOT
	// 409 the caller (workloads-svc forwards best-effort and would just log the
	// error). We silently keep the advanced status and warn. The mutator sets
	// this flag and returns nil so the store leaves the record untouched.
	// unknown: the customer has not got the id of the build yet, so a webhook about it would
	// tell them nothing.
	var dropped, repeated, unknown bool
	var gone []Artifact
	updated, err := s.store.Update(ctx, id, func(curr *Build) error {
		// The first final status ends the build, once: its repetition (a retry,
		// or another replica reading the same outcome) must not meter, settle
		// or notify again (#843).
		if curr.Status == next && next.Terminal() {
			repeated = true
			return nil
		}
		if u.onlyFrom != "" && curr.Status != u.onlyFrom {
			return ErrInvalidTransition
		}
		allowed, downgrade := AllowStatusUpdate(curr.Status, next, note)
		if downgrade {
			dropped = true
			return nil
		}
		if !allowed {
			return ErrInvalidTransition
		}
		unknown = curr.Status == StatusAwaitingCredit && next == StatusRejected
		curr.Status = next
		curr.StatusNote = note
		curr.ExitCode = u.exitCode
		// Record the running provider (atomic with the status write so the
		// terminal emitMetering below sees it). Don't clobber a known id with
		// an empty one if a later callback omits it (#744).
		if u.providerID != "" {
			curr.ProviderID = u.providerID
		}
		if curr.AnyXcode && u.xcode != "" {
			curr.XcodeVersion = u.xcode
		}
		now := s.now()
		if started := u.startedAt; curr.StartedAt == nil && !started.IsZero() {
			curr.StartedAt = &started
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
		if next.Terminal() {
			gone = curr.end(u)
			if curr.OwnerGone {
				curr.forget()
			}
		}
		if next.Terminal() {
			// The outbox: it is stored together with the status, so no end is without it.
			pays := charged(curr, u.abandoned)
			if curr.Hold != nil {
				curr.Hold.End = cmp.Or(u.end, EndFree)
				if pays {
					curr.Hold.End = EndCharged
					if curr.onOwnMac() {
						curr.Hold.End = EndOwn
					}
				}
			}
			if pays || curr.HoldsCredit() {
				due := now.Add(settleRetry)
				curr.SettleDue = &due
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
	if !unknown {
		s.fireWebhook(ctx, updated, note)
	}
	for _, a := range gone {
		s.remove(ctx, a.Key)
	}
	if next.Terminal() {
		if updated.SourceKey != "" {
			s.dropSource(ctx, updated)
		}
		if updated.SettleDue != nil {
			s.settle(ctx, updated)
		}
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
// record, or while it cannot be asked. It ends its builds itself (8h after a Mac
// got them), so this only catches it failing to.
const trackedTTLFactor = 10

// queueLimit is the same for a build that waits in the queue of workloads-svc, which
// ends it itself: after 24h, or 8h after the last Mac gave it back. That can happen
// six times, and each of them may first have loaded an image for some hours.
const queueLimit = 4 * 24 * time.Hour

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
//   - it still works on the build, or has it in its queue: leave it alone;
//   - the Mac disappeared and it gave the build back: start anew (takeBack);
//   - the build is still queued here (the gateway stopped before it had
//     dispatched it, or before it had noted that it did): submit it again,
//     which changes nothing if workloads-svc has it already;
//   - it still waits for its credit, and nobody has sent its order again: end it
//     (expireCredit);
//   - its customer had promised to ask for it and does not: cancel it (endLeft);
//   - anything else that made no progress for ttl, measured from StartedAt or
//     SubmittedAt, is failed. Nobody reported those, so nobody is paid. A phone in the
//     browser is none of these while workloads-svc has it: it may run for as long as it likes.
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
	now := s.now()
	s.leases.look(now)
	if err != nil {
		s.leases.restart(now)
		return nil, err
	}
	s.leases.silence(open, now)
	var reaped []string
	var ended []*Build
	var lookupErr error
	for _, b := range open {
		if b.Status.Terminal() {
			ended = append(ended, b)
			continue
		}
		if b.Status == StatusAwaitingCredit {
			s.expireCredit(ctx, b)
			continue
		}
		if b.Status == StatusAwaitingSource {
			s.expireSource(ctx, b)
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
		if b.QueuedAt != nil {
			last = *b.QueuedAt
		}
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
			if st := Status(st.Status); st == StatusQueued || st == StatusDispatched {
				limit = queueLimit
			}
		case errors.Is(err, workloadclient.ErrUnknownBuild):
			if b.Status == StatusQueued && b.StartedAt == nil {
				limit = queueLimit // workloads-svc was away; now it gets the build
			}
		default:
			if lookupErr == nil {
				s.logger.Warn("reconcile: workloads-svc lookup failed", slog.String("error", err.Error()))
			}
			lookupErr = err
			limit = ttl * trackedTTLFactor
			if b.StartedAt == nil {
				limit = queueLimit
			}
		}
		if lookupErr == nil && s.leaseOver(b) {
			s.endLeft(ctx, b)
			continue
		}
		if b.StartedAt != nil && b.TimeoutSecs == NoTimeLimit && !errors.Is(err, workloadclient.ErrUnknownBuild) {
			// A phone in the browser runs until somebody ends it. As long as workloads-svc has
			// it, that looks after its machine, and one failed question proves nothing against it.
			continue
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

// expireSource ends a build whose source did not come.
func (s *Service) expireSource(ctx context.Context, b *Build) {
	last := b.SubmittedAt
	if b.SourceSeenAt != nil {
		last = *b.SourceSeenAt
	}
	if b.Hold != nil && b.Hold.AskedAt.After(last) {
		last = b.Hold.AskedAt // before that the customer could not send it
	}
	if s.now().Sub(last) < sourceWait {
		return
	}
	if _, err := s.applyStatus(ctx, b.ID, statusUpdate{
		next: StatusRejected, exitCode: -1, note: "the source did not arrive within an hour", onlyFrom: StatusAwaitingSource,
		failure: FailureSource,
	}); err != nil {
		s.logger.Warn("reap: build without a source not ended",
			slog.String("build_id", b.ID), slog.String("error", err.Error()))
	}
}

// finishEnded repeats, for builds that have ended, the withdrawal from
// workloads-svc, the deletion of the source and the settlement until they succeed.
// A service that does not answer must not hold up the next round of ReapStale, so
// there is a limit for all.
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
		if b.SourceKey != "" {
			s.dropSource(ctx, b)
		}
		if b.SettleDue == nil && !b.HoldsCredit() {
			continue
		}
		// Moving SettleDue on claims the attempt, so that of several replicas
		// only one makes it.
		claimed, err := s.store.Update(ctx, b.ID, func(curr *Build) error {
			now := s.now()
			if curr.SettleDue == nil && !curr.HoldsCredit() || curr.SettleDue != nil && now.Before(*curr.SettleDue) {
				return errNotDue
			}
			if curr.HoldsCredit() && curr.Hold.End == "" {
				// A pod of the release before has ended it: that one settles only what is
				// charged, and does not know the hold.
				curr.Hold.End = EndFree
				if curr.SettleDue != nil || curr.SettledAt != nil {
					curr.Hold.End = EndCharged
				}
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

// takeBack records that workloads-svc took the build from its Mac, or got it back from
// there: what that one did neither counts nor costs anything. A phone that ran is the exception.
func (s *Service) takeBack(ctx context.Context, b *Build, givenBack int) (*Build, error) {
	lives := b.endless() && b.StartedAt != nil
	if lives && s.notAnew != nil { // not when its machine never came: the next Mac makes the first one, like for a build
		var err error
		if lives, err = s.notAnew(ctx, b.ID); err != nil {
			return nil, err
		}
	}
	if lives {
		// No other Mac can go on with a phone: it has ended, and the minutes that it ran are paid, until the last
		// sign of life of its Mac. What an end charges stays charged, so without an answer it is tried again.
		st, err := s.dispatcher.Lookup(ctx, b.ID)
		if err != nil && !errors.Is(err, workloadclient.ErrUnknownBuild) {
			return nil, fmt.Errorf("the last sign of life of its Mac: %w", err)
		}
		ended, err := s.applyStatus(ctx, b.ID, statusUpdate{
			next: StatusCancelled, note: "the " + b.Host() + " of this phone stopped", exitCode: -1, finishedAt: st.LeftAt, withdraw: true,
		})
		if err == nil {
			s.withdraw(ctx, ended)
		}
		return ended, err
	}
	var begun bool
	var old []Artifact
	updated, err := s.store.Update(ctx, b.ID, func(curr *Build) error {
		if curr.Status.Terminal() || curr.GivenBack >= givenBack {
			return ErrInvalidTransition
		}
		begun, old = curr.StartedAt != nil, slices.Concat(curr.Artifacts, curr.ArtifactsOnFailure)
		curr.GivenBack, curr.Artifacts, curr.ArtifactsOnFailure, curr.Statement, curr.StoreFailed = givenBack, nil, nil, nil, nil
		curr.Errors = nil
		if !begun {
			return nil // the customer has not seen anything of that Mac
		}
		curr.StartedAt, curr.ProviderID = nil, ""
		curr.StatusNote = "the " + curr.Host() + " that had the build disappeared, another one starts it anew"
		if curr.Status == StatusRunning {
			curr.Status = StatusDispatched
		}
		return nil
	})
	if errors.Is(err, ErrInvalidTransition) { // another replica was faster
		return s.store.GetByIDInternal(ctx, b.ID)
	}
	if err != nil {
		return nil, err
	}
	for _, a := range old {
		s.remove(ctx, a.Key)
	}
	if begun {
		s.remark(ctx, b.ID, updated.StatusNote)
	}
	return updated, nil
}

// adopt records the state workloads-svc has for b, if it is ahead of ours.
func (s *Service) adopt(ctx context.Context, b *Build, st workloadclient.State) bool {
	if st.GivenBack > b.GivenBack {
		var err error
		if b, err = s.takeBack(ctx, b, st.GivenBack); err != nil {
			s.logger.Warn("reconcile: build not taken back", slog.String("error", err.Error()))
			return true // nothing else about it is right before that
		}
	}
	next := Status(st.Status)
	if !next.Terminal() && (next != StatusRunning || b.Status == StatusRunning) {
		return false
	}
	updated, err := s.applyStatus(ctx, b.ID, statusUpdate{
		next: next, note: s.maskNote(ctx, b, st.Note), providerID: st.ProviderID, exitCode: st.ExitCode,
		startedAt: st.StartedAt, finishedAt: st.FinishedAt, abandoned: st.Abandoned,
		failure: Failure(st.Failure), measured: readMeasured(st.Measured), xcode: st.XcodeVersion,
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
	resp, err := s.submit(ctx, b)
	if err == nil {
		_, err = s.markDispatched(ctx, b.ID, resp.AttemptID)
	} else if why := refusal(err); why != "" {
		_, err = s.reject(ctx, b.ID, why, err)
	}
	if err != nil {
		s.logger.Warn("reconcile: resubmit failed",
			slog.String("build_id", b.ID), slog.String("error", err.Error()))
	}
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
		return nil // no state change
	})
	if err != nil {
		return nil, err
	}
	return updated, nil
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

// emitMetering tells billing-svc how many minutes the build ran, for the usage page. The
// charge is that of its hold.
func (s *Service) emitMetering(ctx context.Context, b *Build) error {
	if b == nil || b.StartedAt == nil || b.FinishedAt == nil {
		return nil
	}
	ev := metering.Event{
		BuildID:         b.ID,
		Platform:        b.Platform,
		WorkspaceID:     b.WorkspaceID,
		AttemptID:       b.ProviderAttemptID,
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

const (
	// DefaultTimeoutSecs is the limit for a build that names none.
	DefaultTimeoutSecs = 3600
	minTimeoutSecs     = 60
	maxTimeoutSecs     = 7200
	// NoTimeLimit is the timeout_secs of an order that runs until somebody ends it: a phone in
	// the browser. It is a number, because every program on the way wants one and takes 0 for a
	// limit of its own, and it is two years, because the timer of the Mac's program holds no
	// more than 2.2 of them. Nothing runs so long.
	NoTimeLimit = 2 * 365 * 24 * 60 * 60

	maxEnvBytes = 256 << 10
	// maxStars is far more than a pattern needs. The Mac compares each one with every
	// file of the project.
	maxStars = 16
)

// defaultArtifactPaths is what a build returns if the customer did not say, by platform.
var defaultArtifactPaths = map[string][]string{
	PlatformIOS: {"build/**/*.ipa", "build/**/*.xcarchive", "build/**/*-iphonesimulator/*.app"},
	PlatformAndroid: {"**/build/outputs/apk/**/*.apk", "**/build/outputs/bundle/**/*.aab", "**/build/outputs/mapping/**/mapping.txt",
		"**/build/reports/**", "**/build/test-results/**/*.xml"},
}

// envName is what a shell can export.
var envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// validateSubmit checks req and fills in the defaults that need no other service.
func validateSubmit(req *SubmitRequest) error {
	if err := validatePlatform(req); err != nil {
		return err
	}
	switch req.Source {
	case "", SourceGit:
		req.Source = SourceGit
		if strings.TrimSpace(req.GitURL) == "" {
			return &ErrValidation{Field: "git_url", Message: "required"}
		}
		if !validGitURL(req.GitURL) {
			return &ErrValidation{Field: "git_url",
				Message: `must be https://host/path without a login; for private code send the source itself, with "source": "upload"`}
		}
		if strings.TrimSpace(req.GitRef) == "" {
			return &ErrValidation{Field: "git_ref", Message: "required (branch / tag / commit)"}
		}
		if strings.HasPrefix(req.GitRef, "-") || strings.ContainsAny(req.GitRef, " \t\r\n\x00") {
			return &ErrValidation{Field: "git_ref", Message: "is not the name of a branch, a tag or a commit"}
		}
	case SourceUpload:
		if req.GitURL != "" || req.GitRef != "" {
			return &ErrValidation{Field: "source", Message: `"upload" takes neither git_url nor git_ref`}
		}
	default:
		return &ErrValidation{Field: "source", Message: `must be "git" or "upload"`}
	}
	if strings.TrimSpace(req.BuildCommand) == "" {
		return &ErrValidation{Field: "build_command", Message: "required"}
	}
	if len(req.BuildCommand) > 8192 {
		return &ErrValidation{Field: "build_command", Message: "exceeds 8192 char limit"}
	}
	if strings.Contains(req.BuildCommand, "\x00") {
		return &ErrValidation{Field: "build_command", Message: "contains a NUL character"}
	}
	if _, _, ok := xcode.Resolve(req.XcodeVersion); !ok {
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
	if strings.ContainsAny(req.SigningTeamID, "\r\n\x00") {
		return &ErrValidation{Field: "signing_team_id", Message: "must be one line"}
	}
	if req.TimeoutSecs == 0 {
		req.TimeoutSecs = DefaultTimeoutSecs
	}
	if req.LeaseSecs != 0 && (req.LeaseSecs < minLeaseSecs || req.LeaseSecs > maxLeaseSecs) {
		return &ErrValidation{Field: "lease_secs", Message: fmt.Sprintf("must be from %d to %d, or left out", minLeaseSecs, maxLeaseSecs)}
	}
	if (req.TimeoutSecs < minTimeoutSecs || req.TimeoutSecs > maxTimeoutSecs) && (req.DemoID == "" || req.TimeoutSecs != NoTimeLimit) {
		return &ErrValidation{Field: "timeout_secs", Message: fmt.Sprintf("must be from %d to %d", minTimeoutSecs, maxTimeoutSecs)}
	}
	if req.Nonce != "" && !nonce.MatchString(req.Nonce) {
		return &ErrValidation{Field: "nonce", Message: "must be 16 to 128 letters, digits, - or _"}
	}
	if err := validateKey(req.Key); err != nil {
		return err
	}
	if err := validateEnv(req.EnvVars, req.Secrets, req.DemoID != ""); err != nil {
		return err
	}
	if err := validateArtifactPaths("artifact_paths", req.ArtifactPaths); err != nil {
		return err
	}
	return validateArtifactPaths("artifact_paths_on_failure", req.ArtifactPathsOnFailure)
}

// validatePlatform refuses what belongs to the other platform: ignored, it would only be
// missed later.
func validatePlatform(req *SubmitRequest) error {
	switch req.Platform {
	case "", PlatformIOS:
		req.Platform = "" // the same order as one that does not say it, see fingerprint
		return nil
	case PlatformAndroid:
	default:
		return &ErrValidation{Field: "platform", Message: `must be "ios" or "android"`}
	}
	if req.XcodeVersion != "" {
		return &ErrValidation{Field: "xcode_version", Message: "is not for a build for Android"}
	}
	if req.SigningTeamID != "" {
		return &ErrValidation{Field: "signing_team_id", Message: "is not for a build for Android"}
	}
	for name, value := range req.Secrets {
		if signingKey(name, value) {
			return &ErrValidation{Field: "secrets",
				Message: fmt.Sprintf("%.100q signs the app, or opens the key that does, and we never take that; build without it, and sign the result yourself", name)}
		}
	}
	return nil
}

// validateEnv names the variable that is wrong, and never its value. demo: the order is ours, for a
// demo in the browser.
func validateEnv(env, secrets map[string]string, demo bool) error {
	total, lines := 0, 0
	for _, value := range secrets {
		lines += strings.Count(value, "\n") + 1
	}
	if len(secrets) > maxSecrets || lines > maxSecretLines {
		return &ErrValidation{Field: "secrets",
			Message: fmt.Sprintf("at most %d secrets with %d lines in all; write a file as one line of base64", maxSecrets, maxSecretLines)}
	}
	for field, vars := range map[string]map[string]string{"env_vars": env, "secrets": secrets} {
		for name, value := range vars {
			total += len(value)
			problem := ""
			switch {
			case !envName.MatchString(name):
				problem = "is not a name for a variable (A-Z a-z 0-9 _, not beginning with a digit)"
			case strings.HasPrefix(name, "IOGRID_"):
				problem = "is reserved: IOGRID_-prefixed names are ours"
			case field == "env_vars" && strings.HasPrefix(name, "DEMO_") && !demo:
				// By them a machine knows the order of a demo, which builds nothing and gets no tools for it.
				problem = "is reserved: DEMO_-prefixed variables are those of our demos in the browser; give it another name"
			case strings.Contains(value, "\x00"):
				problem = "contains a NUL character"
			case field == "secrets" && len(strings.TrimSpace(value)) < minSecretLen:
				problem = fmt.Sprintf("is too short: a secret needs at least %d characters, or it could not be hidden in the log", minSecretLen)
			}
			if _, both := env[name]; both && field == "secrets" {
				problem = "is in env_vars as well"
			}
			if problem != "" {
				return &ErrValidation{Field: field, Message: fmt.Sprintf("%.100q %s", name, problem)}
			}
		}
	}
	if total > maxEnvBytes {
		return &ErrValidation{Field: "env_vars", Message: "all values of env_vars and secrets together exceed 256 KiB"}
	}
	return nil
}

func validateArtifactPaths(field string, patterns []string) error {
	if len(patterns) > MaxResults {
		return &ErrValidation{Field: field, Message: fmt.Sprintf("at most %d patterns", MaxResults)}
	}
	for _, p := range patterns {
		if p == "" || len(p) > 512 || strings.ContainsAny(p, "\r\n\x00\\") || path.IsAbs(p) || path.Clean(p) != p ||
			p == "." || p == ".." || strings.HasPrefix(p, "../") {
			return &ErrValidation{Field: field,
				Message: fmt.Sprintf("%.100q is not a pattern inside the project folder, such as build/**/*.ipa", p)}
		}
		if strings.Count(p, "*") > maxStars {
			return &ErrValidation{Field: field, Message: fmt.Sprintf("%.100q has more than %d stars", p, maxStars)}
		}
	}
	return nil
}

// validGitURL accepts what a Mac can clone without a key or a login. None of
// them may be on a Mac (ADR 0003).
func validGitURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.Host != "" && u.User == nil && !strings.ContainsAny(raw, " \t\r\n\x00")
}

func randomHexID() string {
	var b [16]byte
	_, _ = rand.Read(b[:]) // never returns an error
	return hex.EncodeToString(b[:])
}

var idFormat = regexp.MustCompile(`^[0-9a-f]{32}$`)

// IsID reports whether id can be one of a build, see randomHexID.
func IsID(id string) bool { return idFormat.MatchString(id) }
