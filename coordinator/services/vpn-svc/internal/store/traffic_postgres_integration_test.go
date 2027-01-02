//go:build integration

package store

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
)

// traffic is a database with one computer, and a function that opens a connection to it.
func traffic(t *testing.T) (*Traffic, *Postgres, uuid.UUID, func(customer uuid.UUID) uuid.UUID) {
	t.Helper()
	p, machine := newBusyPostgres(t), uuid.New()
	if _, err := p.pool.Exec(context.Background(), `INSERT INTO vpn_providers (id, region, status, last_seen_at) VALUES ($1, $2, $3, now())`,
		machine, "de-frankfurt", "healthy"); err != nil {
		t.Fatal(err)
	}
	return NewTraffic(p.pool), p, machine, func(customer uuid.UUID) uuid.UUID {
		t.Helper()
		id := uuid.New()
		if _, err := p.pool.Exec(context.Background(), `INSERT INTO vpn_sessions (id, customer_id, region, primary_provider_id, current_provider_id, state)
			VALUES ($1, $2, $3, $4, $4, $5)`, id, customer, "de-frankfurt", machine, "ACTIVE"); err != nil {
			t.Fatal(err)
		}
		return id
	}
}

func add(t *testing.T, tr *Traffic, machine, run uuid.UUID, want int, all ...Measured) {
	t.Helper()
	if added, err := tr.Add(context.Background(), machine, run, all); err != nil || added.Kept != want {
		t.Fatalf("taken: %d, %v; want %d", added.Kept, err, want)
	}
}

// ago moves the beginning of a connection, its end and its last count into the past. Nil leaves one as it is.
func ago(t *testing.T, p *Postgres, session uuid.UUID, began, ended, counted *time.Duration) {
	t.Helper()
	ctx := context.Background()
	if _, err := p.pool.Exec(ctx, `UPDATE vpn_sessions SET created_at = COALESCE(now() - $2::interval, created_at),
		terminated_at = COALESCE(now() - $3::interval, terminated_at) WHERE id = $1`, session, began, ended); err != nil {
		t.Fatal(err)
	}
	if _, err := p.pool.Exec(ctx, `UPDATE vpn_traffic SET last_at = COALESCE(now() - $2::interval, last_at) WHERE session_id = $1`, session, counted); err != nil {
		t.Fatal(err)
	}
}

func one(t *testing.T, tr *Traffic, w Which) Connection {
	t.Helper()
	w.Limit = 10
	all, err := tr.Connections(context.Background(), w)
	if err != nil || len(all) != 1 {
		t.Fatalf("%d connections, %v; want one", len(all), err)
	}
	return all[0]
}

func TestTraffic_AReportCountsOnceHoweverOftenItComes(t *testing.T) {
	tr, _, machine, connect := traffic(t)
	id, first, second := connect(uuid.New()), uuid.New(), uuid.New()

	if c := one(t, tr, Which{}); c.BytesIn != nil || !c.Open {
		t.Fatalf("before the first report nothing is measured, and that is not 0: %+v", c)
	}
	add(t, tr, machine, first, 1, Measured{SessionID: id, BytesIn: 100, BytesOut: 1000})
	add(t, tr, machine, first, 1, Measured{SessionID: id, BytesIn: 300, BytesOut: 3000})
	add(t, tr, machine, first, 1, Measured{SessionID: id, BytesIn: 300, BytesOut: 3000}) // twice
	add(t, tr, machine, first, 1, Measured{SessionID: id, BytesIn: 100, BytesOut: 1000}) // late
	// The program was started anew and counts from the beginning.
	add(t, tr, machine, second, 1, Measured{SessionID: id, BytesIn: 5, BytesOut: 50})

	if c := one(t, tr, Which{}); *c.BytesIn != 305 || *c.BytesOut != 3050 {
		t.Errorf("the connection has %d in and %d out, want 305 and 3050", *c.BytesIn, *c.BytesOut)
	}
	all, err := tr.Machines(context.Background())
	if err != nil || len(all) != 1 {
		t.Fatal(len(all), err)
	}
	if m := all[0]; *m.MonthIn != 305 || *m.MonthOut != 3050 || m.Open != 1 || m.Day != 1 || !m.Online {
		t.Errorf("the hours of the machine do not add up to the same: %+v", m)
	}
}

// A guest pays by what the computer says, which can be wrong by mistake or on purpose.
func TestTraffic_AConnectionGrowsByNoMoreThanALineCarries(t *testing.T) {
	const GB = 1 << 30
	tr, p, first, _ := traffic(t)
	ctx, guest, run := t.Context(), connected(t, p, uuid.New(), first, ofADevice()), uuid.New()
	had := int64(0)
	// says lets a computer count, and looks that between least and most seconds of a line are taken of it.
	says := func(when string, machine, run uuid.UUID, in, out int64, least, most float64, newAbove int) {
		t.Helper()
		added, err := tr.Add(ctx, machine, run, []Measured{{SessionID: guest, BytesIn: in, BytesOut: out}})
		if err != nil || added.Kept != 1 || added.NewAbove != newAbove {
			t.Fatalf("%s: %+v, %v", when, added, err)
		}
		all, err := p.ToCharge(ctx)
		if err != nil {
			t.Fatal(err)
		}
		now := had
		for _, u := range all {
			if u.Session == guest {
				now = u.Bytes
			}
		}
		if s := float64(now-had) / aLine; s < least || s > most {
			t.Errorf("%s: %d bytes are to be charged, which are %.3f seconds of a line; want %v to %v", when, now-had, s, least, most)
		}
		had = now
		if _, err := p.Charged(ctx, guest, now, ""); err != nil {
			t.Fatal(err)
		}
	}
	second := func(n int) *time.Duration { d := time.Duration(n) * time.Second; return &d }

	ago(t, p, guest, second(20), nil, nil)
	says("after 20 seconds", first, run, 1<<50, 3<<50, 19, 40, 1)
	if c := one(t, tr, Which{}); *c.BytesOut/3 > *c.BytesIn+1 || *c.BytesIn > *c.BytesOut/3+1 {
		t.Errorf("of 1 to 3 parts %d in and %d out are taken", *c.BytesIn, *c.BytesOut)
	}
	ago(t, p, guest, nil, nil, second(3600))
	says("the same again after an hour", first, run, 1<<50, 3<<50, 0, 0, 0)
	ago(t, p, guest, nil, nil, second(3600))
	says("a GB more after an hour", first, run, 1<<50, 3<<50+GB, float64(GB)/aLine, float64(GB)/aLine, 0)
	says("at once 1000 GB more", first, run, 1<<50, 3<<50+1001*GB, 0, 20, 0)
	says("its program is started anew, and counts from the beginning", first, uuid.New(), 1000*GB, 0, 0, 20, 0)

	// The connection moves on, and the computer before counts on.
	other := uuid.New()
	if _, err := p.pool.Exec(ctx, `INSERT INTO vpn_providers (id, region, status, last_seen_at) VALUES ($1, 'de-frankfurt', 'healthy', now())`, other); err != nil {
		t.Fatal(err)
	}
	if _, err := p.pool.Exec(ctx, `UPDATE vpn_sessions SET current_provider_id = $2 WHERE id = $1`, guest, other); err != nil {
		t.Fatal(err)
	}
	ago(t, p, guest, second(36_000), nil, second(60))
	says("the next computer", other, run, 0, 5000*GB, 59, 80, 0)
	says("the one before", first, uuid.New(), 5000*GB, 0, 0, 20, 0)

	// It is over. The last count comes after that, for the time until then.
	ago(t, p, guest, nil, second(600), second(630))
	says("the last count", other, run, 0, 10_000*GB, 29, 31, 0)
	for n := range int64(3) {
		ago(t, p, guest, nil, second(600), second(600))
		says("after its end", other, run, 0, (11_000+n)*GB, 0, 0, 0)
	}

	days, err := tr.Machines(ctx)
	sum := int64(0)
	for _, m := range days {
		sum += *m.MonthIn + *m.MonthOut
	}
	if err != nil || sum != had {
		t.Errorf("the hours of the computers have %d bytes, the connection %d, %v", sum, had, err)
	}
}

// Of a count that the version before has added, nothing was written beside it.
func TestTraffic_ARowFromBeforeGoesOn(t *testing.T) {
	tr, p, machine, connect := traffic(t)
	id, run := connect(uuid.New()), uuid.New()
	if _, err := p.pool.Exec(t.Context(), `INSERT INTO vpn_traffic (session_id, provider_id, run, bytes_in, bytes_out) VALUES ($1, $2, $3, 100, 1000)`, id, machine, run); err != nil {
		t.Fatal(err)
	}
	if added, err := tr.Add(t.Context(), machine, run, []Measured{{SessionID: id, BytesIn: 130, BytesOut: 1300}}); err != nil || added != (Added{Kept: 1}) {
		t.Fatalf("%+v, %v", added, err)
	}
	if c := one(t, tr, Which{}); *c.BytesIn != 130 || *c.BytesOut != 1300 {
		t.Errorf("the connection has %d in and %d out, want 130 and 1300", *c.BytesIn, *c.BytesOut)
	}
}

func TestTraffic_ReportsAtTheSameTimeAreNotAddedTwice(t *testing.T) {
	tr, _, machine, connect := traffic(t)
	id, run := connect(uuid.New()), uuid.New()
	var wg sync.WaitGroup
	for range 24 {
		wg.Go(func() {
			_, err := tr.Add(context.Background(), machine, run, []Measured{{SessionID: id, BytesIn: 7, BytesOut: 70}})
			if err != nil && !errors.Is(err, ErrReporting) {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	days, err := tr.Days(context.Background(), 1)
	if err != nil || len(days) != 1 || days[0].BytesIn != 7 || days[0].BytesOut != 70 || days[0].Connections != 1 || days[0].Region != "de-frankfurt" {
		t.Errorf("the day has %+v, %v", days, err)
	}
}

// A report that comes while another one of the same computer is being added is sent away at once and holds nothing up.
func TestTraffic_ASecondReportDoesNotWait(t *testing.T) {
	tr, p, machine, connect := traffic(t)
	id, ctx := connect(uuid.New()), context.Background()
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1::text, 10))`, machine); err != nil {
		t.Fatal(err)
	}
	if _, err := tr.Add(ctx, machine, uuid.New(), []Measured{{SessionID: id, BytesIn: 1}}); !errors.Is(err, ErrReporting) {
		t.Errorf("got %v, want that it is busy", err)
	}
}

// Whatever a computer says, the pages of the operator open, for all the others too.
func TestTraffic_AbsurdNumbersBreakNoPage(t *testing.T) {
	tr, p, machine, connect := traffic(t)
	id, ctx := connect(uuid.New()), context.Background()
	for range mostRuns {
		add(t, tr, machine, uuid.New(), 1, Measured{SessionID: id, BytesIn: 1, BytesOut: 1})
	}
	add(t, tr, machine, uuid.New(), 0, Measured{SessionID: id, BytesIn: 1, BytesOut: 1})
	if c := one(t, tr, Which{}); *c.BytesIn != mostRuns {
		t.Errorf("%d counted, want those of %d runs", *c.BytesIn, mostRuns)
	}
	for _, q := range []string{
		`UPDATE vpn_traffic SET bytes_in = 9000000000000000000, bytes_out = 9000000000000000000`,
		`INSERT INTO vpn_traffic_hours SELECT date_trunc('month', now(), 'UTC'), id, 9000000000000000000, 9000000000000000000 FROM vpn_providers ON CONFLICT (hour, provider_id) DO UPDATE SET bytes_in = EXCLUDED.bytes_in`,
		`INSERT INTO vpn_traffic_hours SELECT date_trunc('hour', now()), id, 9000000000000000000, 9000000000000000000 FROM vpn_providers ON CONFLICT (hour, provider_id) DO UPDATE SET bytes_in = EXCLUDED.bytes_in, bytes_out = EXCLUDED.bytes_out`,
	} {
		if _, err := p.pool.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	const most = 9_000_000_000_000_000
	if c := one(t, tr, Which{}); *c.BytesIn != most {
		t.Errorf("the connection shows %d", *c.BytesIn)
	}
	if all, err := tr.Machines(ctx); err != nil || *all[0].MonthIn != most {
		t.Errorf("the computers: %+v, %v", all, err)
	}
	if all, err := tr.Customers(ctx, 10); err != nil || *all[0].MonthOut != most {
		t.Errorf("the customers: %+v, %v", all, err)
	}
	if all, err := tr.Days(ctx, 31); err != nil || len(all) == 0 {
		t.Errorf("the days: %+v, %v", all, err)
	}
}

func TestTraffic_OnlyForItsOwnConnections(t *testing.T) {
	tr, _, machine, connect := traffic(t)
	id := connect(uuid.New())
	add(t, tr, uuid.New(), uuid.New(), 0, Measured{SessionID: id, BytesIn: 1, BytesOut: 1})
	add(t, tr, machine, uuid.New(), 0, Measured{SessionID: uuid.New(), BytesIn: 1, BytesOut: 1})
	add(t, tr, machine, uuid.New(), 0)
	if c := one(t, tr, Which{}); c.BytesIn != nil {
		t.Errorf("another computer has written %d bytes into it", *c.BytesIn)
	}
}

func TestTraffic_WhoIsWhere(t *testing.T) {
	tr, p, machine, connect := traffic(t)
	ann, ben := uuid.New(), uuid.New()
	old, now := connect(ann), connect(ann)
	connect(ben)
	if err := p.TerminateSession(context.Background(), old, "switched off"); err != nil {
		t.Fatal(err)
	}
	shake := time.Now().UTC().Truncate(time.Second)
	add(t, tr, machine, uuid.New(), 1, Measured{SessionID: now, BytesIn: 1, BytesOut: 2, HandshakeAt: &shake})

	if c := one(t, tr, Which{Customer: &ann, OnlyOpen: true}); c.ID != now || c.Machine != machine || !c.LastSeen.Equal(shake) {
		t.Errorf("the open one of a customer: %+v", c)
	}
	all, err := tr.Connections(context.Background(), Which{Machine: &machine, Limit: 10})
	if err != nil || len(all) != 3 {
		t.Fatalf("the machine has %d connections, %v; want 3", len(all), err)
	}
	next, err := tr.Connections(context.Background(), Which{Before: &all[1].Began, Limit: 10})
	if err != nil || len(next) != 1 || next[0].ID != old || next[0].Why != "switched off" || next[0].Open {
		t.Errorf("the page after the second: %+v, %v", next, err)
	}
	who, err := tr.Customers(context.Background(), 10)
	if err != nil || len(who) != 2 || who[0].ID != ben || who[1].Open != 1 || who[1].Month != 2 || *who[1].MonthOut != 2 {
		t.Errorf("the customers: %+v, %v", who, err)
	}
	machines, err := tr.Machines(context.Background())
	if err != nil || machines[0].Active == nil || *machines[0].Active != 1 || machines[0].Open != 2 {
		t.Errorf("one of the two open connections is heard of: %+v, %v", machines, err)
	}
}

// Who was on a computer at a time: whoever had begun by then and was not away yet, also when another computer has the
// connection now.
func TestTraffic_WhoWasOnItThen(t *testing.T) {
	tr, p, machine, connect := traffic(t)
	ctx, then := context.Background(), time.Now().Add(-48*time.Hour)
	old, moved, now := connect(uuid.New()), connect(uuid.New()), connect(uuid.New())
	for _, set := range []struct {
		sql  string
		args []any
	}{
		{`UPDATE vpn_sessions SET created_at = $2, terminated_at = $3 WHERE id = $1`, []any{old, then, then.Add(time.Hour)}},
		{`UPDATE vpn_sessions SET created_at = $2, expires_at = $3, current_provider_id = $4 WHERE id = $1`, []any{moved, then, then.Add(time.Hour), uuid.New()}},
	} {
		if _, err := p.pool.Exec(ctx, set.sql, set.args...); err != nil {
			t.Fatal(err)
		}
	}
	for when, c := range map[string]struct {
		since, before time.Duration
		want          []uuid.UUID
	}{
		"then":                {30 * time.Minute, 40 * time.Minute, []uuid.UUID{old, moved}},
		"after they had gone": {2 * time.Hour, 3 * time.Hour, nil},
		"before they came":    {-2 * time.Hour, -time.Hour, nil},
		"until now":           {2 * time.Hour, 72 * time.Hour, []uuid.UUID{now}},
	} {
		since, before := then.Add(c.since), then.Add(c.before)
		all, err := tr.Connections(ctx, Which{Machine: &machine, Since: &since, Before: &before, Limit: 10})
		if err != nil {
			t.Fatal(err)
		}
		got := map[uuid.UUID]bool{}
		for _, one := range all {
			got[one.ID] = true
		}
		if len(all) != len(c.want) {
			t.Errorf("%s: %+v", when, all)
		}
		for _, id := range c.want {
			if !got[id] {
				t.Errorf("%s: %s is missing", when, id)
			}
		}
	}
	// Without a time the list stays as it was: what another computer has now is not this one's.
	if all, err := tr.Connections(ctx, Which{Machine: &machine, Limit: 10}); err != nil || len(all) != 2 {
		t.Errorf("the list of the computer: %+v, %v", all, err)
	}
}
