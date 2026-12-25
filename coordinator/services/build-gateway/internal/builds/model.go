// Package builds defines the customer-visible build job model and the
// state-machine that the build-gateway maintains.
//
// The build-gateway is the only owner of this state. Mac providers report
// progress via the workloads-svc dispatch stream, which the gateway
// translates into Status transitions here.
package builds

import (
	"errors"
	"strings"
	"time"
)

// Status is the customer-facing lifecycle of a build job. Mirrors the
// dispatch-side iogrid.workloads.v1.WorkloadStatus enum but is kept as a
// stable string in our public API so the JSON shape doesn't drift if the
// proto enum is renumbered.
type Status string

const (
	// StatusAwaitingSource: the customer still has to send the source.
	StatusAwaitingSource Status = "awaiting_source"
	StatusQueued         Status = "queued"
	StatusDispatched     Status = "dispatched"
	StatusRunning        Status = "running"
	StatusSucceeded      Status = "succeeded"
	StatusFailed         Status = "failed"
	StatusTimedOut       Status = "timed_out"
	StatusCancelled      Status = "cancelled"
	StatusRejected       Status = "rejected"
)

// Terminal reports whether the status is final (the gateway will stop
// emitting updates and stop streaming logs once a build reaches one of
// these states).
func (s Status) Terminal() bool {
	switch s {
	case StatusSucceeded, StatusFailed, StatusTimedOut, StatusCancelled, StatusRejected:
		return true
	default:
		return false
	}
}

// Valid reports whether s is a known status value.
func (s Status) Valid() bool {
	switch s {
	case StatusAwaitingSource, StatusQueued, StatusDispatched, StatusRunning,
		StatusSucceeded, StatusFailed, StatusTimedOut,
		StatusCancelled, StatusRejected:
		return true
	default:
		return false
	}
}

// ErrInvalidTransition is returned when a caller tries to advance a build
// from a terminal state, or to walk it backwards. The state machine is
// strictly monotonic.
var ErrInvalidTransition = errors.New("invalid build status transition")

// SchedulerPausedReason is the rejection-note slug the daemon emits when the
// dispatch STREAM path declines a workload because the provider's scheduler is
// paused (an idle-/bandwidth-sharing policy). For iOS builds this rejection is
// NOT authoritative: the build is delivered and driven by the POLL path
// (build_poller, #705/#715), and the scheduler-pause gate has no business
// terminating a customer-paid build the poll path is concurrently running.
//
// The daemon already suppresses this for iOS builds on its side (#742) by
// returning early from the stream Assignment handler, but ordering on the
// daemon lost that race once (#806 recorded rejected/-1 while the poll path
// ran the build to exit 0). This server-side constant lets the gateway refuse
// the downgrade regardless of daemon ordering — the authoritative fix for the
// gateway-side recurrence (#811).
const SchedulerPausedReason = "scheduler_paused"

// IsStreamSchedulerRejection reports whether an incoming status update is a
// dispatch-stream scheduler-pause rejection: a `rejected` status whose note
// carries the scheduler_paused slug. These are the ONLY rejections the gateway
// treats as non-authoritative against a poll-advanced build — a genuine
// never-dispatched rejection (e.g. by Submit when workloads-svc does not take the
// build) carries a different note and stays authoritative.
func IsStreamSchedulerRejection(next Status, note string) bool {
	if next != StatusRejected {
		return false
	}
	return strings.Contains(note, SchedulerPausedReason)
}

// AllowedTransition reports whether moving from cur to next is permitted.
// Specifically:
//
//   - Any non-terminal status may move to any other status.
//   - A terminal status is sticky — no further transitions are accepted.
//   - A no-op transition (cur == next) is also permitted so idempotent
//     status updates from the provider don't 409.
func AllowedTransition(cur, next Status) bool {
	if cur == next {
		return true
	}
	if cur.Terminal() {
		return false
	}
	return next.Valid()
}

// AllowStatusUpdate is the source-aware transition guard the Service applies on
// every status update. It layers the split-brain protection (#811) on top of
// the plain AllowedTransition monotonicity:
//
//   - A stream-origin scheduler_paused rejection (IsStreamSchedulerRejection)
//     must NOT downgrade a build the POLL path has already advanced to
//     `running` or `dispatched`. A build cannot be both 'never started' and
//     'running'; the path that actually executed work wins. The update is
//     dropped (allowed=false, downgrade=true) so the caller keeps the advanced
//     status and logs a warn rather than 409-ing.
//   - Every other transition defers to AllowedTransition.
//
// downgrade is true only for the split-brain case, so the Service can
// distinguish "ignore this non-authoritative rejection" (warn, keep state, no
// error) from a genuine illegal transition (ErrInvalidTransition / 409).
func AllowStatusUpdate(cur, next Status, note string) (allowed, downgrade bool) {
	if IsStreamSchedulerRejection(next, note) {
		// The poll path owns iOS-build lifecycle: a `dispatched` iOS build is
		// awaiting/being claimed by the poll path, and `running` means it has
		// claimed and is executing. A stream scheduler-pause rejection arriving
		// in either state is the #811 split-brain — drop it.
		if cur == StatusRunning || cur == StatusDispatched {
			return false, true
		}
	}
	return AllowedTransition(cur, next), false
}

// Artifact is one file a build returned.
type Artifact struct {
	// Name is the last part of the download path.
	Name      string `json:"name"`
	SizeBytes int64  `json:"size_bytes"`
	// Key is the object in the store. Never shown to the customer.
	Key         string `json:"-"`
	ContentType string `json:"content_type,omitempty"`
	// SHA256 is hex. The gateway has compared it with the bytes it stored.
	SHA256     string    `json:"sha256"`
	UploadedAt time.Time `json:"uploaded_at"`
	// BuildID, ProviderID (the Mac) and AttemptID say where the file was made. Stored
	// with the file, because whoever installs it later may have only that.
	BuildID    string `json:"build_id,omitempty"`
	ProviderID string `json:"provider_id,omitempty"`
	AttemptID  string `json:"attempt_id,omitempty"`
	// Round is the value of GivenBack for the Mac that made the file. Files of a Mac
	// that lost the build are no results.
	Round int `json:"-"`
}

// Where the code of a build comes from (ADR 0003).
const (
	SourceGit    = "git"
	SourceUpload = "upload"
)

// Webhook is a per-build delivery target customers register at submission
// time. Triggered on every status transition.
type Webhook struct {
	// URL must be an https:// endpoint. Plain http is refused at
	// validation time.
	URL string `json:"url"`
	// Secret is the HMAC-SHA256 key used to sign the body. Set on submit,
	// never returned in responses.
	Secret string `json:"-"`
}

// Build is the canonical persisted record of an in-flight or completed iOS
// build job.
type Build struct {
	ID                string `json:"id"`
	WorkspaceID       string `json:"workspace_id"`
	SubmittedByUserID string `json:"submitted_by_user_id,omitempty"`
	// CustomerWallet is the devnet $GRID address the provider's build
	// earnings settle against. Resolved from the workspace→wallet binding
	// (iogrid/iogrid#718); empty until then, which makes settlement a
	// no-op rather than an error.
	CustomerWallet string            `json:"customer_wallet,omitempty"`
	GitURL         string            `json:"git_url,omitempty"`
	GitRef         string            `json:"git_ref,omitempty"`
	XcodeVersion   string            `json:"xcode_version"`
	BuildCommand   string            `json:"build_command"`
	SigningTeamID  string            `json:"signing_team_id,omitempty"`
	EnvVars        map[string]string `json:"env_vars,omitempty"`
	Status         Status            `json:"status"`
	StatusNote     string            `json:"status_note,omitempty"`
	ExitCode       int32             `json:"exit_code"`
	Webhook        *Webhook          `json:"webhook,omitempty"`
	SubmittedAt    time.Time         `json:"submitted_at"`
	StartedAt      *time.Time        `json:"started_at,omitempty"`
	FinishedAt     *time.Time        `json:"finished_at,omitempty"`
	// Job is what ADR 0003 added to a build.
	Job
	// ProviderAttemptID is the attempt_id workloads-svc gave us when we
	// dispatched. billing-svc keeps one settlement per build and attempt id.
	ProviderAttemptID string `json:"-"`
	// ProviderID is the daemon that ran the build, learned from the
	// workloads-svc status callback. Needed to attribute the build's metered
	// minutes to the right provider's earnings (#744). "" until a status
	// callback that carries it arrives.
	ProviderID string `json:"-"`
	// SettleDue is set while a finished build still has to be paid for: the
	// earliest time for the next attempt. It is stored together with the final
	// status and goes away only when billing has accepted the build, which
	// SettledAt then records (#843). Both are nil for a build that is not paid
	// for (paysProvider) and for one that ended before these fields existed.
	SettleDue *time.Time `json:"-"`
	SettledAt *time.Time `json:"-"`
	// WithdrawDue is set while workloads-svc has not confirmed that it dropped a
	// build the gateway ended on its own. Until then a provider could get it.
	WithdrawDue bool `json:"-"`
}

// The platforms of a build. An order without one is for the iPhone.
const (
	PlatformIOS     = "ios"
	PlatformAndroid = "android"
)

// Job is the part of a build that the release before ADR 0003 does not know. The
// store keeps it apart from the rest, because a pod of that release writes the
// rest back without the fields it does not know.
type Job struct {
	// Platform is never empty. It is here and not in the rest, or an old pod would lose it.
	Platform string `json:"platform"`
	Source   string `json:"source"`
	// SourceKey is the uploaded source in the store. It is there from the beginning of
	// the upload, and SourceSHA256 from its end. Empty for a clone, before the upload,
	// and once the object is deleted after the end of the build.
	SourceKey    string `json:"-"`
	SourceSHA256 string `json:"source_sha256,omitempty"`
	SourceSize   int64  `json:"source_size_bytes,omitempty"`
	// SourceSeenAt is when the customer last began to send the source.
	SourceSeenAt *time.Time `json:"-"`
	// QueuedAt is when the build could first be dispatched: at its submission, or
	// when the source had arrived.
	QueuedAt *time.Time `json:"-"`
	// TimeoutSecs limits the time from the "running" report of the Mac to the final one:
	// source, command and results together. 0 if a gateway from before ADR 0003 took the
	// build; that means DefaultTimeoutSecs. The order of a phone in the browser has NoTimeLimit.
	TimeoutSecs int `json:"timeout_secs"`
	// LeaseSecs: the customer has promised to ask for the build at least that often, and
	// ReapStale cancels it when they do not. 0 if they need not.
	LeaseSecs int `json:"lease_secs,omitempty"`
	// SeenAt is when they last asked, to a tenth of LeaseSecs. nil if they never did.
	SeenAt *time.Time `json:"-"`
	// Nonce is a random value of the customer. The Mac signs it as a part of the order, so
	// the statement about an older build is none about this one.
	Nonce string `json:"nonce,omitempty"`
	// ArtifactPaths are the patterns of what the build returns; nil for nothing.
	ArtifactPaths []string `json:"artifact_paths"`
	// ArtifactPathsOnFailure are the patterns of what comes back when the command fails or
	// runs into the time limit; none for nothing.
	ArtifactPathsOnFailure []string `json:"artifact_paths_on_failure,omitempty"`
	// ResultsNote says why nothing comes back.
	ResultsNote string     `json:"results_note,omitempty"`
	Artifacts   []Artifact `json:"artifacts,omitempty"`
	// ArtifactsOnFailure are no results. They have their own list and their own path, so
	// that nobody who only knows Artifacts takes one for something that was built.
	ArtifactsOnFailure []Artifact `json:"artifacts_on_failure,omitempty"`
	// Statement is what the Mac has signed about exactly Artifacts, or of a failed build about
	// exactly ArtifactsOnFailure; nil if it has not. A build from a list never has it, nor
	// Measured.
	Statement *Envelope `json:"statement,omitempty"`
	// Failure and Measured are known when the build has ended.
	Failure  Failure   `json:"failure,omitempty"`
	Measured *Measured `json:"measured,omitempty"`
	// HasSecrets stays set when the secrets themselves are gone.
	HasSecrets bool `json:"-"`
	// NeedsVM: a signing certificate or a profile is among them, or it is a demo. A Mac
	// puts those into a virtual machine only.
	NeedsVM bool `json:"-"`
	// DemoID is set if the build is the machine of a demo in the browser (ADR 0006). It is
	// metered like any other build of the workspace; whoever prices demos differently
	// finds them by this.
	DemoID string `json:"demo_id,omitempty"`
	// KeepUntil: a link to a demo needs the results until then, see Purge.
	KeepUntil *time.Time `json:"-"`
	// SealedSecrets is only read by Store.Create. A build that comes from a store
	// never has it: Store.Secrets does.
	SealedSecrets []byte `json:"-"`
	// Order is the same for the key of the order.
	Order *Order `json:"-"`
	// StoreFailed are the files that our store did not take from the Mac that has the build,
	// or did not give it, by StoredFile.Place, each with the reason as the customer reads
	// it. A file that goes through after all is taken out again.
	StoreFailed map[string]string `json:"-"`
	// GivenBack is what workloadclient.State says, as far as it is known here.
	GivenBack int `json:"-"`
	// Purging: they are being deleted, nobody can keep them any more. PurgedAt is when that
	// was done.
	Purging  bool       `json:"-"`
	PurgedAt *time.Time `json:"-"`
}

// Returns reports whether anything may come back.
func (j *Job) Returns() bool { return len(j.ArtifactPaths)+len(j.ArtifactPathsOnFailure) > 0 }

// NeedsTrustedMac: private code and secrets go to trusted Macs only.
func (b *Build) NeedsTrustedMac() bool { return b.Source == SourceUpload || b.HasSecrets }

// Host is what the customer reads for the computer that builds: an Android build runs on
// any kind.
func (b *Build) Host() string {
	if b.Platform == PlatformAndroid {
		return "machine"
	}
	return "Mac"
}

// BillableMinutes is the wall-clock duration the build occupied a provider,
// rounded up to the nearest whole minute. Used by the metering hook. It is at least one,
// and never more than TimeoutSecs: what a Mac needs beyond that is not the customer's.
//
// Builds that never started bill zero. Builds that started but haven't
// finished yet bill against "now" — useful for in-progress quota
// projections, never recorded as a billing event.
func (b *Build) BillableMinutes(now time.Time) int64 {
	if b.StartedAt == nil {
		return 0
	}
	end := now
	if b.FinishedAt != nil {
		end = *b.FinishedAt
	}
	d := end.Sub(*b.StartedAt)
	if b.TimeoutSecs > 0 {
		d = min(d, time.Duration(b.TimeoutSecs)*time.Second)
	}
	return max(1, int64((d+time.Minute-1)/time.Minute))
}
