// Package store is the workloads-svc persistence layer. The default
// implementation is in-memory; a pgx-backed implementation lives in
// store_pg.go behind the `postgres` build tag.
//
// All public types here are server-side projections — they intentionally
// do NOT embed proto messages so the layer is easy to mock and the
// scheduler can reason about plain Go structs.
package store

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/google/uuid"
)

var (
	ErrNotFound     = errors.New("store: not found")
	ErrInvalidState = errors.New("store: invalid state transition")
)

// WorkloadType — slug form (matches docs/TECH.md).
const (
	TypeBandwidth = "bandwidth"
	TypeDocker    = "docker"
	TypeGPU       = "gpu"
	TypeIOSBuild  = "ios_build"
	// TypeAndroidBuild is a build or a demo for Android (docs/contracts/builds-v1).
	TypeAndroidBuild = "android_build"
	// TypeProgram is a customer's own program on somebody's computer (docs/adr/0014). TypeDocker is
	// another matter, which never ran.
	TypeProgram = "program"
)

// The platforms of what waits for a machine. A provider names those that it takes in its poll.
const (
	PlatformIOS     = "ios"
	PlatformAndroid = "android"
	PlatformProgram = "program"
)

// Platforms are all of them.
var Platforms = []string{PlatformIOS, PlatformAndroid, PlatformProgram}

// Status mirrors workloads/v1.WorkloadStatus.
type Status string

const (
	StatusQueued     Status = "queued"
	StatusDispatched Status = "dispatched"
	StatusRunning    Status = "running"
	StatusSucceeded  Status = "succeeded"
	StatusFailed     Status = "failed"
	StatusTimedOut   Status = "timed_out"
	StatusCancelled  Status = "cancelled"
	StatusRejected   Status = "rejected"
)

// Terminal reports whether s is final.
func (s Status) Terminal() bool {
	switch s {
	case StatusSucceeded, StatusFailed, StatusTimedOut, StatusCancelled, StatusRejected:
		return true
	default:
		return false
	}
}

// Workload is the persisted projection. Spec is type-discriminated by Type
// + the corresponding *Spec fields — exactly one is non-nil per row.
type Workload struct {
	ID                string
	WorkspaceID       string
	SubmittedByUserID string
	Type              string // slug
	Priority          string // "low"/"normal"/"high"
	Status            Status
	SubmittedAt       time.Time
	StartedAt         time.Time
	FinishedAt        time.Time
	Labels            map[string]string

	Bandwidth *BandwidthSpec
	Docker    *DockerSpec
	GPU       *GPUSpec
	IOSBuild  *IOSBuildSpec
	// AndroidBuild says what build-gateway demands in fields. A label means nothing for it.
	AndroidBuild *AndroidBuildSpec

	// Program is said in fields as well.
	Program *ProgramSpec

	Result *Result

	// GivenBack counts the Macs that began this build and disappeared, NotBegun
	// those that had it and did not begin. GivenBackAt is when either happened last.
	GivenBack, NotBegun int
	GivenBackAt         time.Time
}

// Round counts the Macs that had this build before the one that has it now, whether
// they had begun or not. The build-gateway knows by it which files and times still count.
func (w *Workload) Round() int { return w.GivenBack + w.NotBegun }

// IsBuild: it waits in the queue that the Macs poll, and only build-gateway may submit it. For
// that queue a customer's program is a build like the others.
func (w *Workload) IsBuild() bool { return w.Type == TypeIOSBuild || w.onLinux() }

// onLinux: its machine runs Linux, and its order says all that build-gateway demands in fields.
// What that is for an iPhone build travels as labels (ADR 0003).
func (w *Workload) onLinux() bool { return w.Type == TypeAndroidBuild || w.Type == TypeProgram }

// Platform is that of a build.
func (w *Workload) Platform() string {
	switch w.Type {
	case TypeAndroidBuild:
		return PlatformAndroid
	case TypeProgram:
		return PlatformProgram
	}
	return PlatformIOS
}

// BuildImage is the image of the machine for a build.
func (w *Workload) BuildImage() string {
	switch {
	case w.AndroidBuild != nil:
		return w.AndroidBuild.Image
	case w.Program != nil:
		return w.Program.Image
	case w.IOSBuild != nil:
		return w.IOSBuild.TartImage
	}
	return ""
}

// AnyOf is one of the images with which a build may run, and the version that it has.
type AnyOf struct {
	Version string `json:"version"`
	Image   string `json:"image"`
}

// LabelAnyOf holds, as JSON, the images of a build whose customer names no version. The first
// one is taken where a Mac has more than one of them. Its image is also the one that the build
// names, so a pod that does not know the label sees a build that waits for that one alone.
const LabelAnyOf = "any_of"

// AnyOf returns the images with which the build may run. A build that names its version has one.
func (w *Workload) AnyOf() []AnyOf {
	var out []AnyOf
	if w.Type == TypeIOSBuild && json.Unmarshal([]byte(w.Labels[LabelAnyOf]), &out) == nil && len(out) > 0 {
		return out
	}
	return []AnyOf{{Image: w.BuildImage()}}
}

// VersionOf is the version in the image with which a Mac got the build. It is empty when the
// build names one itself.
func (w *Workload) VersionOf(image string) string {
	for _, one := range w.AnyOf() {
		if one.Image == image {
			return one.Version
		}
	}
	return ""
}

// Host is what a customer reads for the computer that has his build.
func (w *Workload) Host() string {
	if w.onLinux() {
		return "machine"
	}
	return "Mac"
}

// iosBuildMiB is what the machine of an iPhone build has. Its order does not say it.
const iosBuildMiB = 8192

// BuildMemoryMiB is the memory of the machine for a build.
func (w *Workload) BuildMemoryMiB() int {
	switch {
	case w.AndroidBuild != nil:
		return int(w.AndroidBuild.MemoryMiB)
	case w.Program != nil:
		return int(w.Program.MemoryMiB)
	}
	return iosBuildMiB
}

// NeedsTrustedMac: only a Mac that an administrator marked may get the build.
func (w *Workload) NeedsTrustedMac() bool {
	if w.onLinux() {
		anyOwner := w.AndroidBuild != nil && w.AndroidBuild.AnyOwner || w.Program != nil && !w.Program.Checked
		return !anyOwner
	}
	return w.Labels["needs_trusted_mac"] == "true"
}

// NeedsVM: it never runs outside a VM. For an iPhone build that is so when it brings a
// signing certificate, for the others always.
func (w *Workload) NeedsVM() bool {
	return w.onLinux() || w.Labels["needs_vm"] == "true"
}

// Demo: it is the machine of a demo in the browser (ADR 0006), see dispatcher.DemosWait.
func (w *Workload) Demo() bool {
	if w.onLinux() {
		return w.AndroidBuild != nil && w.AndroidBuild.Demo
	}
	return w.Labels["demo"] == "true"
}

// HasSecrets: what its Mac says in its own words may hold one of them. An order in fields
// does not say it, only that it has private code or secrets.
func (w *Workload) HasSecrets() bool {
	if w.Program != nil { // its arguments as well, and nobody says here whether it has some
		return true
	}
	if w.onLinux() {
		return w.NeedsTrustedMac()
	}
	return w.Labels["has_secrets"] == "true"
}

// Timeout is how long the build may take from the "running" report of its Mac to the
// final one. The Mac ends it then.
func (w *Workload) Timeout() time.Duration {
	if w.AndroidBuild != nil && w.AndroidBuild.TimeoutSecs > 0 {
		return time.Duration(w.AndroidBuild.TimeoutSecs) * time.Second
	}
	if w.Program != nil {
		return w.Program.timeout()
	}
	if s, err := strconv.Atoi(w.Labels["timeout_secs"]); !w.onLinux() && err == nil && s > 0 {
		return time.Duration(s) * time.Second
	}
	return 2 * time.Hour // the most that the build-gateway allows
}

// Mac is a provider that polls for builds.
type Mac struct {
	ProviderID string
	// Platforms are those that it takes; nil if it did not say, which is iOS alone.
	Platforms []string
	// MemoryMiB is the most memory that it can give to one more machine now; 0 if it did
	// not say. A program that takes no Android builds never does (SaysMemory is false), and
	// only an Android build needs that it does.
	MemoryMiB  int
	SaysMemory bool
	// MachinesMiB is the memory that all its machines can have together; 0 if it did not say.
	// It is for the answer to this poll, and nobody keeps it.
	MachinesMiB int
	// Protocol is what its program understands: 2 is ADR 0003, below that it knows
	// only the fields from before.
	Protocol int
	// Native: it builds without a VM.
	Native bool
	// MaxBuilds is how many builds it takes at a time; 0 if it did not say.
	MaxBuilds int
	// CannotBuild says why it can take none now. "preparing: " comes first if that passes
	// by itself.
	CannotBuild string
	// CannotFetch says why it cannot load another image than Images now.
	CannotFetch string
	// Images are those that are ready there. A program that takes no Android builds names
	// them only with CannotFetch.
	Images []string
	// CannotStart are images with which it begins no build now. The Mac names them, and
	// the dispatcher adds others.
	CannotStart []string
	LastPollAt  time.Time
	// Trusted and OwnerUserID are what providers-svc said at that poll.
	Trusted     bool
	OwnerUserID string
	// TrustUnknown: it said nothing at that poll. SaveMac then keeps the last known Trusted, OwnerUserID and Country.
	TrustUnknown bool
	// MacOS is the major version, 0 if unknown.
	MacOS uint32
	// Renews: its owner has changed what it does for others. It takes nothing more, and its
	// program starts again when nothing runs there. That may be never for a phone, so phones go.
	Renews bool
	// OffOrder counts the orders of its owner to switch off OffPlatforms, and OffDone is the last
	// one that the Mac has done, or -1 for a program that knows no such order. See Off.
	OffOrder, OffDone int64
	OffPlatforms      []string
	// Program is what it can give to one more customer's program now, as it says. Country is that of its
	// address, from providers-svc, and Address where the poll came from (server.Caller). Both are only kept of
	// a computer that takes programs.
	Program          Offer
	Country, Address string
	// Runs are the attempts that still run there, as it says; nil if it does not say. Nobody keeps them.
	Runs []string
	// NoPhones: its limit leaves it builds, and no phone that somebody opens (Demo). Nobody keeps it either: the
	// dispatcher asks each time.
	NoPhones bool
	// ProgramPollAt is when it asked for programs alone, see Part. LastPollAt is then that of its other
	// question, and in what the store returns the later one of both.
	ProgramPollAt time.Time
	// SetUpAt is when the computer was set up again, zero if it never was. SaveMac forgets what its other question
	// said before that: it was another program, and this one has to say itself what it takes. Nobody keeps it.
	SetUpAt time.Time
	// BackAt is since when it is back after it had not asked for a while, zero if it never was away.
	BackAt time.Time
}

// Part is what a question of a computer is about, and so is the answer. A computer may have two that ask: one
// for builds and phones, one for customers' programs. Neither of them knows what the other one has.
type Part string

// The parts. A computer that asks for both at once has only one that asks.
const (
	PartAll      Part = "all"
	PartBuilds   Part = "builds"
	PartPrograms Part = "programs"
)

// Part tells by its platforms what the question is about.
func (m Mac) Part() Part {
	switch {
	case !slices.Contains(m.Platforms, PlatformProgram):
		return PartBuilds
	case len(m.Platforms) == 1:
		return PartPrograms
	}
	return PartAll
}

// asked is m, of which both questions are kept, as those see it who want the computers that have asked since
// then: it takes only what it has asked for.
func (m Mac) asked(since time.Time) (Mac, bool) {
	recent := func(t time.Time) bool { return !t.IsZero() && !t.Before(since) }
	builds, programs := recent(m.LastPollAt), recent(m.ProgramPollAt)
	if !builds {
		m.Platforms = []string{}
	}
	if programs && !slices.Contains(m.Platforms, PlatformProgram) {
		if m.Platforms == nil {
			m.Platforms = []string{PlatformIOS}
		}
		m.Platforms = append(slices.Clone(m.Platforms), PlatformProgram)
	}
	if m.ProgramPollAt.After(m.LastPollAt) {
		m.LastPollAt = m.ProgramPollAt
	}
	return m, builds || programs
}

// Hears reports whether its owner can switch something off on the website.
func (m Mac) Hears() bool {
	return !m.Native && m.OffDone >= 0
}

// Off is what the owner has switched off on the website and the Mac has not yet, and 0 if there is
// nothing of the kind.
func (m Mac) Off() (order int64, platforms []string) {
	if m.OffOrder <= m.OffDone {
		return 0, nil
	}
	return m.OffOrder, m.OffPlatforms
}

// switchOff notes one more order. A Mac may have done more of them than a database that was set
// back knows about.
func (m *Mac) switchOff(platforms []string) {
	_, open := m.Off()
	all := append(slices.Clone(open), platforms...)
	slices.Sort(all)
	m.OffOrder, m.OffPlatforms = max(m.OffOrder, m.OffDone)+1, slices.Compact(all)
}

// Takes reports whether the provider takes builds for a platform.
func (m Mac) Takes(platform string) bool {
	if m.Renews {
		return false
	}
	if m.Platforms == nil {
		return platform == PlatformIOS
	}
	return slices.Contains(m.Platforms, platform)
}

type BandwidthSpec struct {
	TargetURL        string
	Method           string
	SessionID        string
	PreferredRegion  string
	Category         string
	MaxSpendCurrency string
	MaxSpendMicros   int64
}

type DockerSpec struct {
	Image           string
	Command         []string
	Env             map[string]string
	Timeout         time.Duration
	MinCPUCores     uint32
	MinMemoryMiB    uint64
	MinGPUMemoryMiB uint64
}

type GPUSpec struct {
	Image          string
	Command        []string
	Env            map[string]string
	Timeout        time.Duration
	MinVRAMMiB     uint64
	AllowedVendors []string
}

type IOSBuildSpec struct {
	SourceTarballS3Key string
	TartImage          string
	BuildCommands      []string
	ArtifactBucket     string
	ArtifactPrefix     string

	// git-based dispatch (preferred; drives the daemon Tart driver). A
	// submission sets EITHER RepoURL or SourceTarballS3Key.
	RepoURL           string
	GitRef            string
	BuildCommand      string
	UploadURL         string
	ArtifactGuestPath string
	CPU               uint32
	MemoryMiB         uint32
	BootTimeoutSecs   uint32
}

// AndroidBuildSpec is AndroidBuildRequest of the proto. The store keeps no secret: they come
// from build-gateway when a Mac gets the build.
type AndroidBuildSpec struct {
	// Upload: the customer sent the source to build-gateway. Else it is cloned from RepoURL.
	Upload       bool
	RepoURL      string
	GitRef       string
	BuildCommand string
	Image        string
	CPU          uint32
	MemoryMiB    uint32
	TimeoutSecs  uint32
	// AnyOwner: public code without secrets, so also for a Mac that is not trusted.
	AnyOwner bool
	Demo     bool
}

// ProgramSpec is ProgramRequest of the proto: one run of a customer's program. Its arguments and the
// values of its settings are not known here, they come from build-gateway at the hand-over.
type ProgramSpec struct {
	ProgramID    string
	Copy, Copies uint32
	// Image has its digest.
	Image string
	// Processor is amd64 or arm64; empty: its image has both.
	Processor string
	CPUs      uint32
	MemoryMiB uint32
	// CardMemoryMiB is 0 for a program without a graphics card.
	CardMemoryMiB uint32
	// EndsAfterSecs is 0 for one that stays until its customer stops it.
	EndsAfterSecs uint32
	Port          uint32
	Ready         string
	// Internet and Checked: only at an owner who allows it, only on a computer that ioGrid has checked.
	Internet, Checked bool
	Country           string
	EnvNames          []string
	ImageMiB          uint32
}

// forget: what the customer has said of a program goes with its end, for nothing here is ever deleted. Its sizes and
// times stay. Both stores do it at every change of an attempt, and no program ends without one.
func (w *Workload) forget(a *Assignment) {
	if w.Program == nil || !w.Status.Terminal() {
		return
	}
	p := *w.Program
	p.Image, p.Ready, p.EnvNames = "", "", nil
	w.Program = &p
	if a != nil {
		a.Image = ""
	}
}

// programStays is the time limit of a program without one, two years, as for phones.
const programStays = 2 * 365 * 24 * time.Hour

// programBegins is how long a program that ends may take before it is ready: its time counts from there.
const programBegins = 30 * time.Minute

func (p *ProgramSpec) timeout() time.Duration {
	if p.EndsAfterSecs == 0 {
		return programStays
	}
	return p.Ends() + programBegins
}

// Ends is how long it may run once it is ready, and 0 for one that stays.
func (p *ProgramSpec) Ends() time.Duration { return time.Duration(p.EndsAfterSecs) * time.Second }

type Result struct {
	TerminalStatus string // succeeded|failed|timed_out|cancelled
	ExitCode       int32
	LogsS3Key      string
	BytesIn        uint64
	BytesOut       uint64
	ArtifactS3Keys []string
	Currency       string
	CostMicros     int64
	CompletedAt    time.Time
	// Note is the human-readable reason behind TerminalStatus.
	Note string
	// Abandoned marks an outcome no provider reported: the coordinator gave
	// the workload up (#843). The build-gateway never pays for one.
	Abandoned bool
	// Failure and Measured are what a Mac says with its final report on an iOS build: one
	// word for who failed, and JSON about what it has built with. The build-gateway reads
	// and checks them. Text, because a JSONB column takes no JSON with \u0000 in it.
	Failure  string `json:",omitempty"`
	Measured string `json:",omitempty"`
	// Retry: a program that was not ready yet, and the fault was at the computer. Another one may do it.
	Retry bool `json:",omitempty"`
	// HandedBack: the computer has ended a program that had not run there for long yet, whatever it says for a reason. It
	// gets the same program again only after a while.
	HandedBack bool `json:",omitempty"`
}

// Assignment is one dispatch attempt against a specific provider.
type Assignment struct {
	ID              string
	WorkloadID      string
	ProviderID      string
	CreatedAt       time.Time
	Deadline        time.Time
	Accepted        bool
	LatestStatus    Status
	RejectionReason string
	// DeliveredAt is when the provider's poll first returned this attempt.
	// Zero means no daemon has ever seen it, which is the only state in which
	// the build may be handed to another provider (#843).
	DeliveredAt time.Time
	// LastSeenAt is the provider's last sign of life (poll or status report)
	// while this attempt was live. Zero in one that was taken back because nothing was
	// ever heard of it.
	LastSeenAt time.Time
	// Image is the one with which the Mac runs the build. Empty: the one that the build
	// names. LastBuildAttempts always fills it in.
	Image string
	// Stage is how far a program is there.
	Stage string
}

// BuildAttempt is an attempt at a build.
type BuildAttempt struct {
	*Assignment
	// Started: the build has a start now. Only its newest attempt can have made it.
	Started bool
}

// Began reports whether the provider said that the build runs, or that it succeeded.
func (a BuildAttempt) Began() bool {
	return a.LatestStatus == StatusSucceeded ||
		a.Accepted && (a.Started || a.LatestStatus == StatusRejected) // the latter came back
}

// Event captures every workload-status transition; tail of the list is
// the canonical timeline for StreamWorkloadEvents.
type Event struct {
	WorkloadID string
	NewStatus  string
	OccurredAt time.Time
	Note       string
}

// ListOptions parameterises ListWorkloads.
type ListOptions struct {
	WorkspaceID string
	Type        string
	Status      Status
	From        time.Time
	To          time.Time
	PageSize    int
	PageToken   string
}

// Store is the workloads-svc persistence interface.
type Store interface {
	ProgramStore

	CreateWorkload(ctx context.Context, w *Workload) error
	GetWorkload(ctx context.Context, id string) (*Workload, error)
	ListWorkloads(ctx context.Context, opts ListOptions) ([]*Workload, string, error)
	UpdateWorkloadStatus(ctx context.Context, id string, s Status, note string) error
	SetWorkloadResult(ctx context.Context, id string, r *Result) error
	CancelWorkload(ctx context.Context, id, reason string) error

	CreateAssignment(ctx context.Context, a *Assignment) error
	GetAssignment(ctx context.Context, id string) (*Assignment, error)
	UpdateAssignment(ctx context.Context, a *Assignment) error
	AssignmentsForWorkload(ctx context.Context, workloadID string) ([]*Assignment, error)
	// DeliverAssignments returns the live build attempts of a provider, oldest
	// first, those that its question is about. That is for its poll (#705): each of
	// them counts as delivered from then on, and the poll as a sign of life (#843).
	//
	// runs are those that still run there, as the provider says. One that has begun and is not among them
	// has no sign of life by this: it is over, and its report is on its way. nil: the provider does not say.
	DeliverAssignments(ctx context.Context, providerID string, part Part, runs []string) ([]*Assignment, error)
	// LastBuildAttempts returns up to n attempts of a provider at builds, the
	// newest first. A customer's program is none here.
	LastBuildAttempts(ctx context.Context, providerID string, n int) ([]BuildAttempt, error)
	// ClaimBuild writes a, the attempt with which a provider gets the queued build
	// a.WorkloadID. It returns ErrInvalidState, and changes nothing, if the build is
	// not in the queue any more or the provider has max live builds already, its
	// programs not counted. Any number of replicas may try at the same time.
	ClaimBuild(ctx context.Context, a *Assignment, max int) error
	// KindsOfBuilds returns a build for each different demand among those that were
	// submitted since then: only its type, its image and LabelAnyOf. No customers' programs.
	KindsOfBuilds(ctx context.Context, since time.Time) ([]*Workload, error)
	// SaveMac records a poll and fills in what the poll does not say: MacOS, OffOrder and
	// OffPlatforms. OffDone never goes back: a Mac whose settings are new has done them all.
	// A question about one Part changes nothing of the other one, see Mac.SetUpAt for the one case.
	SaveMac(ctx context.Context, m *Mac) error
	// Mac returns what a provider said in its last poll, or ErrNotFound.
	Mac(ctx context.Context, providerID string) (Mac, error)
	// ForgetPlace is for a computer that its owner has taken out: the address of its home, the country and
	// the hours in which it was there go. It can be repeated.
	ForgetPlace(ctx context.Context, providerID string) error
	// SwitchOff notes that its owner wants these platforms switched off, see Mac.Off. It returns
	// ErrNotFound for a Mac that he does not have, and ErrInvalidState for one that does not hear
	// it, see Mac.Hears.
	SwitchOff(ctx context.Context, providerID, ownerUserID string, platforms []string) error
	// SetMacOS records the macOS version of a provider.
	SetMacOS(ctx context.Context, providerID string, version uint32) error
	// Macs returns the providers that have polled since then.
	Macs(ctx context.Context, since time.Time) ([]Mac, error)
	// UpdateAttempt runs fn on a workload and one of its attempts while both
	// are locked against every other writer, and persists the result
	// atomically. attemptID "" selects the newest attempt (nil if there is
	// none). fn may change w's Status, StartedAt, FinishedAt, Result, GivenBack,
	// NotBegun and GivenBackAt, and returns the attempt to write: the one it got, a new
	// one, or nil for none.
	// When fn returns an error nothing is written. fn must not call the store.
	UpdateAttempt(ctx context.Context, workloadID, attemptID string,
		fn func(w *Workload, a *Assignment) (*Assignment, error)) error
	// ListLiveBuilds returns every build that is not terminal, in the order
	// of the queue: what the dispatcher has to look after (#843).
	ListLiveBuilds(ctx context.Context) ([]*Workload, error)
	// Watch is for the question of a Mac that waits: the channel says that a build has come into the
	// queue, or that something has changed about a build of this Mac, whichever pod has done it. It
	// says no more than that somebody has to look again. The second value ends it.
	Watch(providerID string) (<-chan struct{}, func())
	// Listen hears what the other pods say for Watch, until ctx ends.
	Listen(ctx context.Context, log *slog.Logger)

	AppendEvent(ctx context.Context, e Event) error
	SubscribeWorkloadEvents(workloadID string) (<-chan Event, func())
}

// --- in-memory implementation -----------------------------------------------

type memStore struct {
	mu          sync.RWMutex
	workloads   map[string]*Workload
	assignments map[string]*Assignment
	macs        map[string]Mac
	hours       map[string]map[time.Time]bool // of the computers for programs
	events      []Event
	watchers    watchers

	subsMu sync.Mutex
	subs   map[string][]chan Event
}

func NewInMemory() Store {
	return &memStore{
		workloads:   make(map[string]*Workload),
		assignments: make(map[string]*Assignment),
		macs:        make(map[string]Mac),
		hours:       make(map[string]map[time.Time]bool),
		subs:        make(map[string][]chan Event),
	}
}

func (m *memStore) CreateWorkload(_ context.Context, w *Workload) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if w.ID == "" {
		w.ID = uuid.NewString()
	}
	if w.SubmittedAt.IsZero() {
		w.SubmittedAt = time.Now().UTC()
	}
	if w.Status == "" {
		w.Status = StatusQueued
	}
	if _, exists := m.workloads[w.ID]; exists {
		return nil // same as Postgres' ON CONFLICT DO NOTHING
	}
	cp := *w
	m.workloads[w.ID] = &cp
	m.tell(concerned(w, nil))
	return nil
}

func (m *memStore) GetWorkload(_ context.Context, id string) (*Workload, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	w, ok := m.workloads[id]
	if !ok {
		return nil, ErrNotFound
	}
	cp := *w
	return &cp, nil
}

func (m *memStore) ListWorkloads(_ context.Context, opts ListOptions) ([]*Workload, string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]*Workload, 0, len(m.workloads))
	for _, w := range m.workloads {
		if opts.WorkspaceID != "" && w.WorkspaceID != opts.WorkspaceID {
			continue
		}
		if opts.Type != "" && w.Type != opts.Type {
			continue
		}
		if opts.Status != "" && w.Status != opts.Status {
			continue
		}
		if !opts.From.IsZero() && w.SubmittedAt.Before(opts.From) {
			continue
		}
		if !opts.To.IsZero() && !w.SubmittedAt.Before(opts.To) {
			continue
		}
		cp := *w
		out = append(out, &cp)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].SubmittedAt.Before(out[j].SubmittedAt) })

	size := opts.PageSize
	if size <= 0 || size > 200 {
		size = 50
	}
	start := 0
	if opts.PageToken != "" {
		for i, w := range out {
			if w.ID > opts.PageToken {
				start = i
				break
			}
		}
	}
	end := start + size
	next := ""
	if end < len(out) {
		next = out[end-1].ID
	} else {
		end = len(out)
	}
	return out[start:end], next, nil
}

func (m *memStore) UpdateWorkloadStatus(ctx context.Context, id string, s Status, note string) error {
	m.mu.Lock()
	w, ok := m.workloads[id]
	if !ok {
		m.mu.Unlock()
		return ErrNotFound
	}
	w.Status = s
	switch s {
	case StatusRunning:
		if w.StartedAt.IsZero() {
			w.StartedAt = time.Now().UTC()
		}
	case StatusSucceeded, StatusFailed, StatusTimedOut, StatusCancelled, StatusRejected:
		if w.FinishedAt.IsZero() {
			w.FinishedAt = time.Now().UTC()
		}
	}
	m.mu.Unlock()
	return m.AppendEvent(ctx, Event{WorkloadID: id, NewStatus: string(s), Note: note})
}

func (m *memStore) SetWorkloadResult(_ context.Context, id string, r *Result) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	w, ok := m.workloads[id]
	if !ok {
		return ErrNotFound
	}
	w.Result = r
	if r != nil && r.CompletedAt.IsZero() {
		r.CompletedAt = time.Now().UTC()
	}
	return nil
}

func (m *memStore) CancelWorkload(ctx context.Context, id, reason string) error {
	return cancelWorkload(ctx, m, id, reason)
}

// cancelWorkload is CancelWorkload for both stores. The workload and its live
// attempt end together: a cancelled build is no longer handed to a polling
// daemon, and a late report on it is refused. A build that ran ends at the last
// sign of life of its Mac: until then the customer pays.
func cancelWorkload(ctx context.Context, s Store, id, reason string) error {
	err := s.UpdateAttempt(ctx, id, "", func(w *Workload, a *Assignment) (*Assignment, error) {
		if w.Status == StatusCancelled {
			return nil, nil
		}
		if w.Status.Terminal() {
			return nil, ErrInvalidState
		}
		now := time.Now().UTC()
		w.Status = StatusCancelled
		w.FinishedAt = now
		w.Result = &Result{TerminalStatus: string(StatusCancelled), ExitCode: -1, Note: reason, CompletedAt: now}
		if a == nil || a.LatestStatus.Terminal() {
			return nil, nil
		}
		if w.IsBuild() && !w.StartedAt.IsZero() && a.LastSeenAt.Before(now) {
			w.FinishedAt = a.LastSeenAt
			if w.FinishedAt.Before(w.StartedAt) {
				w.FinishedAt = w.StartedAt
			}
		}
		a.LatestStatus = StatusCancelled
		a.RejectionReason = reason
		return a, nil
	})
	if err != nil {
		return err
	}
	return s.AppendEvent(ctx, Event{WorkloadID: id, NewStatus: string(StatusCancelled), Note: reason})
}

func (m *memStore) CreateAssignment(_ context.Context, a *Assignment) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if a.ID == "" {
		a.ID = uuid.NewString()
	}
	if a.CreatedAt.IsZero() {
		a.CreatedAt = time.Now().UTC()
	}
	cp := *a
	m.assignments[a.ID] = &cp
	return nil
}

func (m *memStore) GetAssignment(_ context.Context, id string) (*Assignment, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	a, ok := m.assignments[id]
	if !ok {
		return nil, ErrNotFound
	}
	cp := *a
	return &cp, nil
}

func (m *memStore) UpdateAssignment(_ context.Context, a *Assignment) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.assignments[a.ID]; !ok {
		return ErrNotFound
	}
	cp := *a
	m.assignments[a.ID] = &cp
	return nil
}

func (m *memStore) AssignmentsForWorkload(_ context.Context, workloadID string) ([]*Assignment, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := []*Assignment{}
	for _, a := range m.assignments {
		if a.WorkloadID == workloadID {
			cp := *a
			out = append(out, &cp)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out, nil
}

func (m *memStore) DeliverAssignments(_ context.Context, providerID string, part Part, runs []string) ([]*Assignment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now().UTC()
	out := []*Assignment{}
	for _, a := range m.liveOf(providerID, part) {
		if runs == nil || a.LatestStatus == StatusDispatched || slices.Contains(runs, a.ID) {
			a.LastSeenAt = now
		}
		if a.DeliveredAt.IsZero() {
			a.DeliveredAt = now
		}
		cp := *a
		out = append(out, &cp)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out, nil
}

// liveOf returns the live build attempts of a provider. The caller has the lock.
func (m *memStore) liveOf(providerID string, part Part) []*Assignment {
	var out []*Assignment
	for _, a := range m.assignments {
		w := m.workloads[a.WorkloadID]
		if a.ProviderID == providerID && !a.LatestStatus.Terminal() && w != nil &&
			w.IsBuild() && (part == PartAll || (part == PartPrograms) == (w.Type == TypeProgram)) &&
			(w.Status == StatusDispatched || w.Status == StatusRunning) {
			out = append(out, a)
		}
	}
	return out
}

func (m *memStore) LastBuildAttempts(_ context.Context, providerID string, n int) ([]BuildAttempt, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := []BuildAttempt{}
	for _, a := range m.assignments {
		if w := m.workloads[a.WorkloadID]; a.ProviderID == providerID && w != nil && w.IsBuild() && w.Type != TypeProgram {
			cp := *a
			cp.Image = cmp.Or(cp.Image, w.BuildImage())
			out = append(out, BuildAttempt{Assignment: &cp, Started: !w.StartedAt.IsZero()})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out[:min(n, len(out))], nil
}

func (m *memStore) ClaimBuild(_ context.Context, a *Assignment, max int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	w := m.workloads[a.WorkloadID]
	if w == nil || !w.IsBuild() || w.Status != StatusQueued || len(m.liveOf(a.ProviderID, PartBuilds)) >= max {
		return ErrInvalidState
	}
	for _, old := range m.assignments {
		if old.WorkloadID != w.ID {
			continue
		}
		if old.LatestStatus != StatusRejected || !old.DeliveredAt.IsZero() {
			return ErrInvalidState
		}
		if !a.CreatedAt.After(old.CreatedAt) {
			a.CreatedAt = old.CreatedAt.Add(time.Millisecond)
		}
	}
	w.Status = a.LatestStatus
	cp := *a
	m.assignments[a.ID] = &cp
	return nil
}

func (m *memStore) KindsOfBuilds(_ context.Context, since time.Time) ([]*Workload, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	seen, out := map[[3]string]bool{}, []*Workload{}
	for _, w := range m.workloads {
		if !w.IsBuild() || w.Type == TypeProgram {
			continue
		}
		if kind := [3]string{w.Type, w.BuildImage(), w.Labels[LabelAnyOf]}; !w.SubmittedAt.Before(since) && !seen[kind] {
			seen[kind] = true
			out = append(out, kindOf(kind[0], kind[1], kind[2]))
		}
	}
	return out, nil
}

func kindOf(typ, image, anyOf string) *Workload {
	w := &Workload{Type: typ, Labels: map[string]string{LabelAnyOf: anyOf}}
	if typ == TypeAndroidBuild {
		w.AndroidBuild = &AndroidBuildSpec{Image: image, AnyOwner: true}
	} else {
		w.IOSBuild = &IOSBuildSpec{TartImage: image}
	}
	return w
}

func (m *memStore) SaveMac(_ context.Context, mac *Mac) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	known := m.macs[mac.ProviderID]
	mac.MacOS, mac.OffOrder, mac.OffPlatforms = known.MacOS, known.OffOrder, known.OffPlatforms
	if !known.LastPollAt.IsZero() {
		mac.OffDone = max(mac.OffDone, known.OffDone)
	}
	for _, at := range []*time.Time{&known.LastPollAt, &known.ProgramPollAt} {
		if at.Before(mac.SetUpAt) {
			*at = time.Time{}
		}
	}
	next := *mac
	switch mac.Part() {
	case PartPrograms:
		next = known
		next.ProviderID, next.Protocol, next.Trusted, next.OwnerUserID = mac.ProviderID, mac.Protocol, mac.Trusted, mac.OwnerUserID
		next.BackAt = mac.BackAt
		next.Program, next.Country, next.Address, next.ProgramPollAt = mac.Program, mac.Country, mac.Address, mac.LastPollAt
		if known.LastPollAt.IsZero() {
			next.Platforms, next.OffDone = []string{}, -1
		}
	case PartBuilds:
		next.Program, next.Country, next.Address, next.ProgramPollAt = known.Program, known.Country, known.Address, known.ProgramPollAt
	case PartAll:
		next.ProgramPollAt = mac.LastPollAt
	}
	if mac.TrustUnknown {
		next.Trusted, next.OwnerUserID, next.Country = known.Trusted, known.OwnerUserID, known.Country
	}
	next.TrustUnknown, next.SetUpAt = false, time.Time{}
	m.macs[mac.ProviderID] = next
	m.saveHour(mac)
	return nil
}

func (m *memStore) Mac(_ context.Context, providerID string) (Mac, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	mac, ok := m.macs[providerID].asked(time.Time{})
	if !ok {
		return Mac{}, ErrNotFound
	}
	return mac, nil
}

func (m *memStore) SwitchOff(_ context.Context, providerID, ownerUserID string, platforms []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	mac, ok := m.macs[providerID]
	switch {
	case !ok || mac.OwnerUserID != ownerUserID || mac.LastPollAt.IsZero() && mac.ProgramPollAt.IsZero():
		return ErrNotFound
	case !mac.Hears():
		return ErrInvalidState
	}
	mac.switchOff(platforms)
	m.macs[providerID] = mac
	m.tell([]string{providerID})
	return nil
}

func (m *memStore) SetMacOS(_ context.Context, providerID string, version uint32) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	mac := m.macs[providerID]
	mac.ProviderID, mac.MacOS = providerID, version
	m.macs[providerID] = mac
	return nil
}

func (m *memStore) Macs(_ context.Context, since time.Time) ([]Mac, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []Mac
	for _, mac := range m.macs {
		if mac, ok := mac.asked(since); ok {
			out = append(out, mac)
		}
	}
	return out, nil
}

func (m *memStore) UpdateAttempt(_ context.Context, workloadID, attemptID string,
	fn func(w *Workload, a *Assignment) (*Assignment, error)) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	w, ok := m.workloads[workloadID]
	if !ok {
		return ErrNotFound
	}
	var cur *Assignment
	for _, a := range m.assignments {
		if a.WorkloadID != workloadID || (attemptID != "" && a.ID != attemptID) {
			continue
		}
		if cur == nil || a.CreatedAt.After(cur.CreatedAt) {
			cp := *a
			cur = &cp
		}
	}
	if cur == nil && attemptID != "" {
		return ErrNotFound
	}
	wc := *w
	next, err := fn(&wc, cur)
	if err != nil {
		return err
	}
	wc.forget(next)
	m.workloads[workloadID] = &wc
	if next != nil {
		cp := *next
		m.assignments[next.ID] = &cp
	}
	m.tell(concerned(&wc, next))
	return nil
}

func (m *memStore) ListLiveBuilds(_ context.Context) ([]*Workload, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := []*Workload{}
	for _, w := range m.workloads {
		if w.IsBuild() && !w.Status.Terminal() {
			cp := *w
			out = append(out, &cp)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].SubmittedAt.Equal(out[j].SubmittedAt) {
			return out[i].ID < out[j].ID
		}
		return out[i].SubmittedAt.Before(out[j].SubmittedAt)
	})
	return out, nil
}

func (m *memStore) AppendEvent(_ context.Context, e Event) error {
	if e.OccurredAt.IsZero() {
		e.OccurredAt = time.Now().UTC()
	}
	m.mu.Lock()
	m.events = append(m.events, e)
	m.mu.Unlock()

	m.subsMu.Lock()
	subs := append([]chan Event(nil), m.subs[e.WorkloadID]...)
	m.subsMu.Unlock()
	for _, ch := range subs {
		select {
		case ch <- e:
		default:
		}
	}
	return nil
}

func (m *memStore) SubscribeWorkloadEvents(workloadID string) (<-chan Event, func()) {
	ch := make(chan Event, 32)
	m.subsMu.Lock()
	m.subs[workloadID] = append(m.subs[workloadID], ch)
	m.subsMu.Unlock()
	cancel := func() {
		m.subsMu.Lock()
		defer m.subsMu.Unlock()
		remaining := m.subs[workloadID][:0]
		for _, c := range m.subs[workloadID] {
			if c != ch {
				remaining = append(remaining, c)
			}
		}
		m.subs[workloadID] = remaining
		close(ch)
	}
	return ch, cancel
}
