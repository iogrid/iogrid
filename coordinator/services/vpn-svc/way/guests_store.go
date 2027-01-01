package way

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// exitHomeClosed is why the connection of a guest has ended when the home is there for nobody any more.
const exitHomeClosed = "home_closed"

// stillCounts is a connection of a guest that is not over, and whose customer may use the VPN.
const stillCounts = `s.terminated_at IS NULL AND s.expires_at > now()
	AND NOT EXISTS (SELECT FROM vpn_stops x WHERE x.customer_id = s.customer_id AND x.ended_at IS NULL)`

// Guest implements [Guests], as do the ones below.
func (p Postgres) Guest(ctx context.Context, session string) (g Guest, err error) {
	if uuid.Validate(session) != nil {
		return g, ErrNoDevice
	}
	err = p.Pool.QueryRow(ctx, `
		SELECT s.id::text, s.current_provider_id::text, g.public_key, g.secret_hash
		  FROM vpn_way_guests g JOIN vpn_sessions s ON s.id = g.session_id
		 WHERE g.session_id = $1 AND `+stillCounts, session).Scan(&g.Session, &g.Computer, &g.PublicKey, &g.SecretHash)
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrNoDevice
	}
	return g, err
}

func (p Postgres) GuestsOf(ctx context.Context, computer string) ([]string, error) {
	rows, err := p.Pool.Query(ctx, `
		SELECT s.id::text FROM vpn_way_guests g JOIN vpn_sessions s ON s.id = g.session_id
		 WHERE s.current_provider_id = $1 AND `+stillCounts, computer)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

func (p Postgres) GuestSeen(ctx context.Context, session string) error {
	_, err := p.Pool.Exec(ctx, `UPDATE vpn_sessions SET last_activity_at = now() WHERE id = $1 AND terminated_at IS NULL`, session)
	return err
}

func (p Postgres) EndGuests(ctx context.Context, computer string) error {
	_, err := p.Pool.Exec(ctx, `
		UPDATE vpn_sessions SET terminated_at = now(), last_activity_at = now(), state = 'TERMINATING', exit_reason = $2
		 WHERE current_provider_id = $1 AND terminated_at IS NULL AND id IN (SELECT session_id FROM vpn_way_guests)`, computer, exitHomeClosed)
	return err
}

func (p Postgres) SwitchOff(ctx context.Context, computer string) error {
	_, err := p.Pool.Exec(ctx, `INSERT INTO vpn_way_offs (computer_id) VALUES ($1) ON CONFLICT (computer_id) DO UPDATE SET at = now()`, computer)
	return err
}

func (p Postgres) HasHeard(ctx context.Context, computer string) error {
	_, err := p.Pool.Exec(ctx, `DELETE FROM vpn_way_offs WHERE computer_id = $1`, computer)
	return err
}

func (p Postgres) IsOff(ctx context.Context, computer string) (off bool, err error) {
	err = p.Pool.QueryRow(ctx, `SELECT EXISTS (SELECT FROM vpn_way_offs WHERE computer_id = $1)`, computer).Scan(&off)
	return off, err
}

func (p Postgres) Shared(ctx context.Context, account, computer string, d time.Duration) error {
	_, err := p.Pool.Exec(ctx, `
		INSERT INTO vpn_way_shared AS s (account_id, computer_id, day, seconds)
		VALUES ($1, $2, (now() AT TIME ZONE 'UTC')::date, LEAST($3::int, 86400))
		ON CONFLICT (account_id, computer_id, day) DO UPDATE SET seconds = LEAST(s.seconds + EXCLUDED.seconds, 86400)`,
		account, computer, int(d.Seconds()))
	return err
}

func (p Postgres) SharedSince(ctx context.Context, account string, days int) (time.Duration, error) {
	var seconds int64
	err := p.Pool.QueryRow(ctx, `
		SELECT COALESCE(max(one), 0) FROM (
			SELECT sum(seconds) AS one FROM vpn_way_shared
			 WHERE account_id = $1 AND day > (now() AT TIME ZONE 'UTC')::date - $2::int GROUP BY computer_id) each`, account, days).Scan(&seconds)
	return time.Duration(seconds) * time.Second, err
}

// MemoryGuests is for tests.
type MemoryGuests struct {
	mu     sync.Mutex
	all    []Guest
	off    map[string]bool
	shared map[[2]string]time.Duration
	seen   int
}

// Add lets a guest in.
func (m *MemoryGuests) Add(g Guest) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.all = append(m.all, g)
}

// End ends the connection of one guest.
func (m *MemoryGuests) End(session string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.all = slices.DeleteFunc(m.all, func(g Guest) bool { return g.Session == session })
}

func (m *MemoryGuests) Guest(_ context.Context, session string) (Guest, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if at := slices.IndexFunc(m.all, func(g Guest) bool { return g.Session == session }); at >= 0 {
		return m.all[at], nil
	}
	return Guest{}, ErrNoDevice
}

func (m *MemoryGuests) GuestsOf(_ context.Context, computer string) (ids []string, _ error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, g := range m.all {
		if g.Computer == computer {
			ids = append(ids, g.Session)
		}
	}
	return ids, nil
}

func (m *MemoryGuests) GuestSeen(context.Context, string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.seen++
	return nil
}

func (m *MemoryGuests) EndGuests(_ context.Context, computer string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.all = slices.DeleteFunc(m.all, func(g Guest) bool { return g.Computer == computer })
	return nil
}

func (m *MemoryGuests) SwitchOff(_ context.Context, computer string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.off == nil {
		m.off = map[string]bool{}
	}
	m.off[computer] = true
	return nil
}

func (m *MemoryGuests) HasHeard(_ context.Context, computer string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.off, computer)
	return nil
}

func (m *MemoryGuests) IsOff(_ context.Context, computer string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.off[computer], nil
}

func (m *MemoryGuests) Shared(_ context.Context, account, computer string, d time.Duration) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.shared == nil {
		m.shared = map[[2]string]time.Duration{}
	}
	m.shared[[2]string{account, computer}] += d
	return nil
}

func (m *MemoryGuests) SharedSince(_ context.Context, account string, _ int) (most time.Duration, _ error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for who, d := range m.shared {
		if who[0] == account {
			most = max(most, d)
		}
	}
	return most, nil
}
