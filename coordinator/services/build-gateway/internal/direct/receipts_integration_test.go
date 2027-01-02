//go:build integration

package direct

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit"
	shared "github.com/iogrid/iogrid/coordinator/shared/direct"
)

type entry = map[string]any

func (d *door) signsFor(jti string, amount int64) string { return shared.Receipt(jti, amount, d.signs) }

// What a pass costs is its highest receipt that is right, whatever comes, in whatever order and however often.
func TestReceipts(t *testing.T) {
	for name, c := range map[string]struct {
		send func(w *world, me *door, jti string)
		want int
	}{
		"one": {func(w *world, me *door, jti string) {
			w.kept(entry{"receipt": me.signsFor(jti, 40), "counted": 40})
		}, 40},
		"the same one twice": {func(w *world, me *door, jti string) {
			w.kept(entry{"receipt": me.signsFor(jti, 40), "counted": 40}, entry{"receipt": me.signsFor(jti, 40), "counted": 40})
			w.kept(entry{"receipt": me.signsFor(jti, 40), "counted": 40})
		}, 40},
		"out of order": {func(w *world, me *door, jti string) {
			w.kept(entry{"receipt": me.signsFor(jti, 90), "counted": 90}, entry{"receipt": me.signsFor(jti, 40), "counted": 40})
			w.kept(entry{"receipt": me.signsFor(jti, 1), "counted": 1})
		}, 90},
		"another door signs": {func(w *world, me *door, jti string) {
			w.kept(entry{"receipt": newDoor().signsFor(jti, 500), "counted": 500}, entry{"receipt": me.signsFor(jti, 7), "counted": 7})
		}, 7},
		"another door signs the last one": {func(w *world, me *door, jti string) {
			w.kept(entry{"receipt": newDoor().signsFor(jti, 500), "counted": 500, "ended": true})
			if r := w.row(jti); r != (aRow{}) {
				w.t.Errorf("%+v", r)
			}
			w.kept(entry{"receipt": me.signsFor(jti, 7), "counted": 7})
		}, 7},
		"a receipt beside the number of another pass": {func(w *world, me *door, jti string) {
			w.kept(entry{"receipt": me.signsFor(jti, 500), "jti": strings.Repeat("0", 32), "counted": 500})
		}, 0},
		"another computer hands it in": {func(w *world, me *door, jti string) {
			if status := w.hands(pc2, entry{"receipt": me.signsFor(jti, 500), "counted": 500, "ended": true}, entry{"jti": jti, "counted": 900, "ended": true}); status != http.StatusNoContent {
				w.t.Errorf("%d", status)
			}
			if r := w.row(jti); r != (aRow{}) {
				w.t.Errorf("%+v", r)
			}
			w.kept(entry{"receipt": me.signsFor(jti, 7), "counted": 7})
		}, 7},
		"more than the pass allows": {func(w *world, me *door, jti string) {
			w.kept(entry{"receipt": me.signsFor(jti, 1001), "counted": 1001})
			if !strings.Contains(w.log.String(), "more than the pass allows") {
				w.t.Error("nobody reads that a door signs too much")
			}
		}, 1000},
		"a receipt for another pass": {func(w *world, me *door, jti string) {
			w.kept(entry{"receipt": me.signsFor(strings.Repeat("0", 32), 500), "counted": 500},
				entry{"receipt": me.signsFor(strings.Repeat("0", 32), 500), "jti": jti, "counted": 500, "ended": true})
		}, 0},
		"the number of the pass alone": {func(w *world, _ *door, jti string) {
			w.kept(entry{"jti": jti, "counted": 500})
		}, 0},
		"among others that are wrong": {func(w *world, me *door, jti string) {
			w.kept("x", entry{"receipt": 7}, entry{}, entry{"jti": "'"}, nil, entry{"receipt": "v1..."}, entry{"jti": jti, "counted": -1, "ended": true},
				entry{"receipt": me.signsFor(jti, 7) + "x", "counted": 500, "ended": true}, entry{"receipt": me.signsFor(jti, 7), "counted": 7})
		}, 7},
		"beside a number that no database takes": {func(w *world, me *door, jti string) {
			w.kept(entry{"jti": "\x00", "counted": 1}, entry{"receipt": me.signsFor(jti, 7), "counted": 7}, entry{"jti": strings.Repeat("\x00", 32)})
		}, 7},
		"the end comes before its last receipt": {func(w *world, me *door, jti string) {
			w.kept(entry{"receipt": me.signsFor(jti, 40), "counted": 40, "ended": true}, entry{"receipt": me.signsFor(jti, 90), "counted": 90})
		}, 90},
		"after the end": {func(w *world, me *door, jti string) {
			w.kept(entry{"receipt": me.signsFor(jti, 40), "counted": 40, "ended": true})
			w.kept(entry{"receipt": me.signsFor(jti, 90), "counted": 90})
			w.round()
			w.kept(entry{"receipt": me.signsFor(jti, 91), "counted": 91, "ended": true})
		}, 40},
		"late, but before the closing": {func(w *world, me *door, jti string) {
			w.later += shared.Longest + waitsFor - time.Minute
			w.round()
			w.kept(entry{"receipt": me.signsFor(jti, 40), "counted": 40})
		}, 40},
		"after the closing": {func(w *world, me *door, jti string) {
			w.kept(entry{"receipt": me.signsFor(jti, 40), "counted": 40})
			w.later += shared.Longest + waitsFor
			w.round()
			w.kept(entry{"receipt": me.signsFor(jti, 90), "counted": 90, "ended": true})
		}, 40},
	} {
		t.Run(name, func(t *testing.T) {
			w, me := newWorld(t), newDoor()
			_, p := w.gets(me, nil)
			c.send(w, me, p.JTI)
			w.later += shared.Longest + waitsFor
			w.round()
			w.round()
			w.costs(p.JTI, c.want)
			if r := w.row(p.JTI); !r.Closed || r.Signed != int64(c.want) {
				t.Errorf("%+v", r)
			}
		})
	}
}

func TestWhoMayHandInReceipts(t *testing.T) {
	w := newWorld(t)
	if status, _, _ := w.post("/v1/direct/receipts", "somebody", "", entry{"receipts": []any{}}); status != http.StatusUnauthorized {
		t.Errorf("nobody: %d", status)
	}
	if status := w.hands(pc1); status != http.StatusNoContent {
		t.Errorf("none: %d", status)
	}
	if status := w.hands(pc1, make([]any, 101)...); status != http.StatusBadRequest {
		t.Errorf("101: %d", status)
	}
	w.pool.Close()
	if status := w.hands(pc1, entry{"jti": strings.Repeat("a", 32)}); status != http.StatusServiceUnavailable {
		t.Errorf("without a database the computer has to send them again: %d", status)
	}
}

// A pass that a computer calls over is settled at once, and not only in the next half minute.
func TestTheEndIsSettledAtOnce(t *testing.T) {
	w, me := newWorld(t), newDoor()
	ctx, cancel := context.WithCancel(t.Context())
	var run sync.WaitGroup
	run.Go(func() { w.accounts.Run(ctx) })
	defer run.Wait()
	defer cancel()
	_, p := w.gets(me, nil)
	w.kept(entry{"receipt": me.signsFor(p.JTI, 40), "counted": 40, "ended": true})
	for end := time.Now().Add(everyRound / 2); !w.row(p.JTI).Closed; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("it is not settled")
		}
	}
	w.costs(p.JTI, 40)
	w.leftWith(1e6-40, 0) // the rest is free again, whatever the ledger would have waited for
}

// This service is away for hours, and its computers hand in what was signed when it is back. So it waits for them anew,
// and the ledger still holds what the pass may cost.
func TestAStopOfHours(t *testing.T) {
	for name, away := range map[string]func(w *world){
		"the service": func(w *world) {
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			w.accounts.Run(ctx) // its first round is at once
		},
		"the database": func(w *world) {
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			if err := w.accounts.Round(ctx); err == nil {
				t.Error("it works without a database")
			}
			w.round()
		},
	} {
		t.Run(name, func(t *testing.T) {
			w, me := newWorld(t), newDoor()
			_, p := w.gets(me, nil)
			w.later += 5 * time.Hour
			away(w)
			w.kept(entry{"receipt": me.signsFor(p.JTI, 700), "counted": 700})
			if r := w.row(p.JTI); r.Signed != 700 || r.Ended {
				t.Errorf("%+v", r)
			}
			w.later += waitsFor
			w.round()
			w.costs(p.JTI, 700)
		})
	}
}

// Whatever this service does last, the sum is right and taken once.
func TestAStopBetweenTwoSteps(t *testing.T) {
	stopped := errors.New("stopped here")
	t.Run("the ledger has taken the sum, and the row does not know it", func(t *testing.T) {
		w, me := newWorld(t), newDoor()
		_, p := w.gets(me, nil)
		w.kept(entry{"receipt": me.signsFor(p.JTI, 40), "counted": 40, "ended": true})
		w.ledger.late = func(string) error { return stopped }
		if err := w.accounts.Round(t.Context()); !errors.Is(err, stopped) {
			t.Fatal(err)
		}
		w.costs(p.JTI, 40)
		if r := w.row(p.JTI); r.Closed || !r.Ended {
			t.Errorf("%+v", r)
		}
		w.ledger.late = nil
		w.kept(entry{"receipt": me.signsFor(p.JTI, 90), "counted": 90, "ended": true}) // it would be another sum
		w.round()
		w.costs(p.JTI, 40)
		if r := w.row(p.JTI); !r.Closed || r.Signed != 40 || w.ledger.ends != 2 {
			t.Errorf("%+v, %d ends", r, w.ledger.ends)
		}
	})
	t.Run("the service ends while the ledger answers", func(t *testing.T) {
		w, me := newWorld(t), newDoor()
		_, p := w.gets(me, nil)
		w.kept(entry{"receipt": me.signsFor(p.JTI, 40), "counted": 40, "ended": true})
		ctx, cancel := context.WithCancel(t.Context())
		w.ledger.late = func(string) error { cancel(); return nil }
		if err := w.accounts.Round(ctx); err == nil {
			t.Error("a round that was stopped says that all is well")
		}
		if r := w.row(p.JTI); r.Closed {
			t.Errorf("%+v", r)
		}
		w.round()
		w.costs(p.JTI, 40)
	})
	t.Run("the pass has ended, and nobody has told the ledger", func(t *testing.T) {
		w, me := newWorld(t), newDoor()
		_, p := w.gets(me, nil)
		w.kept(entry{"receipt": me.signsFor(p.JTI, 40), "counted": 40})
		w.later += shared.Longest + waitsFor
		w.ledger.hears = func(string) error { return stopped }
		if err := w.accounts.Round(t.Context()); !errors.Is(err, stopped) {
			t.Fatal(err)
		}
		if r := w.row(p.JTI); !r.Ended || r.Closed {
			t.Errorf("the sum is not fixed before the ledger hears it: %+v", r)
		}
		w.ledger.hears = nil
		w.round()
		w.costs(p.JTI, 40)
	})
	for name, asked := range map[string]bool{"the row is there, and the ledger was not asked": false, "the ledger holds, and the row does not know it": true} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			g := given{jti: newJTI(), workspace: workspace, key: "ci", run: run1, provider: pc1, kind: shared.AI, issued: w.table.now(), expires: w.table.now().Add(shared.Longest)}
			if _, err := w.table.insert(t.Context(), g); err != nil {
				t.Fatal(err)
			}
			if asked {
				if _, _, no := w.passes.begin(t.Context(), g, 0); no != nil {
					t.Fatal("the ledger refuses")
				}
			}
			w.round()
			if r := w.row(g.jti); r.Ended || w.ledger.ends != 0 {
				t.Errorf("somebody may still be at it: %+v", r)
			}
			w.later += unanswered + time.Second
			w.round()
			if r := w.row(g.jti); !r.Closed || w.ledger.ends != 1 || strings.Contains(w.log.String(), "ERROR") {
				t.Errorf("%+v, %d ends\n%s", r, w.ledger.ends, w.log.String())
			}
			w.leftWith(1e6, 0)
		})
	}
	t.Run("the pass is not signed", func(t *testing.T) {
		w := newWorld(t)
		w.passes.Signer = &signer{broken: stopped}
		w.refuses(w.ask(newDoor(), nil), http.StatusServiceUnavailable, "try_again_later")
		if len(w.ledger.held) != 1 || w.rows() != 0 {
			t.Fatalf("%d, %d", len(w.ledger.held), w.rows())
		}
		w.leftWith(1e6, 0)
		w.ledger.hears = func(string) error { return stopped } // and now the ledger is away too
		w.refuses(w.ask(newDoor(), nil), http.StatusServiceUnavailable, "try_again_later")
		if w.rows() != 1 {
			t.Fatal("nobody knows that something is held")
		}
		w.ledger.hears = nil
		w.round() // without waiting for its time
		w.leftWith(1e6, 0)
	})
	t.Run("the workspace is closed while the ledger answers", func(t *testing.T) {
		w := newWorld(t)
		w.ledger.asked = func() {
			if err := w.table.EndWorkspace(t.Context(), workspace); !errors.Is(err, errNotSettled) {
				t.Errorf("a pass that is being made holds nobody back: %v", err)
			}
		}
		w.refuses(w.ask(newDoor(), nil), http.StatusServiceUnavailable, "model_not_ready")
		if len(w.ledger.held) != 1 || w.rows() != 0 {
			t.Errorf("%d, %d", len(w.ledger.held), w.rows())
		}
		w.leftWith(1e6, 0)
	})
	t.Run("the customer goes away in the middle", func(t *testing.T) {
		w := newWorld(t)
		ctx, cancel := context.WithCancel(t.Context())
		w.ledger.asked = cancel
		key, _ := key32(newDoor().asks(nil)["key"].(string))
		if got, no := w.passes.give(ctx, w.who, question{Kind: "ai"}, key, key); no == nil {
			t.Fatalf("%+v", got)
		}
		if len(w.ledger.held) != 1 || w.rows() != 0 {
			t.Fatalf("%d, %d", len(w.ledger.held), w.rows())
		}
		w.leftWith(1e6, 0)
	})
	t.Run("the ledger holds, and its answer is lost", func(t *testing.T) {
		w := newWorld(t)
		w.ledger.lost = stopped
		w.refuses(w.ask(newDoor(), nil), http.StatusServiceUnavailable, "try_again_later")
		if len(w.ledger.held) != 1 || w.rows() != 0 {
			t.Fatalf("%d, %d", len(w.ledger.held), w.rows())
		}
		w.leftWith(1e6, 0)
	})
	t.Run("the ledger hears of the pass only after its end", func(t *testing.T) {
		w := newWorld(t)
		w.ledger.lost = stopped
		w.ledger.hears = func(string) error { return &credit.Refusal{Code: "unknown_call"} }
		w.refuses(w.ask(newDoor(), nil), http.StatusServiceUnavailable, "try_again_later")
		w.ledger.hears = nil
		w.round()
		w.leftWith(1e6-1000, 1000) // not yet: it may be on its way
		w.later += unanswered + time.Second
		w.round()
		w.leftWith(1e6, 0)
	})
}

// Two pods settle at the same time, while receipts still come: each pass has one sum, the one in its row.
func TestTwoSettleAtOnce(t *testing.T) {
	w := newWorld(t)
	var jtis []string
	doors := map[string]*door{}
	for i := range 40 {
		me := newDoor()
		w.who.KeyName = fmt.Sprint(i / 4)
		_, p := w.gets(me, nil)
		jtis, doors[p.JTI] = append(jtis, p.JTI), me
	}
	w.later += shared.Longest + waitsFor - time.Second // within the next second they all end
	other := NewAccounts(w.table, w.ledger, w.accounts.Computers, w.accounts.Log)
	var all sync.WaitGroup
	for _, a := range []*Accounts{w.accounts, other, other} {
		all.Go(func() {
			for end := time.Now().Add(1500 * time.Millisecond); time.Now().Before(end); {
				if err := a.Round(t.Context()); err != nil {
					t.Error(err)
				}
			}
		})
	}
	for i := range 4 {
		all.Go(func() {
			for n := int64(1); n <= 100; n++ {
				for at := i * 10; at < i*10+10; at++ {
					jti := jtis[at]
					if err := w.accounts.take(t.Context(), pc1, []handedIn{{Receipt: doors[jti].signsFor(jti, n), Counted: n}}); err != nil {
						t.Error(err)
					}
				}
				time.Sleep(time.Millisecond)
			}
		})
	}
	all.Wait()
	w.round()
	for _, jti := range jtis {
		r := w.row(jti)
		if !r.Closed {
			t.Errorf("%+v", r)
		}
		w.costs(jti, int(r.Signed))
	}
}

// Whoever changes several passes takes them in the order of their numbers, whatever order they lie in. Else two pods, or a
// pod and somebody who leaves, wait for each other until the database ends one of them.
func TestEverybodyTakesThemInTheSameOrder(t *testing.T) {
	first, second := strings.Repeat("1", 32), strings.Repeat("2", 32)
	for name, c := range map[string]struct {
		before string
		later  time.Duration
		does   func(w *world) error
	}{
		"ends them":       {"ended_at = NULL", shared.Longest + waitsFor, func(w *world) error { return w.accounts.Round(w.t.Context()) }},
		"settles them":    {"ended_at = now()", 0, func(w *world) error { return w.accounts.Round(w.t.Context()) }},
		"forgets them":    {"ended_at = now(), closed_at = now()", keptFor + time.Hour, func(w *world) error { return w.accounts.Round(w.t.Context()) }},
		"ends his":        {"ended_at = NULL", 0, func(w *world) error { return w.table.EndWorkspace(w.t.Context(), workspace) }},
		"takes his along": {"ended_at = now(), closed_at = now()", 0, func(w *world) error { return w.table.EndWorkspace(w.t.Context(), workspace) }},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			for i, jti := range []string{second, first} { // the second one lies before the first one, and is older
				at := w.table.now().Add(time.Duration(i) * time.Second)
				if _, err := w.table.insert(t.Context(), given{jti: jti, workspace: workspace, key: "ci", run: run1, provider: pc1, kind: shared.AI, issued: at, expires: at.Add(shared.Longest)}); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := w.pool.Exec(t.Context(), `UPDATE build_gateway_direct_passes SET most = 9, `+c.before); err != nil {
				t.Fatal(err)
			}
			w.later = c.later + time.Minute
			other, err := w.pool.Begin(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = other.Rollback(context.Background()) }()
			if _, err := other.Exec(t.Context(), `SELECT FROM build_gateway_direct_passes WHERE jti = $1 FOR UPDATE`, first); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- c.does(w) }()
			for waits := false; !waits; time.Sleep(5 * time.Millisecond) {
				if err := w.pool.QueryRow(t.Context(), `SELECT EXISTS (SELECT FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock')`).Scan(&waits); err != nil {
					t.Fatal(err)
				}
				select {
				case err := <-done:
					t.Fatalf("it does not wait for the first one: %v", err)
				default:
				}
			}
			if _, err := other.Exec(t.Context(), `SELECT FROM build_gateway_direct_passes WHERE jti = $1 FOR UPDATE NOWAIT`, second); err != nil {
				t.Errorf("it has the second one and waits for the first one: %v", err)
			}
			if err := other.Rollback(t.Context()); err != nil {
				t.Fatal(err)
			}
			if err := <-done; err != nil && !errors.Is(err, errNotSettled) {
				t.Error(err)
			}
		})
	}
}

// A pass that the ledger has no answer for holds back no other one, and a ledger that is away is not asked 200 times.
func TestALedgerThatIsSilent(t *testing.T) {
	w := newWorld(t)
	var jtis []string
	for i := range 8 {
		me := newDoor()
		w.who.KeyName = fmt.Sprint(i / 4)
		_, p := w.gets(me, nil)
		jtis = append(jtis, p.JTI)
		w.kept(entry{"receipt": me.signsFor(p.JTI, 5), "counted": 5, "ended": true})
	}
	silent := errors.New("no answer")
	w.ledger.hears = func(string) error { return silent }
	if err := w.accounts.Round(t.Context()); !errors.Is(err, silent) || w.ledger.ends != failures {
		t.Errorf("%v after %d ends", err, w.ledger.ends)
	}
	stuck := "" // the first one, so that the others come after it
	w.ledger.hears = func(call string) error {
		if stuck = cmp.Or(stuck, call); call == stuck {
			return silent
		}
		return nil
	}
	if err := w.accounts.Round(t.Context()); !errors.Is(err, silent) {
		t.Error(err)
	}
	for _, jti := range jtis {
		want := 5
		if jti == stuck {
			want = -1
		}
		w.costs(jti, want)
	}
	// What the ledger refuses it refuses tomorrow too.
	w.ledger.hears = func(string) error { return &credit.Refusal{Code: "unknown_call"} }
	w.round()
	if r := w.row(stuck); !r.Closed || !strings.Contains(w.log.String(), "so it is not charged") {
		t.Errorf("%+v", r)
	}
}

// The customer's own computer: nothing is held, nothing is counted, nothing is settled, and nobody misses a receipt.
func TestTheOwnComputer(t *testing.T) {
	w, me := newWorld(t), newDoor()
	w.ledger.free = true
	for range 4 {
		s, p := w.gets(me, nil)
		if !p.Own || p.Most != mostUnits || s.Most != mostUnits {
			t.Errorf("%+v", p)
		}
		w.kept(entry{"receipt": me.signsFor(p.JTI, 40), "counted": 40, "ended": true}, entry{"jti": p.JTI, "counted": 90, "ended": true})
		if r := w.row(p.JTI); r != (aRow{}) {
			t.Errorf("%+v", r)
		}
		w.later += shared.Longest + waitsFor
		w.round()
		if r := w.row(p.JTI); !r.Closed || r.Signed != 0 {
			t.Errorf("%+v", r)
		}
	}
	if len(w.ledger.held) != 0 || w.ledger.ends != 0 {
		t.Errorf("%d held, %d ends", len(w.ledger.held), w.ledger.ends)
	}
	if _, p := w.gets(me, nil); p.Run != run1 {
		t.Errorf("it goes to %s", p.Run)
	}
}

// A month later nothing says any more who was where.
func TestOldPassesAreForgotten(t *testing.T) {
	w := newWorld(t)
	w.gets(newDoor(), nil)
	w.later += shared.Longest + waitsFor
	w.round()
	w.later += keptFor - time.Hour
	w.round()
	if w.rows() != 1 {
		t.Error("it is gone too early")
	}
	w.later += 2 * time.Hour
	w.round()
	if w.rows() != 0 {
		t.Error("it is still there")
	}
}
