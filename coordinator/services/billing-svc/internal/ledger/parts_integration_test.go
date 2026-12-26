//go:build integration

package ledger

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// aPhone is a phone that earns while it runs.
type aPhone struct {
	id       string
	ws       uuid.UUID
	mac      uuid.UUID
	owner    uuid.UUID
	customer uuid.UUID
}

func (l *Ledger) earningPhone(t *testing.T, minutes int64) aPhone {
	t.Helper()
	ws := l.funded(t, minutes)
	return aPhone{id: l.phone(t, ws), ws: ws, mac: uuid.New(), owner: uuid.New(), customer: uuid.New()}
}

func (p aPhone) used(minutes int) *Use {
	return &Use{Minutes: minutes, ProviderID: p.mac, OwnerID: p.owner, OrderedBy: p.customer}
}

func (p aPhone) ran(minutes int) *Run {
	return ranFor(time.Duration(minutes)*time.Minute, p.mac, p.owner, p.customer)
}

// slices takes slices 1 to n: the n-th at five minutes before the end of what is held.
func (l *Ledger) slices(t *testing.T, p aPhone, n int) {
	t.Helper()
	for i := range n {
		if h, err := l.Extend(t.Context(), p.id, p.ws, i+1, 20+10*i, p.used(5+10*i)); err != nil || h.EarnedMinutes != 5+10*i {
			t.Fatalf("slice %d: %+v, %v", i+1, h, err)
		}
	}
}

// owners is what the owner of a Mac gets for so many minutes.
func owners(minutes int64) int64 { return minutes * minutePrice * Share / 100 }

// adds checks that what was charged is what the parts say, and no part more.
func (l *Ledger) adds(t *testing.T, build string, minutes, parts int) {
	t.Helper()
	var sum, n int
	if err := l.pool.QueryRow(t.Context(), `SELECT coalesce(sum(minutes), 0), count(*) FROM earning WHERE build_id = $1`,
		build).Scan(&sum, &n); err != nil {
		t.Fatal(err)
	}
	if sum != minutes || n != parts {
		t.Errorf("%d minutes in %d parts, want %d in %d", sum, n, minutes, parts)
	}
	if err := l.checkBooks(t.Context()); err != nil {
		t.Fatal(err)
	}
	if n := l.count(t, `alarm WHERE kind = 'books_do_not_balance'`); n != 0 {
		t.Errorf("%d alarms of the books", n)
	}
}

// The owner is paid while the phone runs, each minute once, and the customer is charged at
// its end what he would have been charged without that.
func TestAPhoneEarnsWhileItRuns(t *testing.T) {
	l := paying(t, 1, 1000, 1000)
	p := l.earningPhone(t, 100)
	l.setUsable(t, p.owner, newWallet())

	l.slices(t, p, 1) // at minute 5
	l.has(t, p.ws, 80, 20)
	l.shows(t, p.owner, Sum{1, owners(5)}, map[string]Sum{Payable: {1, owners(5)}})
	l.day(t)
	first := l.one(t, p.owner)
	if first.Amount != owners(5) || len(first.Builds) != 1 {
		t.Fatalf("the first payout: %+v", first)
	}
	l.pay(t, first)

	if _, err := l.Extend(t.Context(), p.id, p.ws, 2, 30, p.used(15)); err != nil {
		t.Fatal(err)
	}
	l.shows(t, p.owner, Sum{1, owners(15)}, map[string]Sum{Paid: {1, owners(5)}, Payable: {1, owners(10)}})
	l.tomorrow(t)
	l.day(t)
	all := l.payouts(t, p.owner)
	if len(all) != 2 || all[1].Amount != owners(10) {
		t.Fatalf("the payouts after the second slice: %+v", all)
	}
	l.pay(t, all[1])

	l.closed(t, p.id, p.ws, p.ran(27))
	l.closed(t, p.id, p.ws, p.ran(27))
	l.has(t, p.ws, 73, 0)
	l.adds(t, p.id, 27, 3)
	l.tomorrow(t)
	l.day(t)
	all = l.payouts(t, p.owner)
	if len(all) != 3 || all[2].Amount != owners(12) {
		t.Fatalf("the payouts after the end: %+v", all)
	}
	l.pay(t, all[2])
	l.tomorrow(t)
	l.day(t)
	l.shows(t, p.owner, Sum{1, owners(27)}, map[string]Sum{Paid: {1, owners(27)}})
	if n := len(l.payouts(t, p.owner)); n != 3 {
		t.Errorf("%d payouts, want 3", n)
	}
	payouts, err := l.PayoutsOf(t.Context(), p.owner)
	if err != nil || len(payouts) != 3 || payouts[0].Builds != 1 {
		t.Errorf("the list of payouts: %+v, %v", payouts, err)
	}
}

// A slice that is asked for again, late, or with other minutes, earns nothing again.
func TestNoSliceEarnsTwice(t *testing.T) {
	l := fresh(t, wide)
	p := l.earningPhone(t, 1000)
	l.slices(t, p, 3)
	l.adds(t, p.id, 25, 3)
	for _, again := range []struct{ slice, used int }{{3, 25}, {3, 40}, {1, 5}, {2, 39}, {1, 40}} {
		if h, err := l.Extend(t.Context(), p.id, p.ws, again.slice, 60, p.used(again.used)); err != nil || h.EarnedMinutes != 25 || h.ReservedMinutes != 40 {
			t.Errorf("slice %d with %d minutes: %+v, %v", again.slice, again.used, h, err)
		}
	}
	l.adds(t, p.id, 25, 3)

	// A use that goes back: the clock of build-gateway was put right. The hold still grows.
	if h, err := l.Extend(t.Context(), p.id, p.ws, 4, 50, p.used(20)); err != nil || h.EarnedMinutes != 25 || h.ReservedMinutes != 50 {
		t.Errorf("a slice with fewer minutes: %+v, %v", h, err)
	}
	l.adds(t, p.id, 25, 3)
	if _, err := l.Extend(t.Context(), p.id, p.ws, 5, 60, p.used(26)); err != nil {
		t.Fatal(err)
	}
	l.adds(t, p.id, 26, 4)

	// Never more than what is held for it.
	if h, err := l.Extend(t.Context(), p.id, p.ws, 6, 70, p.used(5000)); err != nil || h.EarnedMinutes != 70 {
		t.Errorf("a slice with more minutes than are held: %+v, %v", h, err)
	}
	l.adds(t, p.id, 70, 5)

	// The close is never less than what was charged, and not a second time either.
	l.closed(t, p.id, p.ws, p.ran(30))
	l.closed(t, p.id, p.ws, p.ran(30))
	l.adds(t, p.id, 70, 5)
	l.has(t, p.ws, 930, 0)
	_, err := l.Extend(t.Context(), p.id, p.ws, 7, 80, p.used(80))
	refused(t, err, HoldClosed, "")
	l.adds(t, p.id, 70, 5)
}

func TestTheSameSliceEarnsOnceForManyCallers(t *testing.T) {
	l := fresh(t, wide)
	p := l.earningPhone(t, 1000)
	for slice := 1; slice <= 5; slice++ {
		for i, err := range l.atOnce(t, 20, func(i int) error {
			_, err := l.Extend(context.Background(), p.id, p.ws, slice, 10+10*slice, p.used(10*slice-5+i%5))
			return err
		}) {
			if err != nil {
				t.Errorf("slice %d, caller %d: %v", slice, i, err)
			}
		}
	}
	h, err := l.hold(t, p.id)
	if err != nil || h.ReservedMinutes != 60 || h.EarnedMinutes < 45 || h.EarnedMinutes > 49 {
		t.Fatalf("the hold is %+v, %v", h, err)
	}
	l.adds(t, p.id, h.EarnedMinutes, 5)
}

func (l *Ledger) hold(t *testing.T, build string) (Hold, error) {
	t.Helper()
	h, err := find(t.Context(), l.pool, build)
	if err != nil || h == nil {
		return Hold{}, fmt.Errorf("no hold: %w", err)
	}
	return *h, nil
}

// The answer of a slice is lost, before and after it was written: asked again it earns once.
func TestASliceThatEarnsKilledAroundTheCommit(t *testing.T) {
	l := fresh(t, wide)
	var where atomic.Int32
	dying := New(connect(t, func(ctx context.Context, network, addr string) (net.Conn, error) {
		c, err := (&net.Dialer{}).DialContext(ctx, network, addr)
		return &cut{Conn: c, where: &where}, err
	}), wide)
	for name, at := range map[string]int32{"before": before, "after": after} {
		t.Run(name, func(t *testing.T) {
			p := l.earningPhone(t, 100)
			where.Store(at)
			var no *Refusal
			if _, err := dying.Extend(t.Context(), p.id, p.ws, 1, 20, p.used(5)); err == nil || errors.As(err, &no) {
				t.Fatalf("the connection was cut and the answer is %v", err)
			}
			if at == before {
				l.adds(t, p.id, 0, 0)
			} else {
				l.adds(t, p.id, 5, 1)
			}
			h, err := dying.Extend(t.Context(), p.id, p.ws, 1, 20, p.used(6))
			want := 6
			if at == after {
				want = 5
			}
			if err != nil || h.EarnedMinutes != want {
				t.Errorf("repeated: %+v, %v", h, err)
			}
			l.adds(t, p.id, want, 1)
			l.has(t, p.ws, 80, 20)
		})
	}
}

// Whichever is first, the last slice or the close: together they are what the phone ran.
func TestACloseAgainstASlice(t *testing.T) {
	l := fresh(t, wide)
	const n = 30
	phones := make([]aPhone, n)
	for i := range phones {
		phones[i] = l.earningPhone(t, 100)
		l.slices(t, phones[i], 1)
	}
	errs := l.atOnce(t, 2*n, func(i int) error {
		p := phones[i%n]
		if i < n {
			_, err := l.Extend(context.Background(), p.id, p.ws, 2, 30, p.used(15))
			return err
		}
		_, err := l.Close(context.Background(), p.id, p.ws, p.ran(17))
		return err
	})
	for i, p := range phones {
		if errs[n+i] != nil {
			t.Errorf("the close: %v", errs[n+i])
		}
		parts := 3
		if errs[i] != nil {
			refused(t, errs[i], HoldClosed, "")
			parts = 2
		}
		l.adds(t, p.id, 17, parts)
		l.has(t, p.ws, 83, 0)
	}
}

// What is in a payout is not taken back: a refund gives the customer the rest, and only once.
func TestTheRefundOfAPhone(t *testing.T) {
	l := paying(t, 1, 1000, 1000)
	p := l.earningPhone(t, 100)
	l.setUsable(t, p.owner, newWallet())
	l.slices(t, p, 2) // 15 minutes
	l.day(t)
	paid := l.one(t, p.owner)
	l.pay(t, paid)
	if _, err := l.Extend(t.Context(), p.id, p.ws, 3, 40, p.used(25)); err != nil {
		t.Fatal(err)
	}
	l.closed(t, p.id, p.ws, p.ran(27))
	l.has(t, p.ws, 73, 0)

	h, err := l.Refund(t.Context(), p.id, who, "our fault")
	if err != nil || !h.Refunded || h.RefundedAmount != 12*minutePrice || h.Charged() != 27*minutePrice {
		t.Errorf("the refund: %+v, %v", h, err)
	}
	l.has(t, p.ws, 85, 0)
	l.shows(t, p.owner, Sum{1, owners(15)}, map[string]Sum{Paid: {1, owners(15)}, Refunded: {1, owners(12)}})
	h, err = l.Refund(t.Context(), p.id, who, "once more")
	if err != nil || h.RefundedAmount != 12*minutePrice {
		t.Errorf("the second refund: %+v, %v", h, err)
	}
	l.has(t, p.ws, 85, 0)
	l.adds(t, p.id, 27, 4)
	l.tomorrow(t)
	l.day(t)
	if n := len(l.payouts(t, p.owner)); n != 1 {
		t.Errorf("%d payouts: a refunded part was paid", n)
	}

	// The list leaves out what was taken back.
	list, err := l.EarningBuilds(t.Context(), p.owner, Which{Limit: 10})
	if err != nil || len(list) != 1 || list[0].Amount != owners(15) || list[0].Minutes != 15 || list[0].State != Paid ||
		list[0].Running || list[0].Signature == nil {
		t.Errorf("the list: %+v, %v", list, err)
	}
	// A repeated close after it changes nothing.
	l.closed(t, p.id, p.ws, p.ran(27))
	l.adds(t, p.id, 27, 4)
}

// A phone that still runs is closed by its refund with what its slices have charged.
func TestTheRefundOfAPhoneThatRuns(t *testing.T) {
	l := fresh(t, wide)

	t.Run("nothing in a payout", func(t *testing.T) {
		p := l.earningPhone(t, 100)
		l.slices(t, p, 2)
		h, err := l.Refund(t.Context(), p.id, who, "our fault")
		if err != nil || !h.Refunded || h.ClosedAt == nil || h.ChargedMinutes != 15 || h.RefundedAmount != 15*minutePrice {
			t.Errorf("the refund: %+v, %v", h, err)
		}
		l.has(t, p.ws, 100, 0)
		l.shows(t, p.owner, Sum{}, map[string]Sum{Refunded: {1, owners(15)}})
		l.adds(t, p.id, 15, 2)
	})

	t.Run("all in a payout", func(t *testing.T) {
		p := l.earningPhone(t, 100)
		l.slices(t, p, 2)
		id := l.approved(t, p.owner, p.id)
		h, err := l.Refund(t.Context(), p.id, who, "our fault")
		if err != nil || h.Refunded || h.ClosedAt == nil || h.ChargedMinutes != 15 || h.RefundedAmount != 0 {
			t.Errorf("the refund: %+v, %v", h, err)
		}
		l.has(t, p.ws, 85, 0)
		_, err = l.Refund(t.Context(), p.id, who, "once more")
		refused(t, err, AlreadyPaidOut, "")
		l.has(t, p.ws, 85, 0)
		l.shows(t, p.owner, Sum{1, owners(15)}, map[string]Sum{InPayout: {1, owners(15)}})

		// The payout comes back unpaid: now it can be refunded, and is not paid again.
		l.exec(t, `UPDATE owner_payout SET returned_at = now(), return_reason = 'a test' WHERE id = $1`, id)
		h, err = l.Refund(t.Context(), p.id, who, "now")
		if err != nil || h.RefundedAmount != 15*minutePrice {
			t.Errorf("the refund: %+v, %v", h, err)
		}
		l.has(t, p.ws, 100, 0)
		l.shows(t, p.owner, Sum{}, map[string]Sum{Refunded: {1, owners(15)}})
	})
}

// The refund of a phone against a payout of its parts, many at once: no part goes to both.
func TestARefundAgainstThePayoutOfAPhone(t *testing.T) {
	l := fresh(t, wide)
	const n = 30
	phones := make([]aPhone, n)
	for i := range phones {
		phones[i] = l.earningPhone(t, 100)
		l.slices(t, phones[i], 4) // 35 minutes in parts of 5, 10, 10 and 10
		if i%2 == 0 {
			l.exec(t, `UPDATE owner_payout SET returned_at = now(), return_reason = 'a test' WHERE id = $1`,
				l.approved(t, phones[i].owner, phones[i].id)) // its parts are payable again
		}
	}
	errs := l.atOnce(t, 2*n, func(i int) error {
		p := phones[i%n]
		if i < n {
			_, err := l.Refund(context.Background(), p.id, who, "our fault")
			return err
		}
		_, err := l.payOut(context.Background(), p.owner, p.id)
		return err
	})
	for i, p := range phones {
		if errs[i] != nil {
			t.Errorf("the refund: %v", errs[i])
		}
		if errs[n+i] == nil {
			l.has(t, p.ws, 65, 0)
			l.shows(t, p.owner, Sum{1, owners(35)}, map[string]Sum{InPayout: {1, owners(35)}})
		} else {
			l.has(t, p.ws, 100, 0)
			l.shows(t, p.owner, Sum{}, map[string]Sum{Refunded: {1, owners(35)}})
		}
		l.adds(t, p.id, 35, 4)
	}
}

// Nothing is earned while it runs on the customer's own Mac, without the four fields, or by a
// slice that got a "no".
func TestWhichSliceEarnsNothing(t *testing.T) {
	l := fresh(t, wide)

	t.Run("own Mac", func(t *testing.T) {
		p := l.earningPhone(t, 100)
		p.customer = p.owner
		if h, err := l.Extend(t.Context(), p.id, p.ws, 1, 20, p.used(5)); err != nil || h.EarnedMinutes != 0 || h.ReservedMinutes != 20 {
			t.Errorf("%+v, %v", h, err)
		}
		l.closed(t, p.id, p.ws, nil)
		l.has(t, p.ws, 100, 0)
		l.adds(t, p.id, 0, 0)
	})

	t.Run("without its use", func(t *testing.T) {
		p := l.earningPhone(t, 100)
		l.extend(t, p.id, p.ws, 1, 20, 20)
		l.adds(t, p.id, 0, 0)
		if _, err := l.Extend(t.Context(), p.id, p.ws, 2, 30, p.used(15)); err != nil { // the owner is known now
			t.Fatal(err)
		}
		l.adds(t, p.id, 15, 1)
		l.closed(t, p.id, p.ws, nil)
		l.closed(t, p.id, p.ws, nil)
		l.has(t, p.ws, 85, 0)
		l.adds(t, p.id, 15, 1)
	})

	t.Run("no credit", func(t *testing.T) {
		p := l.earningPhone(t, 10)
		_, err := l.Extend(t.Context(), p.id, p.ws, 1, 20, p.used(5))
		refused(t, err, InsufficientCredit, "")
		l.adds(t, p.id, 0, 0)
		l.closed(t, p.id, p.ws, p.ran(10))
		l.has(t, p.ws, 0, 0)
		l.adds(t, p.id, 10, 1)
	})

	t.Run("frozen", func(t *testing.T) {
		p := l.earningPhone(t, 100)
		l.slices(t, p, 1)
		if err := l.Freeze(t.Context(), p.ws, true, who, "a test"); err != nil {
			t.Fatal(err)
		}
		if _, err := l.Extend(t.Context(), p.id, p.ws, 2, 30, p.used(15)); err == nil {
			t.Error("a frozen customer got a slice")
		}
		l.adds(t, p.id, 5, 1)
		l.shows(t, p.owner, Sum{1, owners(5)}, map[string]Sum{Held: {1, owners(5)}})
		if _, err := l.payOut(t.Context(), p.owner, p.id); err == nil {
			t.Error("a frozen part was paid out")
		}
	})
}

// A phone stays on its Mac. Who names another one gets a "no", and nobody earns by it.
func TestAPhoneNamesAnotherMac(t *testing.T) {
	l := fresh(t, wide)
	p := l.earningPhone(t, 100)
	l.slices(t, p, 1)
	thief := p
	thief.mac, thief.owner = uuid.New(), uuid.New()
	for range 2 {
		_, err := l.Extend(t.Context(), p.id, p.ws, 2, 30, thief.used(15))
		refused(t, err, OtherContent, "")
	}
	l.adds(t, p.id, 5, 1)
	l.has(t, p.ws, 80, 20)
	if n := l.count(t, `alarm WHERE kind = 'slice_from_other_mac' AND reference = $1`, p.id); n != 1 {
		t.Errorf("%d alarms, want one", n)
	}

	// The close too: the phone ends with what its slices have charged, for its own Mac.
	for range 2 {
		_, err := l.Close(t.Context(), p.id, p.ws, thief.ran(20))
		refused(t, err, OtherContent, "")
		l.has(t, p.ws, 95, 0)
	}
	l.adds(t, p.id, 5, 1)
	l.shows(t, thief.owner, Sum{}, nil)
	l.shows(t, p.owner, Sum{1, owners(5)}, map[string]Sum{Payable: {1, owners(5)}})
	if n := l.count(t, `alarm WHERE kind = 'close_with_other_numbers' AND reference = $1`, p.id); n != 1 {
		t.Errorf("%d alarms, want one", n)
	}

	// The Mac was sold while the phone ran: each part is of who owned it then.
	q := l.earningPhone(t, 100)
	l.slices(t, q, 1)
	sold := q
	sold.owner = uuid.New()
	if _, err := l.Extend(t.Context(), q.id, q.ws, 2, 30, sold.used(15)); err != nil {
		t.Fatal(err)
	}
	l.closed(t, q.id, q.ws, sold.ran(20))
	l.shows(t, q.owner, Sum{1, owners(5)}, map[string]Sum{Payable: {1, owners(5)}})
	l.shows(t, sold.owner, Sum{1, owners(15)}, map[string]Sum{Payable: {1, owners(15)}})
	l.adds(t, q.id, 20, 3)
}

// A phone is one line that grows, with all that it earned until now.
func TestTheListShowsAPhoneOnce(t *testing.T) {
	limits := wide
	limits.EarningAge = time.Hour
	l := fresh(t, limits)
	p := l.earningPhone(t, 1000)
	l.slices(t, p, 6) // 55 minutes: 5, 10, 10, 10, 10, 10
	l.around(t, `UPDATE earning SET closed_at = closed_at - interval '1 hour', payable_from = payable_from - interval '1 hour'
		 WHERE build_id = $1 AND part <= 4`, p.id)
	id, err := l.payOutParts(t.Context(), p.owner, p.id, 1, 2)
	if err != nil {
		t.Fatal(err)
	}
	if on, err := l.EarningBuilds(t.Context(), p.owner, Which{Limit: 1}); err != nil || on[0].InPayout != owners(15) || on[0].Paid != 0 {
		t.Errorf("two parts are on their way: %+v, %v", on, err)
	}
	l.around(t, `UPDATE owner_payout SET paid_at = now(), signature = 'the transfer' WHERE id = $1`, id)

	mac := uuid.New()
	var whole []string
	for range 3 {
		whole = append(whole, l.charged(t, p.ws, mac, p.owner, 10*time.Minute))
	}
	l.shows(t, p.owner, Sum{4, owners(85)}, map[string]Sum{
		Paid: {1, owners(15)}, Payable: {1, owners(20)}, Waiting: {4, owners(50)},
	})

	list := func(which Which) []Earning {
		t.Helper()
		if which.Limit == 0 {
			which.Limit = 10
		}
		out, err := l.EarningBuilds(t.Context(), p.owner, which)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	is := func(got Earning, state string, minutes, paid int64) {
		t.Helper()
		if got.BuildID != p.id || got.ProviderID != p.mac || got.State != state || int64(got.Minutes) != minutes ||
			got.Amount != owners(minutes) || got.Paid != owners(paid) || !got.Running {
			t.Errorf("the phone: %+v", got)
		}
	}
	all := list(Which{})
	if len(all) != 4 || all[0].BuildID != whole[2] || all[0].Running || all[0].State != Waiting {
		t.Fatalf("the list: %+v", all)
	}
	is(all[3], Several, 55, 15)
	if all[3].Signature == nil || *all[3].Signature != "the transfer" || all[3].PaidAt == nil {
		t.Errorf("its transfer: %+v", all[3])
	}
	if e := all[3]; e.Charged != 55*minutePrice || e.InPayout != 0 || e.Payable != owners(20) || e.Waiting != owners(20) ||
		e.WaitsUntil == nil || e.WaitsUntil.Sub(e.To).Round(time.Second) != limits.EarningAge || !e.To.Equal(e.ClosedAt) {
		t.Errorf("what of the phone is where: %+v", e)
	}
	if e := all[0]; e.Charged != 10*minutePrice || e.Waiting != e.Amount || e.From.After(e.To) || e.To.Sub(e.From) > 10*time.Minute {
		t.Errorf("a whole build: %+v", e)
	}
	is(list(Which{State: Paid})[0], Paid, 15, 15)
	if e := list(Which{State: Paid})[0]; e.Charged != 15*minutePrice || e.WaitsUntil != nil || !e.To.Before(e.ClosedAt) {
		t.Errorf("only its parts that are paid: %+v", e)
	}
	is(list(Which{State: Payable})[0], Payable, 20, 0)
	is(list(Which{Payout: &id})[0], Paid, 15, 15)
	if waiting := list(Which{State: Waiting}); len(waiting) != 4 {
		t.Errorf("what waits: %+v", waiting)
	} else {
		is(waiting[3], Waiting, 20, 0)
	}

	// Page by page each build is there once, also of one state only.
	for _, state := range []string{"", Waiting} {
		seen, before := 0, ""
		for range 4 {
			page := list(Which{State: state, Before: before, Limit: 1})
			if len(page) != 1 || page[0].BuildID == before {
				t.Fatalf("after %q: %+v", before, page)
			}
			before = page[0].BuildID
			seen++
		}
		if rest := list(Which{State: state, Before: before}); len(rest) != 0 || seen != 4 {
			t.Errorf("%d builds and then %+v", seen, rest)
		}
	}

	// It moves to the top with its next slice.
	if _, err := l.Extend(t.Context(), p.id, p.ws, 7, 80, p.used(65)); err != nil {
		t.Fatal(err)
	}
	is(list(Which{})[0], Several, 65, 15)
	if other := list(Which{Before: whole[2]}); len(other) != 2 {
		t.Errorf("after the newest whole build: %+v", other)
	}
}

// Whatever the code does, the database keeps the parts of a build together at its charge and
// each of them in one payout.
func TestTheDatabaseGuardsTheParts(t *testing.T) {
	l := fresh(t, wide)
	p := l.earningPhone(t, 100)
	l.slices(t, p, 2)
	const insert = `INSERT INTO earning (build_id, part, minutes, workspace_id, provider_id, owner_user_id, ordered_by, charged,
		                 share, network, closed_at, payable_from)
		SELECT build_id, $2::int, $3::int, workspace_id, provider_id, $4::uuid, $5::uuid, price * $3::int, 85, 'devnet', renewed_at, now()
		  FROM credit_hold WHERE build_id = $1`
	for name, c := range map[string]struct {
		sql  string
		args []any
		want string
	}{
		"one more part":            {insert, []any{p.id, 3, 10, p.owner, p.customer}, "not what the ledger charged"},
		"the rest of an open hold": {insert, []any{p.id, 0, 5, p.owner, p.customer}, "not what the ledger charged"},
		"the same part again":      {insert, []any{p.id, 2, 10, p.owner, p.customer}, "earning_pkey"},
		"more minutes in a part":   {`UPDATE earning SET minutes = 11 WHERE build_id = $1 AND part = 2`, []any{p.id}, "what is written stays"},
		"another number":           {`UPDATE earning SET part = 7 WHERE build_id = $1 AND part = 2`, []any{p.id}, "what is written stays"},
		"more than is held":        {`UPDATE credit_hold SET earned_minutes = 31 WHERE build_id = $1`, []any{p.id}, "credit_hold_earned"},
		"without its Mac":          {`UPDATE credit_hold SET provider_id = NULL WHERE build_id = $1`, []any{p.id}, "credit_hold_earned"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := l.pool.Exec(t.Context(), c.sql, c.args...)
			says(t, err, c.want)
		})
	}

	// A slice whose part is not the minutes that came to its hold.
	for _, earned := range []int{20, 29, 31} {
		err := pgx.BeginFunc(t.Context(), l.pool, func(tx pgx.Tx) error {
			if _, err := tx.Exec(t.Context(), `UPDATE credit_hold SET slice = 3, renewed_at = now(), reserved_minutes = 40, earned_minutes = $2
				WHERE build_id = $1`, p.id, earned); err != nil {
				return err
			}
			_, err := tx.Exec(t.Context(), insert, p.id, 3, 10, p.owner, p.customer)
			return err
		})
		says(t, err, "not what the ledger charged")
	}

	id, err := l.payOutParts(t.Context(), p.owner, p.id, 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := l.payOutParts(t.Context(), p.owner, p.id, 2, 2); err == nil {
		t.Error("a second open payout for the same owner")
	}
	l.around(t, `UPDATE owner_payout SET paid_at = now(), signature = 'the transfer' WHERE id = $1`, id)
	_, err = l.payOutParts(t.Context(), p.owner, p.id, 1, 2)
	says(t, err, "is not payable to this owner")
	if _, err = l.payOutParts(t.Context(), p.owner, p.id, 2); err != nil {
		t.Error(err)
	}
	l.adds(t, p.id, 15, 2)

	// A refund of more than what is in no payout.
	q := l.earningPhone(t, 100)
	l.slices(t, q, 2)
	if _, err := l.payOutParts(t.Context(), q.owner, q.id, 1); err != nil {
		t.Fatal(err)
	}
	l.closed(t, q.id, q.ws, q.ran(15))
	for _, amount := range []int64{15, 5, 11, 9} {
		_, err := l.pool.Exec(t.Context(), `INSERT INTO credit_entry (workspace_id, kind, reference, available, reserved, who, why)
			VALUES ($1, 'refund', $2, $3, 0, 'a test', 'a test')`, q.ws, q.id, amount*minutePrice)
		says(t, err, "not what its owner gives up")
	}
}

// The look of every day finds a part that is missing, too large, or taken back without a refund.
func TestTheBooksOfAPhone(t *testing.T) {
	l := fresh(t, wide)
	for name, sql := range map[string]string{
		"a part is missing":      `DELETE FROM earning WHERE build_id = $1 AND part = 2`,
		"a part is too large":    `UPDATE earning SET minutes = minutes + 1 WHERE build_id = $1 AND part = 2`,
		"a charge is too large":  `UPDATE earning SET charged = charged + 1 WHERE build_id = $1 AND part = 2`,
		"taken back":             `UPDATE earning SET reversed_at = now() WHERE build_id = $1 AND part = 2`,
		"the hold says more":     `UPDATE credit_hold SET earned_minutes = earned_minutes + 1 WHERE build_id = $1`,
		"another Mac for a part": `UPDATE earning SET provider_id = gen_random_uuid() WHERE build_id = $1 AND part = 2`,
	} {
		t.Run(name, func(t *testing.T) {
			p := l.earningPhone(t, 100)
			l.slices(t, p, 2)
			l.adds(t, p.id, 15, 2)
			l.around(t, sql, p.id)
			if err := l.checkBooks(t.Context()); err != nil {
				t.Fatal(err)
			}
			if n := l.count(t, `alarm WHERE kind = 'books_do_not_balance' AND reference = $1`, p.id); n != 1 {
				t.Errorf("%d alarms, want one", n)
			}
			// Away with it, for the look that ends every test.
			l.around(t, `DELETE FROM earning WHERE build_id = $1`, p.id)
			l.around(t, `UPDATE credit_hold SET earned_minutes = 0 WHERE build_id = $1`, p.id)
			l.exec(t, `DELETE FROM alarm`)
		})
	}
}

// Slices of two phones, and the end of one of them, go out together: each with its own number.
func TestTwoPhonesInOnePayout(t *testing.T) {
	l := paying(t, 1, 1000, 1000)
	a, b := l.earningPhone(t, 100), l.earningPhone(t, 100)
	b.owner = a.owner
	l.setUsable(t, a.owner, newWallet())
	l.slices(t, a, 1)
	l.slices(t, b, 1)
	if _, err := l.Extend(t.Context(), a.id, a.ws, 2, 30, a.used(15)); err != nil {
		t.Fatal(err)
	}
	l.closed(t, b.id, b.ws, b.ran(9))
	if _, err := l.Extend(t.Context(), a.id, a.ws, 3, 40, a.used(25)); err != nil {
		t.Fatal(err)
	}
	l.day(t)
	p := l.one(t, a.owner)
	if p.Amount != owners(34) || len(p.Builds) != 5 {
		t.Errorf("the payout: %+v", p)
	}
	l.pay(t, p)
	l.shows(t, a.owner, Sum{2, owners(34)}, map[string]Sum{Paid: {2, owners(34)}})
}
