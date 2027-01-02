package store

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	pb "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/vpn/v1"
	"github.com/iogrid/iogrid/coordinator/shared/uplink"
)

// Memory is an in-memory implementation of Store (for development/testing).
type Memory struct {
	mu         sync.RWMutex
	sessions   map[uuid.UUID]*Session
	candidates map[uuid.UUID][]*pb.IceCandidate // provider_id -> candidates
	providers  map[uuid.UUID]*ProviderInfo      // provider_id -> info

	// innerIPLast is the last Y the search for a new address handed out
	// in 10.66.X.Y for each provider (#605).
	innerIPLast map[uuid.UUID]int // provider_id → last Y

	months map[string]monthRow // by the fingerprint of the place

	secondKeys map[uuid.UUID]string // session_id → the answer that waits for the phone
}

// NewMemory creates a new in-memory store.
func NewMemory() Store {
	return &Memory{
		sessions:    make(map[uuid.UUID]*Session),
		candidates:  make(map[uuid.UUID][]*pb.IceCandidate),
		providers:   make(map[uuid.UUID]*ProviderInfo),
		innerIPLast: make(map[uuid.UUID]int),
		months:      make(map[string]monthRow),
		secondKeys:  make(map[uuid.UUID]string),
	}
}

// CreateSession implements Store.
func (m *Memory) CreateSession(ctx context.Context, session *Session) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.createSession(session)
}

func (m *Memory) createSession(session *Session) error {
	if _, exists := m.sessions[session.ID]; exists {
		return fmt.Errorf("session %s already exists", session.ID)
	}
	if session.InnerIP != "" {
		// Parity with the unique index idx_vpn_sessions_provider_inner_ip.
		for _, s := range m.sessions {
			if s.TerminatedAt == nil && s.CurrentProvider == session.CurrentProvider && s.InnerIP == session.InnerIP {
				return fmt.Errorf("inner IP %s is held by session %s", session.InnerIP, s.ID)
			}
		}
	}
	if session.CreatedAt.IsZero() {
		// Parity with the Postgres schema's `created_at DEFAULT now()` —
		// without this a zero CreatedAt reads as ancient and the #730
		// bring-up cutoff would hide the session from the daemon poll.
		session.CreatedAt = time.Now()
	}
	if off := m.offSince(session.CustomerID); session.CreatedAt.Before(off) {
		session.CreatedAt = off
	}
	m.sessions[session.ID] = session
	if m.paidUntil(session.CustomerID).IsZero() {
		return nil
	}
	var open []*Session
	for _, s := range m.sessions {
		if s.CustomerID == session.CustomerID && s.KeyID == session.KeyID && s.TerminatedAt == nil && s != session {
			open = append(open, s)
		}
	}
	slices.SortFunc(open, func(a, b *Session) int { return b.CreatedAt.Compare(a.CreatedAt) })
	now := time.Now()
	for _, s := range open[min(len(open), MonthConnections-1):] {
		s.TerminatedAt, s.ExitReason, s.State = &now, ExitReasonTooMany, pb.VpnSessionState_VPN_SESSION_STATE_TERMINATING
	}
	return nil
}

// copy is what goes out of the store: the one inside changes while somebody reads.
func (s *Session) copy() *Session {
	out := *s
	return &out
}

// GetSession implements Store.
func (m *Memory) GetSession(ctx context.Context, sessionID uuid.UUID) (*Session, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	session, exists := m.sessions[sessionID]
	if !exists {
		return nil, fmt.Errorf("session %s: %w", sessionID, ErrNotFound)
	}
	return session.copy(), nil
}

// UpdateSessionState implements Store.
func (m *Memory) UpdateSessionState(ctx context.Context, sessionID uuid.UUID, state pb.VpnSessionState) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	session, exists := m.sessions[sessionID]
	if !exists {
		return fmt.Errorf("session %s: %w", sessionID, ErrNotFound)
	}
	session.State = state
	session.LastActivityAt = time.Now()
	return nil
}

// UpdateSessionMetrics implements Store.
func (m *Memory) UpdateSessionMetrics(ctx context.Context, sessionID uuid.UUID, bytesIn, bytesOut uint64, roamingEvents, failoverCount int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	session, exists := m.sessions[sessionID]
	if !exists {
		return fmt.Errorf("session %s: %w", sessionID, ErrNotFound)
	}
	session.BytesIn = bytesIn
	session.BytesOut = bytesOut
	session.RoamingEvents = roamingEvents
	session.FailoverCount = failoverCount
	session.LastActivityAt = time.Now()
	return nil
}

// TerminateSession implements Store.
func (m *Memory) TerminateSession(ctx context.Context, sessionID uuid.UUID, exitReason string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	session, exists := m.sessions[sessionID]
	if !exists {
		return fmt.Errorf("session %s: %w", sessionID, ErrNotFound)
	}
	now := time.Now()
	session.TerminatedAt = &now
	session.ExitReason = exitReason
	session.State = pb.VpnSessionState_VPN_SESSION_STATE_TERMINATING
	return nil
}

// ListActiveSessionsByRegion implements Store.
func (m *Memory) ListActiveSessionsByRegion(ctx context.Context, region string) ([]*Session, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var result []*Session
	for _, session := range m.sessions {
		if session.Region == region && session.TerminatedAt == nil {
			result = append(result, session.copy())
		}
	}
	return result, nil
}

// ListSessionsByCustomer implements Store.
func (m *Memory) ListSessionsByCustomer(ctx context.Context, customerID uuid.UUID) ([]*Session, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var result []*Session
	for _, session := range m.sessions {
		if session.CustomerID == customerID {
			result = append(result, session.copy())
		}
	}
	return result, nil
}

// RegisterCandidates implements Store.
func (m *Memory) RegisterCandidates(ctx context.Context, providerID uuid.UUID, candidates []*pb.IceCandidate) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	// Replace previous candidates with new ones
	m.candidates[providerID] = candidates
	return nil
}

// GetProviderCandidates implements Store.
func (m *Memory) GetProviderCandidates(ctx context.Context, providerID uuid.UUID) ([]*pb.IceCandidate, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	candidates, exists := m.candidates[providerID]
	if !exists {
		return []*pb.IceCandidate{}, nil
	}
	// Filter out expired candidates (in-memory doesn't expire, just return all)
	return candidates, nil
}

// ConfirmWorkingCandidate implements Store.
func (m *Memory) ConfirmWorkingCandidate(ctx context.Context, sessionID uuid.UUID, candidate *pb.IceCandidate) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	session, exists := m.sessions[sessionID]
	if !exists {
		return fmt.Errorf("session %s: %w", sessionID, ErrNotFound)
	}
	if candidate != nil {
		candidate.IsPreferred = true
		session.IceTimeMs = int32(time.Since(time.UnixMilli(candidate.DiscoveredAtUnixMs)).Milliseconds())
	}
	return nil
}

// CleanupExpiredCandidates implements Store.
func (m *Memory) CleanupExpiredCandidates(ctx context.Context) error {
	// In-memory store doesn't actually expire candidates
	return nil
}

// CleanupStaleSessions implements Store.
func (m *Memory) CleanupStaleSessions(ctx context.Context, staleAfter time.Duration) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cutoff := time.Now().Add(-staleAfter)
	cleaned := 0
	for _, session := range m.sessions {
		if session.TerminatedAt != nil {
			continue
		}
		if session.LastActivityAt.Before(cutoff) {
			now := time.Now()
			session.TerminatedAt = &now
			session.ExitReason = "stale_heartbeat"
			session.State = pb.VpnSessionState_VPN_SESSION_STATE_TERMINATING
			cleaned++
		}
	}
	return cleaned, nil
}

// SeedProvider is a test helper that injects a provider into the in-memory store.
// Production code paths register providers via dedicated registration RPCs (TBD).
func (m *Memory) SeedProvider(id uuid.UUID, region, status string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.providers[id] = &ProviderInfo{
		ID:         id,
		Region:     region,
		Status:     status,
		LastSeenAt: time.Now(),
	}
}

// GetProvidersInRegion implements Store.
func (m *Memory) GetProvidersInRegion(ctx context.Context, region string) ([]*ProviderInfo, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var result []*ProviderInfo
	for _, provider := range m.providers {
		if provider.Region == region && provider.Status != "offline" && heardFrom(provider, time.Now()) {
			result = append(result, provider)
		}
	}
	return result, nil
}

// HealthyProviders implements Store.
func (m *Memory) HealthyProviders(context.Context) (ids []uuid.UUID, err error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for id, p := range m.providers {
		if selectable(p, time.Now()) {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

// selectable mirrors the WHERE clause of the Postgres selection queries:
// healthy, and heard from within ProviderStaleAfter.
func selectable(p *ProviderInfo, now time.Time) bool {
	return p.Status == "healthy" && heardFrom(p, now)
}

func heardFrom(p *ProviderInfo, now time.Time) bool {
	return p.LastSeenAt.After(now.Add(-ProviderStaleAfter))
}

// liveSession mirrors execLiveSession in the Postgres store.
func (m *Memory) liveSession(sessionID uuid.UUID) (*Session, error) {
	session, ok := m.sessions[sessionID]
	if !ok || !session.Live(time.Now()) {
		return nil, fmt.Errorf("session %s: %w", sessionID, ErrSessionNotLive)
	}
	return session, nil
}

// isOfKind mirrors the condition on uplink_kind in the same queries.
func isOfKind(p *ProviderInfo, kind string) bool { return kind == "" || p.Uplink.Kind == kind }

// SelectProviderForSession implements Store.
// Round-robin selection among healthy providers in region.
func (m *Memory) SelectProviderForSession(ctx context.Context, region, kind string) (uuid.UUID, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var healthy []*ProviderInfo
	for _, provider := range m.providers {
		if provider.Region == region && selectable(provider, time.Now()) && isOfKind(provider, kind) {
			healthy = append(healthy, provider)
		}
	}
	if len(healthy) == 0 {
		return uuid.Nil, fmt.Errorf("region %s: %w", region, ErrNoProvider)
	}
	// Simple round-robin: pick the one with fewest sessions
	selected := healthy[0]
	for _, p := range healthy[1:] {
		if p.SessionCount < selected.SessionCount {
			selected = p
		}
	}
	selected.SessionCount++
	return selected.ID, nil
}

// RegisterProvider implements Store. Idempotent — re-registering an
// existing provider preserves its SessionCount and replaces the rest.
// WgPublicKey is only overwritten when the new value is non-empty so a
// legacy daemon doesn't blank out a previously-registered key.
func (m *Memory) RegisterProvider(ctx context.Context, p *ProviderInfo) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if existing, ok := m.providers[p.ID]; ok {
		existing.Region = p.Region
		existing.Status = p.Status
		existing.LastSeenAt = p.LastSeenAt
		if p.WgPublicKey != "" {
			existing.WgPublicKey = p.WgPublicKey
		}
		return nil
	}
	// Copy so the caller mutating their input doesn't poke the store.
	clone := *p
	m.providers[p.ID] = &clone
	return nil
}

// InvalidateSessionsOnProviderKeyChange implements Store (#762). Mirrors the
// Postgres CTE: when the daemon re-registers with a server pubkey that differs
// from the one we already hold, every still-active session bound to that
// provider is terminated so the affected clients reconnect against the new key
// (load_or_generate_wg_private_key can mint a fresh server identity on an empty
// state-dir — see the interface doc). Must be called BEFORE RegisterProvider
// persists the new key.
func (m *Memory) InvalidateSessionsOnProviderKeyChange(ctx context.Context, providerID uuid.UUID, newKey string) (int, bool, error) {
	if strings.TrimSpace(newKey) == "" {
		return 0, false, nil // legacy daemon; nothing to compare
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	existing, ok := m.providers[providerID]
	if !ok || existing.WgPublicKey == "" {
		// First register (or a provider that never published a key):
		// no prior identity to diverge from.
		return 0, false, nil
	}
	if existing.WgPublicKey == newKey {
		return 0, false, nil // unchanged
	}
	// Key rotated — terminate every live session pinned to this provider.
	now := time.Now()
	terminated := 0
	for _, s := range m.sessions {
		if s.TerminatedAt != nil {
			continue
		}
		if s.CurrentProvider != providerID && s.PrimaryProvider != providerID {
			continue
		}
		t := now
		s.TerminatedAt = &t
		s.ExitReason = "provider_key_rotated"
		s.State = pb.VpnSessionState_VPN_SESSION_STATE_TERMINATING
		s.LastActivityAt = now
		terminated++
	}
	return terminated, true, nil
}

// SelectTopProvidersInRegion implements Store.
func (m *Memory) SelectTopProvidersInRegion(ctx context.Context, region string, limit int) ([]*ProviderProbe, error) {
	if limit <= 0 {
		limit = 3
	}
	m.mu.RLock()
	// Snapshot healthy providers in region.
	candidates := make([]*ProviderInfo, 0)
	for _, p := range m.providers {
		if p.Region == region && selectable(p, time.Now()) {
			candidates = append(candidates, p)
		}
	}
	// Snapshot candidate sets so we can release the read lock before
	// returning (callers may iterate at their own pace).
	candSnap := make(map[uuid.UUID][]*pb.IceCandidate, len(candidates))
	for _, p := range candidates {
		if cs, ok := m.candidates[p.ID]; ok {
			candSnap[p.ID] = cs
		}
	}
	m.mu.RUnlock()

	// Sort by ascending session_count (least-loaded first) — same
	// heuristic as SelectProviderForSession.
	sort.Slice(candidates, func(i, j int) bool {
		return candidates[i].SessionCount < candidates[j].SessionCount
	})
	if len(candidates) > limit {
		candidates = candidates[:limit]
	}

	out := make([]*ProviderProbe, 0, len(candidates))
	hourAgoMs := time.Now().Add(-1 * time.Hour).UnixMilli()
	for _, p := range candidates {
		probe := &ProviderProbe{
			ProviderID:  p.ID,
			WgPublicKey: p.WgPublicKey,
			Candidates:  candSnap[p.ID],
		}
		// Median RTT over the last hour of candidate-discovery samples.
		latencies := make([]uint32, 0, len(probe.Candidates))
		for _, c := range probe.Candidates {
			if c.LatencyMs > 0 && c.DiscoveredAtUnixMs >= hourAgoMs {
				latencies = append(latencies, c.LatencyMs)
			}
		}
		probe.MedianRttMs = medianUint32(latencies)
		out = append(out, probe)
	}
	return out, nil
}

// SelectProviderAcrossRegions implements Store.
//
// Memory store ignores clientIPHint (geo lookup is a postgres-side
// concern); least-loaded across regions is sufficient for tests +
// dev mode.
func (m *Memory) SelectProviderAcrossRegions(ctx context.Context, kind, clientIPHint string, exclude ...uuid.UUID) (uuid.UUID, string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var selected *ProviderInfo
	for _, p := range m.providers {
		if !selectable(p, time.Now()) || !isOfKind(p, kind) || slices.Contains(exclude, p.ID) {
			continue
		}
		if selected == nil || p.SessionCount < selected.SessionCount {
			selected = p
		}
	}
	if selected == nil {
		return uuid.Nil, "", ErrNoProvider
	}
	selected.SessionCount++
	return selected.ID, selected.Region, nil
}

// medianUint32 returns the median of the slice (0 if empty). For an
// even-length slice it averages the two middle values, matching the
// SQL definition used in the Postgres path.
func medianUint32(xs []uint32) uint32 {
	n := len(xs)
	if n == 0 {
		return 0
	}
	sorted := make([]uint32, n)
	copy(sorted, xs)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	if n%2 == 1 {
		return sorted[n/2]
	}
	return (sorted[n/2-1] + sorted[n/2]) / 2
}

// SelectAlternateProvider implements Store.
func (m *Memory) SelectAlternateProvider(ctx context.Context, region, kind string, exclude []uuid.UUID) (uuid.UUID, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	excludeSet := make(map[uuid.UUID]bool, len(exclude))
	for _, id := range exclude {
		excludeSet[id] = true
	}
	var selected *ProviderInfo
	for _, provider := range m.providers {
		if provider.Region != region || !selectable(provider, time.Now()) || !isOfKind(provider, kind) {
			continue
		}
		if excludeSet[provider.ID] {
			continue
		}
		if selected == nil || provider.SessionCount < selected.SessionCount {
			selected = provider
		}
	}
	if selected == nil {
		return uuid.Nil, fmt.Errorf("region %s without %d: %w", region, len(exclude), ErrNoProvider)
	}
	selected.SessionCount++
	return selected.ID, nil
}

// SetUplink implements Store.
func (m *Memory) SetUplink(_ context.Context, providerID uuid.UUID, u uplink.Uplink) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if p, ok := m.providers[providerID]; ok {
		p.Uplink = u
	}
	return nil
}

// UpdateProviderHealth implements Store.
func (m *Memory) UpdateProviderHealth(ctx context.Context, providerID uuid.UUID, status string, lastSeen time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	provider, exists := m.providers[providerID]
	if !exists {
		return fmt.Errorf("provider %s: %w", providerID, ErrNotFound)
	}
	provider.Status = status
	provider.LastSeenAt = lastSeen
	return nil
}

// BindProviderToSession implements Store.
func (m *Memory) BindProviderToSession(ctx context.Context, sessionID uuid.UUID, providerWgPubKey string, expect BindExpectation) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	session, err := m.liveSession(sessionID)
	if err != nil {
		return err
	}
	if (expect.ProviderID != uuid.Nil && expect.ProviderID != session.CurrentProvider) ||
		(expect.CustomerWgPublicKey != "" && expect.CustomerWgPublicKey != session.CustomerWgPublicKey) ||
		(expect.SecondKey != "" && session.SecondKeyAsk == "") {
		return fmt.Errorf("session %s: %w", sessionID, ErrSessionNotLive)
	}
	session.ProviderWgPublicKey = providerWgPubKey
	session.HasSecondKey = expect.SecondKey != ""
	m.secondKeys[sessionID] = expect.SecondKey
	session.LastActivityAt = time.Now()
	return nil
}

// TakeSecondKey implements Store.
func (m *Memory) TakeSecondKey(_ context.Context, sessionID uuid.UUID) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	session, ok := m.sessions[sessionID]
	if !ok {
		return "", fmt.Errorf("session %s: %w", sessionID, ErrNotFound)
	}
	answer := m.secondKeys[sessionID]
	delete(m.secondKeys, sessionID)
	session.SecondKeyAsk = ""
	return answer, nil
}

// BindCustomerWgKey implements Store.
func (m *Memory) BindCustomerWgKey(ctx context.Context, sessionID uuid.UUID, customerWgPubKey string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	session, err := m.liveSession(sessionID)
	if err != nil {
		return err
	}
	if session.CustomerWgPublicKey != customerWgPubKey {
		session.ProviderWgPublicKey = "" // back to the bind poll (#816)
		session.HasSecondKey = false
	}
	session.CustomerWgPublicKey = customerWgPubKey
	session.LastActivityAt = time.Now()
	return nil
}

// TerminateAllForCustomer implements Store.
func (m *Memory) TerminateAllForCustomer(ctx context.Context, customerID uuid.UUID, exitReason string, andDevices bool) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	n := 0
	for _, s := range m.sessions {
		if s.CustomerID == customerID && s.TerminatedAt == nil && (andDevices || !s.KeyID.Valid) {
			t := now
			s.TerminatedAt = &t
			s.ExitReason = exitReason
			s.LastActivityAt = now
			n++
		}
	}
	return n, nil
}

// ListUnbilledTerminatedSessions implements Store.
func (m *Memory) ListUnbilledTerminatedSessions(ctx context.Context, limit int) ([]*Session, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]*Session, 0)
	for _, s := range m.sessions {
		if s.TerminatedAt != nil && s.BilledAt == nil {
			out = append(out, s.copy())
			if limit > 0 && len(out) >= limit {
				break
			}
		}
	}
	return out, nil
}

// AddMonth implements Store.
func (m *Memory) AddMonth(_ context.Context, customerID uuid.UUID, used, after, kind string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, known := m.months[used]; known {
		return nil
	}
	from := utcToday()
	for _, one := range m.months {
		follows := one.used == after || after == "" && one.customer == customerID && one.off == nil
		if follows && one.endsOn.After(from) {
			from = one.endsOn
		}
	}
	m.months[used] = monthRow{used: used, customer: customerID, endsOn: from.AddDate(0, 0, MonthDays), kind: kind}
	return nil
}

// MonthsOpened implements Store.
func (m *Memory) MonthsOpened(_ context.Context, used []string) (int, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for n, one := range used {
		if _, known := m.months[one]; !known {
			return n, nil
		}
	}
	return len(used), nil
}

// JoinMonths implements Store.
func (m *Memory) JoinMonths(_ context.Context, customer uuid.UUID, months [][]string, kind string, back bool) ([]MonthDevice, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	write, on, err := join(m.months, months, customer, kind, back, utcToday())
	if err != nil {
		return on, err
	}
	for _, one := range write {
		m.months[one.used] = one
	}
	return on, nil
}

// TakeOffMonths implements Store.
func (m *Memory) TakeOffMonths(_ context.Context, months [][]string, which func(MonthDevice) bool) (found bool, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	all := slices.Concat(months...)
	var customer uuid.UUID
	for _, used := range all {
		if one, known := m.months[used]; known && which(one.device()) {
			customer = one.customer
		}
	}
	now, off := time.Now(), false
	for _, used := range all {
		one, known := m.months[used]
		if !known || one.customer != customer || one.endsOn.Before(utcToday()) {
			continue
		}
		if found = true; one.off == nil {
			one.off, off = &now, true
			m.months[used] = one
		}
	}
	if !off || !m.paidUntil(customer).IsZero() {
		return found, nil
	}
	for _, s := range m.sessions {
		if s.CustomerID == customer && s.TerminatedAt == nil {
			s.TerminatedAt, s.ExitReason, s.State = &now, ExitReasonTakenOff, pb.VpnSessionState_VPN_SESSION_STATE_TERMINATING
		}
	}
	return found, nil
}

// PaidUntil implements Store.
func (m *Memory) PaidUntil(_ context.Context, customerID uuid.UUID) (time.Time, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.paidUntil(customerID), nil
}

func (m *Memory) paidUntil(customerID uuid.UUID) time.Time {
	var ends []time.Time
	for _, one := range m.months {
		if one.customer == customerID && one.off == nil {
			ends = append(ends, one.endsOn)
		}
	}
	slices.SortFunc(ends, time.Time.Compare)
	return paidRun(ends, utcToday())
}

// offSince is when a customer was last taken off a month.
func (m *Memory) offSince(customerID uuid.UUID) (last time.Time) {
	for _, one := range m.months {
		if one.customer == customerID && one.off != nil && one.off.After(last) {
			last = *one.off
		}
	}
	return last
}

// SumCustomerBytesThisMonth implements Store.
func (m *Memory) SumCustomerBytesThisMonth(ctx context.Context, customerID uuid.UUID) (uint64, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	now := time.Now().UTC()
	monthStart := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	for _, one := range m.months {
		if over := one.endsOn.AddDate(0, 0, 1); one.customer == customerID && one.off == nil && over.After(monthStart) && !over.After(now) {
			monthStart = over
		}
	}
	if off := m.offSince(customerID); off.After(monthStart) {
		monthStart = off
	}
	var total uint64
	for _, s := range m.sessions {
		if s.CustomerID == customerID && !s.KeyID.Valid && !s.CreatedAt.Before(monthStart) {
			total += s.BytesIn + s.BytesOut
		}
	}
	return total, nil
}

// MarkSessionBilled implements Store.
func (m *Memory) MarkSessionBilled(ctx context.Context, sessionID uuid.UUID) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	session, ok := m.sessions[sessionID]
	if !ok {
		return fmt.Errorf("session %s: %w", sessionID, ErrNotFound)
	}
	if session.BilledAt != nil {
		return nil
	}
	now := time.Now()
	session.BilledAt = &now
	return nil
}

// ListRegions implements Store.
func (m *Memory) ListRegions(ctx context.Context) ([]*RegionSummary, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	byRegion := make(map[string]*RegionSummary)
	for _, p := range m.providers {
		s, ok := byRegion[p.Region]
		if !ok {
			s = &RegionSummary{Region: p.Region}
			byRegion[p.Region] = s
		}
		if selectable(p, time.Now()) {
			s.add(p.Uplink, 1, 1)
		} else {
			s.add(p.Uplink, 0, 1)
		}
	}
	out := make([]*RegionSummary, 0, len(byRegion))
	for _, s := range byRegion {
		if s.HealthyProviders > 0 {
			out = append(out, s)
		}
	}
	return out, nil
}

// ListAssignedSessions implements Store.
func (m *Memory) ListAssignedSessions(ctx context.Context, providerID uuid.UUID) ([]*Session, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var result []*Session
	now := time.Now()
	cutoff := now.Add(-AssignedSessionMaxAge)
	for _, session := range m.sessions {
		if !session.Live(now) {
			continue
		}
		if session.CurrentProvider != providerID {
			continue
		}
		if session.ProviderWgPublicKey != "" {
			continue // already bound
		}
		if session.CreatedAt.Before(cutoff) && session.LastActivityAt.Before(cutoff) {
			continue // abandoned bring-up — never bound, don't poll forever (#730)
		}
		result = append(result, session.copy())
	}
	return result, nil
}

// ListBoundSessions implements Store (#788 daemon-restart recovery).
//
// Mirrors the Postgres query: every non-terminated session on this provider
// with a non-empty customer key, regardless of bind state or age. No
// AssignedSessionMaxAge cutoff, no ExpiresAt check and no already-bound
// filter — the already-bound rows are precisely the live peers a daemon
// restart lost.
func (m *Memory) ListBoundSessions(ctx context.Context, providerID uuid.UUID) ([]*Session, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var result []*Session
	for _, session := range m.sessions {
		if session.TerminatedAt != nil {
			continue
		}
		if session.CurrentProvider != providerID {
			continue
		}
		if session.CustomerWgPublicKey == "" {
			continue // nothing to upsert as a WG peer
		}
		result = append(result, session.copy())
	}
	return result, nil
}

// TriggerFailover implements Store.
func (m *Memory) TriggerFailover(ctx context.Context, sessionID uuid.UUID, currentProvider, altProvider uuid.UUID) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	session, err := m.liveSession(sessionID)
	if err != nil {
		return err
	}
	session.CurrentProvider = altProvider
	session.ProviderWgPublicKey = "" // the old provider's key (#816)
	session.SecondKeyAsk, session.HasSecondKey = "", false
	delete(m.secondKeys, sessionID)
	session.FailoverCount++
	session.State = pb.VpnSessionState_VPN_SESSION_STATE_FAILING_OVER
	session.LastActivityAt = time.Now()
	return nil
}

// CreateMobileSession implements Store. (#605, #816)
func (m *Memory) CreateMobileSession(ctx context.Context, session *Session) (EndedSessions, error) {
	if session.CustomerWgPublicKey == "" {
		return EndedSessions{}, errors.New("create mobile session: no customer WireGuard key")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	provider := session.CurrentProvider

	var earlier []*Session
	var own *Session // the newest earlier one with an address on this provider
	held := make(map[string][]*Session)
	for _, s := range m.sessions {
		here := s.CurrentProvider == provider || s.PrimaryProvider == provider
		switch {
		case s.TerminatedAt != nil:
		case s.CustomerID == session.CustomerID && s.CustomerWgPublicKey == session.CustomerWgPublicKey:
			earlier = append(earlier, s)
			if here && s.InnerIP != "" && (own == nil || s.CreatedAt.After(own.CreatedAt)) {
				own = s
			}
		case here:
			held[s.InnerIP] = append(held[s.InnerIP], s)
		}
	}

	last := max(m.innerIPLast[provider], innerIPFirstY-1)
	const size = innerIPLastY - innerIPFirstY + 1
	freeY, ownFree := 0, false
	var victim *Session
	for i := 0; i < size; i++ {
		y := innerIPFirstY + (last+1-innerIPFirstY+i)%size
		ip := fmt.Sprintf("%s%d", innerIPPrefix(provider), y)
		holders := held[ip]
		if len(holders) == 0 {
			if freeY == 0 {
				freeY = y
			}
			ownFree = ownFree || (own != nil && own.InnerIP == ip)
		} else if s := holders[0]; len(holders) == 1 && s.ExpiresAt != nil &&
			s.ExpiresAt.Before(now.Add(-InnerIPReclaimAfter)) &&
			(victim == nil || s.ExpiresAt.Before(*victim.ExpiresAt)) {
			victim = s
		}
	}

	var ended EndedSessions
	switch {
	case ownFree:
		session.InnerIP = own.InnerIP // innerIPLast stays
	case freeY != 0:
		m.innerIPLast[provider] = freeY
		session.InnerIP = fmt.Sprintf("%s%d", innerIPPrefix(provider), freeY)
	case victim != nil:
		session.InnerIP = victim.InnerIP
		endSession(victim, ExitReasonInnerIPReclaimed, now)
		ended.Reclaimed = 1
	default:
		return ended, fmt.Errorf("provider %s: %w", provider, ErrFull)
	}
	for _, s := range earlier {
		endSession(s, ExitReasonReplaced, now)
	}
	ended.Replaced = len(earlier)
	return ended, m.createSession(session)
}

func endSession(s *Session, exitReason string, now time.Time) {
	s.TerminatedAt = &now
	s.ExitReason = exitReason
	s.State = pb.VpnSessionState_VPN_SESSION_STATE_TERMINATING
	s.LastActivityAt = now
}

// PersistSessionPeerConfig implements Store. Writes the resolved peer
// public key + endpoint onto the session row. Idempotent — repeated
// calls overwrite with the latest values (mobile flow may re-resolve
// the peer on $GRID re-authorization).
func (m *Memory) PersistSessionPeerConfig(ctx context.Context, sessionID uuid.UUID, peerPubKey, peerEndpoint string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	session, ok := m.sessions[sessionID]
	if !ok {
		return fmt.Errorf("session %s: %w", sessionID, ErrNotFound)
	}
	session.ProviderWgPublicKey = peerPubKey
	// Endpoint isn't a top-level field on Session; the mobile flow
	// uses ProviderWgPublicKey for the WG handshake + reads the
	// endpoint from the provider record. Keep peerEndpoint param in
	// the API for forward-compat (Postgres impl will persist it on
	// a new vpn_sessions.peer_endpoint column). For in-memory we
	// drop it — tests assert on ProviderWgPublicKey only.
	_ = peerEndpoint
	return nil
}
