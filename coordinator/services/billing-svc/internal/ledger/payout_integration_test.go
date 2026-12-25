//go:build integration

package ledger

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/store"
)

// An hour of a Mac costs 30 GRID; its owner earns 25.5 of them.
const anHour = 25_500_000_000

func paying(t *testing.T, min, owner, all int64) *Ledger {
	limits := wide
	limits.Payouts, limits.PayoutMin, limits.PayoutOwnerPerDay, limits.PayoutAllPerDay = true, min*Grid, owner*Grid, all*Grid
	return fresh(t, limits)
}

func (l *Ledger) day(t *testing.T) {
	t.Helper()
	if err := l.makePayouts(t.Context()); err != nil {
		t.Fatal(err)
	}
}

// tomorrow moves all payouts and attempts one day back.
func (l *Ledger) tomorrow(t *testing.T) {
	t.Helper()
	l.around(t, `UPDATE owner_payout SET day = day - 1, created_at = created_at - interval '1 day'`)
}

// around does what the guards of the database refuse to everybody, to make a state for a test.
func (l *Ledger) around(t *testing.T, sql string, args ...any) {
	t.Helper()
	if err := pgx.BeginFunc(t.Context(), l.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(t.Context(), `SET LOCAL session_replication_role = replica`); err != nil {
			return err
		}
		_, err := tx.Exec(t.Context(), sql, args...)
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

// hours charges builds of one hour each.
func (l *Ledger) hours(t *testing.T, ws, owner uuid.UUID, n int) (builds []string) {
	t.Helper()
	mac := uuid.New()
	for range n {
		builds = append(builds, l.charged(t, ws, mac, owner, time.Hour))
	}
	return builds
}

type aPayout struct {
	ID             uuid.UUID
	Wallet         string
	Amount         int64
	Builds         []string
	Paid, Returned bool
	Reason         string
}

func (l *Ledger) payouts(t *testing.T, owner uuid.UUID) []aPayout {
	t.Helper()
	rows, err := l.pool.Query(t.Context(), `
		SELECT p.id, p.wallet, p.amount, array(SELECT build_id FROM owner_payout_item WHERE payout_id = p.id ORDER BY build_id),
		       p.paid_at IS NOT NULL, p.returned_at IS NOT NULL, p.return_reason
		  FROM owner_payout p WHERE owner_user_id = $1 ORDER BY day`, owner)
	if err != nil {
		t.Fatal(err)
	}
	all, err := pgx.CollectRows(rows, pgx.RowToStructByPos[aPayout])
	if err != nil {
		t.Fatal(err)
	}
	return all
}

// one returns the only payout of an owner.
func (l *Ledger) one(t *testing.T, owner uuid.UUID) aPayout {
	t.Helper()
	all := l.payouts(t, owner)
	if len(all) != 1 {
		t.Fatalf("%d payouts, want one: %+v", len(all), all)
	}
	return all[0]
}

func sorted(builds ...string) []string {
	slices.Sort(builds)
	return builds
}

// attempt writes a signed transaction for a payout, as payout-svc does.
func attempt(ctx context.Context, db interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, p aPayout, opens bool) (id int64, err error) {
	err = db.QueryRow(ctx, `
		INSERT INTO payout_attempt (payout_id, sender, wallet, account, amount, opens, lamports, genesis, signature, raw,
		                            first_slot, first_height, last_height)
		VALUES ($1, 'us', $2, 'account', $3, $4, 5000, 'devnet', $5, 'bytes', 10, 10, 160) RETURNING id`,
		p.ID, p.Wallet, p.Amount, opens, uuid.NewString()).Scan(&id)
	return id, err
}

func (l *Ledger) signed(t *testing.T, p aPayout, opens bool) int64 {
	t.Helper()
	id, err := attempt(t.Context(), l.pool, p, opens)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func says(t *testing.T, err error, want string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("the answer is %v, want %q", err, want)
	}
}

func TestThePayoutOfADay(t *testing.T) {
	l := paying(t, 30, 1000, 10_000)
	ws, mac, owner, wallet := l.funded(t, 10_000), uuid.New(), uuid.New(), newWallet()
	first := l.charged(t, ws, mac, owner, time.Hour)
	l.setUsable(t, owner, wallet)

	l.day(t) // 25.5 GRID are fewer than 30
	if n := l.count(t, `owner_payout`); n != 0 {
		t.Fatalf("a payout under the smallest one: %d", n)
	}

	second := l.charged(t, ws, mac, owner, time.Hour)
	l.closed(t, l.reserved(t, ws, 60), ws, ranFor(time.Hour, mac, owner, owner)) // his own build
	other := uuid.New()                                                          // has no wallet
	l.hours(t, ws, other, 5)

	l.limits.Payouts = false
	l.day(t)
	if n := l.count(t, `owner_payout`); n != 0 {
		t.Fatalf("a payout while payouts are off: %d", n)
	}
	l.limits.Payouts = true
	for _, err := range l.atOnce(t, 10, func(int) error { return l.makePayouts(t.Context()) }) {
		if err != nil {
			t.Error(err)
		}
	}
	p := l.one(t, owner)
	if p.Wallet != wallet.address || p.Amount != 2*anHour || !slices.Equal(p.Builds, sorted(first, second)) {
		t.Errorf("the payout is %+v", p)
	}
	if n := l.count(t, `owner_payout WHERE owner_user_id = $1`, other); n != 0 {
		t.Errorf("an owner without a wallet has %d payouts", n)
	}

	// Once a day, also when more was earned since.
	l.hours(t, ws, owner, 3)
	l.day(t)
	l.one(t, owner)
	l.tomorrow(t)
	l.day(t)
	if all := l.payouts(t, owner); len(all) != 2 || all[1].Amount != 3*anHour {
		t.Errorf("the next day: %+v", all)
	}
}

// A wallet that has not stood its wait is not paid, and neither is one that was taken back.
func TestWhichWalletIsPaid(t *testing.T) {
	l := paying(t, 10, 1000, 10_000)
	l.limits.WalletWait = time.Hour
	ws, owner := l.funded(t, 10_000), uuid.New()
	l.charged(t, ws, uuid.New(), owner, time.Hour)
	l.set(t, owner, newWallet())
	l.day(t)
	if n := l.count(t, `owner_payout`); n != 0 {
		t.Errorf("a wallet that waits was paid")
	}
}

// What the list of owners says is looked at again under the locks: a wallet may have
// changed since, a payout may have been written, the room of the day may be gone.
func TestTheApprovalLooksAgain(t *testing.T) {
	l := paying(t, 26, 1000, 10_000)
	l.limits.WalletWait = time.Hour
	ws, waits, small, twice := l.funded(t, 10_000), uuid.New(), uuid.New(), uuid.New()
	l.hours(t, ws, waits, 2)
	l.set(t, waits, newWallet())
	l.hours(t, ws, small, 1)
	l.setUsable(t, small, newWallet())
	l.hours(t, ws, twice, 2)
	l.setUsable(t, twice, newWallet())
	for _, owner := range []uuid.UUID{waits, small, twice} {
		if err := l.approve(t.Context(), owner); err != nil {
			t.Fatal(err)
		}
	}
	if n := l.count(t, `owner_payout WHERE owner_user_id <> $1`, twice); n != 0 {
		t.Errorf("%d payouts for a wallet that waits and for too little", n)
	}
	l.one(t, twice)
	l.hours(t, ws, twice, 2)
	if err := l.approve(t.Context(), twice); err != nil {
		t.Errorf("a second payout of the day is no error, there is just none: %v", err)
	}
	l.one(t, twice)
}

func TestTheLimitsOfTheDay(t *testing.T) {
	// Two hours are 51 GRID: they fit into the limit of an owner, three do not.
	l := paying(t, 10, 60, 130)
	ws := l.funded(t, 10_000)
	var owners []uuid.UUID
	var builds [][]string
	for range 3 {
		owner := uuid.New()
		of := l.hours(t, ws, owner, 3)
		l.setUsable(t, owner, newWallet())
		owners, builds = append(owners, owner), append(builds, of)
	}
	l.day(t)
	// 51 + 51 = 102; 28 are left for the third: one hour.
	for i, want := range []int{2, 2, 1} {
		p := l.one(t, owners[i])
		if p.Amount != int64(want)*anHour || !slices.Equal(p.Builds, sorted(slices.Clone(builds[i][:want])...)) {
			t.Errorf("owner %d: %+v, want the %d oldest of %v", i, p, want, builds[i])
		}
	}
	if n := l.count(t, `alarm WHERE kind = 'payout_limit'`); n != 1 {
		t.Errorf("the limit for all raised %d alarms", n)
	}

	// A payout that came back leaves its room to others, but not to its owner on the same day.
	p := l.one(t, owners[0])
	l.exec(t, `SELECT payout_return($1, 'a test')`, p.ID)
	last := uuid.New()
	l.hours(t, ws, last, 2)
	l.setUsable(t, last, newWallet())
	l.day(t)
	l.one(t, owners[0])
	if p := l.one(t, last); p.Amount != 2*anHour {
		t.Errorf("the room of a returned payout: %+v", p)
	}
}

// The limit of one owner alone is no alarm.
func TestTheLimitOfAnOwner(t *testing.T) {
	l := paying(t, 10, 60, 10_000)
	owner := uuid.New()
	l.hours(t, l.funded(t, 10_000), owner, 3)
	l.setUsable(t, owner, newWallet())
	l.day(t)
	if p := l.one(t, owner); p.Amount != 2*anHour {
		t.Errorf("%+v", p)
	}
	if n := l.count(t, `alarm`); n != 0 {
		t.Errorf("%d alarms", n)
	}
}

// A build that no day has room for holds up no other, and somebody hears of it.
func TestABuildLargerThanTheLimit(t *testing.T) {
	l := paying(t, 10, 20, 10_000)
	ws, owner, alone := l.funded(t, 10_000), uuid.New(), uuid.New()
	long := l.charged(t, ws, uuid.New(), owner, time.Hour)
	after := l.charged(t, ws, uuid.New(), owner, 30*time.Minute)
	only := l.charged(t, ws, uuid.New(), alone, time.Hour)
	l.setUsable(t, owner, newWallet())
	l.setUsable(t, alone, newWallet())
	l.day(t)
	l.day(t)
	if p := l.one(t, owner); p.Amount != anHour/2 || !slices.Equal(p.Builds, []string{after}) {
		t.Errorf("%+v", p)
	}
	if p := l.payouts(t, alone); len(p) != 0 {
		t.Errorf("%+v", p)
	}
	if n := l.count(t, `alarm`); n != 2 {
		t.Errorf("%d alarms", n)
	}
	for _, build := range []string{long, only} {
		if n := l.count(t, `alarm WHERE kind = 'payout_too_large' AND reference = $1
			AND text LIKE '% is 26 GRID, more than the 20 GRID %'`, build); n != 1 {
			t.Errorf("%d alarms for build %s", n, build)
		}
	}

	// With a higher limit it is paid like any other.
	l.limits.PayoutOwnerPerDay = 100 * Grid
	l.tomorrow(t)
	l.day(t)
	if p := l.one(t, alone); p.Amount != anHour {
		t.Errorf("%+v", p)
	}
}

// ready returns a payout that is approved and waits for payout-svc.
func (l *Ledger) ready(t *testing.T, ws, owner uuid.UUID, wallet aWallet) aPayout {
	t.Helper()
	l.charged(t, ws, uuid.New(), owner, time.Hour)
	if now, err := l.WalletOf(t.Context(), owner); err != nil {
		t.Fatal(err)
	} else if now.Address == "" {
		l.setUsable(t, owner, wallet)
	}
	l.day(t)
	all := l.payouts(t, owner)
	return all[len(all)-1]
}

func TestAStopTakesThePayoutBack(t *testing.T) {
	l := paying(t, 10, 1000, 10_000)
	ws, owner, late := l.funded(t, 10_000), uuid.New(), uuid.New()
	l.ready(t, ws, owner, newWallet())
	signed := l.signed(t, l.ready(t, ws, late, newWallet()), true)

	for _, o := range []uuid.UUID{owner, late} {
		if err := l.StopPayouts(t.Context(), o, true, "an operator", "a look"); err != nil {
			t.Fatal(err)
		}
	}
	if p := l.one(t, owner); !p.Returned || p.Reason != "your payouts were stopped" {
		t.Errorf("an unsigned payout after a stop: %+v", p)
	}
	hour := Sum{Builds: 1, Amount: anHour}
	l.shows(t, owner, hour, map[string]Sum{Held: hour})
	if p := l.one(t, late); p.Returned {
		t.Errorf("a signed payout came back: %+v", p)
	}
	l.tomorrow(t)
	l.day(t)
	l.one(t, owner) // stopped: nothing new

	// The signed one runs to its end.
	l.exec(t, `UPDATE payout_attempt SET outcome = 'paid', ended_at = now() WHERE id = $1`, signed)
	if p := l.one(t, late); !p.Paid {
		t.Errorf("the payout of a paid attempt: %+v", p)
	}
	if n := l.count(t, `owner_payout p JOIN payout_attempt a ON a.payout_id = p.id AND a.signature = p.signature`); n != 1 {
		t.Error("the payout does not name the transaction that paid it")
	}

	if err := l.StopPayouts(t.Context(), owner, false, "an operator", "all is well"); err != nil {
		t.Fatal(err)
	}
	l.day(t)
	if all := l.payouts(t, owner); len(all) != 2 || all[1].Returned {
		t.Errorf("after the stop: %+v", all)
	}
}

// What the database refuses to sign for.
func TestWhatIsSigned(t *testing.T) {
	l := paying(t, 10, 1000, 10_000)
	ws := l.funded(t, 10_000)
	const (
		notApproved = "this is not what was approved"
		wrongBuilds = "its builds do not add up"
		wrongWallet = "this is not the wallet of its owner"
	)
	for name, c := range map[string]struct {
		change func(p *aPayout, owner uuid.UUID)
		want   string
	}{
		"nothing wrong":  {func(*aPayout, uuid.UUID) {}, ""},
		"more":           {func(p *aPayout, _ uuid.UUID) { p.Amount++ }, notApproved},
		"another wallet": {func(p *aPayout, _ uuid.UUID) { p.Wallet = newWallet().address }, notApproved},
		"a payout that came back": {func(p *aPayout, _ uuid.UUID) {
			l.exec(t, `SELECT payout_return($1, 'a test')`, p.ID)
		}, notApproved},
		"a payout that is paid": {func(p *aPayout, _ uuid.UUID) {
			l.exec(t, `SELECT payout_seen('by hand', $1, 'an operator')`, p.ID)
		}, notApproved},
		"more, also in the approval": {func(p *aPayout, _ uuid.UUID) {
			p.Amount++
			l.around(t, `UPDATE owner_payout SET amount = amount + 1 WHERE id = $1`, p.ID)
		}, wrongBuilds},
		"more, in the approval and its build": {func(p *aPayout, _ uuid.UUID) {
			p.Amount++
			l.around(t, `UPDATE owner_payout SET amount = amount + 1 WHERE id = $1`, p.ID)
			l.around(t, `UPDATE owner_payout_item SET amount = amount + 1 WHERE payout_id = $1`, p.ID)
		}, wrongBuilds},
		"the build of another owner": {func(p *aPayout, _ uuid.UUID) {
			l.around(t, `UPDATE earning SET owner_user_id = gen_random_uuid() WHERE build_id = $1`, p.Builds[0])
		}, wrongBuilds},
		"his own build": {func(p *aPayout, owner uuid.UUID) {
			l.around(t, `UPDATE earning SET ordered_by = $2 WHERE build_id = $1`, p.Builds[0], owner)
		}, wrongBuilds},
		"a build that was taken back": {func(p *aPayout, _ uuid.UUID) {
			l.around(t, `UPDATE earning SET reversed_at = now() WHERE build_id = $1`, p.Builds[0])
		}, wrongBuilds},
		"a build that is too young": {func(p *aPayout, _ uuid.UUID) {
			l.around(t, `UPDATE earning SET payable_from = now() + interval '1 minute' WHERE build_id = $1`, p.Builds[0])
		}, wrongBuilds},
		"a larger share": {func(p *aPayout, _ uuid.UUID) {
			l.around(t, `UPDATE earning SET share = 86 WHERE build_id = $1`, p.Builds[0])
			l.around(t, `UPDATE owner_payout_item SET amount = (SELECT amount FROM earning WHERE build_id = $1) WHERE build_id = $1`, p.Builds[0])
			l.around(t, `UPDATE owner_payout SET amount = (SELECT sum(amount) FROM owner_payout_item WHERE payout_id = $1) WHERE id = $1`, p.ID)
			p.Amount = p.Amount / 85 * 86
		}, wrongBuilds},
		"a charge that was never made": {func(p *aPayout, _ uuid.UUID) {
			l.around(t, `UPDATE credit_hold SET charged_minutes = charged_minutes - 1 WHERE build_id = $1`, p.Builds[0])
		}, wrongBuilds},
		"a build that this payout no longer holds": {func(p *aPayout, _ uuid.UUID) {
			l.around(t, `UPDATE owner_payout_item SET held = false WHERE payout_id = $1`, p.ID)
		}, wrongBuilds},
		"a wallet that was changed": {func(_ *aPayout, owner uuid.UUID) { l.setUsable(t, owner, newWallet()) }, wrongWallet},
		"a wallet that waits": {func(p *aPayout, _ uuid.UUID) {
			l.around(t, `UPDATE payout_wallet SET usable_at = now() + interval '1 minute' WHERE wallet = $1`, p.Wallet)
		}, wrongWallet},
		"an owner who is stopped": {func(_ *aPayout, owner uuid.UUID) {
			l.exec(t, `INSERT INTO owner_payout_stop (owner_user_id, stopped, who, why) VALUES ($1, true, 'an operator', 'a look')`, owner)
		}, "the payouts of its owner are stopped"},
	} {
		t.Run(name, func(t *testing.T) {
			owner := uuid.New()
			p := l.ready(t, ws, owner, newWallet())
			c.change(&p, owner)
			_, err := attempt(t.Context(), l.pool, p, false)
			if c.want == "" {
				if err != nil {
					t.Error(err)
				}
				return
			}
			says(t, err, c.want)
		})
	}
	// The books that this test has broken are not judged at its end.
	l.around(t, `UPDATE credit_hold h SET charged_minutes = e.charged / h.price FROM earning e WHERE e.build_id = h.build_id`)
	l.around(t, `UPDATE earning SET share = 85, reversed_at = NULL`)
	for _, table := range []string{"payout_attempt", "owner_payout_item", "owner_payout"} {
		l.around(t, `DELETE FROM `+table)
	}
}

// One transaction that may count for each payout, and a new one only after that one is void.
func TestOneAttemptAtATime(t *testing.T) {
	l := paying(t, 10, 1000, 10_000)
	p := l.ready(t, l.funded(t, 10_000), uuid.New(), newWallet())

	written := 0
	for _, err := range l.atOnce(t, 10, func(int) error {
		_, err := attempt(t.Context(), l.pool, p, false)
		return err
	}) {
		if err == nil {
			written++
		} else {
			says(t, err, "payout_attempt_once")
		}
	}
	if written != 1 {
		t.Fatalf("%d attempts of ten were written", written)
	}
	_, err := l.pool.Exec(t.Context(), `SELECT payout_return($1, 'a test')`, p.ID)
	says(t, err, "may still count")
	_, err = l.pool.Exec(t.Context(), `SELECT payout_seen('by hand', $1, 'an operator')`, p.ID)
	says(t, err, "a transaction of its own")
	for _, change := range []string{
		`UPDATE payout_attempt SET raw = 'other'`, `UPDATE payout_attempt SET wallet = 'other'`,
		`UPDATE payout_attempt SET last_height = 11`, `UPDATE payout_attempt SET amount = 1`,
	} {
		_, err := l.pool.Exec(t.Context(), change)
		says(t, err, "what was signed stays")
	}
	for _, change := range []string{`DELETE FROM payout_attempt`, `TRUNCATE payout_attempt`, `DELETE FROM owner_payout`} {
		if _, err := l.pool.Exec(t.Context(), change); err == nil {
			t.Errorf("%s was done", change)
		}
	}

	l.exec(t, `UPDATE payout_attempt SET outcome = 'lost', ended_at = now()`)
	second := l.signed(t, p, false)
	l.exec(t, `UPDATE payout_attempt SET outcome = 'paid', ended_at = now() WHERE id = $1`, second)
	if p := l.one(t, uuidOf(t, l, p.ID)); !p.Paid {
		t.Errorf("after the second: %+v", p)
	}
	_, err = l.pool.Exec(t.Context(), `UPDATE payout_attempt SET outcome = 'lost' WHERE id = $1`, second)
	says(t, err, "it ends once")
	_, err = attempt(t.Context(), l.pool, p, false)
	says(t, err, "this is not what was approved")
}

func uuidOf(t *testing.T, l *Ledger, payout uuid.UUID) (owner uuid.UUID) {
	t.Helper()
	if err := l.pool.QueryRow(t.Context(), `SELECT owner_user_id FROM owner_payout WHERE id = $1`, payout).Scan(&owner); err != nil {
		t.Fatal(err)
	}
	return owner
}

// The rent of an account: once for a wallet, and once in 30 days for an owner.
func TestTheRentOfAnAccount(t *testing.T) {
	l := paying(t, 10, 1000, 10_000)
	ws, owner, wallet := l.funded(t, 10_000), uuid.New(), newWallet()
	end := func(id int64, how string) {
		t.Helper()
		l.exec(t, `UPDATE payout_attempt SET outcome = $2, ended_at = now() WHERE id = $1`, id, how)
	}
	next := func(days int) aPayout {
		t.Helper()
		l.around(t, `UPDATE payout_attempt SET created_at = created_at - make_interval(days => $1)`, days)
		l.around(t, `UPDATE owner_payout SET day = day - $1::int`, days)
		return l.ready(t, ws, owner, wallet)
	}

	first := l.ready(t, ws, owner, wallet)
	end(l.signed(t, first, true), "lost") // that one cost nothing
	end(l.signed(t, first, true), "paid")

	p := next(1)
	_, err := attempt(t.Context(), l.pool, p, true)
	says(t, err, "less than 30 days ago")
	end(l.signed(t, p, false), "paid")

	p = next(31)
	_, err = attempt(t.Context(), l.pool, p, true)
	says(t, err, "payout_attempt_rent")
	end(l.signed(t, p, false), "paid")

	wallet = newWallet() // after 32 days another wallet of his gets its account
	l.setUsable(t, owner, wallet)
	l.signed(t, next(1), true)
}

func TestAPayoutThatNobodySends(t *testing.T) {
	l := paying(t, 10, 1000, 10_000)
	p := l.ready(t, l.funded(t, 10_000), uuid.New(), newWallet())
	old := func() int {
		if err := l.lookAtPayouts(t.Context()); err != nil {
			t.Fatal(err)
		}
		return l.count(t, `alarm WHERE kind = 'old_payout' AND reference = $1`, p.ID.String())
	}
	if n := old(); n != 0 {
		t.Errorf("%d alarms on the first day", n)
	}
	l.around(t, `UPDATE owner_payout SET created_at = now() - interval '25 hours'`)
	if a, b := old(), old(); a != 1 || b != 1 {
		t.Errorf("%d and %d alarms after a day", a, b)
	}
}

// payout_user, as whom payout-svc signs in, can do its work and nothing else.
func TestWhatPayoutSvcMayDo(t *testing.T) {
	l := paying(t, 10, 1000, 10_000)
	if err := store.GrantPayouts(t.Context(), l.pool); err != nil {
		t.Fatalf("without the role: %v", err)
	}
	// A role belongs to the whole server: another test may have made it.
	l.exec(t, `DO $$ BEGIN CREATE ROLE payout_user; EXCEPTION WHEN duplicate_object OR unique_violation THEN NULL; END $$`)
	for range 2 { // at every start
		if err := store.GrantPayouts(t.Context(), l.pool); err != nil {
			t.Fatal(err)
		}
	}
	ws, owner := l.funded(t, 10_000), uuid.New()
	p := l.ready(t, ws, owner, newWallet())
	other := l.ready(t, ws, uuid.New(), newWallet())

	svc := asPayoutUser(t, l.pool)
	do := func(sql string, args ...any) error {
		_, err := svc.Exec(t.Context(), sql, args...)
		return err
	}
	for _, sql := range []string{
		`INSERT INTO owner_payout (owner_user_id, wallet, amount, network) VALUES (gen_random_uuid(), 'w', 1, 'devnet')`,
		`INSERT INTO owner_payout_item (payout_id, build_id, amount) SELECT id, 'b', 1 FROM owner_payout`,
		`UPDATE owner_payout SET amount = amount * 2`,
		`UPDATE owner_payout SET wallet = 'w'`,
		`UPDATE owner_payout SET paid_at = now(), signature = 's'`,
		`UPDATE owner_payout SET returned_at = NULL`,
		`UPDATE owner_payout_item SET held = false`,
		`INSERT INTO earning (build_id) VALUES ('b')`,
		`UPDATE earning SET reversed_at = NULL`,
		`INSERT INTO payout_wallet (wallet) VALUES ('w')`,
		`UPDATE payout_wallet SET usable_at = now()`,
		`UPDATE payout_wallet_now SET wallet = 'w'`,
		`INSERT INTO owner_payout_stop (owner_user_id, stopped, who, why) VALUES (gen_random_uuid(), false, 'w', 'w')`,
		`UPDATE payout_attempt SET raw = 'w'`,
		`DELETE FROM payout_attempt`,
		`TRUNCATE payout_attempt`,
		`INSERT INTO payout_known (signature, what, who) VALUES ('s', 'paid', 'an operator')`,
		`SELECT payout_seen('s', NULL, 'an operator')`,
		`INSERT INTO payout_look (slot, at) VALUES (1, now() - interval '1 year')`,
		`INSERT INTO payout_look (slot, who) VALUES (1, 'an operator')`,
		`UPDATE payout_look SET slot = 1`,
		`DELETE FROM payout_look`,
		`UPDATE alarm SET closed_at = now()`,
		`SELECT text FROM alarm`,
		`SELECT * FROM credit_entry`,
		`SELECT * FROM credit_account`,
		`SELECT workspace_id FROM credit_hold`,
		`SELECT signed_by FROM payout_wallet_mail`,
		`CREATE TABLE mine (id INT)`,
		`ALTER TABLE payout_attempt DISABLE TRIGGER ALL`,
		`SET session_replication_role = replica`,
	} {
		if err := do(sql); err == nil || !strings.Contains(err.Error(), "permission denied") && !strings.Contains(err.Error(), "must be owner") {
			// A column that is not there is refused before the right is looked at; a view is not changed by anybody.
			if err != nil && (strings.Contains(err.Error(), "does not exist") || strings.Contains(err.Error(), "cannot update view")) && strings.Contains(sql, "wallet_") {
				continue
			}
			t.Errorf("%s: %v", sql, err)
		}
	}

	for _, sql := range []string{
		`SELECT p.id, p.wallet, i.amount, e.share, h.price * h.charged_minutes FROM owner_payout p
		   JOIN owner_payout_item i ON i.payout_id = p.id JOIN earning e USING (build_id) JOIN credit_hold h USING (build_id)`,
		`SELECT wallet, network, number, signature, usable FROM payout_wallet_now`,
		`INSERT INTO payout_look (slot) VALUES (1)`,
		`SELECT max(at) FROM payout_look`,
		`SELECT stopped FROM owner_payout_stop`,
		`INSERT INTO payout_known (signature) VALUES ('came in')`,
		`INSERT INTO alarm (kind, reference, text) VALUES ('payout_test', 'r', 't') ON CONFLICT (kind, reference) DO NOTHING`,
	} {
		if err := do(sql); err != nil {
			t.Errorf("%s: %v", sql, err)
		}
	}
	id, err := attempt(t.Context(), svc, p, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, sql := range []string{
		`UPDATE payout_attempt SET sent_at = now() WHERE id = $1`,
		`UPDATE payout_attempt SET missed_at = now() WHERE id = $1`,
		`UPDATE payout_attempt SET outcome = 'paid', ended_at = now(), why = '' WHERE id = $1`,
	} {
		if err := do(sql, id); err != nil {
			t.Errorf("%s: %v", sql, err)
		}
	}
	if p := l.one(t, owner); !p.Paid {
		t.Errorf("after its attempt was paid: %+v", p)
	}
	if err := do(`SELECT payout_return($1, 'your wallet cannot take it')`, other.ID); err != nil {
		t.Error(err)
	}
	if err := do(`SELECT payout_return($1, 'once more')`, p.ID); err == nil {
		t.Error("a paid payout came back")
	}
}

// asPayoutUser returns connections that have the rights of payout_user and no others.
func asPayoutUser(t *testing.T, pool *pgxpool.Pool) *pgxpool.Pool {
	t.Helper()
	cfg := pool.Config()
	cfg.AfterConnect = func(ctx context.Context, c *pgx.Conn) error {
		_, err := c.Exec(ctx, `SET SESSION AUTHORIZATION payout_user`)
		return err
	}
	svc, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(svc.Close)
	var user string
	if err := svc.QueryRow(t.Context(), `SELECT current_user`).Scan(&user); err != nil || user != "payout_user" {
		t.Fatal(fmt.Errorf("signed in as %q: %w", user, err))
	}
	return svc
}
