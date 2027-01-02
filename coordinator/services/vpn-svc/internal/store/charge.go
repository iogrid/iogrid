package store

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	pb "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/vpn/v1"
)

// Why only the connection of a signed-in device ends (docs/contracts/account-app-v1.md).
const (
	ExitReasonBalanceEmpty  = "balance_empty"
	ExitReasonAccountFrozen = "account_frozen"
	ExitReasonKeyEnded      = "key_ended"
)

const (
	// mostBytes is as much as billing-svc takes of one connection (mostOfAConnection there).
	mostBytes = 1 << 50
	// mostToCharge is how many connections one round looks at. The next round takes others.
	mostToCharge = 2000
)

// Use is what the connection of a signed-in device has used since it began, as its computer has measured it, or the
// device itself where no computer has.
type Use struct {
	Session, Customer, Key uuid.UUID
	Bytes                  int64 // both directions
	Charged                int64 // what billing-svc has counted of it
	ThroughHome            bool
}

// ToCharge returns the connections of signed-in devices that run, and those that are over and have used more than was
// counted. They come in no order, so that a round that is cut off does not always miss the same ones.
func (p *Postgres) ToCharge(ctx context.Context) ([]Use, error) {
	all, err := list[Use](ctx, p.pool, `
		SELECT id, customer_id, key_id, bytes, charged_bytes, through_home FROM (
			SELECT s.id, s.customer_id, s.key_id, s.charged_bytes, s.through_home,
			       GREATEST(LEAST(COALESCE(m.bytes, s.bytes_in::numeric + s.bytes_out), $1), 0)::bigint AS bytes,
			       s.terminated_at IS NULL AND (s.expires_at IS NULL OR s.expires_at > now()) AS runs
			  FROM vpn_sessions s
			  LEFT JOIN LATERAL (SELECT SUM(v.bytes_in::numeric + v.bytes_out) AS bytes FROM vpn_traffic v WHERE v.session_id = s.id) m ON true
			 WHERE s.key_id IS NOT NULL) one
		 WHERE runs OR bytes > charged_bytes
		 ORDER BY random() LIMIT $2`, int64(mostBytes), mostToCharge)
	if err != nil {
		return nil, fmt.Errorf("list what is to be charged: %w", err)
	}
	return all, nil
}

// Charged notes how much of a connection billing-svc has counted, and ends the connection when there is a reason. It is
// true when it has ended now.
func (p *Postgres) Charged(ctx context.Context, session uuid.UUID, bytes int64, end string) (bool, error) {
	if _, err := p.pool.Exec(ctx, `
		UPDATE vpn_sessions SET charged_bytes = $2 WHERE id = $1 AND charged_bytes < $2 AND key_id IS NOT NULL`, session, bytes); err != nil {
		return false, fmt.Errorf("note what is charged: %w", err)
	}
	if end == "" {
		return false, nil
	}
	done, err := p.pool.Exec(ctx, `
		UPDATE vpn_sessions SET terminated_at = now(), exit_reason = $2, state = 'TERMINATING', last_activity_at = now()
		 WHERE id = $1 AND terminated_at IS NULL`, session, end)
	if err != nil {
		return false, fmt.Errorf("end a connection that nothing pays for: %w", err)
	}
	return done.RowsAffected() == 1, nil
}

// ToCharge: without a database no computer measures, and only the word of the device counts.
func (m *Memory) ToCharge(context.Context) ([]Use, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var all []Use
	for _, s := range m.sessions {
		bytes := int64(min(s.BytesIn+s.BytesOut, mostBytes))
		runs := s.TerminatedAt == nil && (s.ExpiresAt == nil || s.ExpiresAt.After(time.Now()))
		if s.KeyID.Valid && (runs || bytes > s.ChargedBytes) {
			all = append(all, Use{s.ID, s.CustomerID, s.KeyID.UUID, bytes, s.ChargedBytes, s.ThroughHome})
		}
	}
	return all, nil
}

// Charged implements Store.
func (m *Memory) Charged(_ context.Context, session uuid.UUID, bytes int64, end string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[session]
	if !ok {
		return false, fmt.Errorf("session %s: %w", session, ErrNotFound)
	}
	s.ChargedBytes = max(s.ChargedBytes, bytes)
	if end == "" || s.TerminatedAt != nil {
		return false, nil
	}
	now := time.Now()
	s.TerminatedAt, s.ExitReason, s.State = &now, end, pb.VpnSessionState_VPN_SESSION_STATE_TERMINATING
	return true, nil
}
