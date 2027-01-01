//go:build integration

package store

import (
	"bytes"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/vpn-svc/way"
)

func TestPostgresGuests(t *testing.T) {
	p := newBusyPostgres(t)
	ctx, guests := t.Context(), way.Postgres{Pool: p.pool}
	home, customer := uuid.New(), uuid.New()
	var was *Session
	comes := func(who uuid.UUID, key byte) (id string, replaced int) {
		t.Helper()
		now := time.Now()
		ends := now.Add(time.Hour)
		was = &Session{ID: uuid.New(), CustomerID: who, Region: "de", PrimaryProvider: home, CurrentProvider: home, CreatedAt: now, LastActivityAt: now, ExpiresAt: &ends}
		ended, err := AddGuest(ctx, p.pool, was, "the home's", bytes.Repeat([]byte{key}, 32), []byte{key})
		if err != nil {
			t.Fatal(err)
		}
		return was.ID.String(), len(ended)
	}
	here := func(want ...string) {
		t.Helper()
		got, err := guests.GuestsOf(ctx, home.String())
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != len(want) {
			t.Fatalf("%v are there, not %v", got, want)
		}
	}
	first, _ := comes(customer, 1)
	g, err := guests.Guest(ctx, first)
	if err != nil || g.Computer != home.String() || g.Session != first || !bytes.Equal(g.PublicKey, bytes.Repeat([]byte{1}, 32)) || !bytes.Equal(g.SecretHash, []byte{1}) {
		t.Fatalf("%+v, %v", g, err)
	}
	// The exits that go through our server, and what they are paid, know nothing of it.
	if assigned, err := p.ListAssignedSessions(ctx, home); err != nil || len(assigned) != 0 {
		t.Errorf("a computer is told to let in a guest through our server: %v, %v", assigned, err)
	}
	second, replaced := comes(customer, 1)
	if replaced != 1 {
		t.Errorf("the same device again has ended %d of its connections", replaced)
	}
	if _, err := guests.Guest(ctx, first); !errors.Is(err, way.ErrNoDevice) {
		t.Errorf("the one before is still let in: %v", err)
	}
	third, replaced := comes(customer, 2) // another device of the same person
	other, _ := comes(uuid.New(), 3)
	here(second, third, other)
	if replaced != 0 {
		t.Error("another device of the same person is thrown out")
	}
	for _, wrong := range []string{uuid.NewString(), "x", ""} {
		if _, err := guests.Guest(ctx, wrong); !errors.Is(err, way.ErrNoDevice) {
			t.Errorf("%q: %v", wrong, err)
		}
	}
	if err := guests.GuestSeen(ctx, third); err != nil {
		t.Error(err)
	}

	// A customer whom we have stopped is out everywhere.
	if _, err := p.pool.Exec(ctx, `INSERT INTO vpn_stops (customer_id, reason, stopped_by) VALUES ($1, 'abuse', $2)`, customer, uuid.New()); err != nil {
		t.Fatal(err)
	}
	here(other)
	if _, err := p.pool.Exec(ctx, `UPDATE vpn_sessions SET expires_at = now() WHERE id = $1`, other); err != nil {
		t.Fatal(err)
	}
	here()
	last, _ := comes(uuid.New(), 4)
	here(last)
	// A connection through our server at the same computer is none of a home's guests.
	now := time.Now()
	through := &Session{ID: uuid.New(), CustomerID: uuid.New(), Region: "de", PrimaryProvider: home, CurrentProvider: home, CreatedAt: now, LastActivityAt: now}
	if err := p.CreateSession(ctx, through); err != nil {
		t.Fatal(err)
	}
	if err := guests.EndGuests(ctx, home.String()); err != nil {
		t.Fatal(err)
	}
	here()
	if s, err := p.GetSession(ctx, through.ID); err != nil || s.TerminatedAt != nil {
		t.Errorf("the no to guests has ended something else: %+v, %v", s, err)
	}
	var paid, left int
	if err := p.pool.QueryRow(ctx, `SELECT count(*) FROM vpn_sessions WHERE current_provider_id = $1 AND id <> $2 AND billed_at IS NULL`, home, through.ID).Scan(&paid); err != nil || paid != 0 {
		t.Errorf("%d connections of guests wait to be paid, %v", paid, err)
	}
	if err := forgetGuests(ctx, p.pool); err != nil {
		t.Fatal(err)
	}
	if err := p.pool.QueryRow(ctx, `SELECT count(*) FROM vpn_way_guests g JOIN vpn_sessions s ON s.id = g.session_id WHERE s.current_provider_id = $1`, home).Scan(&left); err != nil || left != 0 {
		t.Errorf("what has let in %d guests is still there, %v", left, err)
	}
}

// Homes have few places. One customer who comes again and again, each time as another device, holds three.
func TestPostgresOneCustomerDoesNotTakeEveryPlace(t *testing.T) {
	p := newBusyPostgres(t)
	ctx, guests := t.Context(), way.Postgres{Pool: p.pool}
	home, customer, another := uuid.New(), uuid.New(), uuid.New()
	comes := func(who uuid.UUID, key byte) (id string, ended []string) {
		t.Helper()
		now := time.Now()
		ends := now.Add(time.Hour)
		s := &Session{ID: uuid.New(), CustomerID: who, Region: "de", PrimaryProvider: home, CurrentProvider: home, CreatedAt: now, LastActivityAt: now, ExpiresAt: &ends}
		ended, err := AddGuest(ctx, p.pool, s, "the home's", bytes.Repeat([]byte{key}, 32), []byte{key})
		if err != nil {
			t.Fatal(err)
		}
		return s.ID.String(), ended
	}
	stays, _ := comes(another, 200)
	var all []string
	for i := range 20 {
		id, ended := comes(customer, byte(i))
		if i < 3 && len(ended) > 0 || i >= 3 && !slices.Equal(ended, all[i-3:i-2]) {
			t.Fatalf("number %d has ended %v of %v", i, ended, all)
		}
		all = append(all, id)
	}
	got, err := guests.GuestsOf(ctx, home.String())
	want := append([]string{stays}, all[17:]...)
	slices.Sort(got)
	slices.Sort(want)
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("%v are there, not %v, %v", got, want, err)
	}
}

func TestPostgresTheOwnersNoAndTheTimeOfSharing(t *testing.T) {
	p := newBusyPostgres(t)
	ctx, guests, home, account := t.Context(), way.Postgres{Pool: p.pool}, uuid.NewString(), uuid.NewString()
	is := func(want bool) {
		t.Helper()
		if off, err := guests.IsOff(ctx, home); err != nil || off != want {
			t.Errorf("off is %v, %v", off, err)
		}
	}
	is(false)
	for range 2 {
		if err := guests.SwitchOff(ctx, home); err != nil {
			t.Fatal(err)
		}
	}
	is(true)
	if err := guests.HasHeard(ctx, home); err != nil {
		t.Fatal(err)
	}
	is(false)

	another := uuid.NewString()
	for computer, d := range map[string]time.Duration{home: 20 * time.Hour, another: 2 * time.Hour} {
		if err := guests.Shared(ctx, account, computer, d); err != nil {
			t.Fatal(err)
		}
	}
	since := func(want time.Duration) {
		t.Helper()
		if d, err := guests.SharedSince(ctx, account, 7); err != nil || d != want {
			t.Errorf("%v, %v: it has to be %v", d, err, want)
		}
	}
	since(20 * time.Hour) // two computers side by side are not longer there than one
	if err := guests.Shared(ctx, account, home, 20*time.Hour); err != nil {
		t.Fatal(err)
	}
	since(24 * time.Hour) // a day has no more
	if _, err := p.pool.Exec(ctx, `UPDATE vpn_way_shared SET day = day - 7 WHERE computer_id = $1`, home); err != nil {
		t.Fatal(err)
	}
	since(2 * time.Hour)
	if _, err := p.pool.Exec(ctx, `UPDATE vpn_way_shared SET day = day - 2 WHERE computer_id = $1`, home); err != nil {
		t.Fatal(err)
	}
	if err := forgetGuests(ctx, p.pool); err != nil {
		t.Fatal(err)
	}
	var rows int
	if err := p.pool.QueryRow(ctx, `SELECT count(*) FROM vpn_way_shared WHERE account_id = $1`, account).Scan(&rows); err != nil || rows != 1 {
		t.Errorf("%d days are kept, %v", rows, err)
	}
	if _, err := guests.RemoveAll(ctx, account); err != nil {
		t.Fatal(err)
	}
	since(0)
}
