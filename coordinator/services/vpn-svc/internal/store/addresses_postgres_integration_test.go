//go:build integration

package store

import (
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
)

// fullExit is an exit that has no address left. Each of its connections is ten hours old, and a minute ago it was told of
// and had shaken hands.
type fullExit struct {
	*testing.T
	tr   *Traffic
	p    *Postgres
	id   uuid.UUID
	held map[int]uuid.UUID // the connection with the address .y
}

func newFullExit(t *testing.T) fullExit {
	t.Helper()
	tr, p, id, _ := traffic(t)
	e := fullExit{T: t, tr: tr, p: p, id: id, held: map[int]uuid.UUID{}}
	e.do(`WITH s AS (
			INSERT INTO vpn_sessions (id, customer_id, region, primary_provider_id, current_provider_id, state, customer_wg_public_key, inner_ip,
			                          created_at, last_activity_at, expires_at)
			SELECT gen_random_uuid(), gen_random_uuid(), 'de-frankfurt', $1, $1, 'ACTIVE', 'key ' || y, ($2::text || y)::inet,
			       now() - interval '10 hours', now() - interval '10 hours', now() + interval '14 hours'
			FROM generate_series($3::int, $4::int) y RETURNING id
		)
		INSERT INTO vpn_traffic (session_id, provider_id, run, bytes_in, bytes_out, handshake_at, last_at)
		SELECT id, $1, gen_random_uuid(), 100, 1000, now() - interval '1 minute', now() - interval '1 minute' FROM s`,
		id, innerIPPrefix(id), innerIPFirstY, innerIPLastY)
	rows, err := p.pool.Query(t.Context(), `SELECT id, split_part(host(inner_ip), '.', 4)::int FROM vpn_sessions`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var session uuid.UUID
		var y int
		if err := rows.Scan(&session, &y); err != nil {
			t.Fatal(err)
		}
		e.held[y] = session
	}
	if rows.Err() != nil || len(e.held) != innerIPPoolSize {
		t.Fatal(len(e.held), rows.Err())
	}
	return e
}

func (e fullExit) do(sql string, args ...any) {
	e.Helper()
	if _, err := e.p.pool.Exec(e.Context(), sql, args...); err != nil {
		e.Fatal(err)
	}
}

// reports has the exit say that it is there, and nothing of any connection: as after a new start of its program.
func (e fullExit) reports() {
	e.Helper()
	add(e.T, e.tr, e.id, uuid.New(), 0)
}

// takes is the address that a new device gets, .0 when there is none.
func (e fullExit) takes() (y int) {
	e.Helper()
	s := mobileSession(e.id, uuid.New(), uuid.NewString())
	ended, err := e.p.CreateMobileSession(e.Context(), s)
	if errors.Is(err, ErrFull) {
		if n := e.p.count(e.T, `terminated_at IS NOT NULL`); n != 0 {
			e.Errorf("nobody got an address, and %d connections were ended", n)
		}
		return 0
	}
	if err != nil {
		e.Fatal(err)
	}
	if _, err := fmt.Sscanf(s.InnerIP, innerIPPrefix(e.id)+"%d", &y); err != nil {
		e.Fatal(s.InnerIP, err)
	}
	before, err := e.p.GetSession(e.Context(), e.held[y])
	if err != nil {
		e.Fatal(err)
	}
	if ended != (EndedSessions{Reclaimed: 1}) || before.TerminatedAt == nil || before.ExitReason != ExitReasonInnerIPReclaimed {
		e.Errorf("ended %+v; the one before: %v, %q", ended, before.TerminatedAt, before.ExitReason)
	}
	return y
}

// Each case changes one of the 252 connections, $1, and says whether a new one may have its address.
func TestPostgresFullExit_OnlyADeadConnectionGivesUpItsAddress(t *testing.T) {
	const y = 50
	const notTold = `WITH t AS (DELETE FROM vpn_traffic WHERE session_id = $1) UPDATE vpn_sessions SET `
	for name, c := range map[string]struct {
		change string
		dead   bool
	}{
		"not told of for 31 minutes":                 {`UPDATE vpn_traffic SET last_at = now() - interval '31 minutes' WHERE session_id = $1`, true},
		"not told of for 29 minutes":                 {`UPDATE vpn_traffic SET last_at = now() - interval '29 minutes' WHERE session_id = $1`, false},
		"told of, the last handshake 7 hours ago":    {`UPDATE vpn_traffic SET handshake_at = now() - interval '7 hours' WHERE session_id = $1`, true},
		"told of, the last handshake 5 hours ago":    {`UPDATE vpn_traffic SET handshake_at = now() - interval '5 hours' WHERE session_id = $1`, false},
		"told of, and never a handshake":             {`UPDATE vpn_traffic SET handshake_at = NULL WHERE session_id = $1`, true},
		"never told of":                              {`DELETE FROM vpn_traffic WHERE session_id = $1`, true},
		"never told of, and 29 minutes old":          {notTold + `created_at = now() - interval '29 minutes', last_activity_at = now() - interval '29 minutes' WHERE id = $1`, false},
		"never told of, and a sign of life just now": {notTold + `last_activity_at = now() WHERE id = $1`, false},
		"another one with its key is in use":         {notTold + `customer_wg_public_key = 'key 51' WHERE id = $1`, false},
		"expired 8 days ago, and in use":             {`UPDATE vpn_sessions SET expires_at = now() - interval '8 days' WHERE id = $1`, false},
		"has moved to another exit":                  {notTold + `current_provider_id = gen_random_uuid() WHERE id = $1`, false},
		"has moved, and expired 8 days ago":          {notTold + `current_provider_id = gen_random_uuid(), expires_at = now() - interval '8 days' WHERE id = $1`, true},
		"a second one holds the same address": {`WITH t AS (DELETE FROM vpn_traffic WHERE session_id = $1)
			INSERT INTO vpn_sessions (id, customer_id, region, primary_provider_id, current_provider_id, state, customer_wg_public_key, inner_ip, expires_at)
			SELECT gen_random_uuid(), gen_random_uuid(), region, primary_provider_id, gen_random_uuid(), state, 'key', inner_ip, expires_at FROM vpn_sessions WHERE id = $1`, false},
		"so many new starts of the exit that no report of it is taken": {`WITH t AS (UPDATE vpn_traffic SET last_at = now() - interval '1 hour' WHERE session_id = $1)
			INSERT INTO vpn_traffic (session_id, provider_id, run, bytes_in, bytes_out, last_at)
			SELECT session_id, provider_id, gen_random_uuid(), 0, 0, now() - interval '1 hour' FROM vpn_traffic, generate_series(2, 100) WHERE session_id = $1`, false},
	} {
		t.Run(name, func(t *testing.T) {
			e, want := newFullExit(t), 0
			e.reports()
			if got := e.takes(); got != 0 {
				t.Fatalf("all are in use, and .%d was taken", got)
			}
			e.do(c.change, e.held[y])
			if c.dead {
				want = y
			}
			if got := e.takes(); got != want {
				t.Errorf("a new device got .%d, want .%d", got, want)
			}
		})
	}
}

// While the exit says nothing nobody knows which connections are dead: its way to us may be broken, and not theirs to it.
func TestPostgresFullExit_ASilentExitKeepsAllItsConnections(t *testing.T) {
	e := newFullExit(t)
	e.do(`UPDATE vpn_traffic SET last_at = now() - interval '8 hours', handshake_at = now() - interval '9 hours'`)
	if got := e.takes(); got != 0 {
		t.Errorf("it has never reported, and .%d was taken", got)
	}
	e.reports()
	e.do(`UPDATE vpn_traffic_hours SET last_at = now() - interval '6 minutes'`)
	if got := e.takes(); got != 0 {
		t.Errorf("its last report is 6 minutes old, and .%d was taken", got)
	}
	e.reports()
	if got := e.takes(); got == 0 {
		t.Error("it reports again, and nobody got an address")
	}
}

func TestPostgresFullExit_TheLongestDeadGoesFirst(t *testing.T) {
	e := newFullExit(t)
	e.reports()
	e.do(`UPDATE vpn_traffic SET handshake_at = now() - interval '7 hours' WHERE session_id = $1`, e.held[50])
	e.do(`UPDATE vpn_traffic SET handshake_at = now() - interval '9 hours', last_at = now() - interval '8 hours' WHERE session_id = $1`, e.held[60])
	e.do(`WITH t AS (DELETE FROM vpn_traffic WHERE session_id = $1)
		UPDATE vpn_sessions SET created_at = now() - interval '8 hours', last_activity_at = now() - interval '8 hours' WHERE id = $1`, e.held[70])
	if got, want := []int{e.takes(), e.takes(), e.takes()}, []int{60, 70, 50}; !slices.Equal(got, want) {
		t.Errorf("taken %v, want %v", got, want)
	}
	if _, err := e.p.CreateMobileSession(t.Context(), mobileSession(e.id, uuid.New(), custKey1)); !errors.Is(err, ErrFull) {
		t.Errorf("a fourth one got %v, want %v", err, ErrFull)
	}
}

// What a signed-in device has used is charged to the last byte, whoever gets its address.
func TestPostgresFullExit_WhoLosesTheAddressPaysAsWithEveryEnd(t *testing.T) {
	e := newFullExit(t)
	e.reports()
	device := ofADevice()
	e.do(`UPDATE vpn_sessions SET key_id = $2, charged_bytes = 400 WHERE id = $1`, e.held[50], device)
	e.do(`UPDATE vpn_traffic SET last_at = now() - interval '8 hours' WHERE session_id = $1`, e.held[50])
	before, err := e.p.ToCharge(t.Context())
	if err != nil || len(before) != 1 || before[0].Bytes != 1100 || before[0].Charged != 400 {
		t.Fatalf("while it ran: %+v, %v", before, err)
	}
	if got := e.takes(); got != 50 {
		t.Fatalf("taken .%d, want .50", got)
	}
	after, err := e.p.ToCharge(t.Context())
	if err != nil || !slices.Equal(after, before) {
		t.Errorf("after its end: %+v, %v\nwant          %+v", after, err, before)
	}
	if _, err := e.p.Charged(t.Context(), e.held[50], 1100, ""); err != nil {
		t.Fatal(err)
	}
	if left, err := e.p.ToCharge(t.Context()); err != nil || len(left) != 0 {
		t.Errorf("when all is charged: %+v, %v", left, err)
	}
}

func TestTraffic_AddressesLeft(t *testing.T) {
	e, empty := newFullExit(t), uuid.New()
	e.do(`INSERT INTO vpn_providers (id, region, status, last_seen_at) VALUES ($1, 'it-milan', 'healthy', now()),
		(gen_random_uuid(), 'it-milan', 'offline', now()), (gen_random_uuid(), 'it-milan', 'healthy', now() - $2::interval)`, empty, ProviderStaleAfter+time.Minute)
	left := func(when string, want int) {
		t.Helper()
		got, err := e.tr.AddressesLeft(t.Context())
		if all := []Left{{e.id, "de-frankfurt", want}, {empty, "it-milan", innerIPPoolSize}}; err != nil || !slices.Equal(got, all) {
			t.Errorf("%s: %+v, %v\nwant %+v", when, got, err, all)
		}
	}
	e.reports()
	left("all are in use", 0)
	e.do(`UPDATE vpn_traffic SET last_at = now() - interval '8 hours' WHERE session_id = ANY($1)`, []uuid.UUID{e.held[50], e.held[60]})
	left("two are dead", 2)
	e.do(`UPDATE vpn_sessions SET terminated_at = now() WHERE id = ANY($1)`, []uuid.UUID{e.held[70], e.held[71], e.held[72]})
	left("and three have ended", 5)
	if _, _, err := connect(t.Context(), e.p, e.id); err != nil {
		t.Fatal(err)
	}
	left("a new one", 4)
}

func TestPostgresSelectProviderAcrossRegions_NeverAnExcludedOne(t *testing.T) {
	_, p, first, _ := traffic(t)
	for range 2 {
		if id, region, err := p.SelectProviderAcrossRegions(t.Context(), "", ""); err != nil || id != first || region != "de-frankfurt" {
			t.Errorf("%v in %q, %v; want %v", id, region, err, first)
		}
	}
	if id, _, err := p.SelectProviderAcrossRegions(t.Context(), "", "", uuid.New(), first); !errors.Is(err, ErrNoProvider) {
		t.Errorf("%v, %v; want %v", id, err, ErrNoProvider)
	}
}
