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
		if until, err := p.AddMonth(t.Context(), customer, first); err != nil || until.Before(today.AddDate(0, 0, 31)) || until.After(today.AddDate(0, 0, 32)) {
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
				if _, err := p.AddMonth(t.Context(), customer, used); err != nil {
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
	if until, err := p.AddMonth(t.Context(), customer, aFingerprint()); err != nil || time.Until(until) < 30*24*time.Hour {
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
	add(t, tr, machine, uuid.New(), 1, Measured{SessionID: measured, BytesIn: 1 << 61, BytesOut: 1 << 61})
	if used, err := p.SumCustomerBytesThisMonth(t.Context(), customer); err != nil || used != 9000000000000000 {
		t.Errorf("a wrong number of a computer: used %d, %v", used, err)
	}
}
