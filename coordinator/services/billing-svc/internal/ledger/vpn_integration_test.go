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
	if cost, err := l.PayVPNMonth(t.Context(), ws, paid, 60*Grid, "her"); err != nil || cost != 60*Grid {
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
	_, err := l.PayVPNMonth(t.Context(), other, paid, 60*Grid, "him")
	refused(t, err, OtherContent, "")
	l.has(t, other, 250, 0)
	_, err = l.PayVPNMonth(t.Context(), other, finger(), 60*Grid-1, "him")
	refused(t, err, PriceChanged, "")
	l.has(t, other, 250, 0)

	l.paysMonth(t, ws, finger())
	_, err = l.PayVPNMonth(t.Context(), ws, finger(), 60*Grid, "her")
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

func TestTwentyTapsAtOnceAreOneMonth(t *testing.T) {
	l := fresh(t, wide)
	ws, paid := l.funded(t, 1000), finger()
	for _, err := range l.atOnce(t, 20, func(int) error {
		_, err := l.PayVPNMonth(t.Context(), ws, paid, 60*Grid, "her")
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
	paid, hers := finger(), finger()
	refused(t, l.ClaimVPNMonth(t.Context(), paid, hers), UnknownMonth, "") // nobody has paid it yet
	l.paysMonth(t, l.funded(t, 250), paid)

	won := 0
	claims := []string{hers, finger(), finger(), finger()}
	errs := l.atOnce(t, 40, func(i int) error { return l.ClaimVPNMonth(t.Context(), paid, claims[i%4]) })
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
	if err := l.ClaimVPNMonth(t.Context(), paid, winner); err != nil {
		t.Errorf("the same customer again: %v", err)
	}
}

func TestAFrozenBalancePaysNoMonth(t *testing.T) {
	l := fresh(t, wide)
	ws := l.funded(t, 250)
	if err := l.Freeze(t.Context(), ws, true, "op", "a question"); err != nil {
		t.Fatal(err)
	}
	_, err := l.PayVPNMonth(t.Context(), ws, finger(), 60*Grid, "her")
	refused(t, err, AccountFrozen, "")
	if n := l.count(t, `vpn_month`); n != 0 {
		t.Errorf("%d months are paid", n)
	}
}

// What is kept of a use says neither when it was nor whose, and nobody can undo it.
func TestTheDatabaseKeepsAPaidMonth(t *testing.T) {
	l := fresh(t, wide)
	paid := finger()
	l.paysMonth(t, l.funded(t, 250), paid)
	if err := l.ClaimVPNMonth(t.Context(), paid, finger()); err != nil {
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
