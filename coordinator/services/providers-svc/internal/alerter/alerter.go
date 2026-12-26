// Package alerter scans providers periodically and emits a structured
// ALERT log line when any active provider's last_seen_at exceeds the
// configured staleness threshold. This closes the architectural gap
// behind #479: today when a residential provider's daemon goes silent,
// the bastion has no way to notice — the row keeps `status=active`
// indefinitely, the operator UI keeps showing the daemon as paired,
// and downstream walks (vcard LinkedIn proxy) silently fail because
// the only "live" daemon left is the bastion's datacenter IP.
//
// What this ships:
//
//   - A goroutine that wakes every ScanInterval, paginates through
//     active providers, and per-row checks (NOW() - last_seen_at)
//     vs StalenessThreshold.
//
//   - When a row first crosses the threshold, emits one
//     `provider.heartbeat_loss` log entry (slog WARN level) with
//     {provider_id, owner_user_id, display_name, last_seen_at,
//     staleness}. Subsequent scans don't re-emit for the same row
//     until it heartbeats again (de-dup via in-memory seen-set).
//
//   - When a previously-stale row sends a fresh heartbeat
//     (last_seen_at moves forward past threshold), emits a
//     `provider.heartbeat_recovered` log entry + drops the row from
//     the seen-set.
//
//   - When the active providers of [homeaddr.Shared] owners or more are seen
//     under one address, emits `provider.shared_address` (slog WARN level),
//     once until that is over. These homes are not told an address then
//     (GET /api/v1/providers/address) and go off offer, but for an address
//     that is not public: with that one they ask STUN servers. The cause is a
//     proxy in front of the edge that TRUSTED_PROXY_HOPS does not count, an
//     edge that does not see its callers, or a carrier's NAT; that one belongs
//     into CARRIER_NAT_ADDRESSES.
//
//   - When a new version of iogridd waits for customers of a machine for longer
//     than a day, emits `provider.update_waits`, and when it does not run there,
//     `provider.update_failed` (slog WARN level), once each (docs/RUNBOOKS.md 11).
//
// Why this is the right shape for the iogridd-side architectural fix:
//   - It runs entirely on the coordinator side; ships independently
//     of any daemon change. So a fix lands even when the broken
//     daemon's host (Hatice's Mac) is unreachable.
//   - The structured log line is the alert primitive — log-ingest
//     (Loki / Mimir) routes WARN-level `provider.heartbeat_loss`
//     events to operator notification channels in a follow-up wire-up.
//   - The same scan output feeds the eventual billing-svc → Stalwart
//     email path ("your daemon stopped — here's what to check") in
//     a sibling change.
//
// Refs #479. Out of scope here: the email wire-up (separate package),
// the iogridd-side self-diagnose / reverse-channel feature (separate
// EPIC), and the operator-UI heartbeat-staleness chip.
package alerter

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/providers-svc/internal/homeaddr"
	"github.com/iogrid/iogrid/coordinator/services/providers-svc/internal/store"
)

// Config parameterises the alerter loop.
type Config struct {
	// ScanInterval is how often the goroutine wakes to scan. Default 60s.
	// Faster means more accurate alerts at the cost of more DB scans;
	// slower means alerts lag by up to ScanInterval. 60s is a sane
	// balance for Phase-0 (we don't have SLOs that tighter alerting
	// would unlock).
	ScanInterval time.Duration
	// StalenessThreshold is the (NOW() - last_seen_at) cutoff above
	// which a provider is considered offline. Default 5 min. This is
	// well above the iogridd heartbeat cadence (5s per daemon today),
	// so legitimate network blips don't trip it, but well below the
	// "operator should have noticed by now" multi-hour horizon we'd
	// otherwise wait.
	StalenessThreshold time.Duration
	// PageSize is the inner per-scan ListProviders page size. Default
	// 200. The scan is best-effort; if there are >PageSize active
	// providers we still process the first page (sorted by
	// last_seen_at DESC so the most-recently-stale rows come first).
	// Multi-page pagination is a follow-up when fleet size grows.
	PageSize int
	// CarrierNAT are the addresses that many homes may stand under.
	CarrierNAT homeaddr.Known
}

// defaults applied by Run when the caller leaves a field zero.
const (
	defaultScanInterval       = 60 * time.Second
	defaultStalenessThreshold = homeaddr.HeardWithin
	defaultPageSize           = 200
)

// applyDefaults fills in any zero-valued fields with the package defaults.
// Mutates c in place + returns it for ergonomics in callers like
// `cfg := Config{}.applyDefaults()`.
func (c *Config) applyDefaults() {
	if c.ScanInterval == 0 {
		c.ScanInterval = defaultScanInterval
	}
	if c.StalenessThreshold == 0 {
		c.StalenessThreshold = defaultStalenessThreshold
	}
	if c.PageSize == 0 {
		c.PageSize = defaultPageSize
	}
}

// Alerter wraps the periodic scan loop. Construct via New + drive via Run.
type Alerter struct {
	store store.Store
	log   *slog.Logger
	cfg   Config

	// seen tracks providers we've already emitted a heartbeat_loss for
	// since their last recovery. Keyed by provider id. Empty value (the
	// last_seen_at observed when we first alerted) lets us emit one
	// recovery line when the row's last_seen_at moves forward past
	// that observation. Bounded by active-provider count; no eviction
	// needed for the Phase-0 fleet size.
	seenMu sync.Mutex
	seen   map[string]time.Time
	// shared holds the addresses a shared_address was emitted for.
	shared map[string]bool
	// updates holds, by machine, since when it has been in the state that was emitted.
	updates map[string]time.Time

	// now is injected so unit tests can drive the loop without
	// real-clock dependency. Defaults to time.Now in New.
	now func() time.Time
}

// New constructs an Alerter. The Logger is required (alerter writes
// structured events through it); the Store is required (alerter
// queries ListProviders + reads each Provider's LastSeenAt). cfg is
// optional — zero-valued fields fall back to package defaults.
func New(st store.Store, lg *slog.Logger, cfg Config) *Alerter {
	cfg.applyDefaults()
	return &Alerter{
		store:   st,
		log:     lg,
		cfg:     cfg,
		seen:    make(map[string]time.Time),
		shared:  make(map[string]bool),
		updates: make(map[string]time.Time),
		now:     time.Now,
	}
}

// Run blocks until ctx is cancelled, scanning every ScanInterval.
// Intended to be launched as `go alerter.Run(ctx)` from main; the
// shared-server graceful-shutdown path cancels ctx on SIGTERM and
// the goroutine exits cleanly within one ScanInterval. The first
// scan fires immediately so operators see the initial sweep result
// at boot instead of waiting ScanInterval seconds for the first tick.
func (a *Alerter) Run(ctx context.Context) {
	a.log.Info("providers heartbeat-loss alerter starting",
		slog.Duration("scan_interval", a.cfg.ScanInterval),
		slog.Duration("staleness_threshold", a.cfg.StalenessThreshold))
	// Immediate scan so the initial state is visible without waiting
	// for the first ticker tick.
	a.scanOnce(ctx)
	t := time.NewTicker(a.cfg.ScanInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			a.log.Info("providers heartbeat-loss alerter stopping")
			return
		case <-t.C:
			a.scanOnce(ctx)
		}
	}
}

// updateWaits is how long phones may keep a new version from a machine before we hear of it.
const updateWaits = 24 * time.Hour

// scanUpdates says which machines do not get their new version.
func (a *Alerter) scanUpdates(ctx context.Context) {
	programs, err := a.store.Programs(ctx, "")
	if err != nil {
		a.log.Warn("providers alerter: versions not read (continuing)", slog.String("error", err.Error()))
		return
	}
	for _, p := range programs {
		waits := p.Word.State == "waiting" && a.now().Sub(p.ChangedAt) > updateWaits
		if !waits && p.Word.State != "failed" {
			delete(a.updates, p.ProviderID)
			continue
		}
		if a.updates[p.ProviderID].Equal(p.ChangedAt) {
			continue
		}
		a.updates[p.ProviderID] = p.ChangedAt
		event := "provider.update_failed"
		if waits {
			event = "provider.update_waits"
		}
		a.log.Warn(event,
			slog.String("provider_id", p.ProviderID), slog.String("display_name", p.Name),
			slog.String("version", p.Word.Version), slog.String("wanted", p.Word.Wanted),
			slog.Time("since", p.ChangedAt), slog.Int("customers", p.Word.Customers), slog.String("why", p.Word.Why))
	}
}

// scanOnce runs one pass: list active providers + emit loss/recovery
// events vs the seen-set. Errors are logged + swallowed (the goroutine
// keeps running — a transient DB hiccup shouldn't kill the alerter).
func (a *Alerter) scanOnce(ctx context.Context) {
	a.scanUpdates(ctx)
	providers, _, err := a.store.ListProviders(ctx, store.ListOptions{
		Status:   store.StatusActive,
		PageSize: a.cfg.PageSize,
	})
	if err != nil {
		a.log.Warn("providers alerter scan failed (continuing)",
			slog.String("error", err.Error()))
		return
	}
	now := a.now()
	threshold := a.cfg.StalenessThreshold
	a.seenMu.Lock()
	defer a.seenMu.Unlock()
	owners := make(map[string]map[string]bool) // of the providers heard now, by address
	for _, p := range providers {
		// LastSeenAt zero = never heartbeated (fresh-paired, no /heartbeat
		// yet). We don't alert on those — the daemon may be in the gap
		// between pair RPC and first heartbeat post.
		if p.LastSeenAt.IsZero() {
			continue
		}
		staleness := now.Sub(p.LastSeenAt)
		prev, alreadyAlerted := a.seen[p.ID]
		if staleness > threshold {
			if !alreadyAlerted {
				a.log.Warn("provider.heartbeat_loss",
					slog.String("provider_id", p.ID),
					slog.String("owner_user_id", p.OwnerUserID),
					slog.String("display_name", p.DisplayName),
					slog.Time("last_seen_at", p.LastSeenAt),
					slog.Duration("staleness", staleness),
					slog.Duration("threshold", threshold))
				a.seen[p.ID] = p.LastSeenAt
			}
			continue
		}
		if ip := p.NetworkInfo.PublicIP; ip != "" && !a.cfg.CarrierNAT.Contains(ip) {
			if owners[ip] == nil {
				owners[ip] = make(map[string]bool)
			}
			owners[ip][p.OwnerUserID] = true
		}
		// Row is fresh. If we'd previously alerted + last_seen_at has
		// moved forward, emit recovery + clear the seen entry.
		if alreadyAlerted && p.LastSeenAt.After(prev) {
			a.log.Info("provider.heartbeat_recovered",
				slog.String("provider_id", p.ID),
				slog.String("owner_user_id", p.OwnerUserID),
				slog.String("display_name", p.DisplayName),
				slog.Time("last_seen_at", p.LastSeenAt))
			delete(a.seen, p.ID)
		}
	}
	for ip := range a.shared {
		if len(owners[ip]) < homeaddr.Shared {
			delete(a.shared, ip)
		}
	}
	for ip, by := range owners {
		if len(by) >= homeaddr.Shared && !a.shared[ip] {
			a.shared[ip] = true
			a.log.Warn("provider.shared_address",
				slog.String("address", ip),
				slog.Int("owners", len(by)),
				slog.String("effect", "these homes are not told an address and go off offer"),
				slog.String("check", "a proxy in front of the edge that TRUSTED_PROXY_HOPS does not count; "+
					"a carrier's NAT belongs into CARRIER_NAT_ADDRESSES"))
		}
	}
}
