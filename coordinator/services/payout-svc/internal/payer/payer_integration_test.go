//go:build integration

package payer

import (
	"context"
	"errors"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/iogrid/iogrid/coordinator/services/payout-svc/internal/chain"
	"github.com/iogrid/iogrid/coordinator/services/payout-svc/internal/fakechain"
)

var refusal = map[string]any{"InstructionError": []any{0, "Custom"}}

func lost(int) fakechain.Verdict { return fakechain.Verdict{Lose: true} }

func TestAPayoutReachesTheWallet(t *testing.T) {
	w := fresh(t)
	payout, wallet, owner := w.one()
	w.ends()
	w.must(payout, "paid: paid")
	w.got(wallet, earned)
	w.sent(1)
	if lamports, left := w.net.Has(); lamports != sol-fakechain.Fee-fakechain.Rent || left != 10_000*grid-earned {
		t.Errorf("the paying wallet has %d lamports and %d", lamports, left)
	}
	if signature := w.text(`SELECT signature FROM owner_payout WHERE id = $1`, payout); signature != w.net.Sent()[0] {
		t.Errorf("the owner is shown %s, and %s was sent", signature, w.net.Sent()[0])
	}
	// The next one costs no account.
	second := w.approve(owner, wallet, 2)
	w.ends()
	w.must(second, "paid: paid")
	w.got(wallet, earned, 2*earned)
	if lamports, _ := w.net.Has(); lamports != sol-2*fakechain.Fee-fakechain.Rent {
		t.Errorf("the paying wallet has %d lamports", lamports)
	}
	w.alarmed("")
}

func TestAPayoutReachesAPingWallet(t *testing.T) {
	w := fresh(t)
	owner := uuid.New()
	wallet := w.pingWallet(owner)
	payout := w.approve(owner, wallet, 1)
	w.ends()
	w.must(payout, "paid: paid")
	w.got(wallet, earned)
	w.sent(1)
	w.alarmed("")
}

func TestWhatACustomerSendsReachesHisWallet(t *testing.T) {
	w := fresh(t)
	owner := uuid.New()
	wallet := w.pingWallet(owner)
	payout, workspace := w.sends(owner, wallet)
	w.ends()
	w.must(payout, "paid: paid")
	w.got(wallet, fifty)
	w.sent(1)
	w.left(workspace, 80*grid-fifty)
	w.alarmed("")
}

// What the chain refuses for good is in the balance again, once.
func TestWhatACustomerSendsComesBack(t *testing.T) {
	w := fresh(t)
	w.net.OnSend(func(int) fakechain.Verdict { return fakechain.Verdict{Fail: refusal} })
	owner := uuid.New()
	wallet := w.pingWallet(owner)
	payout, workspace := w.sends(owner, wallet)
	p := w.worker(nil)
	w.until(p, func() bool { return strings.HasPrefix(w.is(payout), "open: failed") })
	if strings.HasPrefix(w.is(payout), "open") {
		w.left(workspace, 80*grid-fifty) // refused once is not refused for good
	}
	w.ends()
	w.must(payout, "the network refused it: failed, failed, failed")
	w.got(wallet)
	w.left(workspace, 80*grid)
	w.net.OnSend(nil)
	w.rounds(w.worker(nil), 10)
	w.sent(3)
	w.left(workspace, 80*grid)
}

// While nobody can ask the chain, nobody knows, so nothing comes back and nothing goes out twice.
func TestTheChainIsAwayWhileACustomerSends(t *testing.T) {
	w := fresh(t)
	owner := uuid.New()
	wallet := w.pingWallet(owner)
	payout, workspace := w.sends(owner, wallet)
	away := func(string) error { return errors.New("the chain is away") }
	p := w.worker(nil)
	w.net.OnCall(away) // before anything is signed
	ctx, stop := context.WithTimeout(t.Context(), time.Second)
	p.Run(ctx)
	stop()
	w.must(payout, "open")
	w.left(workspace, 80*grid-fifty)

	// And right after it was sent, for longer than it can count.
	w.net.OnCall(nil)
	w.net.OnSend(func(int) fakechain.Verdict { return fakechain.Verdict{Last: true, Answer: "timeout"} })
	w.until(p, func() bool { return len(w.net.Sent()) > 0 })
	w.net.OnCall(away)
	w.net.Advance(400)
	ctx, stop = context.WithTimeout(t.Context(), time.Second)
	p.Run(ctx)
	stop()
	w.must(payout, "open: under way")
	w.left(workspace, 80*grid-fifty)
	w.net.OnCall(nil)
	w.ends()
	w.must(payout, "paid: paid")
	w.got(wallet, fifty)
	w.left(workspace, 80*grid-fifty)
}

func TestWhatChangedSinceACustomerSent(t *testing.T) {
	for name, c := range map[string]struct {
		change func(w *world, payout, owner, workspace uuid.UUID)
		is     string
		left   int64
	}{
		"he changed his wallet": {func(w *world, _, owner, _ uuid.UUID) { w.wallet(owner) }, "you changed your wallet", 80 * grid},
		"he disconnected it": {func(w *world, _, owner, _ uuid.UUID) {
			w.do(`INSERT INTO payout_wallet_ended (wallet_id) SELECT id FROM payout_wallet WHERE owner_user_id = $1`, owner)
		}, "you changed your wallet", 80 * grid},
		"he was stopped": {func(w *world, _, owner, _ uuid.UUID) {
			w.do(`INSERT INTO owner_payout_stop (owner_user_id, stopped, who, why) VALUES ($1, true, 'an operator', 'a test')`, owner)
		}, "your payouts were stopped", 80 * grid},
		"his credit was frozen": {func(w *world, _, _, workspace uuid.UUID) {
			w.do(`UPDATE credit_account SET frozen_at = now(), frozen_why = 'a test' WHERE workspace_id = $1`, workspace)
		}, "your credit was frozen", 80 * grid},
		"it became more": {func(w *world, payout, _, _ uuid.UUID) {
			w.around(`UPDATE owner_payout SET amount = amount + 1 WHERE id = $1`, payout)
		}, "open", 80*grid - fifty},
		"it came back by hand": {func(w *world, payout, _, workspace uuid.UUID) {
			w.do(`INSERT INTO credit_entry (workspace_id, kind, reference, available, reserved, who)
				SELECT workspace_id, 'send_back', id::text, amount, 0, 'by hand' FROM wallet_send WHERE payout_id = $1`, payout)
			w.do(`UPDATE credit_account SET available = available + 50000000000 WHERE workspace_id = $1`, workspace)
		}, "open", 80 * grid},
	} {
		t.Run(name, func(t *testing.T) {
			w := fresh(t)
			owner := uuid.New()
			payout, workspace := w.sends(owner, w.pingWallet(owner))
			c.change(w, payout, owner, workspace)
			w.rounds(w.worker(nil), 25)
			w.must(payout, c.is)
			w.sent(0)
			w.left(workspace, c.left)
			if got := w.alarms(); (got != "") != (c.is == "open") {
				t.Errorf("the alarms are about %q", got)
			}
		})
	}
}

// mortal is a payout-svc that ends at one event: before or after a call of the chain or a
// query of the database. Nothing it does after that has an effect.
type mortal struct {
	at     string
	left   atomic.Int64
	dead   atomic.Bool
	cancel context.CancelFunc
}

func (m *mortal) event(at string) {
	if at == m.at && m.left.Add(-1) == 0 {
		m.dead.Store(true)
		m.cancel()
	}
}

func (m *mortal) call(string) error {
	m.event("before a call")
	if m.dead.Load() {
		return errors.New("nobody asked")
	}
	return nil
}

func (m *mortal) answer(string) { m.event("after a call") }

func (m *mortal) TraceQueryStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	m.event("before a query")
	if m.dead.Load() {
		ctx, cancel := context.WithCancel(ctx)
		cancel()
		return ctx
	}
	return ctx
}

func (m *mortal) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {
	m.event("after a query")
}

// TestPaidOnceWhereverItEnds ends payout-svc before and after every single call of the chain
// and of the database, starts it anew, and counts what the owner got.
func TestPaidOnceWhereverItEnds(t *testing.T) {
	paidOnce(t, earned, func(w *world, owner uuid.UUID, wallet string) (uuid.UUID, func()) {
		return w.approve(owner, wallet, 1), func() {}
	})
}

// The same for what a customer sends: it also left his balance once.
func TestSentOnceWhereverItEnds(t *testing.T) {
	paidOnce(t, fifty, func(w *world, owner uuid.UUID, wallet string) (uuid.UUID, func()) {
		payout, workspace := w.sends(owner, wallet)
		return payout, func() { w.left(workspace, 80*grid-fifty) }
	})
}

func paidOnce(t *testing.T, amount uint64, approve func(w *world, owner uuid.UUID, wallet string) (uuid.UUID, func())) {
	w := fresh(t)
	owner := uuid.New()
	wallet := w.wallet(owner)
	for name, c := range map[string]struct {
		send func(n int) fakechain.Verdict
		away int // blocks until it is started again
	}{
		"it goes through":     {},
		"it is away for long": {away: 400},
		"the first is lost":   {send: func(n int) fakechain.Verdict { return fakechain.Verdict{Lose: n == 1} }},
		"slow and no answer":  {send: func(int) fakechain.Verdict { return fakechain.Verdict{Last: true, Answer: "timeout"} }},
	} {
		for _, at := range []string{"before a call", "after a call", "before a query", "after a query"} {
			t.Run(name+", "+at, func(t *testing.T) {
				w := &world{T: t, db: w.db, set: w.set}
				for n := int64(1); ; n++ {
					w.clear()
					w.newChain()
					w.net.OnSend(c.send)
					payout, check := approve(w, owner, wallet)

					ctx, cancel := context.WithCancel(t.Context())
					m := &mortal{at: at, cancel: cancel}
					m.left.Store(n)
					w.net.OnCall(m.call)
					w.net.OnAnswer(m.answer)
					watched := make(chan struct{})
					go func() {
						defer close(watched)
						for w.is(payout) != "paid: paid" && ctx.Err() == nil && !strings.HasSuffix(w.is(payout), "paid") {
							time.Sleep(time.Millisecond)
						}
						cancel()
					}()
					w.worker(m).Run(ctx)
					cancel()
					<-watched // else it asks for a payout that the next round has cleared away
					w.net.OnCall(nil)
					w.net.OnAnswer(nil)
					if !m.dead.Load() {
						if n < 10 {
							t.Fatalf("there were only %d places to end it", n-1)
						}
						t.Logf("%d places", n-1)
						return
					}
					w.net.Advance(c.away)
					w.ends()
					w.got(wallet, amount)
					check()
					if is := w.is(payout); !strings.HasPrefix(is, "paid: ") || strings.Count(is, "paid") != 2 {
						t.Fatalf("ended at place %d: %s", n, is)
					}
					w.alarmed("")
				}
			})
		}
	}
}

func TestTheAnswerIsLost(t *testing.T) {
	w := fresh(t)
	w.net.OnSend(func(int) fakechain.Verdict { return fakechain.Verdict{Answer: "the connection broke"} })
	payout, wallet, _ := w.one()
	w.ends()
	w.must(payout, "paid: paid")
	w.got(wallet, earned)
	w.sent(1)
}

func TestTheSameIsSentAgainAsLongAsItCounts(t *testing.T) {
	w := fresh(t)
	w.net.PerCall(4)
	w.net.OnSend(func(n int) fakechain.Verdict { return fakechain.Verdict{Lose: n < 3} })
	payout, wallet, _ := w.one()
	w.ends()
	w.must(payout, "paid: paid")
	w.got(wallet, earned)
	w.sent(1)
	if n := len(w.net.Sent()); n < 3 {
		t.Errorf("it was sent %d times", n)
	}
}

func TestASecondTransactionOnlyWhenTheFirstCannotCount(t *testing.T) {
	w := fresh(t)
	w.net.OnSend(lost)
	payout, wallet, _ := w.one()
	w.until(w.worker(nil), func() bool { return strings.HasPrefix(w.is(payout), "open: lost, ") })
	w.net.OnSend(nil)
	w.ends()
	w.got(wallet, earned)
	if is := w.is(payout); !strings.HasPrefix(is, "paid: lost, ") || !strings.HasSuffix(is, ", paid") {
		t.Errorf("it is %q", is)
	}
	bad := w.text(`SELECT count(*)::text FROM payout_attempt a JOIN payout_attempt b ON b.payout_id = a.payout_id AND b.id > a.id
		WHERE b.first_height <= a.last_height`)
	if bad != "0" {
		t.Error("a second one was signed while a block could still take the first")
	}
}

// A transaction that no node knew, and that a block holds in the end.
func TestALateTransactionIsNotLost(t *testing.T) {
	w := fresh(t)
	w.net.PerCall(7)
	w.net.OnSend(func(n int) fakechain.Verdict { return fakechain.Verdict{Lose: n > 1, Last: true} })
	payout, wallet, _ := w.one()
	w.ends()
	w.must(payout, "paid: paid")
	w.got(wallet, earned)
	w.sent(1)
}

func TestOnlyOneWorks(t *testing.T) {
	w := fresh(t)
	payout, wallet, _ := w.one()
	first, err := w.db.Acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := first.Exec(t.Context(), `SELECT pg_advisory_lock(hashtextextended('payout-svc', 0))`); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	w.worker(nil).Run(ctx)
	if n := w.net.Calls(""); n != 0 {
		t.Errorf("a second one made %d calls", n)
	}
	if err := first.Conn().Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	first.Release()
	// Two that run side by side.
	ctx, cancel = context.WithCancel(t.Context())
	other := make(chan struct{})
	go func() { defer close(other); w.worker(nil).Run(ctx) }()
	w.ends()
	cancel()
	<-other
	w.must(payout, "paid: paid")
	w.got(wallet, earned)
	w.sent(1)
}

// A node that has not kept the time of a transaction does not say that it is lost.
func TestANodeWithoutItsPastIsNoWitness(t *testing.T) {
	for name, forget := range map[string]func(*world){
		"it began anew": func(w *world) { w.net.Advance(1); w.net.Forget() },
		"a hole":        func(w *world) { w.net.Advance(1); w.net.Hole(30) },
	} {
		t.Run(name, func(t *testing.T) {
			w := fresh(t)
			w.set.Late = time.Millisecond
			w.net.OnSend(func(int) fakechain.Verdict { w.net.PerCall(0); return fakechain.Verdict{Answer: "timeout"} })
			payout, wallet, _ := w.one()
			w.until(w.worker(nil), func() bool { return w.is(payout) == "open: under way" && len(w.net.Sent()) > 0 })
			forget(w)
			w.net.Advance(200)
			w.net.PerCall(40)
			w.rounds(w.worker(nil), 30)
			w.must(payout, "open: under way")
			w.got(wallet, earned)
			w.sent(1)
			if got := w.alarms(); !strings.Contains(got, "attempt "+w.net.Sent()[0]) {
				t.Errorf("the alarms are about %q", got)
			}
		})
	}
}

// The statuses of a node may be older than its blocks: one look is not enough.
func TestOneLookIsNotEnough(t *testing.T) {
	w := fresh(t)
	w.set.Second = time.Hour
	w.net.OnSend(lost)
	payout, _, _ := w.one()
	w.until(w.worker(nil), func() bool {
		return w.text(`SELECT count(missed_at)::text FROM payout_attempt`) == "1"
	})
	w.rounds(w.worker(nil), 10)
	w.must(payout, "open: under way")
	w.sent(1)
}

func TestANodeWhoseStatusesAreOldIsAskedAgain(t *testing.T) {
	w := fresh(t)
	w.net.Lag(100)
	payout, wallet, _ := w.one()
	w.ends()
	w.must(payout, "paid: paid")
	w.got(wallet, earned)
	w.sent(1)
}

// lateOne is a payout that was sent and that no block has yet, on a chain that stands still.
func (w *world) lateOne() (payout uuid.UUID, wallet string) {
	w.Helper()
	w.net.PerCall(1)
	w.net.OnSend(func(int) fakechain.Verdict { return fakechain.Verdict{Last: true} })
	payout, wallet, _ = w.one()
	w.until(w.worker(nil), func() bool { return w.is(payout) == "open: under way" })
	w.net.PerCall(0)
	w.got(wallet)
	return payout, wallet
}

// Its blocks are new and its statuses are from before the payout: "I do not know it" is no answer.
func TestAnOldStatusIsNoWitness(t *testing.T) {
	w := fresh(t)
	payout, wallet := w.lateOne()
	w.net.Advance(300)
	w.got(wallet, earned)
	w.net.Lag(400)
	w.rounds(w.worker(nil), 30)
	w.must(payout, "open: under way")
	w.net.Lag(0)
	w.net.PerCall(40)
	w.ends()
	w.must(payout, "paid: paid")
	w.got(wallet, earned)
}

// A look that found nothing does not count any more once a node knows the transaction.
func TestAFindEndsTheFirstLook(t *testing.T) {
	w := fresh(t)
	payout, wallet := w.lateOne()
	for n := 0; n < 200 && len(w.net.Got(wallet)) == 0; n++ {
		w.net.Advance(1)
	}
	w.around(`UPDATE payout_attempt SET missed_at = now() - interval '2 hours'`)
	w.rounds(w.worker(nil), 3)
	w.must(payout, "open: under way")
	if n := w.text(`SELECT count(missed_at)::text FROM payout_attempt`); n != "0" {
		t.Error("the look from before still counts")
	}
}

// Paid is what no fork can take back.
func TestAForkTakesATransactionBack(t *testing.T) {
	w := fresh(t)
	w.net.PerCall(2)
	payout, wallet, _ := w.one()
	before := w.net.Now()
	w.until(w.worker(nil), func() bool { return len(w.net.Got(wallet)) == 1 })
	w.must(payout, "open: under way")
	w.net.Fork(before)
	w.got(wallet)
	w.net.PerCall(40)
	w.ends()
	w.got(wallet, earned)
	if is := w.is(payout); !strings.HasSuffix(is, " paid") {
		t.Errorf("it is %q", is)
	}
}

func TestAnotherChain(t *testing.T) {
	w := fresh(t)
	right := w.net.Genesis()
	waiting, wallet, _ := w.one()
	w.net.Become("other")
	w.until(w.worker(nil), func() bool { return w.alarms() != "" })
	w.rounds(w.worker(nil), 30)
	w.alarmed("other chain")
	w.must(waiting, "open")
	w.sent(0)
	w.net.Become(right)

	// One is under way when the settings name another chain: that chain cannot say that it is lost.
	w.net.OnSend(lost)
	w.until(w.worker(nil), func() bool { return w.is(waiting) == "open: under way" })
	w.net.OnSend(nil)
	w.net.Become("other")
	w.genesis = "other"
	p := w.worker(nil)
	w.net.Advance(200)
	w.rounds(p, 30)
	w.must(waiting, "open: under way")
	w.got(wallet)
	w.net.Become(right)
	w.genesis = right
	w.ends()
	w.got(wallet, earned)
}

func TestANodeThatIsBehind(t *testing.T) {
	w := fresh(t)
	w.set.Late = 50 * time.Millisecond
	payout, _, _ := w.one()
	w.net = fakechain.New(t, sol, 10_000*grid) // its last blocks are three months old
	w.net.PerCall(0)
	w.genesis = w.net.Genesis()
	w.until(w.worker(nil), func() bool { return w.alarms() != "" })
	w.alarmed("stuck")
	if why := w.text(`SELECT text FROM alarm`); !strings.Contains(why, "the node is behind") {
		t.Errorf("the reason is %q", why)
	}
	w.must(payout, "open")
	w.sent(0)
}

// Its clock says a few minutes only, but another node has shown us a later block.
func TestANodeThatIsALittleBehind(t *testing.T) {
	w := fresh(t)
	w.set.Late = 50 * time.Millisecond
	payout, _, _ := w.one()
	w.do(`INSERT INTO payout_look (slot, who) VALUES (1000000, 'another node')`)
	w.until(w.worker(nil), func() bool { return w.alarms() != "" })
	w.alarmed("stuck")
	if why := w.text(`SELECT text FROM alarm`); !strings.Contains(why, "was seen before") {
		t.Errorf("the reason is %q", why)
	}
	w.must(payout, "open")
	w.sent(0)
}

func TestTheChainRefusesATransfer(t *testing.T) {
	w := fresh(t)
	w.net.OnSend(func(n int) fakechain.Verdict {
		if n < 3 {
			return fakechain.Verdict{Fail: refusal}
		}
		return fakechain.Verdict{}
	})
	payout, wallet, _ := w.one()
	w.ends()
	w.must(payout, "paid: failed, failed, paid")
	w.got(wallet, earned)
	w.alarmed("")
}

func TestARefusedPayoutComesBackOnce(t *testing.T) {
	w := fresh(t)
	w.net.OnSend(func(int) fakechain.Verdict { return fakechain.Verdict{Fail: refusal} })
	payout, wallet, _ := w.one()
	w.ends()
	w.must(payout, "the network refused it: failed, failed, failed")
	w.got(wallet)
	w.sent(3)
	w.alarmed("payout " + payout.String())
	w.net.OnSend(nil)
	w.rounds(w.worker(nil), 10)
	w.sent(3)
	if held := w.text(`SELECT count(*)::text FROM owner_payout_item WHERE held`); held != "0" {
		t.Error("its builds are not payable again")
	}
}

// A database that is put back to a moment before the transfer knows nothing of it. What the
// wallet did itself says so.
func TestARestoredDatabase(t *testing.T) {
	w := fresh(t)
	payout, wallet, _ := w.one()
	w.ends()
	signature := w.net.Sent()[0]
	takeBack := func() {
		w.around(forget)
	}
	takeBack()
	w.until(w.worker(nil), func() bool { return w.alarms() != "" })
	w.rounds(w.worker(nil), 20)
	w.alarmed("history")
	w.must(payout, "open")
	w.got(wallet, earned)
	w.sent(1)

	// An operator enters what the chain shows, and the next payout goes out.
	w.do(`SELECT payout_seen($1, $2, 'an operator')`, signature, payout)
	next, second, _ := w.one()
	w.ends()
	w.must(payout, "paid")
	w.must(next, "paid: paid")
	w.got(wallet, earned)
	w.got(second, earned)
}

const forget = `DELETE FROM payout_attempt; DELETE FROM payout_look; UPDATE owner_payout SET paid_at = NULL, signature = NULL`

// The tables go back to an earlier hour while a worker works. It knows more than they do.
func TestTheBooksGoBackUnderAWorker(t *testing.T) {
	const newest = `(SELECT max(id) FROM payout_attempt)`
	for _, when := range []string{"between two rounds", "while a payout is signed", "just after one was signed", "and its number was given again"} {
		t.Run(when, func(t *testing.T) {
			w := fresh(t)
			payout, wallet, _ := w.one()
			p := w.worker(nil)
			w.until(p, func() bool { return w.is(payout) == "paid: paid" })
			var once sync.Once
			w.net.OnSend(func(int) fakechain.Verdict {
				w.net.PerCall(1)
				if when == "just after one was signed" {
					once.Do(func() { w.around(`DELETE FROM payout_attempt WHERE id = ` + newest) })
				}
				return fakechain.Verdict{Last: true}
			})
			second, his, _ := w.one()
			underWay := func() bool { return w.is(second) == "open: under way" && len(w.net.Sent()) > 1 }
			switch when {
			case "between two rounds":
				w.until(p, underWay)
				w.around(forget)
			case "and its number was given again":
				w.until(p, underWay)
				w.around(`UPDATE payout_attempt SET signature = reverse(signature) WHERE id = ` + newest)
			case "while a payout is signed":
				w.net.OnCall(func(method string) error {
					if method == "getLatestBlockhash" {
						once.Do(func() { w.around(forget) })
					}
					return nil
				})
			}
			// The worker that goes on, and its next turn as well.
			w.until(p, func() bool { return w.alarms() != "" })
			w.net.Advance(400)
			rounds, looks := w.net.Calls("getGenesisHash"), 0
			w.until(p, func() bool { looks++; return looks > 50 })
			if w.net.Calls("getGenesisHash") != rounds {
				t.Error("it goes on")
			}
			w.alarmed("books")
			w.got(wallet, earned)
			if n := len(w.net.Got(his)); n > 1 || n == 1 && when == "while a payout is signed" {
				t.Errorf("the second wallet was paid %d times", n)
			}

			// A new one reads the past of the wallet, and stops as well.
			w.until(w.worker(nil), func() bool { return strings.Contains(w.alarms(), "history") })
			w.got(wallet, earned)
		})
	}
}

// As the next one, but the node that names the newest final block is behind.
func TestTheWaitIsNotCountedFromAnOldBlock(t *testing.T) {
	for _, old := range []int{0, 100, 140, 200, 400, -400} { // below 0: only at the first question
		t.Run(strconv.Itoa(old), func(t *testing.T) {
			w := fresh(t)
			w.set.Skew = 0
			w.net.OnSend(func(n int) fakechain.Verdict { w.net.PerCall(0); return fakechain.Verdict{Last: n == 1} })
			payout, wallet, _ := w.one()
			w.until(w.worker(nil), func() bool { return len(w.net.Sent()) > 0 })
			w.net.Advance(20)
			w.net.PerCall(1)
			w.net.Old("getEpochInfo finalized", max(old, -old))
			asked := 0
			w.net.OnCall(func(method string) error {
				if method == "getEpochInfo" {
					if asked++; asked > 1 && old < 0 {
						w.net.Old("", 0)
					}
				}
				return nil
			})
			w.around(forget)
			w.until(w.worker(nil), func() bool {
				return w.alarms() != "" || strings.HasPrefix(w.is(payout), "paid") || len(w.net.Sent()) > 3
			})
			w.net.Advance(400)
			w.alarmed("history")
			w.got(wallet, earned)
		})
	}
}

// The same while the transaction is still on its way: the wait at the start is long enough
// for it to end first.
func TestARestoredDatabaseAndATransactionOnItsWay(t *testing.T) {
	for _, last := range []bool{false, true} {
		w := fresh(t)
		w.net.OnSend(func(int) fakechain.Verdict { w.net.PerCall(0); return fakechain.Verdict{Last: last} })
		payout, wallet, _ := w.one()
		w.until(w.worker(nil), func() bool { return len(w.net.Sent()) > 0 })
		w.net.PerCall(1) // the new worker is at work long before the transaction can be seen
		w.around(`DELETE FROM payout_attempt; DELETE FROM payout_look; UPDATE owner_payout SET paid_at = NULL, signature = NULL`)
		w.until(w.worker(nil), func() bool { return w.alarms() != "" })
		w.alarmed("history")
		w.must(payout, "open")
		w.got(wallet, earned)
		w.sent(1)
	}
}

// The books say paid or failed; what the wallet did says the other.
func TestTheBooksAgainstTheWallet(t *testing.T) {
	w := fresh(t)
	payout, _, _ := w.one()
	w.ends()
	w.must(payout, "paid: paid")
	w.around(`UPDATE payout_attempt SET outcome = 'lost'`)
	next, _, _ := w.one()
	w.until(w.worker(nil), func() bool { return w.alarms() != "" })
	w.alarmed("history")
	w.must(next, "open")
	w.sent(1)

	w = fresh(t)
	w.net.OnSend(func(int) fakechain.Verdict { return fakechain.Verdict{Fail: "refused"} })
	payout, _, _ = w.one()
	w.until(w.worker(nil), func() bool { return strings.HasPrefix(w.is(payout), "open: failed") })
	w.around(`UPDATE payout_attempt SET outcome = 'paid' WHERE id = (SELECT min(id) FROM payout_attempt);
		DELETE FROM payout_attempt WHERE outcome = ''`)
	w.one()
	w.until(w.worker(nil), func() bool { return w.alarms() != "" })
	w.alarmed("history")
}

func TestTheWalletWasUsedByHand(t *testing.T) {
	w := fresh(t)
	hand := w.net.ByHand(nil)
	payout, wallet, _ := w.one()
	w.until(w.worker(nil), func() bool { return w.alarms() != "" })
	w.rounds(w.worker(nil), 20)
	w.alarmed("history")
	w.must(payout, "open")
	w.sent(0)
	w.do(`SELECT payout_seen($1, NULL, 'an operator')`, hand)
	w.ends()
	w.got(wallet, earned)
}

// Whoever sends something to the wallet cannot stop the payouts, however often.
func TestStrangersDoNotStopThePayouts(t *testing.T) {
	w := fresh(t)
	for range 8 {
		w.net.Gift()
	}
	payout, wallet, _ := w.one()
	w.ends()
	w.must(payout, "paid: paid")
	w.got(wallet, earned)
	w.alarmed("")
}

// The node has a transaction of a stranger and does not give it out. The payouts wait, the
// alarm names it, and once a person has looked at it they go on.
func TestATransactionThatCannotBeRead(t *testing.T) {
	w := fresh(t)
	w.set.Late = 0
	first, second := w.net.Gift(), w.net.Gift()
	w.net.Gift()
	refused := false
	w.net.OnCall(func(method string) error {
		if method == "getTransaction" && !refused { // the newest first, and that is the third
			refused = true
			return nil
		}
		if method == "getTransaction" {
			return errors.New("transaction version (1) is not supported by the requesting client")
		}
		return nil
	})
	payout, wallet, _ := w.one()
	w.until(w.worker(nil), func() bool { return w.alarms() != "" })
	w.rounds(w.worker(nil), 20)
	w.alarmed("unread")
	if text := w.text(`SELECT text FROM alarm`); !strings.HasSuffix(text, "They are: "+second+", "+first) {
		t.Errorf("the alarm does not name %s and %s: %s", second, first, text)
	}
	w.must(payout, "open")
	w.sent(0)
	w.do(`SELECT payout_seen(one, NULL, 'an operator') FROM unnest($1::text[]) one`, []string{first, second})
	w.ends()
	w.must(payout, "paid: paid")
	w.got(wallet, earned)
}

func TestTheHistoryReachesBackToTheLastLook(t *testing.T) {
	w := fresh(t)
	payout, _, _ := w.one()
	w.net.Forget() // the node was set up anew, and the books begin ten days ago
	w.until(w.worker(nil), func() bool { return w.alarms() != "" })
	w.alarmed("past")
	w.must(payout, "open")
	w.sent(0)
}

func TestTheRentIsPaidOnce(t *testing.T) {
	closed := "the GRID account of your wallet was closed, and we open it only once: open it again in your wallet"
	recent := "we opened a GRID account for you less than 30 days ago: open the one of this wallet yourself, or wait"

	t.Run("the account was closed", func(t *testing.T) {
		w := fresh(t)
		_, wallet, owner := w.one()
		w.ends()
		w.net.Close(wallet)
		second := w.approve(owner, wallet, 1)
		w.ends()
		w.must(second, closed)
		w.sent(1)
		// He opens it himself.
		w.net.Open(wallet)
		third := w.approve(owner, wallet, 1)
		w.ends()
		w.must(third, "paid: paid")
		w.got(wallet, earned, earned)
	})
	t.Run("another wallet of the same owner", func(t *testing.T) {
		w := fresh(t)
		_, _, owner := w.one()
		w.ends()
		second := w.wallet(owner)
		payout := w.approve(owner, second, 1)
		w.ends()
		w.must(payout, recent)
		w.sent(1)
		w.around(`UPDATE payout_attempt SET created_at = now() - interval '31 days'`)
		payout = w.approve(owner, second, 1)
		w.ends()
		w.must(payout, "paid: paid")
		w.got(second, earned)
	})
	t.Run("a wallet that has an account costs nothing", func(t *testing.T) {
		w := fresh(t)
		payout, wallet, _ := w.one()
		w.net.Open(wallet)
		w.ends()
		w.must(payout, "paid: paid")
		if lamports, _ := w.net.Has(); lamports != sol-fakechain.Fee {
			t.Errorf("the paying wallet has %d lamports", lamports)
		}
	})
}

func TestAnAccountThatIsNotHis(t *testing.T) {
	for name, change := range map[string]func(w *world, wallet string){
		"frozen": func(w *world, wallet string) { w.net.Freeze(wallet, true) },
		"sold":   func(w *world, wallet string) { w.net.Sell(wallet, w.net.Mint) },
	} {
		t.Run(name, func(t *testing.T) {
			w := fresh(t)
			payout, wallet, _ := w.one()
			w.net.Open(wallet)
			change(w, wallet)
			w.ends()
			w.must(payout, "the GRID account of your wallet is frozen or belongs to somebody else")
			w.sent(0)
		})
	}
}

func TestTheWalletIsEmpty(t *testing.T) {
	for name, c := range map[string]struct {
		sol, grid uint64
		alarms    string
	}{
		"no SOL for the account": {fakechain.KeepAtRest + fakechain.Rent + fakechain.Fee - 1, 10_000 * grid, "sol, empty"},
		"no GRID":                {sol, earned - 1, "grid, empty"},
	} {
		t.Run(name, func(t *testing.T) {
			w := fresh(t)
			payout, wallet, _ := w.one()
			w.net.SOL(c.sol)
			w.net.Fill(c.grid)
			w.until(w.worker(nil), func() bool { return strings.Contains(w.alarms(), "empty") })
			w.rounds(w.worker(nil), 20)
			w.alarmed(c.alarms)
			w.must(payout, "open")
			w.sent(0)
			// What is just enough is enough.
			w.net.SOL(max(c.sol, fakechain.KeepAtRest+fakechain.Rent+fakechain.Fee))
			w.net.Fill(max(c.grid, earned))
			w.ends()
			w.got(wallet, earned)
		})
	}
}

// What is under way is still in the balance, and it is not there for a second payout.
func TestWhatIsUnderWayIsSpent(t *testing.T) {
	w := fresh(t)
	first, _, _ := w.one()
	second, _, _ := w.one()
	w.net.Fill(earned)
	w.net.OnSend(func(int) fakechain.Verdict { w.net.PerCall(0); return fakechain.Verdict{Lose: true} })
	rounds := 0
	w.until(w.worker(nil), func() bool {
		if rounds == 0 && len(w.net.Sent()) > 0 {
			rounds = w.net.Calls("getGenesisHash")
		}
		return rounds > 0 && w.net.Calls("getGenesisHash") > rounds+5
	})
	w.must(first, "open: under way")
	w.must(second, "open")
	w.alarmed("grid") // it runs low, and it is not empty
	w.sent(1)
}

func TestTheKeyHasARightOverTheToken(t *testing.T) {
	for name, right := range map[string]func(*fakechain.Chain){
		"to mint": (*fakechain.Chain).MayMint, "by an extension": (*fakechain.Chain).MayTake,
	} {
		t.Run(name, func(t *testing.T) {
			w := fresh(t)
			payout, _, _ := w.one()
			right(w.net)
			w.until(w.worker(nil), func() bool { return w.alarms() != "" })
			w.rounds(w.worker(nil), 20)
			w.alarmed("token")
			w.must(payout, "open")
			w.sent(0)
		})
	}
}

func TestTheLimitsOfADay(t *testing.T) {
	t.Run("of an owner", func(t *testing.T) {
		w := fresh(t)
		w.set.OwnerPerDay = 2 * earned
		first, wallet, owner := w.one()
		p := w.worker(nil)
		w.until(p, func() bool { return w.is(first) == "paid: paid" })
		second := w.approve(owner, wallet, 1)
		w.until(p, func() bool { return w.is(second) == "paid: paid" })
		third := w.approve(owner, wallet, 1)
		other, _, _ := w.one()
		w.until(p, func() bool { return w.is(other) == "paid: paid" })
		w.rounds(p, 20)
		w.must(third, "open")
		w.must(other, "paid: paid")
		w.got(wallet, earned, earned)
		w.around(`UPDATE payout_attempt SET day = day - 1`)
		w.ends()
		w.got(wallet, earned, earned, earned)
	})
	t.Run("one payout above it", func(t *testing.T) {
		w := fresh(t)
		w.set.OwnerPerDay = earned - 1
		payout, _, _ := w.one()
		w.until(w.worker(nil), func() bool { return w.alarms() != "" })
		w.alarmed("payout " + payout.String())
		w.must(payout, "open")
		w.sent(0)
	})
	t.Run("of all", func(t *testing.T) {
		w := fresh(t)
		w.set.AllPerDay = 2*earned + earned/2
		w.one()
		w.one()
		third, _, _ := w.one()
		w.until(w.worker(nil), func() bool { return w.alarms() != "" })
		w.rounds(w.worker(nil), 20)
		w.alarmed("limit")
		w.must(third, "open")
		w.sent(2)
	})
	t.Run("of the fees", func(t *testing.T) {
		w := fresh(t)
		w.set.LamportsPerDay = fakechain.Rent + 2*fakechain.Fee
		first, _, _ := w.one()
		second, _, _ := w.one()
		w.until(w.worker(nil), func() bool { return w.alarms() != "" })
		w.rounds(w.worker(nil), 20)
		w.alarmed("fees")
		w.must(first, "paid: paid")
		w.must(second, "open")
		w.sent(1)
	})
	// What customers send takes half of them and no more: the owners are still paid.
	t.Run("of the fees, by what customers send", func(t *testing.T) {
		w := fresh(t)
		w.set.LamportsPerDay = 2*fakechain.Rent + 4*fakechain.Fee
		send := func() uuid.UUID {
			owner := uuid.New()
			payout, _ := w.sends(owner, w.wallet(owner))
			return payout
		}
		first, second := send(), send()
		w.until(w.worker(nil), func() bool { return w.alarms() != "" })
		earned, _, _ := w.one()
		w.until(w.worker(nil), func() bool {
			return w.text(`SELECT coalesce(paid_at::text, '') FROM owner_payout WHERE id = $1`, earned) != ""
		})
		w.alarmed("fees of sends")
		w.must(first, "paid: paid")
		w.must(second, "open")
		w.must(earned, "paid: paid")
		w.sent(2)
	})
	// What the chain refused counts as well, and as if it had opened the account.
	t.Run("of the fees, by refused ones", func(t *testing.T) {
		w := fresh(t)
		w.set.LamportsPerDay = 3*(fakechain.Rent+fakechain.Fee) - 1
		w.net.OnSend(func(int) fakechain.Verdict { return fakechain.Verdict{Fail: refusal} })
		payout, _, _ := w.one()
		w.until(w.worker(nil), func() bool { return w.alarms() != "" })
		w.alarmed("fees")
		w.must(payout, "open: failed, failed")
	})
}

// A phone runs on while its owner is paid: each slice reaches him once.
func TestAPhoneIsPaidWhileItRuns(t *testing.T) {
	w := fresh(t)
	owner := uuid.New()
	wallet := w.wallet(owner)
	phone := w.phone(owner, 4)
	first := w.parts(owner, wallet, phone, 1, 2)
	w.ends()
	w.must(first, "paid: paid")
	second := w.parts(owner, wallet, phone, 3, 4)
	w.ends()
	w.must(second, "paid: paid")
	w.got(wallet, 2*slice, 2*slice)
	w.alarmed("")
}

// The books say that a phone earned more than it was charged for: nothing of it goes out.
func TestThePartsAreMoreThanTheWhole(t *testing.T) {
	w := fresh(t)
	owner := uuid.New()
	wallet := w.wallet(owner)
	phone := w.phone(owner, 4)
	w.around(`UPDATE credit_hold SET earned_minutes = 30 WHERE build_id = $1`, phone)
	payout := w.parts(owner, wallet, phone, 1)
	w.rounds(w.worker(nil), 25)
	w.must(payout, "open")
	w.sent(0)
	w.alarmed("payout " + payout.String())
}

// After the first minutes of its day a minute of a phone costs less: its owner gets his share of
// what was charged for each part.
func TestAPhoneWithTwoPricesIsPaid(t *testing.T) {
	w := fresh(t)
	owner := uuid.New()
	wallet := w.wallet(owner)
	phone := w.phone(owner, 4)
	w.cheap(phone, 3)
	payout := w.parts(owner, wallet, phone, 1, 2, 3, 4)
	w.ends()
	w.must(payout, "paid: paid")
	w.got(wallet, 2*slice+2*85_000_000)
	w.alarmed("")
}

// A part says the full price for minutes that were charged at the low one: nothing goes out.
func TestAPartIsDearerThanItsMinutes(t *testing.T) {
	for name, lie := range map[string]string{
		"by its charge":  `UPDATE earning SET charged = 5000000000 WHERE build_id = $1 AND part = 3`,
		"by its minutes": `UPDATE earning SET charged = 5000000000, low_minutes = 0 WHERE build_id = $1 AND part = 3`,
	} {
		t.Run(name, func(t *testing.T) {
			w := fresh(t)
			owner := uuid.New()
			wallet := w.wallet(owner)
			phone := w.phone(owner, 4)
			w.cheap(phone, 3)
			w.around(lie, phone)
			payout := w.parts(owner, wallet, phone, 3)
			w.rounds(w.worker(nil), 25)
			w.must(payout, "open")
			w.sent(0)
			w.alarmed("payout " + payout.String())
		})
	}
}

// What docs/RUNBOOKS.md (10.4) tells an operator to run when a restore lost a payout with some
// parts of a phone: these parts are paid and the others are still owed.
func TestTheRunbookEntersAPayoutWithPartsOfAPhone(t *testing.T) {
	text, err := os.ReadFile("../../../../../docs/RUNBOOKS.md")
	if err != nil {
		t.Fatal(err)
	}
	_, sql, found := strings.Cut(string(text), "```sql\n   BEGIN;")
	sql, _, end := strings.Cut(sql, "COMMIT;")
	if !found || !end {
		t.Fatal("the runbook has no such lines")
	}
	w := fresh(t)
	owner := uuid.New()
	wallet := w.wallet(owner)
	phone := w.phone(owner, 5)
	for _, statement := range strings.Split(strings.NewReplacer("<owner>", owner.String(), "<wallet>", wallet,
		"<amount>", strconv.Itoa(3*slice), "<day>", "2026-12-26", "<transaction>", "a transaction", "<your name>", "a test").Replace(sql), ";\n") {
		if strings.TrimSpace(statement) != "" {
			w.do(statement)
		}
	}
	if is := w.text(`
		SELECT string_agg(part || ' ' || state, ', ' ORDER BY part) FROM earning_now WHERE build_id = $1`, phone); is != "1 paid, 2 paid, 3 paid, 4 payable, 5 payable" {
		t.Errorf("the parts are %s", is)
	}
}

func TestWhatChangedSinceItWasApproved(t *testing.T) {
	for name, c := range map[string]struct {
		change func(w *world, payout, owner uuid.UUID)
		is     string
		alarm  bool
	}{
		"he changed his wallet": {func(w *world, _, owner uuid.UUID) { w.wallet(owner) }, "you changed your wallet", false},
		"he disconnected his wallet": {func(w *world, _, owner uuid.UUID) {
			w.do(`INSERT INTO payout_wallet_ended (wallet_id) SELECT id FROM payout_wallet WHERE owner_user_id = $1`, owner)
		}, "you changed your wallet", false},
		"he was stopped": {func(w *world, _, owner uuid.UUID) {
			w.do(`INSERT INTO owner_payout_stop (owner_user_id, stopped, who, why) VALUES ($1, true, 'an operator', 'a test')`, owner)
		}, "your payouts were stopped", false},
		"it went to another wallet": {func(w *world, payout, _ uuid.UUID) {
			w.around(`UPDATE owner_payout SET wallet = $2 WHERE id = $1`, payout, w.wallet(uuid.New()))
		}, "you changed your wallet", false},
		"it became more": {func(w *world, payout, _ uuid.UUID) {
			w.around(`UPDATE owner_payout SET amount = amount + 1 WHERE id = $1`, payout)
		}, "open", true},
		"a build was paid back": {func(w *world, payout, _ uuid.UUID) {
			w.around(`UPDATE earning SET reversed_at = now()`)
		}, "open", true},
	} {
		t.Run(name, func(t *testing.T) {
			w := fresh(t)
			payout, _, owner := w.one()
			c.change(w, payout, owner)
			w.rounds(w.worker(nil), 25)
			w.must(payout, c.is)
			w.sent(0)
			if got := w.alarms(); (got == "payout "+payout.String()) != c.alarm {
				t.Errorf("the alarms are about %q", got)
			}
		})
	}
}

// Nothing the worker writes down or says names the address of the node, which may hold a key.
func TestTheNodeIsNotNamed(t *testing.T) {
	w := fresh(t)
	w.set.Late = time.Millisecond
	w.one()
	w.net.OnCall(func(string) error { return errors.New("no") })
	w.until(w.worker(nil), func() bool { return w.alarms() != "" })
	if text := w.text(`SELECT string_agg(text, ' ') FROM alarm`); strings.Contains(text, strings.TrimPrefix(w.net.URL, "http://")) {
		t.Errorf("the alarm says %q", text)
	}
}

func TestTheGenesisIsAskedBeforeEverySignature(t *testing.T) {
	w := fresh(t)
	var calls []string
	w.net.OnCall(func(method string) error { calls = append(calls, method); return nil })
	w.one()
	w.ends()
	n := slices.Index(calls, "sendTransaction")
	if n < 0 || !slices.Contains(calls[max(0, n-40):n], "getGenesisHash") {
		t.Errorf("the calls were %v", calls)
	}
	if _, err := chain.New(w.net.URL, chain.MainNetwork, w.net.Mint, w.net.Key); err == nil {
		t.Error("the main network is not refused")
	}
}

// The clock of the database was ahead when the history was last read, and is right again. Then
// the books lose a payout. The history is read from the last look that can be true.
func TestALookFromTheFutureHidesNothing(t *testing.T) {
	for _, ahead := range []string{"0 hours", "59 minutes", "5 hours"} {
		t.Run(ahead, func(t *testing.T) {
			w := fresh(t)
			payout, wallet, _ := w.one()
			w.ends()
			w.around(`UPDATE payout_look SET at = at + $1::interval`, ahead)
			w.around(`DELETE FROM payout_attempt; UPDATE owner_payout SET paid_at = NULL, signature = NULL`)
			w.until(w.worker(nil), func() bool { return w.alarms() != "" || w.is(payout) != "open" })
			w.net.Advance(400)
			w.alarmed("history")
			if n := len(w.net.Got(wallet)); n != 1 {
				t.Errorf("paid %d times", n)
			}
		})
	}
}

// What is kept of a look is the time of the block up to which it went, which is in whole
// seconds, and not what the clock of the database says.
func TestALookKeepsTheTimeOfTheBlock(t *testing.T) {
	w := fresh(t)
	w.one()
	w.ends()
	if of := w.text(`SELECT bool_and(at = date_trunc('second', at))::text FROM payout_look`); of != "true" {
		t.Error("the time of a look is not that of a block")
	}
	// A look from the future does not keep the next one out.
	w.around(`UPDATE payout_look SET at = at + interval '5 hours'`)
	w.one()
	w.ends()
	if n := w.text(`SELECT count(*)::text FROM payout_look WHERE at <= now()`); n != "1" {
		t.Errorf("%s looks since the clock is right, want one", n)
	}
}
