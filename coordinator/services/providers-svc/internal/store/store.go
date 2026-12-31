// Package store is the providers-svc persistence layer. The default
// implementation is in-memory and is what the test suite and the local
// development binary use. A pgx-backed implementation lives in store_pg.go
// behind the `postgres` build tag — see internal/db/migrations for the
// schema it expects.
//
// All public types here are server-side projections (NOT the wire protos).
// Handlers translate between proto messages and these structs to keep the
// store DB-agnostic and easy to unit-test.
package store

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/shared/providerauth"
)

// Errors returned by the store. Handlers map these to Connect codes.
var (
	ErrNotFound      = errors.New("store: not found")
	ErrTokenInvalid  = errors.New("store: pairing token invalid or already consumed")
	ErrAlreadyExists = errors.New("store: already exists")
	ErrBlocked       = errors.New("store: this machine was suspended or deactivated")
)

// Platform mirrors providers/v1.Platform for storage purposes.
type Platform string

const (
	PlatformUnspecified Platform = ""
	PlatformMacOS       Platform = "macos"
	PlatformLinux       Platform = "linux"
	PlatformWindows     Platform = "windows"
)

// Status mirrors providers/v1.ProviderStatus.
type Status string

const (
	StatusActive       Status = "active"
	StatusOffline      Status = "offline"
	StatusSuspended    Status = "suspended"
	StatusDeactivated  Status = "deactivated"
	StatusUnspecified  Status = ""
)

// HostInfo is the persisted projection of providers/v1.HostInfo.
type HostInfo struct {
	Platform        Platform
	Architecture    string
	OSVersion       string
	DaemonVersion   string
	TotalMemoryMiB  uint64
	CPUModel        string
	CPULogicalCores uint32
	GPUModels       []string
	DockerAvailable bool
	TartAvailable   bool
	// Cards are the graphics cards on which a customer's program can run, with their sentence
	// for the owner where one cannot.
	Cards []Card
	// Model is what Apple calls a Mac ("Mac16,10"), or "laptop", "desktop" or "server". Empty:
	// not known.
	Model string
}

// Card is one graphics card, as its own driver names it (providers/v1.Card).
type Card struct {
	Name      string `json:"name"`
	MemoryMiB uint64 `json:"memory_mib"`
	Driver    string `json:"driver"`
	// Cannot is why no program gets it, one sentence for the owner. Empty: programs can.
	Cannot string `json:"cannot"`
}

// NetworkInfo is the persisted projection of providers/v1.NetworkInfo.
type NetworkInfo struct {
	PublicIP       string
	ASN            uint32
	ISP            string
	ThroughputMbps uint32
	LatencyMs      uint32
	RegionSlug     string
	RegionName     string
	CountryCode    string
}

// Capability is the persisted projection of providers/v1.CapabilityInventory.
type Capability struct {
	SupportedTypes  []string // e.g. "bandwidth", "docker", "gpu", "ios_build", "android_build"
	GPUEnabled      bool
	IOSBuildEnabled bool
	// HostMacosVersion is the provider's host macOS MAJOR version (14 =
	// Sonoma, 15 = Sequoia); 0 = unknown / not macOS. Reported by the
	// daemon's startup capability refresh (#746) so the admin/provider
	// dashboard can show which Xcode a Mac can run and scheduling can
	// route iOS-build jobs by it (#737).
	HostMacosVersion uint32
	// AndroidBuildEnabled is the owner's own yes to builds of Android apps.
	AndroidBuildEnabled bool
	// ProgramEnabled: the computer has a safe place for customers' programs, and its owner lets
	// it work for others. A yes to builds is none to these.
	ProgramEnabled bool
	// InternetEnabled is his separate yes: these programs may use his line.
	InternetEnabled bool
}

// Provider is the persisted projection used by the registration RPCs.
type Provider struct {
	ID            string
	OwnerUserID   string
	DisplayName   string
	Status        Status
	HostInfo      HostInfo
	NetworkInfo   NetworkInfo
	Capabilities  Capability
	RegisteredAt  time.Time
	LastSeenAt    time.Time
	PublicKey     []byte // DER-encoded SubjectPublicKeyInfo, captured at pairing time
	// IsPrimary marks the owner's elected default daemon for /provide/*
	// surfaces. At-most-one TRUE per owner_user_id (enforced by a partial
	// unique index in migration 0002). On PairDaemon: the first row for
	// an owner is promoted to primary; subsequent pairings stay false
	// until the owner promotes them via SetPrimaryProvider. See #325.
	IsPrimary bool
	// BuildTrust is changed by SetBuildTrust only, Check by AskForCheck and SetBuildTrust, and
	// RemovedAt by RemoveProvider and Pair. RemoveProvider ends the first two.
	BuildTrust BuildTrust
	Check      BuildCheck
	RemovedAt  time.Time
	// PausedAt is changed by SetPaused, and a removal ends it. See Paused.
	PausedAt time.Time
	// SaysPaused is changed by UpdateLastSeen only: its program has said that it is paused.
	SaysPaused bool
	// HeldAt is changed by Hold only. See Held.
	HeldAt time.Time
	// OnlyKinds is changed by Pair and SameComputer alone, and never becomes wider. See cut.
	OnlyKinds providerauth.Limit

	// Hardware is what the program sends with a pairing. Pair alone reads it, and nobody gets it back: the store
	// keeps mark, which no other package sees. Both are in same_computer.go.
	Hardware HardwareMark
	mark     []byte
	// sameAs is the id of the machine of which its owner is asked whether this one is it, see SameAs.
	sameAs string
	// SetUpAt is when it got its key by being set up again; zero: it still has its first one. Pair alone changes it.
	SetUpAt time.Time
	// before are the programs that had this entry earlier, the oldest first. twoComputers and oldKeySeenAt: see
	// OldKeySeen.
	before       []programBefore
	twoComputers bool
	oldKeySeenAt time.Time
}

// SchedulingConfig is the persisted desired-state for a single provider.
type SchedulingConfig struct {
	ProviderID         string
	BandwidthCapGB     uint32
	CPUCapPct          uint32
	MemoryCapPct       uint32
	GPUCapWhenIdlePct  uint32
	GPUCapWhenActivePct uint32
	CalendarWindows    []CalendarWindow
	IdleEnabled        bool
	IdleThresholdSecs  uint32
	AllowedCategories  []string
	DisallowedCategories []string
	DestinationBlocklist []string
	PerCustomerMinutesCap uint32
	UpdatedAt          time.Time
	UpdatedByUserID    string
}

// CalendarWindow is the persisted form of providers/v1.CalendarWindow.
type CalendarWindow struct {
	DaysOfWeek []uint32
	StartLocal string // HH:MM
	EndLocal   string // HH:MM
	Timezone   string // IANA
}

// PairingToken is a one-time secret that adds one machine to its owner's
// account. The store keeps only its hash, see PairingID, so what it holds does
// not pair a machine.
type PairingToken struct {
	OwnerUserID string
	IssuedAt    time.Time
	ExpiresAt   time.Time
	ConsumedAt  *time.Time
	ConsumedBy  string // the provider that used it, empty until then
	// OnlyKinds is the limit for the machine that pairs with it.
	OnlyKinds providerauth.Limit
}

// AuditEvent is the persisted projection used by the transparency feed.
type AuditEvent struct {
	ID                  string
	ProviderID          string
	Kind                string // matches providers/v1.EventKind enum slug
	OccurredAt          time.Time
	WorkloadType        string
	Category            string
	CustomerDisplayName string
	DestinationSummary  string
	Bytes               uint64
	Metadata            map[string]string
}

// EarningsEntry is a single credit against a provider, summed in
// GetEarningsSummary. Workload-type breakdown is computed by bucketing on
// WorkloadType.
type EarningsEntry struct {
	ProviderID   string
	WorkloadType string
	OccurredAt   time.Time
	Currency     string
	Micros       int64
}

// Store is the providers-svc persistence interface. The in-memory impl is
// returned by NewInMemory; tests construct one directly.
type Store interface {
	// Provider CRUD ------------------------------------------------------
	CreateProvider(ctx context.Context, p *Provider) error
	// UpdateProvider lets change alter the entry as it is now and returns what is stored. Nobody else
	// writes it meanwhile, so what change leaves alone stays as somebody else has just made it: a stop,
	// a name that was erased. change must not call the store. key is the one of the program that speaks:
	// when the machine was set up again since and has another one, nothing is written over the new
	// program. ErrNotFound then, and for an unknown id.
	UpdateProvider(ctx context.Context, id string, key []byte, change func(*Provider)) (*Provider, error)
	GetProvider(ctx context.Context, id string) (*Provider, error)
	ListProviders(ctx context.Context, opts ListOptions) (providers []*Provider, nextToken string, err error)
	DeactivateProvider(ctx context.Context, id, reason string) error
	// RemoveProvider takes a machine out of its owner's account: it cannot connect any more, and
	// ListProviders leaves it out. Pair with a new code brings it back. To remove it twice does
	// nothing. ErrNotFound: it is not his.
	RemoveProvider(ctx context.Context, ownerUserID, id string) error
	// SameComputer is his yes to the question of Program.SameAs: id is the machine old, set up again. old is removed
	// as with RemoveProvider, so what it has earned stays his, and id gets its name, and is the first one if old was.
	// To say it twice does nothing. ErrNotFound: nobody asks him that; ErrAnotherComputer: old has been heard since.
	SameComputer(ctx context.Context, ownerUserID, id, old string) error
	// OtherComputer is his no: they are two, and he is not asked again.
	OtherComputer(ctx context.Context, ownerUserID, id string) error
	// AskForCheck stores the question of the owner by whether ioGrid checks his Mac, with the
	// text for owners that he accepts. It changes nothing while one is open or the Mac is
	// checked. ErrNotFound: it is not his; ErrNoBuilds, ErrNotTrustable, ErrPairedAway: it cannot
	// be checked.
	AskForCheck(ctx context.Context, id, by, termsVersion string) (*Provider, error)
	// SetBuildTrust gives or takes the mark that Provider.Trusted reads, and
	// writes an audit entry with it. by is the administrator's user id. It is also the
	// answer to the question of AskForCheck. lookedAt is what a yes is about, for a machine that was set up again:
	// its SetUpAt, or the time of its owner's question since then. ErrLookAgain: it is neither of them.
	SetBuildTrust(ctx context.Context, id string, trusted bool, by, reason string, lookedAt time.Time) (*Provider, error)
	// Earns reports whether what p has earned is its owner's to have: ioGrid has not stopped it,
	// and it is trusted, or was until he removed it or paired it with another account. The last
	// word of an administrator counts, also on a machine that is gone.
	Earns(ctx context.Context, p *Provider) (bool, error)
	// UpdateLastSeen bumps providers.last_seen_at for one row. Called on
	// every heartbeat (#311) so /admin/providers can render a real
	// "last seen N seconds ago" recency signal. Returns ErrNotFound if
	// the id doesn't exist (which after pairing should not happen and is
	// surfaced as a warning by the caller). key is the one of the program that is heard: when the machine has
	// another one since, it is ErrNotFound too. saysPaused is for Provider.SaysPaused. paused, for the
	// answer: Provider.Paused or Provider.Held.
	UpdateLastSeen(ctx context.Context, id string, key []byte, at time.Time, saysPaused bool) (paused bool, err error)
	// SetPaused is for Provider.Paused. Only the owner of the machine can: for anybody else it
	// is ErrNotFound.
	SetPaused(ctx context.Context, id, owner string, on bool) error
	// Hold is for Provider.Held, with an audit entry for each word. by is the administrator's user id,
	// and the owner of this entry reads the reason. was: it was held before. ErrNotTrustable: it has no key, so it
	// cannot connect at all.
	Hold(ctx context.Context, id string, on bool, by, reason string) (was bool, err error)
	// CountOwnersAt returns how many owners have an active provider that is
	// seen under this address and was heard after since.
	CountOwnersAt(ctx context.Context, address string, since time.Time) (int, error)

	// SetPrimaryProvider atomically flips the per-owner primary flag:
	// the previous primary (if any) is cleared and providerID becomes the
	// new primary. Both rows MUST be owned by ownerUserID — mismatch
	// returns ErrNotFound (handlers translate to PermissionDenied to
	// avoid leaking provider existence to non-owners). Returns the
	// freshly-promoted Provider. See #325.
	SetPrimaryProvider(ctx context.Context, ownerUserID, providerID string) (*Provider, error)

	// SelectProviderForOwner returns the deterministic "which paired
	// daemon answers for this user" pick for /provide/* surfaces:
	//   ORDER BY is_primary DESC,
	//            last_seen_at DESC NULLS LAST,
	//            registered_at DESC
	//   LIMIT 1
	// Returns (nil, nil) when the owner has zero rows — that's the
	// "install daemon" empty-state path (#313), NOT an error. See #325
	// for why a separate method (rather than reusing ListProviders +
	// client-side sort) — the ordering is load-bearing and we want the
	// SQL planner to keep it on the server.
	SelectProviderForOwner(ctx context.Context, ownerUserID string) (*Provider, error)

	// Pairing -----------------------------------------------------------
	// label is what the machine shows of the owner's account, see newPairingToken. only are the
	// kinds of work to which it limits the machine; none: no limit.
	IssuePairingToken(ctx context.Context, ownerUserID, label string, ttl time.Duration, only ...string) (string, error)
	// Pair uses up a token and stores the machine p for the token's owner, both
	// or nothing. The public key identifies the machine: one that the owner
	// has already keeps its id and history, any other is new. The display name
	// does not, two machines may have the same host name; the second one gets
	// a number. p comes back as it was stored, with LastSeenAt = ConsumedAt.
	//
	// The answer to a pairing may get lost on its way. So the machine that used
	// the token may use it again, also when it has expired since, and gets the
	// same id again.
	//
	// ErrTokenInvalid: the token is unknown, expired, or another machine used
	// it. ErrBlocked: the machine was suspended or deactivated; the token stays
	// unused.
	//
	// A machine that its owner has removed comes back with its id and history. That needs a
	// token which it has not used before.
	//
	// The limit of the token goes to the machine and stays: a later token can only add another one
	// to it, whatever account it is for.
	// A machine that is set up again has a new key. With the mark of the hardware in p.Hardware it goes on with the
	// entry that the owner has of it where nothing speaks against that, see same_computer.go.
	Pair(ctx context.Context, token string, p *Provider) error
	// OldKeySeen keeps that a program has spoken with one of the KeysBefore of a machine: the key that ended when the
	// machine was set up again is still at work somewhere. So there are two computers, and one had the entry of the
	// other. Its owner reads that on his page, and from then on he is asked each time.
	OldKeySeen(ctx context.Context, id string) error
	// PairingOwner says to whose account Pair would add the machine with this
	// key, and changes nothing. ErrTokenInvalid as for Pair.
	PairingOwner(ctx context.Context, token string, publicKey []byte) (string, error)
	// StoppedComputer reports whether Pair would say ErrBlocked to a machine of this owner because of its hardware:
	// the key is a new one, and ioGrid has stopped an entry with this mark.
	StoppedComputer(ctx context.Context, ownerUserID string, publicKey []byte, mark HardwareMark) (bool, error)
	// GetPairing returns what became of a token, by its PairingID. Somebody
	// else's token is ErrNotFound.
	GetPairing(ctx context.Context, ownerUserID, pairingID string) (PairingToken, error)

	// Scheduling --------------------------------------------------------
	GetSchedulingConfig(ctx context.Context, providerID string) (*SchedulingConfig, error)
	UpdateSchedulingConfig(ctx context.Context, cfg *SchedulingConfig) (*SchedulingConfig, error)

	// Audit + Earnings --------------------------------------------------
	// AppendAuditEvent does nothing when an event with the ID of e is there already.
	AppendAuditEvent(ctx context.Context, e AuditEvent) error
	ListAuditEvents(ctx context.Context, providerID string, opts AuditQuery) ([]AuditEvent, string, error)
	SubscribeAuditEvents(providerID string) (<-chan AuditEvent, func())
	CreditEarnings(ctx context.Context, e EarningsEntry) error
	SumEarnings(ctx context.Context, providerID string, from, to time.Time) (total int64, byType map[string]int64, currency string, err error)

	// The versions of iogridd (docs/adr/0012) ---------------------------
	AddProgramOrder(ctx context.Context, o ProgramOrder) error
	// ProgramOrders returns every order there ever was, the newest first.
	ProgramOrders(ctx context.Context) ([]ProgramOrder, error)
	// ProgramSays keeps the last word of a machine about its program.
	ProgramSays(ctx context.Context, id string, w ProgramWord) (Program, error)
	// ProgramWanted keeps what an owner wants for his machine; nil leaves it. ErrNotFound: it is
	// not his.
	ProgramWanted(ctx context.Context, id, owner string, version *string, always *bool) error
	Program(ctx context.Context, id string) (Program, error)
	// Programs returns the machines of one owner, or of all: those that nobody has removed.
	Programs(ctx context.Context, owner string) ([]Program, error)
	// StoppedPrograms returns every entry of a machine that is Held, also a removed one.
	StoppedPrograms(ctx context.Context) ([]Program, error)

	// OwnerTerms is what a person has answered to the terms for owners. Nobody there: no answer.
	OwnerTerms(ctx context.Context, owner string) (OwnerTerms, error)
	// AnswerTerms keeps the yes or no of an owner to a version of them. Of several answers to one version the last one counts.
	AnswerTerms(ctx context.Context, owner, version string, yes bool) error

	// Our own programs for AI, natively (docs/adr/0019) -----------------
	// AISays keeps the last report of a machine for a version of iogridd.
	AISays(ctx context.Context, id string, r AIReport) error
	// AIComputers returns every report of the machines that nobody has removed, the newest of
	// each machine first.
	AIComputers(ctx context.Context) ([]AIComputer, error)
	// SetAIListeners says which models that write speech down a machine shall have, or with no id every one
	// that has no list of its own. No models: the list goes.
	SetAIListeners(ctx context.Context, id string, models []string) error
	// AIListeners returns the list for a machine. None: iogridd decides.
	AIListeners(ctx context.Context, id string) ([]string, error)
}

// ListOptions parameterises ListProviders.
type ListOptions struct {
	// Removed: also those that their owners have removed.
	Removed      bool
	OwnerUserID  string
	Status       Status
	PageSize     int
	PageToken    string
}

// AuditQuery parameterises ListAuditEvents.
type AuditQuery struct {
	From      time.Time
	To        time.Time
	Kinds     []string
	PageSize  int
	PageToken string
}

// --- in-memory implementation -----------------------------------------------

type memStore struct {
	mu        sync.RWMutex
	providers map[string]*Provider
	configs   map[string]*SchedulingConfig
	tokens    map[string]*PairingToken
	audits    []AuditEvent
	earnings  []EarningsEntry

	programOrders []ProgramOrder // the newest first
	programs      map[string]Program
	ai            []AIComputer
	listeners     map[string][]string // which models a machine shall listen with; "": all
	terms         map[string]map[string]bool // the last answer of an owner to a version of the terms
	held          map[string]hold // by the key of the machine

	subsMu sync.Mutex
	subs   map[string][]chan AuditEvent
}

// NewInMemory builds a fresh in-memory store. Safe for concurrent use.
func NewInMemory() Store {
	return &memStore{
		providers: make(map[string]*Provider),
		configs:   make(map[string]*SchedulingConfig),
		tokens:    make(map[string]*PairingToken),
		programs:  make(map[string]Program),
		held:      make(map[string]hold),
		subs:      make(map[string][]chan AuditEvent),
	}
}

func (m *memStore) CreateProvider(_ context.Context, p *Provider) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if p.ID == "" {
		p.ID = uuid.NewString()
	}
	if _, exists := m.providers[p.ID]; exists {
		return ErrAlreadyExists
	}
	if p.RegisteredAt.IsZero() {
		p.RegisteredAt = time.Now().UTC()
	}
	if p.LastSeenAt.IsZero() {
		p.LastSeenAt = p.RegisteredAt
	}
	if p.Status == StatusUnspecified {
		p.Status = StatusActive
	}
	// First daemon paired by this owner is auto-promoted to primary, so
	// single-daemon users (the overwhelming majority) never need to
	// touch the picker. Second-and-onwards default to false; the owner
	// flips them via SetPrimaryProvider. Mirrors pgStore.CreateProvider.
	if p.OwnerUserID != "" {
		hasAny := false
		for _, existing := range m.providers {
			if existing.OwnerUserID == p.OwnerUserID {
				hasAny = true
				break
			}
		}
		if !hasAny {
			p.IsPrimary = true
		}
	}
	p.cut()
	copy := *p
	m.providers[p.ID] = &copy
	return nil
}

func (m *memStore) UpdateProvider(_ context.Context, id string, key []byte, change func(*Provider)) (*Provider, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	was, ok := m.providers[id]
	if !ok {
		return nil, ErrNotFound
	}
	if !bytes.Equal(was.PublicKey, key) {
		return nil, ErrNotFound
	}
	copy := *was
	change(&copy)
	copy.BuildTrust, copy.Check, copy.RemovedAt = was.BuildTrust, was.Check, was.RemovedAt
	copy.PausedAt, copy.HeldAt, copy.SaysPaused = was.PausedAt, was.HeldAt, was.SaysPaused
	copy.OnlyKinds = was.OnlyKinds
	copy.PublicKey, copy.Hardware, copy.mark, copy.sameAs, copy.SetUpAt = was.PublicKey, "", was.mark, was.sameAs, was.SetUpAt
	copy.before, copy.twoComputers, copy.oldKeySeenAt = was.before, was.twoComputers, was.oldKeySeenAt
	copy.cut()
	m.providers[id] = &copy
	out := copy
	return &out, nil
}

// UpdateLastSeen bumps the last_seen_at timestamp on a single provider.
// Hot path: invoked on every heartbeat tick (~5s per paired daemon), so
// it intentionally does NOT take the full Provider struct or rewrite all
// columns — just the recency stamp.
func (m *memStore) UpdateLastSeen(_ context.Context, id string, key []byte, at time.Time, saysPaused bool) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.providers[id]
	if !ok || !bytes.Equal(p.PublicKey, key) {
		return false, ErrNotFound
	}
	p.LastSeenAt, p.SaysPaused = at, saysPaused
	return p.Paused() || p.Held(), nil
}

func (m *memStore) CountOwnersAt(_ context.Context, address string, since time.Time) (int, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	owners := map[string]bool{}
	for _, p := range m.providers {
		if p.NetworkInfo.PublicIP == address && p.Status == StatusActive && !p.Removed() && p.LastSeenAt.After(since) {
			owners[p.OwnerUserID] = true
		}
	}
	return len(owners), nil
}

// SetPrimaryProvider atomically swaps the per-owner primary flag. See
// the Store interface comment for the contract. In-memory: we hold the
// write lock for the duration so a concurrent CreateProvider for the
// same owner can't slip a second primary in between the clear + set.
func (m *memStore) SetPrimaryProvider(_ context.Context, ownerUserID, providerID string) (*Provider, error) {
	if ownerUserID == "" || providerID == "" {
		return nil, ErrNotFound
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	target, ok := m.providers[providerID]
	if !ok || target.OwnerUserID != ownerUserID || target.Removed() {
		// Caller doesn't own this id (or id doesn't exist). Surfacing
		// ErrNotFound rather than ErrAlreadyExists keeps the handler's
		// error mapping uniform; the handler turns this into
		// PermissionDenied so non-owners can't probe ids by error code.
		return nil, ErrNotFound
	}
	for _, existing := range m.providers {
		if existing.OwnerUserID == ownerUserID {
			existing.IsPrimary = false
		}
	}
	target.IsPrimary = true
	out := *target
	return &out, nil
}

// SelectProviderForOwner returns the primary (or best-available)
// provider for the owner. (nil, nil) when the owner has zero rows.
// Mirrors the pgStore SQL: ORDER BY is_primary DESC, last_seen_at DESC,
// registered_at DESC — deterministic and stable across restarts so the
// same daemon answers for /provide/* until the owner re-elects.
func (m *memStore) SelectProviderForOwner(_ context.Context, ownerUserID string) (*Provider, error) {
	if ownerUserID == "" {
		return nil, nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	var best *Provider
	for _, existing := range m.providers {
		if existing.OwnerUserID != ownerUserID || existing.Removed() {
			continue
		}
		if best == nil || providerBeatsForOwner(existing, best) {
			best = existing
		}
	}
	if best == nil {
		return nil, nil
	}
	out := *best
	return &out, nil
}

// providerBeatsForOwner is the ranking predicate used by
// SelectProviderForOwner. cand "beats" cur when (in order):
//   1. cand.IsPrimary && !cur.IsPrimary
//   2. cand.LastSeenAt > cur.LastSeenAt
//   3. cand.RegisteredAt > cur.RegisteredAt
// Final tiebreaker: lexical ID (stable, deterministic).
func providerBeatsForOwner(cand, cur *Provider) bool {
	if cand.IsPrimary != cur.IsPrimary {
		return cand.IsPrimary
	}
	if !cand.LastSeenAt.Equal(cur.LastSeenAt) {
		return cand.LastSeenAt.After(cur.LastSeenAt)
	}
	if !cand.RegisteredAt.Equal(cur.RegisteredAt) {
		return cand.RegisteredAt.After(cur.RegisteredAt)
	}
	return cand.ID < cur.ID
}

func (m *memStore) GetProvider(_ context.Context, id string) (*Provider, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	p, ok := m.providers[id]
	if !ok {
		return nil, ErrNotFound
	}
	copy := *p
	return &copy, nil
}

func (m *memStore) ListProviders(_ context.Context, opts ListOptions) ([]*Provider, string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	out := make([]*Provider, 0, len(m.providers))
	for _, p := range m.providers {
		if opts.OwnerUserID != "" && p.OwnerUserID != opts.OwnerUserID {
			continue
		}
		if opts.Status != StatusUnspecified && p.Status != opts.Status || p.Removed() && !opts.Removed {
			continue
		}
		c := *p
		out = append(out, &c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })

	size := opts.PageSize
	if size <= 0 || size > 200 {
		size = 50
	}
	start := 0
	if opts.PageToken != "" {
		for i, p := range out {
			if p.ID > opts.PageToken {
				start = i
				break
			}
			if i == len(out)-1 {
				start = len(out)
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

func (m *memStore) DeactivateProvider(_ context.Context, id, reason string) error {
	m.mu.Lock()
	p, ok := m.providers[id]
	if !ok {
		m.mu.Unlock()
		return ErrNotFound
	}
	p.Status = StatusDeactivated
	m.mu.Unlock()

	// Audit on deactivate (best-effort; never block on subscribers).
	_ = m.AppendAuditEvent(context.Background(), AuditEvent{
		ID:         uuid.NewString(),
		ProviderID: id,
		Kind:       "EVENT_KIND_SCHEDULER_TRANSITION",
		OccurredAt: time.Now().UTC(),
		Metadata:   map[string]string{"reason": reason, "transition": "deactivated"},
	})
	return nil
}

// newPairingToken returns a token of 122 random bits.
//
// A label comes after it, "<random>.<label in base64>". The machine reads there to whose account
// it goes. Nobody can change it: the store knows the token by the hash of all of it. So nothing
// of a person is stored for that.
func newPairingToken(label string) string {
	token := strings.ReplaceAll(uuid.NewString(), "-", "")
	if label != "" {
		token += "." + base64.RawURLEncoding.EncodeToString([]byte(label))
	}
	return token
}

// PairingID is the SHA-256 of a pairing token. The store keeps the token under
// it, and GetPairing answers to it. The token is random, so it needs no salt
// and the id does not give it away. Migration 0005 computes the same in SQL.
//
// A token with a limit has LimitedPairingID.
func PairingID(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// LimitedPairingID is the PairingID of a token with a limit. It is another one because a
// providers-svc from before there were limits would take the token, and leave the limit out for
// good. It does not find the token under this id, and refuses it.
func LimitedPairingID(token string) string { return "only:" + PairingID(token) }

// pairingIDs are those under which a token can be kept.
func pairingIDs(token string) []string { return []string{PairingID(token), LimitedPairingID(token)} }

// newPairingID is the one for a new token, whose limit is only.
func newPairingID(token string, only []string) string {
	if only != nil {
		return LimitedPairingID(token)
	}
	return PairingID(token)
}

// takes says if the machine with this key may use the token now. owned are the
// machines of the token's owner. The command that once added a machine does not bring it
// back after he has removed it.
func (pt PairingToken) takes(publicKey []byte, owned []*Provider, now time.Time) bool {
	if pt.ConsumedAt == nil {
		return now.Before(pt.ExpiresAt)
	}
	return slices.ContainsFunc(owned, func(q *Provider) bool {
		return q.ID == pt.ConsumedBy && bytes.Equal(q.PublicKey, publicKey) && !q.Removed()
	})
}

// mergePaired completes p, a machine that pairs now, from the machines that its
// owner has already. was is the one of them that it is, nil for a new one: the one with its key, or
// else the one with its hardware. The second has another key than p, and the caller then ends what
// belonged to the program from before, see setUpAgain.
func mergePaired(p *Provider, owned []*Provider, now time.Time, last lastPairing) (was *Provider, err error) {
	p.Status, p.LastSeenAt = StatusActive, now
	p.ID, p.RegisteredAt = uuid.NewString(), now
	p.IsPrimary = !slices.ContainsFunc(owned, func(q *Provider) bool { return !q.Removed() })
	p.mark, p.Hardware = p.Hardware.of(p.OwnerUserID), ""
	for _, q := range owned {
		if bytes.Equal(q.PublicKey, p.PublicKey) {
			was = q
		}
	}
	if was == nil {
		if was, err = sameComputer(p, owned, now, last); err != nil {
			return nil, err
		}
	}
	name := p.DisplayName
	if was != nil {
		if was.Stopped() {
			return was, ErrBlocked
		}
		p.ID, p.RegisteredAt, p.IsPrimary = was.ID, was.RegisteredAt, p.IsPrimary || was.IsPrimary
		p.Capabilities, p.BuildTrust, p.Check, p.PausedAt = was.Capabilities, was.BuildTrust, was.Check, was.PausedAt
		if p.HostInfo.Platform == PlatformUnspecified {
			// The pairing of the installer does not say what the machine is.
			p.HostInfo = was.HostInfo
		}
		if len(p.mark) == 0 {
			p.mark = was.mark
		}
		p.SaysPaused = was.SaysPaused // until its program speaks for itself
		p.sameAs, p.SetUpAt = was.sameAs, was.SetUpAt
		p.before, p.twoComputers, p.oldKeySeenAt = was.before, was.twoComputers, was.oldKeySeenAt
		if name == "" { // the computer does not say it, and it has one
			name = was.DisplayName
		}
	} else {
		p.sameAs = maybeSame(p, owned, now)
		besides(p, owned)
	}
	taken := make(map[string]bool, len(owned))
	for _, q := range owned {
		if q != was {
			taken[q.DisplayName] = taken[q.DisplayName] || !q.Removed()
		}
	}
	if name == "" {
		name = "provider-" + p.OwnerUserID[:min(8, len(p.OwnerUserID))]
	}
	p.DisplayName = name
	for n := 2; taken[p.DisplayName]; n++ {
		p.DisplayName = fmt.Sprintf("%s (%d)", name, n)
	}
	return was, nil
}

func (m *memStore) IssuePairingToken(_ context.Context, ownerUserID, label string, ttl time.Duration, only ...string) (string, error) {
	if ttl == 0 {
		ttl = 15 * time.Minute
	}
	tok := newPairingToken(label)
	now := time.Now().UTC()
	m.mu.Lock()
	m.tokens[newPairingID(tok, only)] = &PairingToken{
		OwnerUserID: ownerUserID,
		IssuedAt:    now,
		ExpiresAt:   now.Add(ttl),
		OnlyKinds:   only,
	}
	m.mu.Unlock()
	return tok, nil
}

func (m *memStore) Pair(ctx context.Context, token string, p *Provider) error {
	events, err := m.pair(token, p)
	for _, e := range events {
		err = errors.Join(err, m.AppendAuditEvent(ctx, e))
	}
	return err
}

func (m *memStore) pair(token string, p *Provider) (events []AuditEvent, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now().UTC()
	pt, owned, err := m.openPairing(token, p.PublicKey, now)
	if err != nil {
		return nil, err
	}
	p.OwnerUserID = pt.OwnerUserID
	was, err := mergePaired(p, owned, now, m.lastPairing)
	if err != nil {
		return nil, err
	}
	if from := heldBefore(p, was, owned); from != nil {
		events = m.holdToo(p, from)
	}
	if was != nil && !bytes.Equal(was.PublicKey, p.PublicKey) {
		events = append(events, setUpAgain(p, was, earns(was, m.wordsOf(was.ID)))...)
		m.ai = slices.DeleteFunc(m.ai, func(c AIComputer) bool { return c.ProviderID == p.ID })
		m.programs[p.ID] = Program{Always: m.programs[p.ID].Always}
	}
	p.HeldAt = m.held[string(p.PublicKey)].at
	m.limitPaired(p, pt.OnlyKinds.And(limitBefore(p, was, owned)))
	stored := *p
	m.providers[p.ID] = &stored
	pt.ConsumedAt, pt.ConsumedBy = &now, p.ID
	for _, q := range m.providers {
		if q.OwnerUserID != p.OwnerUserID && bytes.Equal(q.PublicKey, p.PublicKey) && (!q.BuildTrust.At.IsZero() || q.Check.Open()) {
			events = append(events, pairedAway(q))
		}
	}
	return events, nil
}

func (m *memStore) PairingOwner(_ context.Context, token string, publicKey []byte) (string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	pt, _, err := m.openPairing(token, publicKey, time.Now().UTC())
	if err != nil {
		return "", err
	}
	return pt.OwnerUserID, nil
}

// openPairing returns a token that the machine with this key may use, and the
// machines of its owner. The caller holds the lock.
func (m *memStore) openPairing(token string, publicKey []byte, now time.Time) (*PairingToken, []*Provider, error) {
	var pt *PairingToken
	for _, id := range pairingIDs(token) {
		if found, ok := m.tokens[id]; ok {
			pt = found
		}
	}
	if pt == nil {
		return nil, nil, ErrTokenInvalid
	}
	var owned []*Provider
	for _, q := range m.providers {
		if q.OwnerUserID == pt.OwnerUserID {
			owned = append(owned, q)
		}
	}
	if !pt.takes(publicKey, owned, now) {
		return nil, nil, ErrTokenInvalid
	}
	return pt, owned, nil
}

func (m *memStore) GetPairing(_ context.Context, ownerUserID, pairingID string) (PairingToken, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	pt, ok := m.tokens[pairingID]
	if !ok || pt.OwnerUserID != ownerUserID {
		return PairingToken{}, ErrNotFound
	}
	return *pt, nil
}

func (m *memStore) GetSchedulingConfig(_ context.Context, providerID string) (*SchedulingConfig, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	cfg, ok := m.configs[providerID]
	if !ok {
		return defaultConfig(providerID), nil
	}
	c := *cfg
	return &c, nil
}

func (m *memStore) UpdateSchedulingConfig(_ context.Context, cfg *SchedulingConfig) (*SchedulingConfig, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cfg.UpdatedAt = time.Now().UTC()
	copy := *cfg
	m.configs[cfg.ProviderID] = &copy
	out := copy
	return &out, nil
}

// defaultConfig returns the documented out-of-the-box settings (see
// docs/TECH.md §Scheduling: Defaults).
func defaultConfig(providerID string) *SchedulingConfig {
	return &SchedulingConfig{
		ProviderID:           providerID,
		BandwidthCapGB:       50,
		CPUCapPct:            30,
		MemoryCapPct:         25,
		GPUCapWhenIdlePct:    100,
		GPUCapWhenActivePct:  0,
		CalendarWindows:      nil,
		IdleEnabled:          true,
		IdleThresholdSecs:    300,
		AllowedCategories:    []string{"e_commerce", "seo", "ad_verification", "ai_training_data", "iogrid_internal"},
		DisallowedCategories: nil,
		DestinationBlocklist: nil,
		PerCustomerMinutesCap: 0,
		UpdatedAt:            time.Now().UTC(),
	}
}

func (m *memStore) AppendAuditEvent(_ context.Context, e AuditEvent) error {
	if e.ID == "" {
		e.ID = uuid.NewString()
	}
	if e.OccurredAt.IsZero() {
		e.OccurredAt = time.Now().UTC()
	}
	m.mu.Lock()
	if slices.ContainsFunc(m.audits, func(have AuditEvent) bool { return have.ID == e.ID }) {
		m.mu.Unlock()
		return nil
	}
	m.audits = append(m.audits, e)
	m.mu.Unlock()

	m.subsMu.Lock()
	subs := append([]chan AuditEvent(nil), m.subs[e.ProviderID]...)
	m.subsMu.Unlock()
	for _, ch := range subs {
		select {
		case ch <- e:
		default: // drop on slow subscriber rather than block writers
		}
	}
	return nil
}

func (m *memStore) ListAuditEvents(_ context.Context, providerID string, q AuditQuery) ([]AuditEvent, string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	filtered := make([]AuditEvent, 0)
	for _, e := range m.audits {
		if e.ProviderID != providerID {
			continue
		}
		if !q.From.IsZero() && e.OccurredAt.Before(q.From) {
			continue
		}
		if !q.To.IsZero() && !e.OccurredAt.Before(q.To) {
			continue
		}
		if len(q.Kinds) > 0 && !containsString(q.Kinds, e.Kind) {
			continue
		}
		filtered = append(filtered, e)
	}
	sort.Slice(filtered, func(i, j int) bool {
		return filtered[i].OccurredAt.Before(filtered[j].OccurredAt)
	})

	size := q.PageSize
	if size <= 0 || size > 500 {
		size = 100
	}
	start := 0
	if q.PageToken != "" {
		for i, e := range filtered {
			if e.ID > q.PageToken {
				start = i
				break
			}
		}
	}
	end := start + size
	next := ""
	if end < len(filtered) {
		next = filtered[end-1].ID
	} else {
		end = len(filtered)
	}
	return filtered[start:end], next, nil
}

func (m *memStore) SubscribeAuditEvents(providerID string) (<-chan AuditEvent, func()) {
	ch := make(chan AuditEvent, 64)
	m.subsMu.Lock()
	m.subs[providerID] = append(m.subs[providerID], ch)
	m.subsMu.Unlock()

	cancel := func() {
		m.subsMu.Lock()
		defer m.subsMu.Unlock()
		remaining := m.subs[providerID][:0]
		for _, c := range m.subs[providerID] {
			if c != ch {
				remaining = append(remaining, c)
			}
		}
		m.subs[providerID] = remaining
		close(ch)
	}
	return ch, cancel
}

func (m *memStore) CreditEarnings(_ context.Context, e EarningsEntry) error {
	if e.Currency == "" {
		// Match the pgStore default — Phase-0 native ledger is $GRID
		// (see store_pg.go::CreditEarnings, #312).
		e.Currency = "GRID"
	}
	m.mu.Lock()
	m.earnings = append(m.earnings, e)
	m.mu.Unlock()
	return nil
}

func (m *memStore) SumEarnings(_ context.Context, providerID string, from, to time.Time) (int64, map[string]int64, string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var total int64
	byType := make(map[string]int64)
	currency := ""
	for _, e := range m.earnings {
		if e.ProviderID != providerID {
			continue
		}
		if !from.IsZero() && e.OccurredAt.Before(from) {
			continue
		}
		if !to.IsZero() && !e.OccurredAt.Before(to) {
			continue
		}
		total += e.Micros
		byType[e.WorkloadType] += e.Micros
		if currency == "" {
			currency = e.Currency
		}
	}
	if currency == "" {
		// Phase-0 native ledger currency is $GRID; see store_pg.go
		// SumEarnings for the rationale (#312).
		currency = "GRID"
	}
	return total, byType, currency, nil
}

func containsString(haystack []string, needle string) bool {
	for _, s := range haystack {
		if s == needle {
			return true
		}
	}
	return false
}
