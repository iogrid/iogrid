//go:build integration

package direct

import (
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	shared "github.com/iogrid/iogrid/coordinator/shared/direct"
)

// Who is not believed: a door that does not sign, and a computer that says so of everybody.

// used is the pass of a new door, used and left to its end.
func (w *world) used(counted, signed int64) {
	w.t.Helper()
	me := newDoor()
	_, p := w.gets(me, nil)
	e := entry{"jti": p.JTI, "counted": counted}
	if signed > 0 {
		e = entry{"receipt": me.signsFor(p.JTI, signed), "counted": counted}
	}
	if status := w.hands(pc1[:35]+p.Run[31:], e); status != http.StatusNoContent {
		w.t.Fatal(status)
	}
	w.later += shared.Longest + waitsFor
	w.round()
	w.costs(p.JTI, int(signed))
}

// missed is a pass of this workspace that has ended now at a computer of this owner, without its receipts.
func (w *world) missed(workspace, provider, owner string) {
	w.t.Helper()
	now := w.table.now()
	if _, err := w.pool.Exec(w.t.Context(), `
INSERT INTO build_gateway_direct_passes (jti, workspace_id, key_name, ordered_by, run_id, provider_id, owner_id, kind, most, signs, issued_at, expires_at, counted, ended_at, closed_at)
VALUES ($1, $2, 'ci', $3, 'r', $4, $5, 'ai', 1000, $6, $7, $8, 40, $7, $7)`,
		newJTI(), workspace, person, provider, owner, bytes.Repeat([]byte{9}, 32), now, now.Add(shared.Longest)); err != nil {
		w.t.Fatal(err)
	}
}

// Without receipts the customer pays nothing. That computer comes after the others for him then, and the second time it is
// not chosen at all. Nobody else notices.
func TestAComputerThatMissesTheReceiptsOfACustomer(t *testing.T) {
	w := newWorld(t)
	all := w.places
	// Who has used nothing owes nothing, and one answer whose receipt was lost is no fault.
	for range missingHere {
		w.used(0, 0)
		w.used(40, 20)
	}
	w.goes(run1)
	w.used(40, 19)
	w.goes(run2)
	w.places = all[:1]
	w.goes(run1) // nobody else can do the work
	w.used(40, 0)
	s := w.ask(newDoor(), nil)
	if w.refuses(s, http.StatusServiceUnavailable, "no_direct_way"); !s.Over {
		t.Error("the door is not told that the way over our server is there")
	}
	w.places = all
	w.goes(run2)
	w.who.WorkspaceID = "33333333-3333-4333-8333-333333333333"
	w.goes(run1)
	w.who.WorkspaceID = workspace
	w.later += missingFor
	w.goes(run1)
}

// Only the computers of three different owners shut a customer out. His own and those of his team are none of them.
func TestThreeOwnersMissTheReceipts(t *testing.T) {
	w := newWorld(t)
	colleague := "66666666-6666-4666-8666-66666666666a"
	w.who.UserID = colleague
	w.goes(run1)
	w.who.UserID = person
	for i, owner := range []string{"owner-4", "owner-4", "OWNER-4", "owner-5", person, strings.ToUpper(colleague)} {
		w.missed(workspace, fmt.Sprint("another computer ", i), owner)
		w.goes(run1)
	}
	newcomer := "77777777-7777-4777-8777-77777777777a" // asks for the first time
	w.missed(workspace, "the computer of a newcomer", strings.ToUpper(newcomer))
	w.who.UserID = newcomer
	w.goes(run1)
	w.who.UserID = person
	w.missed(workspace, "the last computer", "owner-6")
	asked := len(w.ledger.begun)
	if w.refuses(w.ask(newDoor(), nil), http.StatusForbidden, "receipts_missing"); len(w.ledger.begun) != asked {
		t.Error("the ledger was asked")
	}
	w.who.WorkspaceID = "33333333-3333-4333-8333-333333333333"
	w.goes(run1)
	w.who.WorkspaceID = workspace
	w.later += missingFor
	w.goes(run1)
}

// A computer that says it of three workspaces is the last one for everybody, and the log names it once in an hour.
func TestAComputerThatMissesTheReceiptsOfMany(t *testing.T) {
	w, me := newWorld(t), newDoor()
	named := func(times int) {
		t.Helper()
		if got := strings.Count(w.log.String(), "level=WARN"); got != times || times > 0 && !strings.Contains(w.log.String(), "provider_id="+pc1) {
			t.Errorf("named %d times, want %d\n%s", got, times, w.log.String())
		}
	}
	w.gets(me, nil)
	for i := range missingAllOver {
		w.goes(run1)
		named(0)
		w.missed(fmt.Sprint("a workspace ", i), pc1, "owner-1")
	}
	w.goes(run2)
	if _, p := w.gets(me, nil); p.Run != run2 {
		t.Error("a door stays at it")
	}
	named(1)
	w.later += namedAgain
	w.goes(run2)
	w.goes(run2)
	named(2)
	w.places = w.places[:1]
	w.goes(run1) // it is the only one
	w.later += missingFor
	w.goes(run1)
	named(2)
}

// A computer that counts more than the pass allows makes nobody guilty, and keeps no door away.
func TestACountAboveThePass(t *testing.T) {
	w, me := newWorld(t), newDoor()
	for range 4 {
		_, p := w.gets(me, nil)
		w.kept(entry{"receipt": me.signsFor(p.JTI, 1000), "counted": 1_000_000, "ended": true})
		w.round()
		w.costs(p.JTI, 1000)
	}
	if _, p := w.gets(me, nil); p.Run != run1 {
		t.Errorf("it goes to %s", p.Run)
	}
}

// A door that does not sign gets three passes to a copy, and no other one, whether they have ended or not. It can go to
// another computer, and another door of the same key notices nothing.
func TestADoorThatDoesNotSign(t *testing.T) {
	w, me := newWorld(t), newDoor()
	all := w.places
	w.places = all[:1]
	var jtis []string
	for range 3 {
		_, p := w.gets(me, nil)
		jtis = append(jtis, p.JTI)
		w.kept(entry{"jti": p.JTI, "counted": 1000})
	}
	s := w.ask(me, nil)
	if w.refuses(s, http.StatusServiceUnavailable, "no_direct_way"); !s.Over || len(w.ledger.begun) != 3 {
		t.Errorf("%+v, the ledger was asked %d times", s, len(w.ledger.begun))
	}
	w.goes(run1)
	w.places = all
	if _, p := w.gets(me, nil); p.Run != run2 {
		t.Errorf("it goes to %s", p.Run)
	}
	w.places = all[:1]
	for _, jti := range jtis { // it signs after all
		w.kept(entry{"receipt": me.signsFor(jti, 1000), "counted": 1000})
	}
	w.gets(me, nil)
}

// A door that signs a part of each pass owes the rest, also when it has ended: 400 of each are too many after the sixth.
func TestADoorThatSignsAPart(t *testing.T) {
	w, me := newWorld(t), newDoor()
	w.places = w.places[:1]
	for range 6 {
		_, p := w.gets(me, nil)
		w.kept(entry{"receipt": me.signsFor(p.JTI, 600), "counted": 1000, "ended": true})
		w.round()
		w.costs(p.JTI, 600)
	}
	w.refuses(w.ask(me, nil), http.StatusServiceUnavailable, "no_direct_way")
	w.later += missingFor + shared.Longest
	w.gets(me, nil)
}

// Nor does it help to ask many times at once. Many keys, because it is a matter of luck.
func TestADoorThatDoesNotSignAtTheSameTime(t *testing.T) {
	w := newWorld(t)
	for key := range 20 {
		var all sync.WaitGroup
		for range 12 {
			all.Go(func() {
				if _, err := w.table.insert(t.Context(), given{
					jti: newJTI(), workspace: workspace, key: fmt.Sprint(key), run: run1, provider: pc1, kind: shared.AI,
					issued: w.table.now(), expires: w.table.now().Add(shared.Longest),
				}); err != nil && !errors.Is(err, errOwes) {
					t.Error(err)
				}
			})
		}
		all.Wait()
		if got := w.rows(); got != (key+1)*3 {
			t.Fatalf("%d passes of %d keys", got, key+1)
		}
	}
	w.refuses(w.ask(newDoor(), map[string]any{"reach": "none"}), http.StatusServiceUnavailable, "no_direct_way")
}

// Who signs what it uses never comes near that, however much it is: an hour in which each pass is used up within a minute.
func TestADoorThatSigns(t *testing.T) {
	w, me := newWorld(t), newDoor()
	last := ""
	for i := range 60 {
		_, p := w.gets(me, nil)
		if p.Run != run1 || p.Most != 1000 {
			t.Fatalf("pass %d: %+v", i, p)
		}
		if last != "" {
			w.kept(entry{"receipt": me.signsFor(last, 1000), "counted": 1000, "ended": true})
		}
		w.kept(entry{"receipt": me.signsFor(p.JTI, 800), "counted": 800})
		last = p.JTI
		w.later += time.Minute
	}
}
