//go:build integration

package store

import (
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
)

func aFingerprint() string { return strings.ReplaceAll(uuid.NewString()+uuid.NewString(), "-", "") }

func TestMonths_EachCountsOnceAndFollowsTheLast(t *testing.T) {
	p, customer := newBusyPostgres(t), uuid.New()
	if until, err := p.PaidUntil(t.Context(), customer); err != nil || !until.IsZero() {
		t.Fatalf("before the first month: %v, %v", until, err)
	}
	today := time.Now().UTC().Truncate(24 * time.Hour)
	first := aFingerprint()
	for range 3 {
		if err := p.AddMonth(t.Context(), customer, first, "", ""); err != nil {
			t.Fatal(err)
		}
		if until, err := p.PaidUntil(t.Context(), customer); err != nil || until.Before(today.AddDate(0, 0, 31)) || until.After(today.AddDate(0, 0, 32)) {
			t.Fatalf("the first month ends on %v, %v", until, err)
		}
	}
	start, err := p.PaidUntil(t.Context(), customer)
	if err != nil {
		t.Fatal(err)
	}
	// Eight months at once, each sent twice: all eight count, one after the other.
	var wg sync.WaitGroup
	for range 8 {
		used := aFingerprint()
		for range 2 {
			wg.Go(func() {
				if err := p.AddMonth(t.Context(), customer, used, "", ""); err != nil {
					t.Error(err)
				}
			})
		}
	}
	wg.Wait()
	if until, err := p.PaidUntil(t.Context(), customer); err != nil || !until.Equal(start.AddDate(0, 0, 8*MonthDays)) {
		t.Errorf("nine months end on %v, %v; the first one ended on %v", until, err, start)
	}
	if until, err := p.PaidUntil(t.Context(), uuid.New()); err != nil || !until.IsZero() {
		t.Errorf("somebody else has paid until %v, %v", until, err)
	}
}

func TestMonths_AMonthThatHasEndedIsFollowedFromToday(t *testing.T) {
	p, customer := newBusyPostgres(t), uuid.New()
	if _, err := p.pool.Exec(t.Context(), `INSERT INTO vpn_months (used, customer_id, ends_on) VALUES ($1, $2, '2026-01-31')`, aFingerprint(), customer); err != nil {
		t.Fatal(err)
	}
	if err := p.AddMonth(t.Context(), customer, aFingerprint(), "", ""); err != nil {
		t.Fatal(err)
	}
	if until, err := p.PaidUntil(t.Context(), customer); err != nil || time.Until(until) < 30*24*time.Hour {
		t.Errorf("a new month ends on %v, %v", until, err)
	}
}

// What the computer has measured counts, and what the phone says only where nobody has measured.
func TestTheFreeShareIsWhatWasMeasured(t *testing.T) {
	tr, p, machine, connect := traffic(t)
	customer := uuid.New()
	measured, told := connect(customer), connect(customer)
	for id, bytes := range map[uuid.UUID]uint64{measured: 7, told: 100} {
		if err := p.UpdateSessionMetrics(t.Context(), id, bytes, bytes, 0, 0); err != nil {
			t.Fatal(err)
		}
	}
	add(t, tr, machine, uuid.New(), 1, Measured{SessionID: measured, BytesIn: 1000, BytesOut: 2000})
	add(t, tr, machine, uuid.New(), 1, Measured{SessionID: measured, BytesIn: 10, BytesOut: 20})
	if used, err := p.SumCustomerBytesThisMonth(t.Context(), customer); err != nil || used != 3230 {
		t.Errorf("used %d, %v; want 3230", used, err)
	}
	if _, err := p.pool.Exec(t.Context(), `INSERT INTO vpn_traffic (session_id, provider_id, run, bytes_in, bytes_out) VALUES ($1, $2, gen_random_uuid(), $3, $3)`,
		measured, machine, int64(1)<<61); err != nil {
		t.Fatal(err)
	}
	if used, err := p.SumCustomerBytesThisMonth(t.Context(), customer); err != nil || used != 9000000000000000 {
		t.Errorf("a wrong number of a computer: used %d, %v", used, err)
	}
}

// One rewrite leaves the months as they are, with one transaction number and an order that says nothing.
func TestMonths_AfterADayNoRowSaysWhenItCame(t *testing.T) {
	p := newBusyPostgres(t)
	const all = `SELECT COALESCE(string_agg(m::text, ' ' ORDER BY used), '') FROM vpn_months m`
	for range 40 {
		if err := p.AddMonth(t.Context(), uuid.New(), aFingerprint(), "", "mac"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := p.pool.Exec(t.Context(), `UPDATE vpn_months SET off_at = now() WHERE used < '8'`); err != nil {
		t.Fatal(err)
	}
	var before, after string
	if err := p.pool.QueryRow(t.Context(), all).Scan(&before); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := MixMonths(t.Context(), p.pool); err != nil {
			t.Fatal(err)
		}
	}
	if err := p.pool.QueryRow(t.Context(), all).Scan(&after); err != nil || after != before {
		t.Errorf("the months are not the same: %v", err)
	}
	var numbers int
	var inOrder bool
	if err := p.pool.QueryRow(t.Context(), `
		SELECT count(DISTINCT number), bool_and(before < used)
		FROM (SELECT xmin::text AS number, used, lag(used, 1, '') OVER (ORDER BY ctid) AS before FROM vpn_months) m`).Scan(&numbers, &inOrder); err != nil {
		t.Fatal(err)
	}
	if numbers != 1 || !inOrder {
		t.Errorf("the months have %d transaction numbers; in the order of the fingerprints: %v", numbers, inOrder)
	}
}

// What went through while a month was paid takes nothing from the free share after it.
func TestMonths_PaidDaysTakeNothingFromTheFreeShare(t *testing.T) {
	tr, p, machine, connect := traffic(t)
	now := time.Now().UTC()
	today := now.Truncate(24 * time.Hour)
	first := today.AddDate(0, 0, 1-today.Day())
	customer := uuid.New()
	used := func(want uint64) {
		t.Helper()
		if got, err := p.SumCustomerBytesThisMonth(t.Context(), customer); err != nil || got != want {
			t.Errorf("used of the free share: %d, %v; want %d", got, err, want)
		}
	}
	at := func(when time.Time, bytes int64) {
		t.Helper()
		id := connect(customer)
		add(t, tr, machine, uuid.New(), 1, Measured{SessionID: id, BytesIn: bytes})
		if _, err := p.pool.Exec(t.Context(), `UPDATE vpn_sessions SET created_at = $2 WHERE id = $1`, id, when); err != nil {
			t.Fatal(err)
		}
	}
	at(now, 7)
	at(first, 100) // today, on the first day of a month
	used(107)
	ends := func(day time.Time) {
		t.Helper()
		if _, err := p.pool.Exec(t.Context(), `INSERT INTO vpn_months (used, customer_id, ends_on) VALUES ($1, $2, $3)`, aFingerprint(), customer, day); err != nil {
			t.Fatal(err)
		}
	}
	ends(first.AddDate(0, 0, -40)) // long ago
	used(107)
	if today.After(first) {
		ends(today.AddDate(0, 0, -1)) // until yesterday: the first day of this month was paid
		used(7)
	}
	ends(today.AddDate(0, 0, 5)) // while it runs nobody asks for the free share, and nothing is hidden
	if today.After(first) {
		used(7)
	} else {
		used(107)
	}
}
