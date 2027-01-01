//go:build integration

package ledger

import (
	"strings"
	"testing"

	"github.com/google/uuid"
)

// finger is a fingerprint.
func finger() string { return build() + build() }

func (l *Ledger) paysMonth(t *testing.T, ws uuid.UUID, paid string) {
	t.Helper()
	if cost, err := l.PayVPNMonth(t.Context(), ws, paid, 60*Grid, "her", false); err != nil || cost != 60*Grid {
		t.Fatalf("a month costs %d, %v; want 60 GRID", cost, err)
	}
}

func TestAMonthOfTheVPNIsPaidOnce(t *testing.T) {
	l := fresh(t, wide)
	if price, err := l.VPNMonth(t.Context()); err != nil || price != 60*Grid {
		t.Fatalf("the price is %d, %v", price, err)
	}
	ws, other := l.funded(t, 250), l.funded(t, 250) // 125 GRID each
	paid := finger()
	for range 3 { // the answer was lost, and the app asks again
		l.paysMonth(t, ws, paid)
	}
	l.has(t, ws, 130, 0)
	_, err := l.PayVPNMonth(t.Context(), other, paid, 60*Grid, "him", false)
	refused(t, err, OtherContent, "")
	l.has(t, other, 250, 0)
	_, err = l.PayVPNMonth(t.Context(), other, finger(), 60*Grid-1, "him", false)
	refused(t, err, PriceChanged, "")
	l.has(t, other, 250, 0)

	l.paysMonth(t, ws, finger())
	_, err = l.PayVPNMonth(t.Context(), ws, finger(), 60*Grid, "her", false)
	if no := refused(t, err, InsufficientCredit, ""); no.Needed != 60*Grid || no.Available != 5*Grid {
		t.Errorf("the refusal says %+v", no)
	}
	l.has(t, ws, 10, 0)

	b, err := l.Balance(t.Context(), ws)
	if err != nil || len(b.Lines) != 3 || b.Lines[0].Kind != "vpn" || b.Lines[0].Amount != -60*Grid {
		t.Fatalf("the lines are %+v, %v", b.Lines, err)
	}
	checkSums(t, l.pool)
}

// Whoever shares their internet has one month for nothing in 30 days, whichever workspace asks and however often.
func TestWhoSharesHasOneMonthForNothing(t *testing.T) {
	l := fresh(t, wide)
	ws, second := l.funded(t, 250), l.funded(t, 250)
	free := func(who string, want bool) {
		t.Helper()
		if is, err := l.FreeVPNMonth(t.Context(), who); err != nil || is != want {
			t.Errorf("a month for nothing for %s: %v, %v", who, is, err)
		}
	}
	pays := func(ws uuid.UUID, paid string, most int64, who string, shares bool, want int64) {
		t.Helper()
		if cost, err := l.PayVPNMonth(t.Context(), ws, paid, most, who, shares); err != nil || cost != want {
			t.Errorf("it costs %d, %v; want %d", cost, err, want)
		}
	}
	free("her", true)
	_, err := l.PayVPNMonth(t.Context(), ws, finger(), 0, "her", false)
	refused(t, err, PriceChanged, "") // she does not share any more since she has seen the price

	months := make([]string, 20)
	for i := range months {
		months[i] = finger()
	}
	won := 0
	for _, err := range l.atOnce(t, 20, func(i int) error {
		_, err := l.PayVPNMonth(t.Context(), []uuid.UUID{ws, second}[i%2], months[i], 0, "her", true)
		return err
	}) {
		if err == nil {
			won++
			continue
		}
		refused(t, err, PriceChanged, "")
	}
	if won != 1 {
		t.Fatalf("%d months for nothing at once", won)
	}
	free("her", false)
	l.has(t, ws, 250, 0)
	l.has(t, second, 250, 0)
	pays(ws, finger(), 60*Grid, "her", true, 60*Grid) // one more costs what it costs
	l.has(t, ws, 130, 0)
	free("him", true)
	mine := finger()
	pays(ws, mine, 60*Grid, "him", true, 0) // he has seen the price, and has shared since
	pays(ws, mine, 0, "him", false, 0)      // the answer was lost, and he does not share any more
	l.has(t, ws, 130, 0)

	l.around(t, `UPDATE credit_entry SET created_at = created_at - interval '30 days'`)
	free("her", true)
	pays(ws, finger(), 0, "her", true, 0)
	checkSums(t, l.pool)
}

func TestTwentyTapsAtOnceAreOneMonth(t *testing.T) {
	l := fresh(t, wide)
	ws, paid := l.funded(t, 1000), finger()
	for _, err := range l.atOnce(t, 20, func(int) error {
		_, err := l.PayVPNMonth(t.Context(), ws, paid, 60*Grid, "her", false)
		return err
	}) {
		if err != nil {
			t.Error(err)
		}
	}
	l.has(t, ws, 880, 0)
}

func TestAPaidMonthIsUsedByOneCustomer(t *testing.T) {
	l := fresh(t, wide)
	open, hers := finger(), finger()
	refused(t, l.ClaimVPNMonth(t.Context(), open, hers), UnknownMonth, "") // nobody has paid it yet
	l.paysMonth(t, l.funded(t, 250), PaidWith(open))
	refused(t, l.ClaimVPNMonth(t.Context(), PaidWith(open), hers), UnknownMonth, "") // what stands in the books opens nothing

	won := 0
	claims := []string{hers, finger(), finger(), finger()}
	errs := l.atOnce(t, 40, func(i int) error { return l.ClaimVPNMonth(t.Context(), open, claims[i%4]) })
	var winner string
	for i, err := range errs {
		if err == nil {
			won++
			if winner != "" && winner != claims[i%4] {
				t.Fatal("two customers have used one month")
			}
			winner = claims[i%4]
			continue
		}
		refused(t, err, MonthUsed, "")
	}
	if won != 10 {
		t.Errorf("the winner heard yes %d times of 10", won)
	}
	if err := l.ClaimVPNMonth(t.Context(), open, winner); err != nil {
		t.Errorf("the same customer again: %v", err)
	}
}

func TestAFrozenBalancePaysNoMonth(t *testing.T) {
	l := fresh(t, wide)
	ws := l.funded(t, 250)
	if err := l.Freeze(t.Context(), ws, true, "op", "a question"); err != nil {
		t.Fatal(err)
	}
	_, err := l.PayVPNMonth(t.Context(), ws, finger(), 60*Grid, "her", false)
	refused(t, err, AccountFrozen, "")
	if n := l.count(t, `vpn_month`); n != 0 {
		t.Errorf("%d months are paid", n)
	}
}

// What is kept of a use says neither when it was nor whose, and nobody can undo it.
func TestTheDatabaseKeepsAPaidMonth(t *testing.T) {
	l := fresh(t, wide)
	open := finger()
	l.paysMonth(t, l.funded(t, 250), PaidWith(open))
	if err := l.ClaimVPNMonth(t.Context(), open, finger()); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{`DELETE FROM vpn_month`, `UPDATE vpn_month SET claim = NULL`, `TRUNCATE vpn_month`} {
		if _, err := l.pool.Exec(t.Context(), q); err == nil || !strings.Contains(err.Error(), "used once") {
			t.Errorf("%s: %v", q, err)
		}
	}
	if n := l.count(t, `information_schema.columns WHERE table_name = 'vpn_month'`); n != 2 {
		t.Errorf("a paid month has %d columns: does the new one say who it was?", n)
	}
}

// After a day no key of a customer says when he came, beside whose payment. Other keys stay as they are.
func TestTheCustomersOfTheVPNAreMixed(t *testing.T) {
	l := fresh(t, wide)
	for i := range 40 {
		label := "consumer:self-registered"
		if i%4 == 0 {
			label = "a laptop"
		}
		if _, err := l.pool.Exec(t.Context(), `INSERT INTO api_key (id, workspace_id, label, key_hash, last_four, tier) VALUES (gen_random_uuid(), gen_random_uuid(), $1, $2, '1234', 'free')`, label, finger()); err != nil {
			t.Fatal(err)
		}
	}
	const all = `SELECT string_agg(k::text, ' ' ORDER BY id) FROM api_key k`
	var before, after string
	if err := l.pool.QueryRow(t.Context(), all).Scan(&before); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := l.mixVPNCustomers(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if err := l.pool.QueryRow(t.Context(), all).Scan(&after); err != nil || after != before {
		t.Errorf("the keys are not the same: %v", err)
	}
	var numbers, others int
	var inOrder bool
	if err := l.pool.QueryRow(t.Context(), `
		SELECT count(DISTINCT number) FILTER (WHERE theirs), count(DISTINCT number) FILTER (WHERE NOT theirs), bool_and(before < key_hash) FILTER (WHERE theirs)
		FROM (SELECT xmin::text AS number, label LIKE 'consumer:%' AS theirs, key_hash, lag(key_hash, 1, '') OVER (PARTITION BY label ORDER BY ctid) AS before FROM api_key) k`).Scan(&numbers, &others, &inOrder); err != nil {
		t.Fatal(err)
	}
	if numbers != 1 || others != 10 || !inOrder {
		t.Errorf("the customers have %d numbers, the other keys %d; in the order of the fingerprints: %v", numbers, others, inOrder)
	}
}
