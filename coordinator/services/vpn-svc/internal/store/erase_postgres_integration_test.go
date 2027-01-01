//go:build integration

package store

import (
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/vpn-svc/way"
	"github.com/iogrid/iogrid/coordinator/shared/erasetest"
)

// After it nothing says whose the connections of a customer were, and what their computers have carried is still there.
func TestErase_NothingSaysWhoseItWas(t *testing.T) {
	tr, p, machine, connect := traffic(t)
	ctx, e, ann, bob := t.Context(), NewEraser(p.pool), uuid.New(), uuid.New()
	running, ended, old, his := connect(ann), connect(ann), connect(ann), connect(bob)
	now := time.Now()
	for n, id := range []uuid.UUID{running, ended, old, his} {
		of := "of-ann"
		if id == his {
			of = "of-bob"
		}
		if _, err := p.pool.Exec(ctx, `UPDATE vpn_sessions SET customer_wg_public_key = $2::text || id::text, client_public_key = $2::text, inner_ip = $3, mlkem768_key = $2::text, mlkem768_answer = $2::text,
			payment_authorization = jsonb_build_object('signed', $2::text), bytes_out = 7, created_at = created_at - $4::int * interval '1 day' WHERE id = $1`,
			id, of, fmt.Sprintf("10.66.0.%d", n+1), map[uuid.UUID]int{old: 3}[id]); err != nil {
			t.Fatal(err)
		}
		if _, err := p.pool.Exec(ctx, `INSERT INTO vpn_session_escrow (session_id, customer_id, wallet_address, escrowed_grid_atomic, max_grid_per_min_atomic, nonce)
			SELECT id, customer_id, 'w', 1, 1, 'n' FROM vpn_sessions WHERE id = $1`, id); err != nil {
			t.Fatal(err)
		}
		add(t, tr, machine, uuid.New(), 1, Measured{SessionID: id, BytesIn: 5, BytesOut: 7, HandshakeAt: &now})
	}
	if err := p.TerminateSession(ctx, ended, ExitReasonTakenOff); err != nil {
		t.Fatal(err)
	}
	for used, ends := range map[string]int{"a": -1, "b": 5} {
		if _, err := p.pool.Exec(ctx, `INSERT INTO vpn_months (used, customer_id, ends_on, off_at, kind) VALUES (repeat($1, 64), $2, (now() AT TIME ZONE 'UTC')::date + $3::int, CASE WHEN $3 < 0 THEN now() END, 'android')`, used, ann, ends); err != nil {
			t.Fatal(err)
		}
	}
	stops, admin := NewStops(p.pool), uuid.New()
	if _, err := stops.Stop(ctx, ann, admin, "a mistake"); err != nil {
		t.Fatal(err)
	}
	if _, err := stops.Lift(ctx, ann, admin); err != nil {
		t.Fatal(err)
	}

	for call, want := range []bool{true, false} {
		if found, _, err := e.Erase(ctx, ann); err != nil || found != want {
			t.Fatalf("erase %d: %v, %v; want %v", call+1, found, err, want)
		}
	}
	erasetest.Forgotten(t, p.pool, map[string]string{
		"vpn_months": ann.String() + " her paid month runs, and whoever knows only her number must not end it",
	}, ann.String(), "of-ann")

	if until, err := p.PaidUntil(ctx, ann); err != nil || until.IsZero() {
		t.Errorf("her month is gone: %s, %v", until, err)
	}
	var months int
	if err := p.pool.QueryRow(ctx, `SELECT count(*) FROM vpn_months WHERE customer_id = $1 OR used = repeat('a', 64) AND (off_at IS NOT NULL OR kind <> '')`, ann).Scan(&months); err != nil || months != 1 {
		t.Errorf("%d months say something of her, %v; want the one that runs", months, err)
	}

	type row struct {
		customer uuid.UUID
		clean    bool
	}
	look := func(id uuid.UUID) (r row) {
		t.Helper()
		if err := p.pool.QueryRow(ctx, `SELECT s.customer_id, s.customer_wg_public_key IS NULL AND s.client_public_key IS NULL AND s.inner_ip IS NULL AND s.payment_authorization IS NULL
			AND s.mlkem768_key IS NULL AND s.mlkem768_answer IS NULL AND s.exit_reason IS NULL AND e.customer_id = s.customer_id
			AND s.terminated_at IS NOT NULL AND s.forgotten_at IS NULL AND s.billed_at IS NULL AND s.bytes_out = 7
			FROM vpn_sessions s JOIN vpn_session_escrow e ON e.session_id = s.id WHERE s.id = $1`, id).Scan(&r.customer, &r.clean); err != nil {
			t.Fatal(err)
		}
		return r
	}
	a, b, c := look(running), look(ended), look(old)
	if !a.clean || !b.clean || !c.clean {
		t.Errorf("too much is gone, or too little: %+v %+v %+v", a, b, c)
	}
	if a.customer != b.customer || a.customer == c.customer {
		t.Errorf("the numbers %s and %s of one day, %s of another; want the same only for the first two", a.customer, b.customer, c.customer)
	}
	if got := look(his); got.customer != bob || got.clean {
		t.Errorf("another customer has lost something: %+v", got)
	}

	// The owner of the computer still gets what it has carried.
	due, err := p.ListUnbilledTerminatedSessions(ctx, 10)
	if err != nil || len(due) != 3 {
		t.Errorf("%d connections are still to be counted, %v; want 3", len(due), err)
	}
	// And its computer hears of none of hers any more.
	bound, err := p.ListAssignedSessions(ctx, machine)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range bound {
		if s.ID != his {
			t.Errorf("a connection of hers goes on: %s", s.ID)
		}
	}
}

// Somebody who goes out through a home is out there, and nothing stays of what has let him in.
func TestErase_AGuestAtAHome(t *testing.T) {
	p := newBusyPostgres(t)
	ctx, e, homes := t.Context(), NewEraser(p.pool), way.Postgres{Pool: p.pool}
	home, ann, bob := uuid.New(), uuid.New(), uuid.New()
	comes := func(who uuid.UUID, key string) string {
		t.Helper()
		now := time.Now()
		ends := now.Add(time.Hour)
		s := &Session{ID: uuid.New(), CustomerID: who, Region: "de", PrimaryProvider: home, CurrentProvider: home, CreatedAt: now, LastActivityAt: now, ExpiresAt: &ends}
		if _, err := AddGuest(ctx, p.pool, s, "the home's", []byte(strings.Repeat(key, 32)), []byte("secret of "+key)); err != nil {
			t.Fatal(err)
		}
		return s.ID.String()
	}
	hers, second, his := comes(ann, "a"), comes(ann, "b"), comes(bob, "c")

	found, guests, err := e.Erase(ctx, ann)
	slices.Sort(guests)
	want := []string{hers, second}
	slices.Sort(want)
	if err != nil || !found || !slices.Equal(guests, want) {
		t.Errorf("erased: %v, guests %v, %v; want %v", found, guests, err, want)
	}
	if here, err := homes.GuestsOf(ctx, home.String()); err != nil || !slices.Equal(here, []string{his}) {
		t.Errorf("%v go out through the home, %v; want only %s", here, err, his)
	}
	for _, id := range want {
		if _, err := homes.Guest(ctx, id); !errors.Is(err, way.ErrNoDevice) {
			t.Errorf("she is still let in: %v", err)
		}
	}
	erasetest.Forgotten(t, p.pool, nil, ann.String(), hex.EncodeToString([]byte(strings.Repeat("a", 32))), hex.EncodeToString([]byte("secret of b")))
	if found, guests, err := e.Erase(ctx, ann); err != nil || found || len(guests) != 0 {
		t.Errorf("once more: %v, %v, %v", found, guests, err)
	}
}

// A stop that holds and a month that runs are not hers to take away, nor anybody's who knows her number.
func TestErase_AStopGoesWhenItHasEnded(t *testing.T) {
	_, p, _, _ := traffic(t)
	ctx, e, stops, ann, admin := t.Context(), NewEraser(p.pool), NewStops(p.pool), uuid.New(), uuid.New()
	if _, err := stops.Stop(ctx, ann, admin, "spam"); err != nil {
		t.Fatal(err)
	}
	if found, _, err := e.Erase(ctx, ann); err != nil || found {
		t.Errorf("erased: %v, %v", found, err)
	}
	if is, err := stops.Of(ctx, ann); err != nil || is == nil {
		t.Fatalf("the stop is gone: %v", err)
	}
	if _, err := stops.Lift(ctx, ann, admin); err != nil {
		t.Fatal(err)
	}
	if found, _, err := e.Erase(ctx, ann); err != nil || !found {
		t.Errorf("erased: %v, %v", found, err)
	}
	if all, err := stops.All(ctx, ann); err != nil || len(all) != 0 {
		t.Errorf("%d stops of her, %v", len(all), err)
	}
}

// Her month goes on with her next connection, and the free share begins anew.
func TestErase_TheNumberCanComeBack(t *testing.T) {
	_, p, _, connect := traffic(t)
	ctx, ann := t.Context(), uuid.New()
	connect(ann)
	if err := p.AddMonth(ctx, ann, strings.Repeat("c", 64), "", "android"); err != nil {
		t.Fatal(err)
	}
	before, err := p.PaidUntil(ctx, ann)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := NewEraser(p.pool).Erase(ctx, ann); err != nil {
		t.Fatal(err)
	}
	connect(ann)
	if after, err := p.PaidUntil(ctx, ann); err != nil || !after.Equal(before) {
		t.Errorf("paid until %s, %v; before it was %s", after, err, before)
	}
	if on, err := p.JoinMonths(ctx, ann, [][]string{{strings.Repeat("c", 64)}}, "android", false); err != nil || len(on) != 1 {
		t.Errorf("%d devices on the month, %v; want hers", len(on), err)
	}
}
