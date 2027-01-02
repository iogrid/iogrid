//go:build integration

package ledger

import (
	"context"
	"errors"
	"log/slog"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// others stands for identity-svc and providers-svc.
type others struct {
	home  map[uuid.UUID]uuid.UUID // the first workspace of an owner
	bad   map[uuid.UUID]bool      // Macs that are stopped or not trusted
	again map[uuid.UUID]time.Time // and one of them that was trusted until it was set up again
	dark  map[uuid.UUID]bool      // Macs of which nobody knows
	away  error                   // identity-svc does not answer
	first func()                  // runs before the workspace is told
	boxes map[uuid.UUID]string    // the mailbox of somebody who shares it; everybody else has one alone
}

func (o *others) FirstWorkspace(_ context.Context, owner uuid.UUID) (uuid.UUID, error) {
	if o.first != nil {
		o.first()
	}
	return o.home[owner], o.away
}

func (o *others) Mailbox(_ context.Context, person uuid.UUID) (string, error) {
	if box, ok := o.boxes[person]; ok {
		return box, o.away
	}
	return person.String(), o.away
}

func (o *others) GoodMac(_ context.Context, mac uuid.UUID) (bool, time.Time, error) {
	if o.dark[mac] {
		return false, time.Time{}, errors.New("no answer")
	}
	return !o.bad[mac], o.again[mac], nil
}

// earning is a ledger that pays wallets and balances, a customer, and an owner with his workspace.
func earning(t *testing.T, limits Limits) (l *Ledger, o *others, customer, owner uuid.UUID) {
	t.Helper()
	limits.Payouts, limits.PayoutEvery = true, 24*time.Hour
	if limits.PayoutMin == 0 {
		limits.PayoutMin, limits.PayoutOwnerPerDay, limits.PayoutAllPerDay = Grid, 1_000_000*Grid, 1_000_000*Grid
	}
	l = fresh(t, limits)
	owner = uuid.New()
	o = &others{home: map[uuid.UUID]uuid.UUID{owner: uuid.New()}, bad: map[uuid.UUID]bool{}, dark: map[uuid.UUID]bool{}}
	l.Credits(o)
	return l, o, l.funded(t, 1_000_000), owner
}

func (l *Ledger) credits(t *testing.T) {
	t.Helper()
	if err := l.creditEarnings(t.Context()); err != nil {
		t.Fatal(err)
	}
}

// holds checks what is in a workspace, and how much of it the owner has earned.
func (l *Ledger) holds(t *testing.T, ws, owner uuid.UUID, all, earned int64) {
	t.Helper()
	var has int64
	if err := l.pool.QueryRow(t.Context(),
		`SELECT coalesce(sum(available + reserved), 0)::bigint FROM credit_account WHERE workspace_id = $1`, ws).Scan(&has); err != nil {
		t.Fatal(err)
	}
	if e := l.earned(t, owner); has != all || e.InBalance != earned {
		t.Errorf("the balance is %s, earned of it %s, want %s and %s", GridText(has), GridText(e.InBalance), GridText(all), GridText(earned))
	}
}

func TestEarningsGoIntoTheBalance(t *testing.T) {
	l, o, customer, owner := earning(t, wide)
	home := o.home[owner]
	l.hours(t, customer, owner, 2)
	phone := l.opens(t, customer, "a phone", base())
	phone.owner = owner
	l.runs(t, phone, 20) // two parts, one phone
	const forPhone = 8_500_000_000
	all := int64(2*anHour + forPhone)

	for range 3 { // again is nothing new
		l.credits(t)
		l.day(t)
		l.holds(t, home, owner, all, all)
		l.shows(t, owner, Sum{Builds: 3, Amount: all}, map[string]Sum{Credited: {Builds: 3, Amount: all}})
	}
	if e := l.earned(t, owner); e.GoesTo != ToBalance || e.NextPayable != nil {
		t.Errorf("%+v", e)
	}
	// It is no payout for anybody who asks, and payout-svc cannot send it.
	if p, err := l.PayoutsOf(t.Context(), owner); err != nil || len(p) != 0 {
		t.Errorf("payouts: %+v, %v", p, err)
	}
	if _, err := attempt(t.Context(), l.pool, l.one(t, owner), false); err == nil {
		t.Error("a credit was signed for the chain")
	}

	l.hours(t, customer, owner, 1)
	l.credits(t)
	all += anHour
	l.holds(t, home, owner, all, all)
	if n := l.count(t, `credit_entry WHERE kind = 'earned' AND who = 'billing-svc' AND workspace_id = $1`, home); n != 2 {
		t.Errorf("%d entries, want 2", n)
	}
	b, err := l.Balance(t.Context(), home)
	if err != nil {
		t.Fatal(err)
	}
	// Over midnight of UTC it is one line for each of the two days.
	var amount int64
	var builds, phones int
	for _, line := range b.Lines {
		if line.Kind != "earned" {
			t.Errorf("a line %+v", line)
		}
		amount, builds, phones = amount+line.Amount, builds+line.Builds, phones+line.Phones
	}
	if len(b.Lines) == 0 || len(b.Lines) > 2 || amount != all || builds != 3 || phones != 1 {
		t.Errorf("the lines are %+v", b.Lines)
	}
	if a, err := l.Account(t.Context(), home); err != nil || a.Available != all || a.Earned != all {
		t.Errorf("operators see %+v, %v", a, err)
	}

	// It pays for a build like any other balance.
	b2 := l.reserved(t, home, 60)
	l.holds(t, home, owner, all, all)
	l.closed(t, b2, home, ran(time.Hour, uuid.New()))
	l.holds(t, home, owner, all-60*minutePrice, all-60*minutePrice)
}

// What waits, is held, or comes from a Mac that is not good stays what it is.
func TestWhatDoesNotGoIntoTheBalance(t *testing.T) {
	t.Run("too early", func(t *testing.T) {
		early := wide
		early.EarningAge = time.Hour
		l, o, customer, owner := earning(t, early)
		l.hours(t, customer, owner, 1)
		l.credits(t)
		l.holds(t, o.home[owner], owner, 0, 0)
		l.shows(t, owner, Sum{1, anHour}, map[string]Sum{Waiting: {1, anHour}})
	})
	t.Run("the customer is frozen", func(t *testing.T) {
		l, o, customer, owner := earning(t, wide)
		l.hours(t, customer, owner, 1)
		if err := l.Freeze(t.Context(), customer, true, who, "a stolen card"); err != nil {
			t.Fatal(err)
		}
		l.credits(t)
		l.shows(t, owner, Sum{1, anHour}, map[string]Sum{Held: {1, anHour}})
		if err := l.Freeze(t.Context(), customer, false, who, "a mistake"); err != nil {
			t.Fatal(err)
		}
		l.credits(t)
		l.holds(t, o.home[owner], owner, anHour, anHour)
	})
	t.Run("the owner is stopped", func(t *testing.T) {
		l, o, customer, owner := earning(t, wide)
		l.hours(t, customer, owner, 1)
		for _, stop := range []bool{true, false} {
			if err := l.StopPayouts(t.Context(), owner, stop, who, "a test"); err != nil {
				t.Fatal(err)
			}
			l.credits(t)
			want := int64(anHour)
			if stop {
				want = 0
			}
			l.holds(t, o.home[owner], owner, want, want)
		}
	})
	t.Run("his own workspace is frozen", func(t *testing.T) {
		l, o, customer, owner := earning(t, wide)
		l.hours(t, customer, owner, 1)
		home := o.home[owner]
		for _, frozen := range []bool{true, false} {
			if err := l.Freeze(t.Context(), home, frozen, who, "a test"); err != nil {
				t.Fatal(err)
			}
			l.credits(t)
			want := int64(anHour)
			if frozen {
				want = 0
			}
			l.holds(t, home, owner, want, want)
		}
	})
	t.Run("a Mac that is not trusted", func(t *testing.T) {
		l, o, customer, owner := earning(t, wide)
		good, bad, dark := uuid.New(), uuid.New(), uuid.New()
		for _, mac := range []uuid.UUID{good, bad, dark} {
			l.charged(t, customer, mac, owner, time.Hour)
		}
		o.bad[bad], o.dark[dark] = true, true
		says(t, l.creditEarnings(t.Context()), "nobody knows whether Mac "+dark.String())
		l.holds(t, o.home[owner], owner, anHour, anHour) // the good one's
		l.shows(t, owner, Sum{3, 3 * anHour}, map[string]Sum{Credited: {1, anHour}, Payable: {2, 2 * anHour}})
		if n := l.count(t, `alarm WHERE kind = 'earning_stays' AND reference = $1`, bad.String()); n != 1 {
			t.Errorf("%d alarms for the Mac that is not trusted", n)
		}
		clear(o.dark)
		l.credits(t)
		l.holds(t, o.home[owner], owner, 2*anHour, 2*anHour)
		clear(o.bad) // an administrator trusts it
		l.credits(t)
		l.holds(t, o.home[owner], owner, 3*anHour, 3*anHour)
	})
	// The program that was on it was in order, and what it has earned is his, also what is booked a little later.
	t.Run("a Mac that was set up again", func(t *testing.T) {
		l, o, customer, owner := earning(t, wide)
		mac := uuid.New()
		began := func(build string, ago time.Duration, minutes int) {
			t.Helper()
			l.around(t, `UPDATE credit_hold SET created_at = now() - $2::interval WHERE build_id = $1`, build, ago)
			l.around(t, `UPDATE earning SET closed_at = now() - $2::interval + make_interval(mins => $3 + 1), minutes = $3 WHERE build_id = $1`, build, ago, minutes)
		}
		before, across, after := l.charged(t, customer, mac, owner, time.Hour), l.charged(t, customer, mac, owner, time.Hour), l.charged(t, customer, mac, owner, time.Hour)
		began(before, 5*time.Hour, 60)
		began(across, 3*time.Hour+30*time.Minute, 60)
		began(after, 2*time.Hour, 60)
		o.bad[mac], o.again = true, map[uuid.UUID]time.Time{mac: time.Now().Add(-3 * time.Hour)}
		for range 2 {
			l.credits(t)
			l.holds(t, o.home[owner], owner, 2*anHour, 2*anHour)
			l.shows(t, owner, Sum{3, 3 * anHour}, map[string]Sum{Credited: {2, 2 * anHour}, Payable: {1, anHour}})
		}
		if n := l.count(t, `alarm WHERE kind = 'earning_stays' AND reference = $1 AND text LIKE '%since %when it was set up again%'`, mac.String()); n != 1 {
			t.Errorf("%d alarms for what the new program has earned", n)
		}
		clear(o.bad) // an administrator has looked at the new program
		l.credits(t)
		l.holds(t, o.home[owner], owner, 3*anHour, 3*anHour)
	})
	t.Run("one that was set up again and has earned nothing since raises no alarm", func(t *testing.T) {
		l, o, customer, owner := earning(t, wide)
		mac := uuid.New()
		l.charged(t, customer, mac, owner, time.Hour)
		o.bad[mac], o.again = true, map[uuid.UUID]time.Time{mac: time.Now().Add(time.Minute)}
		l.credits(t)
		l.holds(t, o.home[owner], owner, anHour, anHour)
		if n := l.count(t, `alarm`); n != 0 {
			t.Errorf("%d alarms", n)
		}
	})
	t.Run("nobody knows his workspace", func(t *testing.T) {
		l, o, customer, owner := earning(t, wide)
		other, home := uuid.New(), o.home[owner]
		l.hours(t, customer, owner, 1)
		l.hours(t, customer, other, 1)
		o.home[other] = uuid.New()
		delete(o.home, owner)
		says(t, l.creditEarnings(t.Context()), "he owns no workspace")
		l.holds(t, o.home[other], other, anHour, anHour) // the other one gets his
		if n := l.count(t, `alarm`); n != 0 {
			t.Errorf("%d alarms after a minute", n)
		}
		l.around(t, `UPDATE earning SET closed_at = closed_at - interval '2 days', payable_from = payable_from - interval '2 days'`)
		o.home[owner], o.away = home, errors.New("no answer")
		says(t, l.creditEarnings(t.Context()), "no answer")
		if n := l.count(t, `alarm WHERE kind = 'credit_waits' AND reference = $1`, owner.String()); n != 1 {
			t.Errorf("%d alarms after a day", n)
		}
		l.shows(t, owner, Sum{1, anHour}, map[string]Sum{Payable: {1, anHour}})
		o.away = nil
		l.credits(t)
		l.holds(t, home, owner, anHour, anHour)
	})
}

func TestWhereEarningsGo(t *testing.T) {
	l, o, customer, owner := earning(t, wide)
	home := o.home[owner]
	goes := func(want string, wallet bool) {
		t.Helper()
		if to, has, err := l.GoesTo(t.Context(), owner); err != nil || to != want || has != wallet || l.earned(t, owner).GoesTo != want {
			t.Errorf("it goes to %q, wallet %v, %v; want %q, %v", to, has, err, want, wallet)
		}
	}
	goes(ToBalance, false)
	refused(t, l.Choose(t.Context(), owner, ToWallet), NoWallet, "")
	goes(ToBalance, false)

	// He signs with his wallet that he wants to be paid to it: that is his choice too.
	w := newWallet()
	wallet := l.set(t, owner, w)
	goes(ToWallet, true)
	l.chooses(t, owner, ToBalance)
	goes(ToBalance, true)
	l.hours(t, customer, owner, 1)
	l.day(t)
	l.credits(t)
	l.holds(t, home, owner, anHour, anHour)

	// Also with the wallet that he has: it keeps the wait that it has stood. The same call again, late,
	// does not take back what he chose after it.
	a := l.asked(t, owner, w)
	sign := func() {
		t.Helper()
		if err := l.SetWallet(t.Context(), owner, w.address, a.Number, w.sign(a.Text)); err != nil {
			t.Fatal(err)
		}
		if again := l.has1(t, owner, w.address); again.ID != wallet.ID {
			t.Errorf("a second wallet %d for the same address", again.ID)
		}
	}
	sign()
	goes(ToWallet, true)
	l.chooses(t, owner, ToBalance)
	sign()
	goes(ToBalance, true)
	l.chooses(t, owner, ToWallet)
	l.chooses(t, owner, ToWallet)
	if n := l.count(t, `earning_choice`); n != 5 { // each change is one, the same again is none
		t.Errorf("%d choices, want 5", n)
	}
	l.hours(t, customer, owner, 1)
	l.credits(t)
	l.holds(t, home, owner, anHour, anHour)
	l.shows(t, owner, Sum{2, 2 * anHour}, map[string]Sum{Credited: {1, anHour}, Payable: {1, anHour}})
	l.day(t)
	l.shows(t, owner, Sum{2, 2 * anHour}, map[string]Sum{Credited: {1, anHour}, InPayout: {1, anHour}})

	// What is approved goes its way, what comes after it does not.
	l.chooses(t, owner, ToBalance)
	goes(ToBalance, true)
	l.hours(t, customer, owner, 1)
	l.day(t)
	l.credits(t)
	l.holds(t, home, owner, 2*anHour, 2*anHour)
	for _, p := range l.payouts(t, owner) {
		if p.Wallet != "balance" {
			l.pay(t, p)
		}
	}
	l.shows(t, owner, Sum{3, 3 * anHour}, map[string]Sum{Credited: {2, 2 * anHour}, Paid: {1, anHour}})

	// Without a wallet nothing can go to one.
	l.chooses(t, owner, ToWallet)
	if err := l.EndWallet(t.Context(), owner, wallet.ID); err != nil {
		t.Fatal(err)
	}
	goes(ToBalance, false)
	l.hours(t, customer, owner, 1)
	l.credits(t)
	l.holds(t, home, owner, 3*anHour, 3*anHour)
}

// He chooses the wallet after the round began: what was read before the lock does not count.
func TestTheChoiceIsReadUnderTheLock(t *testing.T) {
	l, o, customer, owner := earning(t, wide)
	l.set(t, owner, newWallet())
	l.chooses(t, owner, ToBalance)
	l.hours(t, customer, owner, 1)
	o.first = func() { l.chooses(t, owner, ToWallet) }
	l.credits(t)
	l.holds(t, o.home[owner], owner, 0, 0)
	l.shows(t, owner, Sum{1, anHour}, map[string]Sum{Payable: {1, anHour}})
}

// Credits do not count against what may leave in a day.
func TestCreditsLeaveTheLimitsAlone(t *testing.T) {
	limits := wide
	limits.PayoutMin, limits.PayoutOwnerPerDay, limits.PayoutAllPerDay = Grid, 60*Grid, 60*Grid
	l, o, customer, owner := earning(t, limits)
	l.hours(t, customer, owner, 4)
	l.credits(t)
	l.holds(t, o.home[owner], owner, 4*anHour, 4*anHour)
	l.setUsable(t, owner, newWallet())
	l.hours(t, customer, owner, 2)
	l.day(t)
	l.shows(t, owner, Sum{6, 6 * anHour}, map[string]Sum{Credited: {4, 4 * anHour}, InPayout: {2, 2 * anHour}})
}

// A customer wants his money back: a credit is what a payout is, the owner keeps it.
func TestARefundAfterACredit(t *testing.T) {
	l, o, customer, owner := earning(t, wide)
	home := o.home[owner]
	paid := l.hours(t, customer, owner, 1)[0]
	l.setUsable(t, owner, newWallet())
	l.day(t)
	l.pay(t, l.one(t, owner))
	payout := l.one(t, owner).ID
	l.chooses(t, owner, ToBalance)
	credited := l.hours(t, customer, owner, 1)[0]
	l.credits(t)
	later := l.hours(t, customer, owner, 1)[0]

	for _, b := range []string{paid, credited} {
		_, err := l.Refund(t.Context(), b, who, "our fault")
		refused(t, err, AlreadyPaidOut, "")
	}
	if h, err := l.Refund(t.Context(), later, who, "our fault"); err != nil || h.RefundedAmount != 60*minutePrice {
		t.Errorf("the customer got %d back, %v", h.RefundedAmount, err)
	}
	l.credits(t)
	l.holds(t, home, owner, anHour, anHour)
	if n := l.count(t, `owner_payout_item WHERE held AND payout_id <> $1`, payout); n != 1 {
		t.Errorf("%d parts are credited, want 1", n)
	}
}

// What was bought or given is used first.
func TestWhatIsLeftOfTheEarned(t *testing.T) {
	l, o, customer, owner := earning(t, wide)
	home := o.home[owner]
	give := func(grid int64) {
		t.Helper()
		if err := l.Grant(t.Context(), uuid.New(), home, grid*Grid, who, "a test"); err != nil {
			t.Fatal(err)
		}
	}
	uses := func(minutes int) string {
		t.Helper()
		b := l.reserved(t, home, minutes)
		l.closed(t, b, home, ran(time.Duration(minutes)*time.Minute, uuid.New()))
		return b
	}
	give(50)
	l.hours(t, customer, owner, 1)
	l.credits(t)
	l.holds(t, home, owner, 50*Grid+anHour, anHour)
	uses(60) // 30 of the 50
	l.holds(t, home, owner, 20*Grid+anHour, anHour)
	second := uses(60) // the other 20, and 10 of what he earned
	l.holds(t, home, owner, anHour-10*Grid, anHour-10*Grid)
	give(100) // new money does not change what is left of the earned
	l.holds(t, home, owner, 90*Grid+anHour, anHour-10*Grid)
	open := l.reserved(t, home, 60) // what is held for something that runs is still his
	l.holds(t, home, owner, 90*Grid+anHour, anHour-10*Grid)
	if _, err := l.Close(t.Context(), open, home, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Refund(t.Context(), second, who, "our fault"); err != nil {
		t.Fatal(err)
	}
	l.holds(t, home, owner, 120*Grid+anHour, anHour)

	// He sends all of it to his wallet, and the tokens come back.
	w := l.setUsable(t, owner, newWallet())
	l.chooses(t, owner, ToBalance)
	s := l.sends(t, home, owner, 145, w)
	l.holds(t, home, owner, anHour-25*Grid, anHour-25*Grid)
	l.exec(t, `SELECT payout_return(payout_id, 'a test') FROM wallet_send WHERE id = $1`, s.ID)
	l.holds(t, home, owner, 120*Grid+anHour, anHour)
}

// before23 is billing-svc as it was: it approves for everybody who has a wallet, and knows of no choice.
type before23 struct{ *Ledger }

func (l before23) approve(ctx context.Context, owner uuid.UUID) error {
	return pgx.BeginFunc(ctx, l.pool, func(tx pgx.Tx) error {
		if err := lockPayouts(ctx, tx); err != nil {
			return err
		}
		if err := lockWallet(ctx, tx, owner); err != nil {
			return err
		}
		wallet, err := walletOf(ctx, tx, owner)
		if err != nil || wallet.ID == 0 {
			return err
		}
		var builds []string
		var parts []int
		var amount int64
		if err := tx.QueryRow(ctx, `
			SELECT coalesce(array_agg(build_id ORDER BY build_id, part), '{}'), coalesce(array_agg(part ORDER BY build_id, part), '{}'),
			       coalesce(sum(amount), 0)::bigint
			  FROM earning_now WHERE owner_user_id = $1 AND state = 'payable' AND amount > 0
			   AND NOT EXISTS (SELECT FROM owner_payout WHERE owner_user_id = $1 AND paid_at IS NULL AND returned_at IS NULL)`, owner).
			Scan(&builds, &parts, &amount); err != nil || amount == 0 {
			return err
		}
		var id uuid.UUID
		if err := tx.QueryRow(ctx, `
			INSERT INTO owner_payout (owner_user_id, wallet, amount, network) VALUES ($1, $2, $3, $4) RETURNING id`,
			owner, wallet.Address, amount, Network).Scan(&id); err != nil {
			return err
		}
		for i := range builds {
			if _, err := tx.Exec(ctx, `
				INSERT INTO owner_payout_item (payout_id, build_id, part, amount)
				SELECT $1, build_id, part, amount FROM earning WHERE build_id = $2 AND part = $3`, id, builds[i], parts[i]); err != nil {
				return err
			}
		}
		return nil
	})
}

// Two pods of this version, one of the version before and payout-svc work at the same time, the
// owners choose to and fro, and some connections are cut. Each part goes out once: into the balance
// or to the wallet.
func TestEachPartGoesOutOnce(t *testing.T) {
	l, o, customer, _ := earning(t, wide)
	ctx := context.Background()
	const owners, builds = 8, 6
	var people []uuid.UUID
	for range owners {
		owner := uuid.New()
		o.home[owner] = uuid.New()
		l.setUsable(t, owner, newWallet())
		people = append(people, owner)
	}
	pods := []*Ledger{l, New(connect(t, nil), l.limits)}
	pods[1].Credits(o)
	cutter := connect(t, nil)
	stop := make(chan struct{})
	var beside sync.WaitGroup
	beside.Go(func() {
		for {
			select {
			case <-stop:
				return
			case <-time.After(25 * time.Millisecond):
				_, _ = cutter.Exec(ctx, `
					SELECT pg_terminate_backend(pid) FROM pg_stat_activity
					 WHERE datname = current_database() AND pid <> pg_backend_pid() AND state <> 'idle' ORDER BY random() LIMIT 1`)
			}
		}
	})
	var onePayer sync.Mutex // payout-svc holds a lock of the database for that
	var cuts, deadlocks atomic.Int64
	var wg sync.WaitGroup
	mac := uuid.New()
	for g := range 20 {
		wg.Go(func() {
			r := rand.New(rand.NewPCG(uint64(g), 23))
			pod := pods[g%2]
			for i := range 60 {
				owner := people[r.IntN(owners)]
				var err error
				switch what := g % 5; {
				case what == 0 && i < builds*owners/4: // builds come in all the time
					owner = people[(g/5*builds*owners/4+i)%owners]
					b := order(customer, 60)
					if _, err = pod.Reserve(ctx, b); err == nil {
						_, err = pod.Close(ctx, b.BuildID, customer, ranFor(time.Hour, mac, owner, uuid.New()))
					}
				case what <= 1:
					err = pod.creditEarnings(ctx)
				case what == 2:
					err = before23{pod}.approve(ctx, owner)
				case what == 3:
					if r.IntN(2) == 0 {
						err = pod.Choose(ctx, owner, []string{ToBalance, ToWallet}[r.IntN(2)])
					} else {
						err = pod.makePayouts(ctx)
					}
				default:
					onePayer.Lock()
					var p aPayout
					var signed int64
					err = pod.pool.QueryRow(ctx, `SELECT id, wallet, amount FROM owner_payout WHERE paid_at IS NULL AND returned_at IS NULL ORDER BY random() LIMIT 1`).
						Scan(&p.ID, &p.Wallet, &p.Amount)
					if err == nil && p.Wallet == "balance" {
						t.Error("payout-svc sees a credit")
					}
					if err == nil {
						if signed, err = attempt(ctx, pod.pool, p, false); err == nil {
							_, err = pod.pool.Exec(ctx, `UPDATE payout_attempt SET outcome = $2, ended_at = now() WHERE id = $1`, signed, []string{"paid", "failed"}[r.IntN(2)])
						}
					}
					onePayer.Unlock()
				}
				switch {
				case err == nil || errors.Is(err, pgx.ErrNoRows):
				case strings.Contains(err.Error(), "40P01"):
					deadlocks.Add(1)
				default: // a cut connection, or a guard of the database: nothing may be left of it
					cuts.Add(1)
				}
			}
		})
	}
	wg.Wait()
	close(stop)
	beside.Wait()
	if n := deadlocks.Load(); n != 0 {
		t.Errorf("%d deadlocks", n)
	}
	t.Logf("%d calls ended with an error", cuts.Load())

	// The rest goes into the balances. A connection of the first pools may still be a cut one.
	l = New(connect(t, nil), l.limits)
	l.Credits(o)
	for _, owner := range people {
		l.chooses(t, owner, ToBalance)
	}
	l.credits(t)
	var earned, credited, sent, balances, entries int64
	if err := l.pool.QueryRow(ctx, `
		SELECT (SELECT sum(amount) FROM earning), (SELECT sum(amount) FROM earning_credit),
		       (SELECT coalesce(sum(amount), 0) FROM owner_payout WHERE wallet <> 'balance' AND returned_at IS NULL),
		       (SELECT sum(available) FROM credit_account WHERE workspace_id <> $1),
		       (SELECT sum(available) FROM credit_entry WHERE kind = 'earned')`, customer).
		Scan(&earned, &credited, &sent, &balances, &entries); err != nil {
		t.Fatal(err)
	}
	if earned == 0 || credited == 0 || sent == 0 || earned != credited+sent || balances != credited || entries != credited {
		t.Errorf("earned %d, credited %d, sent %d; the balances have %d, their entries %d", earned, credited, sent, balances, entries)
	}
	if n := l.count(t, `(SELECT FROM owner_payout_item WHERE held GROUP BY build_id, part HAVING count(*) > 1) x`); n != 0 {
		t.Errorf("%d parts went out twice", n)
	}
	if n := l.count(t, `earning_now WHERE state = 'payable'`); n != 0 {
		t.Errorf("%d parts are left", n)
	}
}

// The books are compared once an hour: a credit that is not what it should be raises an alarm.
func TestTheBooksOfCredits(t *testing.T) {
	l, o, customer, owner := earning(t, wide)
	l.hours(t, customer, owner, 2)
	l.credits(t)
	home := o.home[owner]
	texts := func() (all []string) {
		t.Helper()
		if err := l.checkBooks(t.Context()); err != nil {
			t.Fatal(err)
		}
		rows, err := l.pool.Query(t.Context(), `SELECT text FROM alarm WHERE kind = 'books_do_not_balance' ORDER BY text`)
		if err != nil {
			t.Fatal(err)
		}
		if all, err = pgx.CollectRows(rows, pgx.RowTo[string]); err != nil {
			t.Fatal(err)
		}
		l.exec(t, `DELETE FROM alarm`)
		return all
	}
	if found := texts(); len(found) != 0 {
		t.Fatalf("good books: %v", found)
	}
	for name, wrong := range map[string][2]string{
		"more came in than was earned": {
			`UPDATE credit_entry SET available = available + 1 WHERE kind = 'earned'`,
			`UPDATE credit_entry SET available = available - 1 WHERE kind = 'earned'`},
		"it went into another workspace": {
			`UPDATE earning_credit SET workspace_id = gen_random_uuid()`,
			`UPDATE earning_credit SET workspace_id = '` + home.String() + `'`},
		"a credit without its line": {
			`UPDATE credit_entry SET kind = 'grant' WHERE kind = 'earned'`,
			`UPDATE credit_entry SET kind = 'earned' WHERE workspace_id = '` + home.String() + `'`},
		"a part is missing": {
			`UPDATE owner_payout_item SET held = false WHERE build_id = (SELECT min(build_id) FROM owner_payout_item)`,
			`UPDATE owner_payout_item SET held = true`},
	} {
		t.Run(name, func(t *testing.T) {
			l.around(t, wrong[0])
			found := texts()
			if !slices.ContainsFunc(found, func(s string) bool {
				return strings.Contains(s, "What went into a balance") || strings.Contains(s, "does not fit its builds")
			}) {
				t.Errorf("the alarms are %q", found)
			}
			l.around(t, wrong[1])
			if found := texts(); len(found) != 0 {
				t.Errorf("put right again: %q", found)
			}
		})
	}
}

// Nobody calls creditEarnings but Watch.
func TestWatchCreditsEarnings(t *testing.T) {
	l, o, customer, owner := earning(t, wide)
	l.hours(t, customer, owner, 1)
	ctx, stop := context.WithTimeout(t.Context(), time.Second)
	defer stop()
	l.Watch(ctx, nil, slog.New(slog.DiscardHandler))
	l.holds(t, o.home[owner], owner, anHour, anHour)
}
