//go:build integration

package store

import (
	"context"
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
	kept, err := tr.Add(context.Background(), machine, run, all)
	if err != nil || kept != want {
		t.Fatalf("taken: %d, %v; want %d", kept, err, want)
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

func TestTraffic_ReportsAtTheSameTimeAreNotAddedTwice(t *testing.T) {
	tr, _, machine, connect := traffic(t)
	id, run := connect(uuid.New()), uuid.New()
	var wg sync.WaitGroup
	for range 24 {
		wg.Go(func() {
			if _, err := tr.Add(context.Background(), machine, run, []Measured{{SessionID: id, BytesIn: 7, BytesOut: 70}}); err != nil {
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
