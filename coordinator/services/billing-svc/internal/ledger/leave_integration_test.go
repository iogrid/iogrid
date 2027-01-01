//go:build integration

package ledger

import (
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/shared/programprice"
)

func (l *Ledger) stillHas(t *testing.T, owner uuid.UUID, want Open, workspaces ...uuid.UUID) {
	t.Helper()
	if got, err := l.OpenOf(t.Context(), owner, workspaces); err != nil || got != want {
		t.Errorf("open: %+v, %v; want %+v", got, err, want)
	}
}

// Whatever may still bring or cost something is seen, and nothing of anybody else.
func TestWhatAnAccountStillHas(t *testing.T) {
	l := paying(t, 1, 1000, 10_000)
	owner, other := uuid.New(), l.funded(t, 500)
	mine, second := l.funded(t, 100), l.funded(t, 10)
	l.stillHas(t, owner, Open{})
	l.stillHas(t, owner, Open{Balance: 110 * minutePrice}, mine, second)

	running := l.reserved(t, mine, 10)
	l.reserved(t, other, 10)
	l.stillHas(t, owner, Open{Orders: 1, Balance: 110 * minutePrice}, mine, second) // what is reserved is theirs too
	if _, err := l.Close(t.Context(), running, mine, nil); err != nil {
		t.Fatal(err)
	}
	l.stillHas(t, owner, Open{Balance: 110 * minutePrice}, mine, second)

	wish := l.wish(t, mine, 1)
	top, err := l.OrderTopUp(t.Context(), wish)
	if err != nil {
		t.Fatal(err)
	}
	l.stillHas(t, owner, Open{TopUps: 1, Balance: 110 * minutePrice}, mine, second) // Ping has not answered yet
	l.took(t, copyAt(top, 0))
	l.stillHas(t, owner, Open{TopUps: 1, Balance: 110 * minutePrice}, mine, second)
	l.stillHas(t, owner, Open{Balance: 10 * minutePrice}, second)
	l.took(t, copyAt(top, 1, receipt(top)))
	if o, err := l.OpenOf(t.Context(), owner, []uuid.UUID{mine}); err != nil || o.TopUps != 0 || o.Balance <= 100*minutePrice {
		t.Errorf("paid: %+v, %v", o, err)
	}

	l.hours(t, other, owner, 2)
	earned, err := l.OpenOf(t.Context(), owner, nil)
	if err != nil || earned.Earned <= 0 || earned.Payouts != 0 {
		t.Errorf("earned: %+v, %v", earned, err)
	}
	l.setUsable(t, owner, newWallet())
	l.day(t)
	l.stillHas(t, owner, Open{Payouts: 1})
	l.pay(t, l.one(t, owner))
	l.stillHas(t, owner, Open{})
}

// A program stands in the way until it is stopped. Calls for AI do not: nobody could end their hold. It
// ends by itself after the account, its rest is given back, and the owner of the computer is paid.
func TestProgramsAndCallsForAIOfAnAccount(t *testing.T) {
	l := fresh(t, wide)
	owner, ws := uuid.New(), l.funded(t, 2) // 1 GRID
	c := aCall(ws, 30)
	c.OrderedBy = &owner
	l.begins(t, c)
	l.stillHas(t, owner, Open{Balance: Grid}, ws)
	o := l.program(ws, 10, programprice.Size{CPUs: 1, MemoryMiB: 2048})
	if _, err := l.Reserve(t.Context(), o); err != nil {
		t.Fatal(err)
	}
	l.stillHas(t, owner, Open{Orders: 1, Balance: Grid}, ws)
	if _, err := l.Close(t.Context(), o.BuildID, ws, nil); err != nil {
		t.Fatal(err)
	}
	l.stillHas(t, owner, Open{Balance: Grid}, ws)

	if err := l.CloseOwner(t.Context(), owner); err != nil {
		t.Fatal(err)
	}
	l.ends(t, c, 7, 7) // the call was on its way

	// The owner of the computer would lose it if that account went now.
	l.stillHas(t, c.Owner, Open{Calls: 1})
	l.ages(t, 11*time.Minute)
	l.leaves(t, ws, Grid-7*unit, 0)
	l.stillHas(t, c.Owner, Open{Earned: 7 * unit / 100 * 85})
	paid := Sum{Builds: 1, Amount: 7 * unit / 100 * 85}
	l.shows(t, c.Owner, paid, map[string]Sum{Payable: paid})
}

// After the end nothing is paid to them any more, and what is no record of money is gone.
func TestAnOwnerIsForgotten(t *testing.T) {
	limits := wide
	limits.Payouts, limits.PayoutEvery, limits.PayoutMin = true, 24*time.Hour, Grid
	limits.PayoutOwnerPerDay, limits.PayoutAllPerDay = 1000*Grid, 10_000*Grid
	limits.WalletWait, limits.PingConnect = 24*time.Hour, "cash://connect"
	l := fresh(t, limits)
	ws, owner, stays := l.funded(t, 10_000), uuid.New(), uuid.New()
	for _, o := range []uuid.UUID{owner, stays} {
		w := newWallet()
		l.setUsable(t, o, w)
		l.asked(t, o, newWallet())
		l.asksPing(t, o)
		// As the version before this one left it.
		l.exec(t, `INSERT INTO payout_wallet_mail (address, subject, text) VALUES ('ada@example.org', 's', $1)`, "The wallet "+w.address)
		l.hours(t, ws, o, 2)
	}
	left := func(table string, o uuid.UUID) int {
		t.Helper()
		return l.count(t, table+` WHERE owner_user_id = $1`, o)
	}
	mails := func(o uuid.UUID) int {
		t.Helper()
		return l.count(t, `payout_wallet_mail m JOIN payout_wallet_of w ON strpos(m.text, w.wallet) > 0 WHERE w.owner_user_id = $1`, o)
	}
	for _, o := range []uuid.UUID{owner, stays} {
		if left("payout_wallet_ask", o) == 0 || left("wallet_connect", o) == 0 || mails(o) == 0 {
			t.Fatalf("the test shows nothing: %d asks, %d links, %d mails", left("payout_wallet_ask", o), left("wallet_connect", o), mails(o))
		}
	}
	for range 2 {
		if err := l.CloseOwner(t.Context(), owner); err != nil {
			t.Fatal(err)
		}
		if a, c, m := left("payout_wallet_ask", owner), left("wallet_connect", owner), mails(owner); a+c+m != 0 {
			t.Errorf("%d asks, %d links and %d mails are left", a, c, m)
		}
	}
	if left("payout_wallet_ask", stays) == 0 || left("wallet_connect", stays) == 0 || mails(stays) == 0 {
		t.Error("somebody else has lost something")
	}
	l.hours(t, ws, owner, 1) // a build that ends after it
	l.day(t)
	l.tomorrow(t)
	l.day(t)
	if n := len(l.payouts(t, owner)); n != 0 {
		t.Errorf("%d payouts to somebody who is gone", n)
	}
	if n := len(l.payouts(t, stays)); n == 0 {
		t.Error("somebody else is not paid any more")
	}
}

// A payout for which something is signed may still pay: it stays, and it stands in the way before.
func TestWhatIsSignedStaysWhenTheOwnerGoes(t *testing.T) {
	l := paying(t, 1, 1000, 10_000)
	ws, owner := l.funded(t, 1000), uuid.New()
	p := l.ready(t, ws, owner, newWallet())
	l.signed(t, p, true)
	if err := l.CloseOwner(t.Context(), owner); err != nil {
		t.Fatal(err)
	}
	if now := l.one(t, owner); now.Returned {
		t.Errorf("%+v", now)
	}
	l.stillHas(t, owner, Open{Payouts: 1})
}
