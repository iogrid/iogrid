//go:build integration

package ledger

import (
	"context"
	"errors"
	"math/rand/v2"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// charged orders a build of an owner's Mac for somebody else, runs it and charges it.
func (l *Ledger) charged(t *testing.T, ws, mac, owner uuid.UUID, d time.Duration) string {
	t.Helper()
	b := l.reserved(t, ws, 60)
	l.closed(t, b, ws, ranFor(d, mac, owner, uuid.New()))
	return b
}

func (l *Ledger) closed(t *testing.T, b string, ws uuid.UUID, run *Run) {
	t.Helper()
	if _, err := l.Close(t.Context(), b, ws, run); err != nil {
		t.Fatal(err)
	}
}

func ranFor(d time.Duration, mac, owner, orderedBy uuid.UUID) *Run {
	run := ran(d, mac)
	run.OwnerID, run.OrderedBy = &owner, &orderedBy
	return run
}

// payOut writes a payout of these builds, as billing-svc does, and returns its id.
func (l *Ledger) payOut(ctx context.Context, owner uuid.UUID, builds ...string) (id uuid.UUID, err error) {
	err = pgx.BeginFunc(ctx, l.pool, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `
			INSERT INTO owner_payout (owner_user_id, day, wallet, amount, network)
			SELECT $1, '2000-01-01'::date + (SELECT count(*)::int FROM owner_payout), 'a wallet', sum(amount), 'devnet'
			  FROM earning WHERE build_id = ANY($2) RETURNING id`, owner, builds).Scan(&id); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `
			INSERT INTO owner_payout_item (payout_id, build_id, part, amount)
			SELECT $1, build_id, part, amount FROM earning WHERE build_id = ANY($2) ORDER BY build_id, part`, id, builds)
		return err
	})
	return id, err
}

// payOutParts is payOut for some parts of one build.
func (l *Ledger) payOutParts(ctx context.Context, owner uuid.UUID, build string, parts ...int) (id uuid.UUID, err error) {
	err = pgx.BeginFunc(ctx, l.pool, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `
			INSERT INTO owner_payout (owner_user_id, day, wallet, amount, network)
			SELECT $1, '2000-01-01'::date + (SELECT count(*)::int FROM owner_payout), 'a wallet', sum(amount), 'devnet'
			  FROM earning WHERE build_id = $2 AND part = ANY($3) RETURNING id`, owner, build, parts).Scan(&id); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `
			INSERT INTO owner_payout_item (payout_id, build_id, part, amount)
			SELECT $1, build_id, part, amount FROM earning WHERE build_id = $2 AND part = ANY($3) ORDER BY part`, id, build, parts)
		return err
	})
	return id, err
}

func (l *Ledger) approved(t *testing.T, owner uuid.UUID, builds ...string) uuid.UUID {
	t.Helper()
	id, err := l.payOut(t.Context(), owner, builds...)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func (l *Ledger) exec(t *testing.T, sql string, args ...any) {
	t.Helper()
	if _, err := l.pool.Exec(t.Context(), sql, args...); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
}

func (l *Ledger) earned(t *testing.T, owner uuid.UUID) Earnings {
	t.Helper()
	e, err := l.EarningsOf(t.Context(), owner)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

// shows checks the sums of an owner: each state that is not named must be empty.
func (l *Ledger) shows(t *testing.T, owner uuid.UUID, earned Sum, states map[string]Sum) {
	t.Helper()
	e := l.earned(t, owner)
	if e.Earned != earned {
		t.Errorf("earned %+v, want %+v", e.Earned, earned)
	}
	if len(e.States) != len(states) {
		t.Errorf("the states are %+v, want %+v", e.States, states)
	}
	for state, want := range states {
		if e.States[state] != want {
			t.Errorf("%s: %+v, want %+v", state, e.States[state], want)
		}
	}
}

// 85 percent of 0.5 GRID for each started minute, once for each charged build, and only for
// builds that somebody else ordered.
func TestWhatAnOwnerEarns(t *testing.T) {
	l := fresh(t, wide)
	ws, owner, mac, mac2 := l.funded(t, 1000), uuid.New(), uuid.New(), uuid.New()

	first := l.charged(t, ws, mac, owner, 5*time.Minute+time.Second) // 6 minutes: 3 GRID
	l.charged(t, ws, mac2, owner, 10*time.Minute)                    // 5 GRID
	l.charged(t, ws, uuid.New(), uuid.New(), time.Hour)              // the Mac of somebody else

	own := l.reserved(t, ws, 60)
	l.closed(t, own, ws, ranFor(time.Hour, mac, owner, owner))
	free := l.reserved(t, ws, 60)
	l.closed(t, free, ws, nil)

	want := Sum{Builds: 2, Amount: 2_550_000_000 + 4_250_000_000}
	l.shows(t, owner, want, map[string]Sum{Payable: want, OwnBuild: {Builds: 1}})
	if n := l.count(t, `earning WHERE build_id = $1`, free); n != 0 {
		t.Errorf("a build without a charge has %d earnings", n)
	}
	if e, err := l.EarningsOfMac(t.Context(), mac); err != nil || e.Earned != (Sum{Builds: 1, Amount: 2_550_000_000}) {
		t.Errorf("the first Mac: %+v, %v", e.Earned, err)
	}

	// The same close again, from many callers at once, earns nothing more.
	orderedBy := uuid.UUID{}
	if err := l.pool.QueryRow(t.Context(), `SELECT ordered_by FROM earning WHERE build_id = $1`, first).Scan(&orderedBy); err != nil {
		t.Fatal(err)
	}
	for _, err := range l.atOnce(t, 10, func(int) error {
		_, err := l.Close(context.Background(), first, ws, ranFor(5*time.Minute+time.Second, mac, owner, orderedBy))
		return err
	}) {
		refused(t, err, "", "")
	}
	l.shows(t, owner, want, map[string]Sum{Payable: want, OwnBuild: {Builds: 1}})

	// The builds of the owner, page by page, and nothing of anybody else.
	var got []Earning
	for before := ""; ; before = got[len(got)-1].BuildID {
		page, err := l.EarningBuilds(t.Context(), owner, Which{Before: before, Limit: 2})
		if err != nil {
			t.Fatal(err)
		}
		if got = append(got, page...); len(page) < 2 {
			break
		}
	}
	if len(got) != 3 || got[0].BuildID != own || got[0].State != OwnBuild || got[0].Amount != 0 || got[0].Minutes != 60 ||
		got[2].BuildID != first || got[2].Minutes != 6 || got[2].Amount != 2_550_000_000 || got[2].ProviderID != mac {
		t.Errorf("the builds: %+v", got)
	}
	if page, err := l.EarningBuilds(t.Context(), owner, Which{State: Payable, Limit: 10}); err != nil || len(page) != 2 {
		t.Errorf("the payable builds: %+v, %v", page, err)
	}
	if page, err := l.EarningBuilds(t.Context(), uuid.New(), Which{Before: first, Limit: 10}); err != nil || len(page) != 0 {
		t.Errorf("the builds of somebody else: %+v, %v", page, err)
	}
}

// Without an owner nothing is lost and nothing is paid: a later call can name him, once.
// What does not divide stays with us: the shares never add up to more than was charged.
func TestTheShareIsRoundedDown(t *testing.T) {
	l := fresh(t, wide)
	ws, owner := l.funded(t, 100), uuid.New()
	l.exec(t, `UPDATE price SET amount = 333_333_333`)
	l.charged(t, ws, uuid.New(), owner, time.Minute)
	want := Sum{Builds: 1, Amount: 283_333_333} // of 283,333,333.05
	l.shows(t, owner, want, map[string]Sum{Payable: want})
}

func TestAnOwnerWhoIsNotKnownYet(t *testing.T) {
	l := fresh(t, wide)
	ws, owner, orderedBy, mac := l.funded(t, 1000), uuid.New(), uuid.New(), uuid.New()
	b := l.reserved(t, ws, 60)
	l.closed(t, b, ws, ran(10*time.Minute, mac))
	alarms := func(kind, reference string) int {
		return l.count(t, `alarm WHERE closed_at IS NULL AND kind = $1 AND reference = $2`, kind, reference)
	}
	if _, err := l.payOut(t.Context(), owner, b); err == nil || alarms("earning_without_owner", mac.String()) != 1 {
		t.Errorf("a build without an owner was paid out, or there is no alarm for its Mac")
	}

	half := ran(10*time.Minute, mac)
	half.OwnerID = &owner
	l.closed(t, b, ws, half)
	l.shows(t, owner, Sum{}, map[string]Sum{Unknown: {Builds: 1, Amount: 4_250_000_000}})

	l.closed(t, b, ws, ranFor(10*time.Minute, mac, owner, orderedBy))
	want := Sum{Builds: 1, Amount: 4_250_000_000}
	l.shows(t, owner, want, map[string]Sum{Payable: want})

	// Now both stay as they are.
	for _, run := range []*Run{ranFor(10*time.Minute, mac, uuid.New(), orderedBy), ranFor(10*time.Minute, mac, owner, uuid.New())} {
		_, err := l.Close(t.Context(), b, ws, run)
		refused(t, err, OtherContent, "")
	}
	if alarms("close_with_other_owner", b) != 1 {
		t.Error("another owner raised no alarm")
	}
	l.closed(t, b, ws, ran(10*time.Minute, mac)) // without names, as an older caller does it
	l.shows(t, owner, want, map[string]Sum{Payable: want})
}

func TestWhenAnEarningIsPayable(t *testing.T) {
	limits := wide
	limits.EarningAge = time.Hour
	l := fresh(t, limits)
	ws, owner, mac := l.funded(t, 1000), uuid.New(), uuid.New()
	b := l.charged(t, ws, mac, owner, 10*time.Minute)
	want := Sum{Builds: 1, Amount: 4_250_000_000}

	l.shows(t, owner, want, map[string]Sum{Waiting: want})
	next := l.earned(t, owner).NextPayable
	if next == nil || time.Until(*next) < 59*time.Minute || time.Until(*next) > time.Hour+time.Minute {
		t.Errorf("payable at %v", next)
	}
	if _, err := l.payOut(t.Context(), owner, b); err == nil {
		t.Error("a build was paid out while it waits")
	}

	l.limits.EarningAge = 0
	b = l.charged(t, ws, mac, owner, 10*time.Minute)
	both := Sum{Builds: 2, Amount: 2 * want.Amount}
	l.shows(t, owner, both, map[string]Sum{Waiting: want, Payable: want})

	if err := l.Freeze(t.Context(), ws, true, who, "stolen card"); err != nil {
		t.Fatal(err)
	}
	l.shows(t, owner, both, map[string]Sum{Held: both})
	if _, err := l.payOut(t.Context(), owner, b); err == nil {
		t.Error("a build of a frozen customer was paid out")
	}
	if err := l.Freeze(t.Context(), ws, false, who, "a mistake"); err != nil {
		t.Fatal(err)
	}
	l.approved(t, owner, b)
	l.shows(t, owner, both, map[string]Sum{Waiting: want, InPayout: want})
}

func TestStopAnOwner(t *testing.T) {
	l := fresh(t, wide)
	ws, owner := l.funded(t, 1000), uuid.New()
	b := l.charged(t, ws, uuid.New(), owner, 10*time.Minute)
	for range 2 { // the same twice is one row
		if err := l.StopPayouts(t.Context(), owner, true, who, "his Mac lies"); err != nil {
			t.Fatal(err)
		}
	}
	if err := l.StopPayouts(t.Context(), uuid.New(), false, who, "never stopped"); err != nil {
		t.Fatal(err)
	}
	if n := l.count(t, `owner_payout_stop`); n != 1 || !l.earned(t, owner).Stopped {
		t.Errorf("%d rows, stopped: %v", n, l.earned(t, owner).Stopped)
	}
	if _, err := l.payOut(t.Context(), owner, b); err == nil {
		t.Error("a stopped owner was paid")
	}
	if err := l.StopPayouts(t.Context(), owner, false, who, "it was another one"); err != nil {
		t.Fatal(err)
	}
	l.approved(t, owner, b)
}

func TestARefundTakesTheEarningBack(t *testing.T) {
	l := fresh(t, wide)
	ws, owner, mac := l.funded(t, 1000), uuid.New(), uuid.New()
	one := Sum{Builds: 1, Amount: 4_250_000_000}
	refund := func(b string) error {
		_, err := l.Refund(t.Context(), b, who, "our fault")
		return err
	}

	b := l.charged(t, ws, mac, owner, 10*time.Minute)
	refused(t, refund(b), "", "")
	refused(t, refund(b), "", "") // again
	l.shows(t, owner, Sum{}, map[string]Sum{Refunded: one})
	if _, err := l.payOut(t.Context(), owner, b); err == nil {
		t.Error("a refunded build was paid out")
	}

	// In a payout it is too late, and nothing moves. A payout that came back opens it again.
	b2 := l.charged(t, ws, mac, owner, 10*time.Minute)
	id := l.approved(t, owner, b2)
	refused(t, refund(b2), AlreadyPaidOut, "")
	if l.count(t, `credit_entry WHERE kind = 'refund' AND reference = $1`, b2) != 0 {
		t.Error("the customer got his credit back although the owner is being paid")
	}
	l.exec(t, `UPDATE owner_payout SET returned_at = now(), return_reason = 'no such wallet' WHERE id = $1`, id)
	refused(t, refund(b2), "", "")

	b3 := l.charged(t, ws, mac, owner, 10*time.Minute)
	id = l.approved(t, owner, b3)
	l.exec(t, `UPDATE owner_payout SET paid_at = now(), signature = 'a transfer' WHERE id = $1`, id)
	refused(t, refund(b3), AlreadyPaidOut, "")
	l.shows(t, owner, one, map[string]Sum{Refunded: {Builds: 2, Amount: 2 * one.Amount}, Paid: one})

	// A build that was refunded before there were earnings gets none by a late close.
	b4 := l.reserved(t, ws, 60)
	l.closed(t, b4, ws, ranFor(10*time.Minute, mac, owner, uuid.New()))
	refused(t, refund(b4), "", "")
	l.exec(t, `ALTER TABLE earning DISABLE TRIGGER earning_guard`)
	l.exec(t, `DELETE FROM earning WHERE build_id = $1`, b4)
	l.exec(t, `ALTER TABLE earning ENABLE TRIGGER earning_guard`)
	l.closed(t, b4, ws, ranFor(10*time.Minute, mac, owner, uuid.New()))
	if l.count(t, `earning WHERE build_id = $1`, b4) != 0 {
		t.Error("a refunded build earned something")
	}
}

// The version of billing-svc before the earnings goes on refunding while the new one is
// rolled out. It writes the entry and nothing else, so the database takes the earning back.
func TestARefundByTheVersionBefore(t *testing.T) {
	l := fresh(t, wide)
	ws, owner, mac := l.funded(t, 1000), uuid.New(), uuid.New()
	one := Sum{Builds: 1, Amount: 4_250_000_000}
	refund := func(b string) error {
		return l.locked(t.Context(), ws, func(tx pgx.Tx, _ account) (*Refusal, error) {
			h, err := find(t.Context(), tx, b)
			if err != nil {
				return nil, err
			}
			return nil, post(t.Context(), tx, entry{ws, "refund", b, h.Charged(), 0, who, "the version before"})
		})
	}

	b := l.charged(t, ws, mac, owner, 10*time.Minute)
	if err := refund(b); err != nil {
		t.Fatal(err)
	}
	l.has(t, ws, 1000, 0)
	l.shows(t, owner, Sum{}, map[string]Sum{Refunded: one})
	if _, err := l.payOut(t.Context(), owner, b); err == nil {
		t.Error("a refunded build was paid out")
	}

	// In a payout the build keeps its earning, and the customer his charge.
	b2 := l.charged(t, ws, mac, owner, 10*time.Minute)
	l.approved(t, owner, b2)
	if err := refund(b2); err == nil || !strings.Contains(err.Error(), "not what its owner gives up") {
		t.Errorf("the refund of a build that is in a payout: %v", err)
	}
	l.has(t, ws, 990, 0)
	if l.count(t, `credit_entry WHERE kind = 'refund' AND reference = $1`, b2) != 0 {
		t.Error("the customer got his credit back although the owner is being paid")
	}
}

// What was granted is with the customers, held for builds, with the owners or with us, to the
// last unit, whatever a minute costs.
func TestNothingIsLostInTheSharing(t *testing.T) {
	l := fresh(t, wide)
	r := rand.New(rand.NewPCG(7, 7))
	for range 60 {
		l.exec(t, `UPDATE price SET amount = $1`, 1+r.Int64N(1_999_999_999))
		ws, owner := uuid.New(), uuid.New()
		if err := l.Grant(t.Context(), uuid.New(), ws, 400*Grid+r.Int64N(1000), who, "a test"); err != nil {
			t.Fatal(err)
		}
		orderer := uuid.New()
		if r.IntN(6) == 0 {
			orderer = owner
		}
		b := l.reserved(t, ws, 1+r.IntN(90))
		l.closed(t, b, ws, ranFor(time.Duration(r.IntN(100*60))*time.Second, uuid.New(), owner, orderer))
		if r.IntN(5) == 0 {
			refused(t, func() error { _, err := l.Refund(t.Context(), b, who, "a test"); return err }(), "", "")
		}
		l.reserved(t, ws, 1+r.IntN(20)) // still held
	}
	var granted, available, held, charged, owners, ours int64
	if err := l.pool.QueryRow(t.Context(), `
		SELECT (SELECT sum(available) FROM credit_entry WHERE kind = 'grant')::bigint,
		       (SELECT sum(available) FROM credit_account)::bigint, (SELECT sum(reserved) FROM credit_account)::bigint,
		       (SELECT sum(price * charged_minutes) FROM credit_hold h WHERE closed_at IS NOT NULL
		           AND NOT EXISTS (SELECT 1 FROM credit_entry WHERE kind = 'refund' AND reference = h.build_id))::bigint,
		       sum(amount) FILTER (WHERE state <> 'refunded')::bigint,
		       sum(charged - amount) FILTER (WHERE state <> 'refunded')::bigint
		  FROM earning_now`).Scan(&granted, &available, &held, &charged, &owners, &ours); err != nil {
		t.Fatal(err)
	}
	if owners == 0 || ours == 0 || granted != available+held+owners+ours || charged != owners+ours {
		t.Errorf("granted %d, with the customers %d, held %d, charged %d, the owners' %d, ours %d", granted, available, held, charged, owners, ours)
	}
}

// A refund and a payout of the same build at the same time: one of them wins, never both.
func TestARefundAgainstAPayout(t *testing.T) {
	l := fresh(t, wide)
	ws, mac := l.funded(t, 10_000), uuid.New()
	const n = 40
	builds, owners := make([]string, n), make([]uuid.UUID, n)
	for i := range n {
		owners[i] = uuid.New()
		builds[i] = l.charged(t, ws, mac, owners[i], 10*time.Minute)
	}
	errs := l.atOnce(t, 2*n, func(i int) error {
		if i < n {
			_, err := l.Refund(context.Background(), builds[i], who, "our fault")
			return err
		}
		_, err := l.payOut(context.Background(), owners[i-n], builds[i-n])
		return err
	})
	for i := range n {
		refunded, paidOut := errs[i] == nil, errs[n+i] == nil
		if refunded == paidOut && !collided(errs[n+i]) {
			t.Errorf("refund: %v, payout: %v", errs[i], errs[n+i])
		}
		if !refunded {
			refused(t, errs[i], AlreadyPaidOut, "")
		}
	}
}

// collided: this owner has a payout that is still open.
func collided(err error) bool {
	var pg interface{ SQLState() string }
	return errors.As(err, &pg) && pg.SQLState() == "23505"
}

func TestTheListOfPayouts(t *testing.T) {
	l := fresh(t, wide)
	ws, owner, mac := l.funded(t, 1000), uuid.New(), uuid.New()
	b1, b2 := l.charged(t, ws, mac, owner, time.Minute), l.charged(t, ws, mac, owner, time.Minute)
	first := l.approved(t, owner, b1, b2)
	l.exec(t, `UPDATE owner_payout SET returned_at = now(), return_reason = 'the wallet has no account for the token' WHERE id = $1`, first)
	second := l.approved(t, owner, b1, b2)
	l.exec(t, `UPDATE owner_payout SET paid_at = now(), signature = 'a transfer' WHERE id = $1`, second)

	got, err := l.PayoutsOf(t.Context(), owner)
	if err != nil || len(got) != 2 {
		t.Fatalf("%+v, %v", got, err)
	}
	if p := got[0]; p.ID != second || p.Builds != 2 || p.Amount != 850_000_000 || p.PaidAt == nil || p.Signature == nil || p.ReturnedAt != nil {
		t.Errorf("the paid one: %+v", p)
	}
	if p := got[1]; p.ID != first || p.Builds != 2 || p.PaidAt != nil || p.ReturnedAt == nil || p.ReturnReason == "" {
		t.Errorf("the returned one: %+v", p)
	}
	builds, err := l.EarningBuilds(t.Context(), owner, Which{Payout: &second, Limit: 10})
	if err != nil || len(builds) != 2 || builds[0].State != Paid || builds[0].Signature == nil {
		t.Errorf("its builds: %+v, %v", builds, err)
	}
	if got, err := l.PayoutsOf(t.Context(), uuid.New()); err != nil || len(got) != 0 {
		t.Errorf("the payouts of somebody else: %+v, %v", got, err)
	}
}

func TestTheDatabaseGuardsTheEarnings(t *testing.T) {
	l := fresh(t, wide)
	ws, owner, mac := l.funded(t, 1000), uuid.New(), uuid.New()
	inPayout, free := l.charged(t, ws, mac, owner, 10*time.Minute), l.charged(t, ws, mac, owner, 20*time.Minute)
	foreign := l.charged(t, ws, mac, uuid.New(), 10*time.Minute)
	id := l.approved(t, owner, inPayout)
	noCharge := l.reserved(t, ws, 60)

	// A payout and its builds, written as one: it must fail at the latest at its end.
	payout := func(owner uuid.UUID, build string, amount, item int64) string {
		return `WITH p AS (INSERT INTO owner_payout (owner_user_id, day, wallet, amount, network)
		                   VALUES ('` + owner.String() + `', '1999-01-01', 'w', ` + strconv.FormatInt(amount, 10) + `, 'devnet') RETURNING id)
		        INSERT INTO owner_payout_item (payout_id, build_id, amount) SELECT id, '` + build + `', ` + strconv.FormatInt(item, 10) + ` FROM p`
	}
	set := func(sql string) string { return `UPDATE earning SET ` + sql + ` WHERE build_id = '` + free + `'` }

	// An owner has one payout at a time. Without this rule each of the others still holds.
	if _, err := l.pool.Exec(t.Context(), payout(owner, free, 8_500_000_000, 8_500_000_000)); err == nil || !strings.Contains(err.Error(), "payout_one_open") {
		t.Errorf("a second open payout of an owner: %v", err)
	}
	l.exec(t, `DROP INDEX payout_one_open`)
	for _, sql := range []string{
		`INSERT INTO earning (build_id, workspace_id, provider_id, charged, share, network, closed_at, payable_from)
		   SELECT build_id, workspace_id, gen_random_uuid(), price, 85, 'devnet', now(), now() FROM credit_hold WHERE build_id = '` + noCharge + `'`,
		set(`charged = charged * 2`), set(`share = 100`), set(`amount = amount + 1`), set(`payable_from = payable_from + interval '1 hour'`), set(`network = 'mainnet-beta'`),
		set(`owner_user_id = gen_random_uuid()`), set(`owner_user_id = NULL`), set(`ordered_by = gen_random_uuid()`), set(`provider_id = gen_random_uuid()`),
		`UPDATE earning SET reversed_at = now() WHERE build_id = '` + inPayout + `'`,
		`DELETE FROM earning`, `TRUNCATE earning CASCADE`,

		// The build of another owner, one that is in a payout, a part of one, more than the builds.
		payout(owner, foreign, 4_250_000_000, 4_250_000_000),
		payout(owner, inPayout, 4_250_000_000, 4_250_000_000),
		payout(owner, free, 1, 1),
		payout(owner, free, 8_500_000_000, 1),
		payout(owner, free, 8_500_000_001, 8_500_000_000),
		// No build at all, and one that is added later.
		`INSERT INTO owner_payout (owner_user_id, wallet, amount, network) VALUES (gen_random_uuid(), 'w', 1, 'devnet')`,
		`INSERT INTO owner_payout_item (payout_id, build_id, amount) VALUES ('` + id.String() + `', '` + free + `', 8500000000)`,

		`UPDATE owner_payout SET amount = amount + 1`, `UPDATE owner_payout SET wallet = 'mine'`, `UPDATE owner_payout SET owner_user_id = gen_random_uuid()`,
		`UPDATE owner_payout SET paid_at = now()`, `UPDATE owner_payout SET signature = 's'`, `UPDATE owner_payout SET returned_at = now()`,
		`UPDATE owner_payout SET paid_at = now(), signature = 's', returned_at = now(), return_reason = 'r'`,
		`UPDATE owner_payout_item SET held = false`, `UPDATE owner_payout_item SET amount = 1`,
		`DELETE FROM owner_payout_item`, `DELETE FROM owner_payout`, `TRUNCATE owner_payout CASCADE`, `TRUNCATE owner_payout_item`,
	} {
		if _, err := l.pool.Exec(t.Context(), sql); err == nil {
			t.Errorf("the database took %s", sql)
		}
	}
	if _, err := l.pool.Exec(t.Context(), payout(owner, free, 8_500_000_000, 8_500_000_000)); err != nil {
		t.Errorf("the database did not take a payout as it should be: %v", err)
	}

	// Once it has ended it stays so.
	l.exec(t, `UPDATE owner_payout SET paid_at = now(), signature = 's' WHERE id = $1`, id)
	for _, sql := range []string{
		`UPDATE owner_payout SET signature = 'other'`, `UPDATE owner_payout SET paid_at = NULL, signature = NULL`,
		`UPDATE owner_payout SET paid_at = NULL, signature = NULL, returned_at = now(), return_reason = 'r'`,
	} {
		if _, err := l.pool.Exec(t.Context(), sql+` WHERE id = $1`, id); err == nil {
			t.Errorf("the database took %s", sql)
		}
	}

	// Without the check of each build a build still cannot be in two payouts.
	l.exec(t, `ALTER TABLE owner_payout_item DISABLE TRIGGER payout_item_guard`)
	if _, err := l.pool.Exec(t.Context(), strings.Replace(payout(owner, inPayout, 4_250_000_000, 4_250_000_000), "1999", "1998", 1)); err == nil {
		t.Error("the database took a build into two payouts")
	}
	l.exec(t, `ALTER TABLE owner_payout_item ENABLE TRIGGER payout_item_guard`)
}

// What the guards would never let through is found by the daily look at the books.
func TestTheBooks(t *testing.T) {
	l := fresh(t, wide)
	ws, owner, mac := l.funded(t, 1000), uuid.New(), uuid.New()
	lost, changed, good := l.charged(t, ws, mac, owner, time.Minute), l.charged(t, ws, mac, owner, time.Minute), l.charged(t, ws, mac, owner, time.Minute)
	id := l.approved(t, owner, good)

	found := func() (n int) {
		t.Helper()
		if err := l.checkBooks(t.Context()); err != nil {
			t.Fatal(err)
		}
		return l.count(t, `alarm WHERE kind = 'books_do_not_balance'`)
	}
	if n := found(); n != 0 {
		t.Fatalf("%d alarms for good books", n)
	}
	guards := func(on string) {
		for _, name := range []string{"earning", "owner_payout", "owner_payout_item"} {
			l.exec(t, `ALTER TABLE `+name+` `+on+` TRIGGER USER`)
		}
	}
	guards("DISABLE")
	l.exec(t, `DELETE FROM earning WHERE build_id = $1`, lost)
	l.exec(t, `UPDATE earning SET charged = charged * 2 WHERE build_id = $1`, changed)
	l.exec(t, `UPDATE owner_payout SET amount = amount + 1 WHERE id = $1`, id)
	l.extend(t, l.phone(t, ws), ws, 1, 20, 20)
	l.exec(t, `UPDATE credit_account SET available = available + 1 WHERE workspace_id = $1`, ws)
	for range 2 {
		if n := found(); n != 4 {
			t.Errorf("%d alarms, want 4", n)
		}
	}
	// Put right again, for the look that ends every test.
	l.exec(t, `UPDATE earning SET charged = charged / 2 WHERE build_id = $1`, changed)
	l.exec(t, `UPDATE owner_payout SET amount = amount - 1 WHERE id = $1`, id)
	l.exec(t, `UPDATE credit_account SET available = available - 1 WHERE workspace_id = $1`, ws)
	guards("ENABLE")
	l.closed(t, lost, ws, ranFor(time.Minute, mac, owner, uuid.New()))
	l.exec(t, `DELETE FROM alarm`)
	if n := found(); n != 0 {
		t.Errorf("%d alarms after the books were put right", n)
	}
}
