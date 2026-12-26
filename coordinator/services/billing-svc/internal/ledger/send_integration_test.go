//go:build integration

package ledger

import (
	"context"
	"errors"
	"io/fs"
	"math/rand/v2"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/db"
)

// sending returns a ledger that sends to wallets, with these limits for one and for all in GRID.
func sending(t *testing.T, owner, all int64) *Ledger {
	limits := wide
	limits.Payouts, limits.PayoutEvery, limits.SendAge = true, 24*time.Hour, 10*time.Minute
	limits.PayoutMin, limits.PayoutOwnerPerDay, limits.PayoutAllPerDay = Grid, owner*Grid, all*Grid
	return fresh(t, limits)
}

// someone returns a workspace with so many GRID, and a member whose wallet can be paid to.
func (l *Ledger) someone(t *testing.T, grid int64) (ws, by uuid.UUID, w Wallet) {
	t.Helper()
	by = uuid.New()
	return l.funded(t, grid*Grid/minutePrice), by, l.setUsable(t, by, newWallet())
}

func (l *Ledger) sends(t *testing.T, ws, by uuid.UUID, grid int64, w Wallet) Send {
	t.Helper()
	s, err := l.Send(t.Context(), uuid.New(), ws, by, grid*Grid, w.ID)
	if err != nil {
		t.Fatal(err)
	}
	return *s
}

// can returns what a member can send.
func (l *Ledger) can(t *testing.T, ws, by uuid.UUID) Sending {
	t.Helper()
	s, err := l.Sending(t.Context(), ws, by)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// left checks the balance, in GRID.
func (l *Ledger) left(t *testing.T, ws uuid.UUID, grid int64) {
	t.Helper()
	if a, err := l.Account(t.Context(), ws); err != nil || a.Available != grid*Grid {
		t.Errorf("the balance is %s (%v), want %d", GridText(a.Available), err, grid)
	}
}

func TestGridIsSent(t *testing.T) {
	l := sending(t, 1000, 10_000)
	ws, by, w := l.someone(t, 100)
	if s := l.can(t, ws, by); !s.Offered || s.Most != 100*Grid || s.Waits != 0 || s.Today != 1000*Grid || s.Last != nil {
		t.Errorf("before: %+v", s)
	}
	s := l.sends(t, ws, by, 40, w)
	if s.State != SendUnderway || s.Amount != 40*Grid || s.EndsIn != w.Address[len(w.Address)-4:] || s.Signature != nil || s.Reason != "" {
		t.Errorf("on its way: %+v", s)
	}
	l.left(t, ws, 60) // before anything is signed
	p := l.one(t, by)
	if p.Wallet != w.Address || p.Amount != 40*Grid || len(p.Builds) != 0 {
		t.Errorf("the payout is %+v", p)
	}
	line := func() Line {
		b, err := l.Balance(t.Context(), ws)
		if err != nil {
			t.Fatal(err)
		}
		return b.Lines[0]
	}
	if n := line(); n.Kind != "send" || n.Amount != -40*Grid || n.EndsIn != s.EndsIn || n.State != SendUnderway || n.Sent != nil {
		t.Errorf("the statement says %+v", n)
	}

	l.pay(t, p)
	last := l.can(t, ws, by).Last
	if last == nil || last.ID != s.ID || last.State != SendArrived || last.Signature == nil {
		t.Fatalf("arrived: %+v", last)
	}
	if n := line(); n.State != SendArrived || n.Sent == nil || *n.Sent != *last.Signature {
		t.Errorf("the statement says %+v", n)
	}
	l.left(t, ws, 60)
	// It is nothing that he earned, and another member sees nothing of it but the statement.
	if all, err := l.PayoutsOf(t.Context(), by); err != nil || len(all) != 0 {
		t.Errorf("his payouts are %+v, %v", all, err)
	}
	if s := l.can(t, ws, uuid.New()); s.Last != nil || s.Most != 60*Grid {
		t.Errorf("another member: %+v", s)
	}

	l.sends(t, ws, by, 60, w) // all of it
	l.left(t, ws, 0)
}

// The same press of the button is one transfer, however often it arrives.
func TestTheSameSendManyTimes(t *testing.T) {
	l := sending(t, 1000, 10_000)
	ws, by, w := l.someone(t, 100)
	id := uuid.New()
	send := func() error {
		s, err := l.Send(context.Background(), id, ws, by, 30*Grid, w.ID)
		if err == nil && (s.ID != id || s.Amount != 30*Grid) {
			err = errors.New("the answer is about something else")
		}
		return err
	}
	for _, err := range l.atOnce(t, 40, func(int) error { return send() }) {
		refused(t, err, "", "")
	}
	l.left(t, ws, 70)
	l.pay(t, l.one(t, by))
	if s, err := l.Send(t.Context(), id, ws, by, 30*Grid, w.ID); err != nil || s.State != SendArrived {
		t.Errorf("once more, after it has arrived: %+v, %v", s, err)
	}
	l.one(t, by)
	l.left(t, ws, 70)

	ws2, by2, w2 := l.someone(t, 100)
	for name, f := range map[string]func() (*Send, error){
		"another amount":    func() (*Send, error) { return l.Send(t.Context(), id, ws, by, 31*Grid, w.ID) },
		"another workspace": func() (*Send, error) { return l.Send(t.Context(), id, ws2, by, 30*Grid, w.ID) },
		"somebody else":     func() (*Send, error) { return l.Send(t.Context(), id, ws2, by2, 30*Grid, w2.ID) },
	} {
		s, err := f()
		refused(t, err, OtherContent, "")
		if s != nil {
			t.Errorf("%s hears %+v", name, s)
		}
	}
	l.left(t, ws2, 100)
}

// Two tabs, and two members of one workspace: what is in the balance leaves it once.
func TestTheWholeBalanceAtOnce(t *testing.T) {
	l := sending(t, 1000, 10_000)
	ws, by, w := l.someone(t, 100)
	yes := 0
	for _, err := range l.atOnce(t, 40, func(int) error {
		_, err := l.Send(context.Background(), uuid.New(), ws, by, 50*Grid, w.ID)
		return err
	}) {
		if err == nil {
			yes++
		} else {
			refused(t, err, SendOpen, "")
		}
	}
	if yes != 1 {
		t.Errorf("%d of 40 tabs sent", yes)
	}
	l.left(t, ws, 50)

	members := make([]uuid.UUID, 20)
	wallets := make([]Wallet, len(members))
	for i := range members {
		members[i] = uuid.New()
		wallets[i] = l.setUsable(t, members[i], newWallet())
	}
	yes = 0
	for _, err := range l.atOnce(t, len(members), func(i int) error {
		_, err := l.Send(context.Background(), uuid.New(), ws, members[i], 50*Grid, wallets[i].ID)
		return err
	}) {
		if err == nil {
			yes++
		} else {
			refused(t, err, InsufficientCredit, "")
		}
	}
	if yes != 1 {
		t.Errorf("%d of 20 members sent the whole balance", yes)
	}
	l.left(t, ws, 0)
	if n := l.count(t, `owner_payout p JOIN payout_wallet_of o ON o.wallet = p.wallet WHERE o.owner_user_id <> p.owner_user_id`); n != 0 {
		t.Error("it goes to the wallet of somebody else")
	}
}

// A build and a send want the same credit.
func TestABuildAndASendAtOnce(t *testing.T) {
	l := sending(t, 1000, 10_000)
	for range 20 {
		ws, by, w := l.someone(t, 30)
		o := order(ws, 60)
		var sent, reserved error
		var wg sync.WaitGroup
		wg.Go(func() { _, sent = l.Send(context.Background(), uuid.New(), ws, by, Grid, w.ID) })
		wg.Go(func() { _, reserved = l.Reserve(context.Background(), o) })
		wg.Wait()
		if (sent == nil) == (reserved == nil) {
			t.Fatalf("the send says %v, the build %v", sent, reserved)
		}
	}
}

func TestWhatIsNotSent(t *testing.T) {
	l := sending(t, 60, 100)
	ws, by, w := l.someone(t, 100)
	try := func(what, code string, by uuid.UUID, amount, wallet int64) {
		t.Helper()
		s, err := l.Send(t.Context(), uuid.New(), ws, by, amount, wallet)
		if refused(t, err, code, ""); s != nil || t.Failed() {
			t.Fatalf("%s: %+v, %v", what, s, err)
		}
	}
	try("nothing", TooLittle, by, 0, w.ID)
	try("less than nothing", TooLittle, by, -5*Grid, w.ID)
	try("less than one", TooLittle, by, Grid-1, w.ID)
	try("more than there is", InsufficientCredit, by, 100*Grid+1, w.ID)
	try("more than a day has", DailyLimitReached, by, 60*Grid+1, w.ID)

	// Whoever has no wallet, or another one than he saw, or one that is new.
	stranger := uuid.New()
	try("no wallet", WalletChanged, stranger, Grid, 0)
	try("the wallet of another member", WalletChanged, stranger, Grid, w.ID)
	try("a wallet from before", WalletChanged, by, Grid, w.ID+1)
	l.limits.WalletWait = time.Hour
	fresh := l.set(t, stranger, newWallet())
	try("a wallet that waits", WalletWaits, stranger, Grid, fresh.ID)
	refused(t, l.EndWallet(t.Context(), stranger, fresh.ID, ""), "", "")
	try("a wallet that was disconnected", WalletChanged, stranger, Grid, fresh.ID)

	// What a build holds is not there.
	b := l.reserved(t, ws, 160)
	try("what is held", InsufficientCredit, by, 21*Grid, w.ID)
	if s := l.can(t, ws, by); s.Most != 20*Grid {
		t.Errorf("beside a build %+v can be sent", s)
	}
	l.closed(t, b, ws, nil)

	if err := l.StopPayouts(t.Context(), by, true, who, "a look"); err != nil {
		t.Fatal(err)
	}
	try("an operator has stopped it", PayoutsStopped, by, Grid, w.ID)
	if err := l.StopPayouts(t.Context(), by, false, who, "all is well"); err != nil {
		t.Fatal(err)
	}
	if err := l.Freeze(t.Context(), ws, true, who, "a look"); err != nil {
		t.Fatal(err)
	}
	try("frozen", AccountFrozen, by, Grid, w.ID)
	if s := l.can(t, ws, by); s.Most != 0 {
		t.Errorf("frozen, and %+v can be sent", s)
	}
	if err := l.Freeze(t.Context(), ws, false, who, "all is well"); err != nil {
		t.Fatal(err)
	}
	l.limits.Payouts = false
	try("switched off", NotOffered, by, Grid, w.ID)
	if s := l.can(t, ws, by); s.Offered {
		t.Errorf("switched off: %+v", s)
	}
	if n := l.count(t, `wallet_send`) + l.count(t, `owner_payout`) + l.count(t, `credit_entry WHERE kind = 'send'`); n != 0 {
		t.Errorf("%d rows of what was not sent", n)
	}
	l.left(t, ws, 100)
}

// A payment can be found wrong for a while, and then the tokens are taken back.
func TestTokensThatWereBoughtLately(t *testing.T) {
	l := sending(t, 1000, 10_000)
	ws, by, w := l.someone(t, 20)
	money := found(60 * Grid / minutePrice)
	n := l.written(t, money)
	if err := l.Book(t.Context(), n, ws, who, "x"); err != nil {
		t.Fatal(err)
	}
	if s := l.can(t, ws, by); s.Most != 20*Grid || s.Waits != 60*Grid {
		t.Errorf("right after: %+v", s)
	}
	_, err := l.Send(t.Context(), uuid.New(), ws, by, 20*Grid+1, w.ID)
	refused(t, err, TokensTooNew, "")

	// What is spent meanwhile is spent from what was there before.
	b := l.reserved(t, ws, 30)
	if s := l.can(t, ws, by); s.Most != 5*Grid || s.Waits != 60*Grid {
		t.Errorf("beside a build: %+v", s)
	}
	l.reserved(t, ws, 30)
	if s := l.can(t, ws, by); s.Most != 0 || s.Waits != 50*Grid {
		t.Errorf("beside two: %+v", s)
	}
	l.closed(t, b, ws, nil)

	l.around(t, `UPDATE credit_entry SET created_at = created_at - interval '11 minutes' WHERE kind = 'topup'`)
	if s := l.can(t, ws, by); s.Most != 65*Grid || s.Waits != 0 {
		t.Errorf("a little later: %+v", s)
	}
	l.sends(t, ws, by, 65, w)
}

// The limits of a day are one for what owners earned and for what customers send.
func TestSendsCountWithThePayouts(t *testing.T) {
	l := sending(t, 60, 100)
	ws, by, w := l.someone(t, 10_000)
	l.charged(t, ws, uuid.New(), by, time.Hour) // he owns a Mac too
	l.day(t)
	earned := l.one(t, by)
	if earned.Amount != anHour || len(earned.Builds) != 1 {
		t.Fatalf("%+v", earned)
	}
	// One at a time goes to a wallet, whatever it is for.
	_, err := l.Send(t.Context(), uuid.New(), ws, by, Grid, w.ID)
	refused(t, err, SendOpen, "")
	l.pay(t, earned)

	if s := l.can(t, ws, by); s.Today != 60*Grid-anHour || s.Most != s.Today {
		t.Errorf("after a payout: %+v", s)
	}
	_, err = l.Send(t.Context(), uuid.New(), ws, by, 35*Grid, w.ID)
	refused(t, err, DailyLimitReached, "")
	l.sends(t, ws, by, 34, w)

	// Of the 100 for all, 59.5 are gone. The next owner finds what is left.
	other := l.someoneEarns(t, ws, 2)
	l.day(t)
	if p := l.one(t, other); p.Amount != anHour {
		t.Errorf("another owner gets %+v", p)
	}
	ws3, by3, w3 := l.someone(t, 100)
	_, err = l.Send(t.Context(), uuid.New(), ws3, by3, 16*Grid, w3.ID)
	refused(t, err, DailyLimitReached, "")
	l.sends(t, ws3, by3, 15, w3)
	all := l.payouts(t, by)
	l.pay(t, all[len(all)-1])
	l.tomorrow(t)
	if s := l.can(t, ws, by); s.Today != 50*Grid-15*Grid {
		t.Errorf("tomorrow: %+v", s) // what is still on its way counts on every day
	}
}

// However much is sent, half of the day is left for those who have earned it.
func TestSendsLeaveHalfOfTheDayToOwners(t *testing.T) {
	l := sending(t, 60, 110)
	for range 2 {
		ws, by, w := l.someone(t, 100)
		l.sends(t, ws, by, 25, w)
	}
	ws, by, w := l.someone(t, 10_000)
	if s := l.can(t, ws, by); s.Today != 5*Grid || s.Most != 5*Grid {
		t.Errorf("beside 50 of 55: %+v", s)
	}
	_, err := l.Send(t.Context(), uuid.New(), ws, by, 5*Grid+1, w.ID)
	refused(t, err, DailyLimitReached, "")
	l.sends(t, ws, by, 5, w)

	owners := []uuid.UUID{l.someoneEarns(t, ws, 1), l.someoneEarns(t, ws, 1)}
	l.day(t)
	for _, owner := range owners {
		if p := l.one(t, owner); p.Amount != anHour {
			t.Errorf("an owner gets %+v", p)
		}
	}
	if n := l.count(t, `alarm`); n != 0 {
		t.Errorf("%d alarms", n)
	}
}

// someoneEarns returns an owner with a wallet and so many payable hours.
func (l *Ledger) someoneEarns(t *testing.T, ws uuid.UUID, hours int) uuid.UUID {
	t.Helper()
	owner := uuid.New()
	l.hours(t, ws, owner, hours)
	l.setUsable(t, owner, newWallet())
	return owner
}

// What somebody sends does not put off what he earned, nor does one that came back.
func TestSendsAreNoPartOfTheRhythm(t *testing.T) {
	l := sending(t, 1000, 10_000)
	ws, by, w := l.someone(t, 10_000)
	l.sends(t, ws, by, 5, w)
	l.charged(t, ws, uuid.New(), by, time.Hour)
	l.day(t)
	p := l.one(t, by) // it waits for what is on its way
	l.exec(t, `SELECT payout_return($1, 'the network refused it')`, p.ID)
	l.day(t)
	all := l.payouts(t, by)
	if len(all) != 2 || all[1].Amount != anHour {
		t.Fatalf("after it came back: %+v", all)
	}
	l.pay(t, all[1])
	l.sends(t, ws, by, 5, w)
	if n := l.count(t, `payout_wallet_now w WHERE owner_user_id = $2 AND `+nextPayout, l.limits.PayoutEvery, by); n != 0 {
		t.Error("the next payout is due before its time")
	}
}

func TestAFewTimesADay(t *testing.T) {
	l := sending(t, 1000, 10_000)
	ws, by, w := l.someone(t, 100)
	for i := range sendsPerDay {
		l.sends(t, ws, by, 1, w)
		all := l.payouts(t, by)
		if p := all[len(all)-1]; i%2 == 0 {
			l.pay(t, p)
		} else {
			l.exec(t, `SELECT payout_return($1, 'the network refused it')`, p.ID)
		}
	}
	_, err := l.Send(t.Context(), uuid.New(), ws, by, Grid, w.ID)
	refused(t, err, DailyLimitReached, "")
	if s := l.can(t, ws, by); s.Most != 0 || s.Today != 0 {
		t.Errorf("%+v", s)
	}
	l.tomorrow(t)
	l.sends(t, ws, by, 1, w)
}

// It is in the balance again when nothing can pay it any more, and never before.
func TestASendComesBack(t *testing.T) {
	l := sending(t, 1000, 10_000)
	ws, by, w := l.someone(t, 100)
	s := l.sends(t, ws, by, 40, w)
	p := l.one(t, by)
	back := func() error {
		_, err := l.pool.Exec(context.Background(), `SELECT payout_return($1, 'the network refused it')`, p.ID)
		return err
	}
	signed := l.signed(t, p, false)
	says(t, back(), "a transaction for it may still count")
	l.left(t, ws, 60)
	l.exec(t, `UPDATE payout_attempt SET outcome = 'failed', ended_at = now() WHERE id = $1`, signed)
	l.left(t, ws, 60) // payout-svc tries again

	yes := 0
	for _, err := range l.atOnce(t, 20, func(int) error { return back() }) {
		if err == nil {
			yes++
		} else {
			says(t, err, "it has ended")
		}
	}
	if yes != 1 {
		t.Errorf("it came back %d times", yes)
	}
	l.left(t, ws, 100)
	if last := l.can(t, ws, by).Last; last.State != SendCameBack || last.Reason != "the network refused it" {
		t.Errorf("%+v", last)
	}
	b, err := l.Balance(t.Context(), ws)
	if err != nil {
		t.Fatal(err)
	}
	if in, out := b.Lines[0], b.Lines[1]; in.Kind != "send_back" || in.Amount != 40*Grid || in.EndsIn != s.EndsIn || in.Reason != "the network refused it" ||
		out.Kind != "send" || out.State != SendCameBack || out.Amount != -40*Grid {
		t.Errorf("the statement says %+v and %+v", in, out)
	}
	if again, err := l.Send(t.Context(), s.ID, ws, by, 40*Grid, w.ID); err != nil || again.State != SendCameBack {
		t.Errorf("the same press again: %+v, %v", again, err)
	}
	l.left(t, ws, 100)
	l.sends(t, ws, by, 100, w)
}

// An operator freezes the workspace or stops the member: what is not signed yet comes back, what
// is signed runs to its end.
func TestAnOperatorStopsASend(t *testing.T) {
	l := sending(t, 1000, 10_000)
	for name, stop := range map[string]struct {
		do  func(ws, by uuid.UUID) error
		why string
	}{
		"freeze": {func(ws, _ uuid.UUID) error { return l.Freeze(t.Context(), ws, true, who, "a look") }, "your credit was frozen"},
		"stop":   {func(_, by uuid.UUID) error { return l.StopPayouts(t.Context(), by, true, who, "a look") }, "your payouts were stopped"},
	} {
		ws, by, w := l.someone(t, 100)
		l.sends(t, ws, by, 40, w)
		if err := stop.do(ws, by); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if p := l.one(t, by); !p.Returned || p.Reason != stop.why {
			t.Errorf("%s: %+v", name, p)
		}
		l.left(t, ws, 100)

		ws, by, w = l.someone(t, 100)
		l.sends(t, ws, by, 40, w)
		id := l.signed(t, l.one(t, by), false)
		if err := stop.do(ws, by); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		l.left(t, ws, 60)
		l.exec(t, `UPDATE payout_attempt SET outcome = 'paid', ended_at = now() WHERE id = $1`, id)
		if p := l.one(t, by); !p.Paid {
			t.Errorf("%s: a signed one: %+v", name, p)
		}
		l.left(t, ws, 60)
	}
}

// Whoever changes his wallet in between gets nothing on the old one: the database refuses the
// signature, and payout-svc gives it back.
func TestTheWalletChangesAfterASend(t *testing.T) {
	l := sending(t, 1000, 10_000)
	ws, by, w := l.someone(t, 100)
	l.sends(t, ws, by, 40, w)
	l.setUsable(t, by, newWallet())
	_, err := attempt(t.Context(), l.pool, l.one(t, by), false)
	says(t, err, "this is not the wallet of its owner")
	l.exec(t, `SELECT payout_return($1, 'you changed your wallet')`, l.one(t, by).ID)
	l.left(t, ws, 100)
	_, err = l.Send(t.Context(), uuid.New(), ws, by, Grid, w.ID)
	refused(t, err, WalletChanged, "")
}

// What the database refuses, whoever asks.
func TestTheDatabaseGuardsASend(t *testing.T) {
	l := sending(t, 1000, 10_000)
	ws, by, w := l.someone(t, 100)
	write := func(paid, said, gone int64, from uuid.UUID) error {
		return pgx.BeginFunc(t.Context(), l.pool, func(tx pgx.Tx) error {
			payout, id := uuid.New(), uuid.New()
			for _, q := range []struct {
				sql  string
				args []any
			}{
				{`INSERT INTO owner_payout (id, owner_user_id, wallet, amount, network) VALUES ($1, $2, $3, $4, 'devnet')`, []any{payout, by, w.Address, paid}},
				{`INSERT INTO wallet_send (id, workspace_id, payout_id, amount) VALUES ($1, $2, $3, $4)`, []any{id, ws, payout, said}},
				{`INSERT INTO credit_entry (workspace_id, kind, reference, available, reserved, who) SELECT $1, 'send', $2, $3::bigint, 0, 'x' WHERE $3::bigint <> 0`, []any{from, id.String(), gone}},
			} {
				if _, err := tx.Exec(t.Context(), q.sql, q.args...); err != nil {
					return err
				}
			}
			return nil
		})
	}
	const no = "it is not what left the balance"
	says(t, write(5*Grid, 5*Grid, 0, ws), no)
	says(t, write(5*Grid, 5*Grid, -4*Grid, ws), no)
	says(t, write(5*Grid, 4*Grid, -5*Grid, ws), no)
	says(t, write(5*Grid, 5*Grid, 5*Grid, ws), no)
	says(t, write(5*Grid, 5*Grid, -5*Grid, l.funded(t, 10)), no)
	says(t, write(Grid/2, Grid/2, -Grid/2, ws), "wallet_send_amount_check")

	s := l.sends(t, ws, by, 40, w)
	for _, sql := range []string{
		`UPDATE wallet_send SET amount = amount * 2`, `DELETE FROM wallet_send`, `TRUNCATE wallet_send`,
	} {
		_, err := l.pool.Exec(t.Context(), sql)
		says(t, err, "rows are never changed or deleted")
	}
	// Frozen behind the back of the ledger.
	l.exec(t, `UPDATE credit_account SET frozen_at = now(), frozen_why = 'x' WHERE workspace_id = $1`, ws)
	_, err := attempt(t.Context(), l.pool, l.one(t, by), false)
	says(t, err, "the credit that it comes from is frozen")
	l.exec(t, `UPDATE credit_account SET frozen_at = NULL, frozen_why = '' WHERE workspace_id = $1`, ws)

	// The books find what fits nothing: an entry without its send, and one that came back alone.
	alarmed := func(want string) {
		t.Helper()
		if err := l.checkBooks(t.Context()); err != nil {
			t.Fatal(err)
		}
		if n := l.count(t, `alarm WHERE kind = 'books_do_not_balance' AND reference = $1`, want); n != 1 {
			t.Errorf("%d alarms about %s", n, want)
		}
	}
	lost := uuid.NewString()
	l.around(t, `INSERT INTO credit_entry (workspace_id, kind, reference, available, reserved, who, created_at) VALUES ($1, 'send', $2, -1, 0, 'x', now())`, ws, lost)
	alarmed(lost)
	l.around(t, `DELETE FROM credit_entry WHERE reference = $1`, lost)
	l.around(t, `INSERT INTO credit_entry (workspace_id, kind, reference, available, reserved, who, created_at) VALUES ($1, 'send_back', $2, 1, 0, 'x', now())`, ws, s.ID.String())
	alarmed(s.ID.String())
	_, err = attempt(t.Context(), l.pool, l.one(t, by), false)
	says(t, err, no)
	l.around(t, `DELETE FROM credit_entry WHERE kind = 'send_back'`)
	l.around(t, `DELETE FROM alarm`)
}

// The answer is lost, or the connection, at any moment, and the page asks again with the same id.
// payout-svc and an operator work beside it. Each id is one payout, and every sum stays right.
func TestCutConnectionsSendOnce(t *testing.T) {
	l := sending(t, 1_000_000, 1_000_000)
	ctx := context.Background()
	type press struct {
		id, ws, by uuid.UUID
		w          Wallet
	}
	var presses []press
	for range 8 {
		ws, by, w := l.someone(t, 100)
		for range 6 {
			presses = append(presses, press{uuid.New(), ws, by, w})
		}
	}
	stop, cutter := make(chan struct{}), connect(t, nil)
	var beside sync.WaitGroup
	var cuts, worked, unknown, deadlocks atomic.Int64
	beside.Go(func() {
		for {
			select {
			case <-stop:
				return
			case <-time.After(10 * time.Millisecond):
			}
			if tag, err := cutter.Exec(ctx, `
				SELECT pg_terminate_backend(pid) FROM pg_stat_activity
				 WHERE datname = current_database() AND pid <> pg_backend_pid() AND state <> 'idle' ORDER BY random() LIMIT 2`); err == nil {
				cuts.Add(tag.RowsAffected())
			}
		}
	})
	l.atOnce(t, 30, func(worker int) error {
		r := rand.New(rand.NewPCG(21, uint64(worker)))
		for range 120 {
			p := presses[r.IntN(len(presses))]
			var err error
			switch r.IntN(12) {
			case 0:
				err = l.Freeze(ctx, p.ws, r.IntN(4) == 0, who, "x")
			case 1:
				err = l.StopPayouts(ctx, p.by, r.IntN(4) == 0, who, "x")
			case 2:
				_, err = l.pool.Exec(ctx, `SELECT payout_return(id, 'x') FROM owner_payout WHERE owner_user_id = $1 AND paid_at IS NULL AND returned_at IS NULL`, p.by)
			case 3, 4:
				_, err = l.pool.Exec(ctx, `
					INSERT INTO payout_attempt (payout_id, sender, wallet, account, amount, opens, lamports, genesis, signature, raw, first_slot, first_height, last_height)
					SELECT id, 'us', wallet, 'account', amount, false, 5000, 'devnet', gen_random_uuid()::text, 'bytes', 10, 10, 160
					  FROM owner_payout WHERE owner_user_id = $1 AND paid_at IS NULL AND returned_at IS NULL`, p.by)
			case 5, 6:
				_, err = l.pool.Exec(ctx, `UPDATE payout_attempt SET outcome = $2, ended_at = now()
					 WHERE outcome = '' AND payout_id IN (SELECT id FROM owner_payout WHERE owner_user_id = $1)`,
					p.by, []string{"paid", "lost", "failed"}[r.IntN(3)])
			case 7:
				err = l.Grant(ctx, uuid.New(), p.ws, Grid, who, "x")
			default:
				_, err = l.Send(ctx, p.id, p.ws, p.by, Grid*(1+int64(p.id[0]%5)), p.w.ID)
			}
			var no *Refusal
			switch {
			case err == nil:
				worked.Add(1)
			case errors.As(err, &no):
			default:
				if unknown.Add(1); strings.Contains(err.Error(), "deadlock") {
					deadlocks.Add(1)
				}
			}
		}
		return nil
	})
	close(stop)
	beside.Wait()
	if _, err := cutter.Exec(ctx, `
		SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = current_database() AND pid <> pg_backend_pid()`); err != nil {
		t.Fatal(err)
	}
	l.pool.Reset()
	sent, paid, back := l.count(t, `wallet_send`), l.count(t, `owner_payout WHERE paid_at IS NOT NULL`), l.count(t, `owner_payout WHERE returned_at IS NOT NULL`)
	t.Logf("%d cuts, %d calls worked, of %d nobody knows; %d of %d were sent, %d arrived, %d came back", cuts.Load(), worked.Load(), unknown.Load(), sent, len(presses), paid, back)
	if deadlocks.Load() != 0 {
		t.Errorf("%d deadlocks", deadlocks.Load())
	}
	if cuts.Load() == 0 || unknown.Load() == 0 || paid == 0 || back == 0 {
		t.Error("that tried nothing")
	}
	if n := l.count(t, `owner_payout`); n != sent {
		t.Errorf("%d payouts for %d sends", n, sent)
	}
	// fresh holds each balance against its entries, and each entry against its send.
}

// The version before still books and approves while 0021 comes.
func TestTheVersionBeforeBooksWhileSendsCome(t *testing.T) {
	l := migrated(t, wide, upTo(t, "0021"))
	ws, owner := l.funded(t, 1_000_000), uuid.New()
	l.limits.WalletWait = 0
	// Only to set the wallet: this version reads the choice for its mail, the one before did not.
	l.exec(t, `CREATE TABLE earning_choice (id bigint, owner_user_id uuid, goes_to text)`)
	l.set(t, owner, newWallet())
	l.exec(t, `DROP TABLE earning_choice`)
	old := func(ctx context.Context) error { // the approval of the version before, and its look at the statement
		return pgx.BeginFunc(ctx, l.pool, func(tx pgx.Tx) error {
			for _, sql := range []string{
				`SELECT pg_advisory_xact_lock(hashtextextended('owner_payout', 0))`,
				`SELECT count(*) FROM payout_wallet_now`,
				`SELECT count(*) FROM earning_now`,
				`WITH e AS (SELECT build_id, part, amount, owner_user_id FROM earning_now WHERE state = 'payable' AND amount > 0 LIMIT 1),
				      p AS (INSERT INTO owner_payout (owner_user_id, wallet, amount, network) SELECT owner_user_id, 'w', amount, 'devnet' FROM e RETURNING id)
				 SELECT id FROM p`,
				`INSERT INTO owner_payout_item (payout_id, build_id, part, amount)
				 SELECT p.id, e.build_id, e.part, e.amount FROM owner_payout p, LATERAL (
				        SELECT * FROM earning_now WHERE state = 'payable' AND amount = p.amount AND owner_user_id = p.owner_user_id LIMIT 1) e
				  WHERE p.paid_at IS NULL AND p.returned_at IS NULL`,
				`UPDATE owner_payout SET returned_at = now(), return_reason = 'x' WHERE paid_at IS NULL AND returned_at IS NULL`,
			} {
				if _, err := tx.Exec(ctx, sql); err != nil {
					return err
				}
			}
			return nil
		})
	}
	statement := func(ctx context.Context) error {
		return pgx.BeginTxFunc(ctx, l.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead}, func(tx pgx.Tx) error {
			for _, sql := range []string{`SELECT available FROM credit_account LIMIT 1`, `SELECT max(id) FROM credit_entry`} {
				if _, err := tx.Exec(ctx, sql); err != nil {
					return err
				}
			}
			return nil
		})
	}
	stop := make(chan struct{})
	var wg sync.WaitGroup
	var worked atomic.Int64
	mac := uuid.New()
	for worker := range 16 {
		wg.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
				}
				var err error
				switch worker % 4 {
				case 0, 1:
					err = before22{l}.life(context.Background(), ws, mac, owner)
				case 2:
					err = old(context.Background())
				case 3:
					err = statement(context.Background())
				}
				if err != nil {
					t.Errorf("worker %d: %v", worker, err)
					return
				}
				worked.Add(1)
			}
		})
	}
	time.Sleep(300 * time.Millisecond)
	before := worked.Load()
	err := db.MigrateUpFS(context.Background(), os.Getenv("DATABASE_URL"), upTo(t, "0022"), "migrations")
	time.Sleep(300 * time.Millisecond)
	close(stop)
	wg.Wait()
	if err != nil || before == 0 || worked.Load() == before {
		t.Errorf("the change says %v; %d calls worked before it, %d in all", err, before, worked.Load())
	}

	file, err := fs.ReadFile(store.Migrations, "migrations/0021_send_to_wallet.sql")
	if err != nil {
		t.Fatal(err)
	}
	_, down, _ := strings.Cut(string(file), "-- +goose Down")
	_, err = l.pool.Exec(t.Context(), down)
	says(t, err, "0021 is not taken back")
}
