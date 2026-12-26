//go:build integration

package demos

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/workloadclient"
	"github.com/jackc/pgx/v5"
)

// runbook returns the statement that begins like this in docs/RUNBOOKS.md, for this Mac.
func runbook(t *testing.T, begins, mac string) string {
	t.Helper()
	return strings.ReplaceAll(statement(t, begins, "<id of the Mac>"), "<id of the Mac>", mac)
}

// statement returns the first one in docs/RUNBOOKS.md that begins like this and has these words.
func statement(t *testing.T, begins, has string) string {
	t.Helper()
	text, err := os.ReadFile("../../../../../docs/RUNBOOKS.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, block := range regexp.MustCompile("(?s)```sql\n(.*?)```").FindAllStringSubmatch(string(text), -1) {
		if sql := strings.TrimSpace(block[1]); strings.HasPrefix(sql, begins) && strings.Contains(sql, has) {
			return sql
		}
	}
	t.Fatalf("the runbook has no statement that begins with %q and has %q", begins, has)
	return ""
}

// What an operator does after the roll-out in which phones got two prices, with the very statements
// of the runbook: a phone whose reservation is from before stays at the one price until it moves.
func TestMoving_WhatIsOpenAtTheOldPrice(t *testing.T) {
	e := newEnv(t)
	e.limits.Orders = 9
	opened := func(workspace string) *Started {
		t.Helper()
		key, _ := newKey()
		d, _, err := e.pod().StartOwned(bg, e.ownPhone("somebody in "+workspace, workspace), Opening{
			Key:  func(string) string { return key },
			Also: func(pgx.Tx, string) (string, error) { return "", nil },
		})
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	begun := func(d *Started) *Started {
		t.Helper()
		e.round()
		e.mac(e.order(d.ID), builds.StatusRunning)
		e.running(d)
		return d
	}
	old, renewed := begun(opened("ws-1")), begun(opened("ws-2"))
	_, reference := e.linkBy("maker-3", "ws-3")
	link := begun(e.start(reference))
	// What billing-svc has answered: an older one names no phone, and for a link there is none.
	if n := one[int](e, `SELECT count(*) FROM build_gateway_builds WHERE credit->>'open' = 'true' AND credit->>'phone_id' IS NULL AND id = ANY($1)`,
		[]string{e.order(old.ID), e.order(renewed.ID), e.order(link.ID)}); n != 3 {
		t.Fatalf("%d of the 3 have an open reservation that names no phone", n)
	}
	named := func(d *Started) {
		t.Helper()
		e.sql(`UPDATE build_gateway_builds SET credit = credit || '{"phone_id": "a phone"}' WHERE id = $1`, e.order(d.ID))
	}
	named(renewed)
	waits := opened("ws-4") // for a Mac, with no order: it is reserved with the new price

	left := func() int {
		t.Helper()
		return one[int](e, statement(t, "SELECT count(*)", "b.credit->>'phone_id' IS NULL"))
	}
	if n := left(); n != 1 {
		t.Errorf("%d are open at the old price, want 1", n)
	}
	e.sql(statement(t, "UPDATE build_gateway_demos", "b.credit->>'phone_id' IS NULL"))
	e.ended(old, Moving)
	for name, d := range map[string]*Started{"a phone with two prices": renewed, "a link": link, "one that waits": waits} {
		if st := e.state(d); st.State == Ended {
			t.Errorf("%s has ended: %+v", name, st)
		}
	}
	if n := left(); n != 1 {
		t.Errorf("%d: its machine is still there", n)
	}
	e.stops(e.order(old.ID))
	e.round()
	if e.order(waits.ID) == "" {
		t.Fatal("the one that waited has no order yet")
	}
	named(waits)
	if n := left(); n != 0 {
		t.Errorf("%d are left", n)
	}
}

// What an operator does before he updates a Mac, with the very statements of the runbook.
func TestMoving(t *testing.T) {
	e := newEnv(t)
	e.limits.Orders = 9
	begin := func(workspace string) *Started {
		t.Helper()
		_, reference := e.linkBy("maker-"+workspace, workspace)
		d := e.start(reference)
		e.round()
		e.mac(e.order(d.ID), builds.StatusRunning)
		e.running(d)
		return d
	}
	here, elsewhere := begin("ws-1"), begin("ws-2")
	e.sql(`UPDATE build_gateway_builds SET record = record || '{"provider_id": "mac-2"}' WHERE id = $1`, e.order(elsewhere.ID))
	_, reference := e.linkBy("maker-3", "ws-3")
	waits := e.start(reference)
	left := func() int { t.Helper(); return one[int](e, runbook(t, "SELECT count(*)", "mac-1")) }
	if n := left(); n != 1 {
		t.Errorf("%d are open there", n)
	}
	e.sql(runbook(t, "UPDATE build_gateway_demos", "mac-1"))
	e.ended(here, Moving)
	if n := left(); n != 1 {
		t.Errorf("%d: its machine is still there", n)
	}
	for _, d := range []*Started{elsewhere, waits} {
		if st := e.state(d); st.State == Ended {
			t.Errorf("one of another Mac, or of none yet, has ended: %+v", st)
		}
	}
	e.round() // its order is cancelled
	e.macs.SetState(e.order(here.ID), workloadclient.State{Status: string(builds.StatusCancelled)})
	e.mac(e.order(here.ID), builds.StatusCancelled)
	e.round()
	if n := left(); n != 0 {
		t.Errorf("%d machines are left", n)
	}
}

// The owner of a Mac switches something off or on there. A build goes to its end, but a phone may
// run for weeks, and his Mac waits for the last one.
func TestMoving_TheOwnerOfTheMacChangesSomething(t *testing.T) {
	e := newEnv(t)
	_, reference := e.linkBy("maker-1", "ws-1")
	d := e.start(reference)
	e.round()
	order := e.order(d.ID)
	e.mac(order, builds.StatusRunning)
	e.running(d)
	at := func(renews bool) {
		e.macs.SetState(order, workloadclient.State{Status: string(builds.StatusRunning), MacRenews: renews})
		e.round()
	}
	at(false)
	if st := e.state(d); st.State == Ended {
		t.Fatalf("it ended: %+v", st)
	}
	at(true)
	e.ended(d, Moving)
	e.round()
	if got := e.macs.Cancels(); len(got) != 1 || got[0] != order {
		t.Errorf("cancelled %v, want its order %s", got, order)
	}
}
