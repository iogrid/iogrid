package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	pb "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/vpn/v1"
	"github.com/iogrid/iogrid/coordinator/shared/uplink"
)

// AssignedSessionMaxAge is the bring-up window for ListAssignedSessions:
// a session the daemon hasn't been able to bind within this window is an
// abandoned connect attempt (the mobile app's attempt lives ~30s), and
// returning it forever floods the binder log + grows the poll unbounded
// (#730). Generous so slow clients / retries still bind.
//
// Measured from the session's last activity, NOT its creation (#816): a
// failover or a customer key change puts a session of any age back into
// bring-up, and both stamp last_activity_at. An abandoned attempt has no
// activity after creation, so for it the two are the same.
const AssignedSessionMaxAge = 15 * time.Minute

// ProviderStaleAfter is how long a provider stays selectable without a
// daemon heartbeat (one is sent every 15 s). It is the only signal that
// retires a provider whose daemon crashed, or was upgraded to one that no
// longer registers because it cannot forward traffic (#817). Must match
// the INTERVAL in the Postgres selection queries.
const ProviderStaleAfter = 5 * time.Minute

// InnerIPReclaimAfter is how long after its ExpiresAt a session keeps its
// inner address when its provider has no free one left and does not tell
// whether the session is still in its tunnel (addresses.go). Nothing ends a
// tunnel at ExpiresAt, hence the margin.
const InnerIPReclaimAfter = 7 * 24 * time.Hour

// Exit reasons of the sessions CreateMobileSession ends.
const (
	ExitReasonReplaced         = "replaced_by_same_device"
	ExitReasonInnerIPReclaimed = "inner_ip_reclaimed"
)

// ErrNotFound is returned for a session, a provider or an escrow that is not there.
var ErrNotFound = errors.New("not found")

// ErrNoProvider is returned by the calls that select a provider when none is healthy.
var ErrNoProvider = errors.New("no healthy provider")

// ErrFull is returned by CreateMobileSession when every address of the provider belongs to a connection that is in use.
var ErrFull = errors.New("inner-ip space exhausted")

// ErrSessionNotLive is returned by the calls that hand a session to a
// provider daemon when there is no live session to act on (see Session.Live),
// or when it is no longer the one the caller meant. The caller must open a
// new session, or poll again, instead of waiting for a peer.
var ErrSessionNotLive = fmt.Errorf("%w, terminated, expired or reassigned", ErrNotFound)

// Store defines the interface for VPN session and ICE candidate persistence.
type Store interface {
	// --- VPN Sessions ---

	// CreateSession creates a new VPN session.
	CreateSession(ctx context.Context, session *Session) error

	// GetSession retrieves a session by ID.
	GetSession(ctx context.Context, sessionID uuid.UUID) (*Session, error)

	// UpdateSessionState updates the session state.
	UpdateSessionState(ctx context.Context, sessionID uuid.UUID, state pb.VpnSessionState) error

	// UpdateSessionMetrics updates bytes/roaming/failover counts.
	UpdateSessionMetrics(ctx context.Context, sessionID uuid.UUID, bytesIn, bytesOut uint64, roamingEvents, failoverCount int64) error

	// TerminateSession marks a session as terminated.
	TerminateSession(ctx context.Context, sessionID uuid.UUID, exitReason string) error

	// TerminateAllForCustomer marks every active session owned by the
	// customer as terminated. Used by /logout to cascade key-revoke (#549)
	// — without this a compromised key keeps serving traffic until the
	// stale-cleanup tick fires (5 min). Returns the count of sessions
	// terminated by this call (0 if none were active). Those of signed-in
	// devices go on unless andDevices.
	TerminateAllForCustomer(ctx context.Context, customerID uuid.UUID, exitReason string, andDevices bool) (int, error)

	// ToCharge and Charged are for the connections of signed-in devices: see charge.go.
	ToCharge(ctx context.Context) ([]Use, error)
	Charged(ctx context.Context, session uuid.UUID, bytes int64, end string) (ended bool, err error)

	// ListActiveSessionsByRegion lists all active sessions in a region.
	ListActiveSessionsByRegion(ctx context.Context, region string) ([]*Session, error)

	// ListSessionsByCustomer lists all sessions for a customer (active + terminated).
	ListSessionsByCustomer(ctx context.Context, customerID uuid.UUID) ([]*Session, error)

	// --- ICE Candidates ---

	// RegisterCandidates registers ICE candidates for a provider.
	RegisterCandidates(ctx context.Context, providerID uuid.UUID, candidates []*pb.IceCandidate) error

	// GetProviderCandidates retrieves all non-expired candidates for a provider.
	GetProviderCandidates(ctx context.Context, providerID uuid.UUID) ([]*pb.IceCandidate, error)

	// ConfirmWorkingCandidate marks a candidate as the preferred one for a session.
	ConfirmWorkingCandidate(ctx context.Context, sessionID uuid.UUID, candidate *pb.IceCandidate) error

	// CleanupExpiredCandidates deletes the network addresses that a
	// computer reported and that nothing reads any more: they have expired,
	// and an hour later the middle latency of a region no longer counts them.
	CleanupExpiredCandidates(ctx context.Context) error

	// CleanupStaleSessions marks sessions terminated if they haven't
	// received a /refresh heartbeat in `staleAfter`. Customer SDKs
	// heartbeat every 30s by default, so a 5-minute threshold means
	// ~10 missed ticks before cleanup — generous enough that a
	// transient network hiccup on the customer's side doesn't yank the session.
	// Returns the number of sessions cleaned up.
	CleanupStaleSessions(ctx context.Context, staleAfter time.Duration) (int, error)

	// --- Provider Health & Failover ---

	// RegisterProvider inserts (or refreshes) a provider row. Used at
	// daemon pairing time to seed the failover table; the in-cluster
	// pairing flow calls this once with a `healthy` row before the
	// daemon starts its `health` reporter (VPN-7, #511). Idempotent —
	// re-registering an existing provider id replaces region / status
	// / last_seen_at with the supplied values. SessionCount is reset
	// to zero only on first insert; subsequent calls leave it alone.
	RegisterProvider(ctx context.Context, p *ProviderInfo) error

	// InvalidateSessionsOnProviderKeyChange compares newKey against the
	// provider's currently-stored wg_public_key and, when they differ
	// (and both are non-empty), terminates every still-active session
	// bound to that provider so the affected clients re-fetch the new
	// server key on their next Connect (G1 server-key recurrence, #762).
	//
	// Why this exists: load_or_generate_wg_private_key (daemon) mints a
	// FRESH server static key whenever /var/lib/iogridd has no wg.key —
	// a re-provisioned host, wiped state-dir, or volume-less container
	// silently gets a brand-new server pubkey. Clients that already
	// installed an NE tunnel toward that provider keep the OLD baked
	// server pubkey, so every handshake-init they send is MAC1-rejected
	// ("did not decapsulate") forever, because MAC1 is keyed on the
	// responder (server) static pubkey. Terminating their session forces
	// a clean reconnect: the mobile bring-up returns the NEW peer_public_key
	// (lookupProvider reads vpn_providers.wg_public_key) and #760's client
	// self-heal rebuilds the NE config against it.
	//
	// MUST be called BEFORE RegisterProvider persists the new key, so the
	// comparison still sees the prior value. Returns the number of sessions
	// terminated and whether a key change was detected. A no-op (returns
	// 0,false) when: the provider is new (no prior key), newKey is empty
	// (legacy daemon — preserves the cached key), or the key is unchanged.
	InvalidateSessionsOnProviderKeyChange(ctx context.Context, providerID uuid.UUID, newKey string) (terminated int, changed bool, err error)

	// GetProvidersInRegion lists the providers in a region that are not
	// offline and have been heard from within ProviderStaleAfter, so it
	// never shows capacity that ListRegions and the selectors ignore.
	GetProvidersInRegion(ctx context.Context, region string) ([]*ProviderInfo, error)

	// SelectProviderForSession picks a provider for a new session (round-robin or health-based).
	//
	// The kind, here and in the other two selectors, is one of uplink.IsKind, or "" for any provider. With a kind, one
	// whose own is not known is never picked.
	SelectProviderForSession(ctx context.Context, region, kind string) (uuid.UUID, error)

	// SelectAlternateProvider picks a provider in the same region but excluding the listed IDs.
	// Used by failover to avoid re-selecting the provider that just failed.
	SelectAlternateProvider(ctx context.Context, region, kind string, exclude []uuid.UUID) (uuid.UUID, error)

	// HealthyProviders are those that the selectors can name now.
	HealthyProviders(ctx context.Context) ([]uuid.UUID, error)

	// UpdateProviderHealth updates provider status (healthy/degraded/offline).
	UpdateProviderHealth(ctx context.Context, providerID uuid.UUID, status string, lastSeen time.Time) error

	// SetUplink notes what the internet connection of a provider counts as. Until then it is uplink.Unknown.
	SetUplink(ctx context.Context, providerID uuid.UUID, u uplink.Uplink) error

	// TriggerFailover switches a session to an alternate provider. It
	// also clears ProviderWgPublicKey: that key is the OLD provider's, and
	// while it is set ListAssignedSessions hides the session from the new
	// provider, which would then never bind it (#816). ErrSessionNotLive
	// when the session is unknown, terminated or expired: no daemon would
	// serve it.
	TriggerFailover(ctx context.Context, sessionID uuid.UUID, currentProvider, altProvider uuid.UUID) error

	// --- WG Peer Binding (#536) ---

	// BindProviderToSession records the provider's WG public key for
	// a session. Called by the provider daemon after it allocates a
	// peer slot for the customer. Customer SDK then reads this via
	// GetSession to know which key to authenticate against.
	// ErrSessionNotLive when the session is unknown, terminated, expired,
	// or no longer matches `expect`.
	BindProviderToSession(ctx context.Context, sessionID uuid.UUID, providerWgPubKey string, expect BindExpectation) error

	// BindCustomerWgKey records the customer's WG public key for a
	// session. Called by the customer SDK before connect so the daemon
	// can pre-allocate the peer ahead of the WG handshake.
	//
	// A CHANGED key clears ProviderWgPublicKey, so the session goes back
	// through ListAssignedSessions and the daemon adds the new peer (#816);
	// re-posting the same key leaves the binding alone. ErrSessionNotLive
	// when the session is unknown, terminated or expired: no daemon will
	// ever bind it.
	BindCustomerWgKey(ctx context.Context, sessionID uuid.UUID, customerWgPubKey string) error

	// ListAssignedSessions returns sessions assigned to a provider that
	// don't yet have ProviderWgPublicKey set. Daemon polls this every
	// ~5s to find new customers to allocate peer slots for. Sessions
	// idle for longer than AssignedSessionMaxAge are excluded: a session
	// that hasn't been bound within the bring-up window is an abandoned
	// connect attempt, and without the cutoff the daemon polls it
	// forever (#730 — 9 day-old zombies, every 5s, unbounded growth).
	// Expired sessions (ExpiresAt in the past) are excluded too.
	ListAssignedSessions(ctx context.Context, providerID uuid.UUID) ([]*Session, error)

	// ListBoundSessions returns EVERY non-terminated session on this
	// provider whose customer_wg_public_key is set — WITHOUT the
	// ListAssignedSessions exclusions (no already-keyed filter, no
	// AssignedSessionMaxAge cutoff, no ExpiresAt check). ExpiresAt is set
	// to creation + 24 h and nothing renews it or ends the tunnel at that
	// time, so filtering on it here would cut off a phone that is still
	// connected, but only when the daemon happens to restart.
	//
	// It is the daemon's restart-recovery query (#788): the binder calls it
	// on startup + on a slow reconcile tick to re-derive the live WG peer
	// set after its in-memory boringtun peer map was wiped by a restart.
	//
	// Why this is separate from ListAssignedSessions: a daemon restart
	// drops every per-customer peer Tunn out of boringtun's map. The
	// normal bind-poll deliberately HIDES already-bound + >15-min-old
	// sessions (#730), so a still-live customer who bound an hour ago is
	// invisible to it — and every WG handshake-init that customer sends
	// after the restart is dropped ("did not decapsulate against any
	// known peer") forever. Re-upserting the customers this query returns
	// repopulates the map. Unlike the #762 key-rotation case, the right
	// remedy here is RE-BIND, not terminate: the session is still valid,
	// only the daemon's volatile state was lost.
	//
	// Only the customer key + inner-IP are needed to upsert the peer, so
	// rows with an empty customer_wg_public_key (customer hasn't advertised
	// a key yet) are excluded — there is nothing to upsert for them, and
	// they are still covered by the live ListAssignedSessions bring-up path.
	ListBoundSessions(ctx context.Context, providerID uuid.UUID) ([]*Session, error)

	// ListRegions aggregates provider counts per region for the customer
	// region picker. Returns one entry per known region with healthy +
	// total counts, the most healthy first. Regions without a healthy one
	// are filtered out.
	ListRegions(ctx context.Context) ([]*RegionSummary, error)

	// SelectTopProvidersInRegion returns up to `limit` providers in the
	// given region ordered by ascending session_count (least-loaded first),
	// joined with their fresh ICE candidates (expires_at > now()) and the
	// median candidate-discovery RTT over the last hour. Powers the
	// mobile-app top-providers endpoint (#570) — the iOS client probes
	// each one independently before committing to a session.
	SelectTopProvidersInRegion(ctx context.Context, region string, limit int) ([]*ProviderProbe, error)

	// SelectProviderAcrossRegions picks the best-scoring healthy provider
	// across ALL regions for a `region=auto` session request (#570). The
	// scoring is (session_count asc, region-affinity asc) — region
	// affinity is derived from the caller's IP via a simple country/AS
	// hint (`clientIPHint`) supplied by the handler from the
	// X-Forwarded-For header. When clientIPHint is empty (e.g. dev mode
	// behind no proxy), the scorer degenerates to "least-loaded across
	// all regions", which is still correct — just less locality-aware.
	// Returns the chosen provider's UUID + the region it lives in, and never
	// one of exclude.
	SelectProviderAcrossRegions(ctx context.Context, kind, clientIPHint string, exclude ...uuid.UUID) (uuid.UUID, string, error)

	// --- Earnings batch (#547) ---

	// ListUnbilledTerminatedSessions returns sessions where
	// terminated_at IS NOT NULL AND billed_at IS NULL — the input
	// queue for the periodic billing batcher. Bounded by `limit` to
	// keep a single batch tick small.
	ListUnbilledTerminatedSessions(ctx context.Context, limit int) ([]*Session, error)

	// MarkSessionBilled stamps billed_at = now() once the batcher has
	// successfully published the usage event. Idempotent: a second call
	// is a no-op (billed_at column is not re-overwritten).
	MarkSessionBilled(ctx context.Context, sessionID uuid.UUID) error

	// CountRefusal notes that a phone asked for a place and could not be connected (refusals.go).
	CountRefusal(ctx context.Context, region, why string) error

	// --- Quota enforcement (#548) ---

	// AddMonth opens a paid month for a customer. used is the fingerprint of what paid it: the same one again adds
	// nothing. The month follows the one that after names, and the last one that the customer has when after is "".
	AddMonth(ctx context.Context, customerID uuid.UUID, used, after, kind string) error

	// MonthsOpened is how many of these months are opened, up to the first one that is not.
	MonthsOpened(ctx context.Context, used []string) (int, error)

	// JoinMonths gives a device its place on months that follow each other, each of them given by the fingerprints of its
	// places. It returns who uses the one that runs, also with ErrMonthFull and ErrMonthWornOut. A device that was taken
	// off gets ErrTakenOff, unless it is to come back.
	JoinMonths(ctx context.Context, customer uuid.UUID, months [][]string, kind string, back bool) ([]MonthDevice, error)

	// TakeOffMonths takes a device off all of the same months and ends its connections. which knows it by one of its
	// places. found is false when it has none there.
	TakeOffMonths(ctx context.Context, months [][]string, which func(MonthDevice) bool) (found bool, err error)

	// TakeSecondKey returns what the provider has answered to SecondKeyAsk, "" if it has not. In both cases nobody asks
	// any more, so an answer that comes later is refused, and nothing of the question or the answer is kept.
	TakeSecondKey(ctx context.Context, sessionID uuid.UUID) (answer string, err error)

	// PaidUntil is until when a customer has paid without a gap from today, the zero time if today is not paid.
	PaidUntil(ctx context.Context, customerID uuid.UUID) (time.Time, error)

	// SumCustomerBytesThisMonth is what counts against the free share: of what the computers have measured, and of what
	// the phone says where none has. What went through during a paid month that is over, or before the device was taken
	// off one, does not count. It returns
	// total bytes_in + bytes_out
	// across every session this customer created since the start of the
	// current calendar month (UTC). The free-tier quota check on
	// RequestSession compares this against FreeTierQuotaBytes.
	SumCustomerBytesThisMonth(ctx context.Context, customerID uuid.UUID) (uint64, error)

	// --- Mobile session bring-up (#588 / #605) ---

	// CreateMobileSession picks a tunnel-inner IPv4 address on the session's
	// CurrentProvider, sets session.InnerIP to it (e.g. "10.66.42.3") and
	// creates the session. It is one transaction with the two things below,
	// so when it fails no session has been ended.
	//
	// First it ends the earlier non-terminated sessions of the same
	// customer AND the same CustomerWgPublicKey. That is the same device,
	// which has one tunnel, and the iOS app never terminates a session
	// itself (#816). A key alone never ends anything: public keys are not
	// secret, so CustomerID must come from the caller's credentials.
	//
	// The device keeps its address: it gets that of the newest session just
	// ended on this provider, unless another session holds the same one.
	// Ending a session does not end its tunnel. After a relaunch the iOS app
	// shows OFF while the tunnel is up, and a tap on Connect then opens a
	// new session but leaves the tunnel running with the old address when
	// keys and endpoint are unchanged. Given to another customer, that
	// address would take the replies of one to the other.
	//
	// On another provider the device gets an address there, and its old one
	// is free for others at once; coming back, it gets a new one. That is
	// fine once the app has the answer: the server key differs, so it
	// replaces the tunnel. If the answer is lost, the old tunnel runs on
	// with the freed address until the old daemon learns that the session
	// has ended, and then carries nothing any more.
	//
	// The daemon does not rely on any of this to keep customers apart: it
	// gives an address to one key only and puts it into the key's packets
	// itself. A daemon older than that is protected only by the address
	// being reused as late as possible.
	//
	// Any other address is in the 10.66.X.Y/16 space where X derives from
	// the provider UUID's first byte and Y runs from innerIPFirstY to
	// innerIPLastY. The search for Y starts after the last one it handed
	// out and wraps around, skipping every address held by a session that
	// is not terminated and has this provider as its current OR primary one
	// (a session that failed over may come back). So the address of a
	// terminated session goes to another device as late as possible.
	//
	// Only when no address is free, it ends the session that has been dead
	// the longest and takes its address. Which are dead the provider says with
	// its reports (addresses.go). Of a provider that does not report, and in
	// Memory, which has no reports, it is the session that has been past its
	// ExpiresAt the longest, if for more than InnerIPReclaimAfter. When there
	// is none the error is ErrFull.
	//
	// Ended sessions go to the earnings batch like any other terminated one:
	// once each, with their own bytes.
	CreateMobileSession(ctx context.Context, session *Session) (EndedSessions, error)

	// PersistSessionPeerConfig writes the resolved peer endpoint +
	// public key onto the session row so a subsequent GetSession can
	// surface it to the mobile client without re-running peer
	// selection. Called by the mobile session handler after it picks
	// a provider via the geo-nearest picker.
	PersistSessionPeerConfig(ctx context.Context, sessionID uuid.UUID, peerPubKey, peerEndpoint string) error
}

// EndedSessions counts the sessions CreateMobileSession ended.
type EndedSessions struct {
	Replaced  int // earlier sessions of the same device
	Reclaimed int // dead session whose inner address was needed
}

// Range of the last octet CreateMobileSession hands out: .0, .1 (gateway), .254
// and .255 are reserved.
const (
	innerIPFirstY = 2
	innerIPLastY  = 253
)

// innerIPPrefix returns "10.66.X." for a provider. X is the UUID's first byte,
// clamped to [2, 253] to stay clear of 10.66.0.0/24 (tooling) and
// 10.66.255.0/24 (broadcast space).
func innerIPPrefix(providerID uuid.UUID) string {
	return fmt.Sprintf("10.66.%d.", min(max(providerID[0], 2), 253))
}

// BindExpectation is what a daemon saw when it decided to bind a session. The
// bind is refused when the session has changed since: a late POST from the
// previous provider, or for a previous customer key, would otherwise mark the
// session as bound while its real peer is still missing (#816). A zero field
// is not checked; daemons that predate the fields send neither.
type BindExpectation struct {
	ProviderID          uuid.UUID
	CustomerWgPublicKey string
	// SecondKey is the answer to Session.SecondKeyAsk, "" from a daemon that has none. The bind is also refused when
	// nobody asks any more: then the phone has gone on without a second key.
	SecondKey string
}

// RegionSummary is one row of the customer region picker.
type RegionSummary struct {
	Region           string
	HealthyProviders int32
	TotalProviders   int32
	Uplinks          []UplinkCount // of the healthy ones
}

// UplinkCount is how many providers of a region have the same sort of internet connection.
type UplinkCount struct {
	uplink.Uplink
	Computers int32 `json:"computers"`
}

// add counts providers with the same uplink.
func (s *RegionSummary) add(u uplink.Uplink, healthy, total int32) {
	s.HealthyProviders += healthy
	s.TotalProviders += total
	if healthy == 0 {
		return
	}
	u = u.OrUnknown()
	for i := range s.Uplinks {
		if s.Uplinks[i].Uplink == u {
			s.Uplinks[i].Computers += healthy
			return
		}
	}
	s.Uplinks = append(s.Uplinks, UplinkCount{u, healthy})
}

// Session represents a VPN session in the ledger.
type Session struct {
	ID              uuid.UUID
	CustomerID      uuid.UUID
	Region          string
	AskedKind       string // the kind of provider that the customer wants, "" for any
	ThroughHome     bool   // its computer is somebody's at home who shares the line (AddGuest)
	PrimaryProvider uuid.UUID
	CurrentProvider uuid.UUID
	State           pb.VpnSessionState
	BytesIn         uint64
	BytesOut        uint64
	RoamingEvents   int64
	FailoverCount   int64
	IceCandidates   int32
	IceTimeMs       int32
	WgEstablishMs   int32
	CreatedAt       time.Time
	TerminatedAt    *time.Time
	LastActivityAt  time.Time
	ExitReason      string
	// KeyID is the key of a signed-in device. Then the customer is a workspace, and its balance pays. ChargedBytes is what
	// billing-svc has counted of such a connection.
	KeyID        uuid.NullUUID
	ChargedBytes int64
	// ProviderWgPublicKey is set by the provider daemon via BindProvider
	// once it has allocated a peer slot for this customer. The customer
	// SDK reads it via GetSession to know which key to authenticate against.
	ProviderWgPublicKey string
	// CustomerWgPublicKey is set by the customer SDK via ConfirmCandidate
	// so the provider daemon can pre-allocate the peer ahead of the WG
	// handshake landing.
	CustomerWgPublicKey string
	// SecondKeyAsk is what the phone asks its provider for a second key with, while it waits for the answer. HasSecondKey
	// says that both ends use one (ADR 0025).
	SecondKeyAsk string
	HasSecondKey bool
	// BilledAt is stamped by the earnings batcher (#547) once the
	// session's bytes have been forwarded to billing-svc, or when it
	// carried none. Nil means the session is either still active OR
	// terminated-but-unbilled (pending in the next batch tick).
	BilledAt *time.Time

	// ── Mobile session fields (#588 / #605) ──────────────────────
	//
	// The mobile PacketTunnelProvider needs a single-round-trip
	// session bring-up (POST /v1/vpn/sessions/mobile) that returns
	// the complete WG peer config. The four fields below carry that
	// payload; all are zero/empty for the legacy daemon-driven
	// session flow (which uses ICE candidates + bind-provider RPC
	// instead).

	// ClientPublicKey is the customer's WireGuard public key, base64
	// encoded. Sent by the mobile app in the start-session request;
	// kept here so the provider daemon can pre-allocate the peer
	// slot when it next polls /assigned-sessions.
	ClientPublicKey string

	// InnerIP is the per-session tunnel-inner IPv4 address the
	// mobile client uses inside the VPN namespace. Allocated by
	// CreateMobileSession. Empty for non-mobile sessions.
	InnerIP string

	// ExpiresAt is the wall-clock deadline after which the mobile
	// client must call POST /sessions/{id}/heartbeat to renew its
	// $GRID payment authorization. Nil for non-$GRID sessions
	// (legacy daemon flow or paid-tier customers).
	ExpiresAt *time.Time

	// PaymentAuthorization is the opaque $GRID payment-authorization
	// blob the mobile client supplies at start-session time. Track 5
	// (#596) validates it against on-chain balance + signs an escrow
	// receipt; vpn-svc stores it as opaque bytes for now so the
	// handler contract is forward-compatible while #596 finishes.
	PaymentAuthorization []byte
}

// Live reports whether the session can still be handed to a provider daemon:
// neither terminated nor past ExpiresAt. The Postgres store applies the same
// rule in SQL (execLiveSession).
func (s *Session) Live(now time.Time) bool {
	return s.TerminatedAt == nil && (s.ExpiresAt == nil || s.ExpiresAt.After(now))
}

// ProviderInfo represents a provider for regional failover selection.
type ProviderInfo struct {
	ID           uuid.UUID
	Region       string
	Status       string // "healthy", "degraded", "offline"
	LastSeenAt   time.Time
	SessionCount int32
	// WgPublicKey is the daemon's static WireGuard public key (base64).
	// Populated at /v1/vpn/providers/{id}/register time when the daemon
	// includes it in the body. The mobile-app top-providers endpoint
	// (#570) returns it so the client can latency-probe BEFORE creating
	// a session. Empty string is valid (legacy daemons that pre-date the
	// schema bump).
	WgPublicKey string
	// Uplink is for SetUplink alone: the other calls neither read nor write it.
	Uplink uplink.Uplink
}

// ProviderProbe is one entry of the mobile-app top-providers response —
// the wire shape exposed by GET /v1/vpn/regions/{region}/providers?limit=N
// (#570). Mirrors the proto ProviderProbe but kept in the store layer so
// the SQL path can SELECT the median_rtt_ms aggregate without round-
// tripping through proto. Candidates are the same shape the existing
// GetProviderCandidates returns (fresh = expires_at > now()).
type ProviderProbe struct {
	ProviderID  uuid.UUID
	WgPublicKey string
	Candidates  []*pb.IceCandidate
	MedianRttMs uint32
}
