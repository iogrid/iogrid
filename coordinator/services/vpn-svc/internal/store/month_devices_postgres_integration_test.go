//go:build integration

package store

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
)

// placesFor are the fingerprints of some months that follow each other.
func placesFor(months int) [][]string {
	all := make([][]string, months)
	for i := range all {
		for range MonthPlaces {
			all[i] = append(all[i], aFingerprint())
		}
	}
	return all
}

func (p *Postgres) paid(t *testing.T, customer uuid.UUID) time.Time {
	t.Helper()
	until, err := p.PaidUntil(t.Context(), customer)
	if err != nil {
		t.Fatal(err)
	}
	return until
}

func TestMonthDevices_AHundredAtOnce(t *testing.T) {
	p, months := newBusyPostgres(t), placesFor(1)
	if err := p.AddMonth(t.Context(), uuid.New(), months[0][0], "", "iphone"); err != nil {
		t.Fatal(err)
	}
	var in, full atomic.Int32
	var wg sync.WaitGroup
	for range 100 {
		customer := uuid.New()
		for range 2 { // each twice at the same moment
			wg.Go(func() {
				switch _, err := p.JoinMonths(t.Context(), customer, months, "mac", false); {
				case err == nil:
					in.Add(1)
				case errors.Is(err, ErrMonthFull):
					full.Add(1)
				default:
					t.Error(err)
				}
			})
		}
	}
	// The rewrite of every day comes between them.
	wg.Go(func() {
		for range 5 {
			if err := MixMonths(t.Context(), p.pool); err != nil {
				t.Error(err)
			}
		}
	})
	wg.Wait()
	var rows, customers int
	if err := p.pool.QueryRow(t.Context(), `SELECT count(*), count(DISTINCT customer_id) FROM vpn_months WHERE used = ANY($1)`, months[0]).Scan(&rows, &customers); err != nil {
		t.Fatal(err)
	}
	if rows != MonthDevices || customers != MonthDevices || in.Load() != 2*(MonthDevices-1) || full.Load() != 200-2*(MonthDevices-1) {
		t.Errorf("%d rows of %d devices; %d times in, %d times full", rows, customers, in.Load(), full.Load())
	}
}

func TestMonthDevices_FiveOfManyWhileOthersAreTakenOff(t *testing.T) {
	p, months := newBusyPostgres(t), placesFor(1)
	devices := make([]uuid.UUID, MonthPlaces)
	for i := range devices {
		devices[i] = uuid.New()
	}
	if err := p.AddMonth(t.Context(), devices[0], months[0][0], "", ""); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for _, device := range devices {
		for range 2 {
			wg.Go(func() {
				for range 10 {
					on, err := p.JoinMonths(t.Context(), device, months, "", true)
					if err != nil && !errors.Is(err, ErrMonthFull) || len(on) > MonthDevices {
						t.Errorf("%d devices on the month, %v", len(on), err)
					}
					if _, err := p.TakeOffMonths(t.Context(), months, func(one MonthDevice) bool { return one.Customer == device }); err != nil {
						t.Error(err)
					}
				}
			})
		}
	}
	wg.Wait()
	for _, device := range devices {
		if until := p.paid(t, device); !until.IsZero() {
			t.Errorf("taken off and paid until %v", until)
		}
	}
	// Some may have found it full every time.
	for _, device := range devices {
		if _, err := p.JoinMonths(t.Context(), device, months, "", true); err != nil {
			t.Fatal(err)
		}
		if _, err := p.TakeOffMonths(t.Context(), months, func(one MonthDevice) bool { return one.Customer == device }); err != nil {
			t.Fatal(err)
		}
	}
	if on, err := p.JoinMonths(t.Context(), uuid.New(), months, "", false); !errors.Is(err, ErrMonthWornOut) || len(on) != 0 {
		t.Errorf("the eleventh device: %v, %v", on, err)
	}
}

func TestMonthDevices_MonthsThatFollowEachOther(t *testing.T) {
	p, months := newBusyPostgres(t), placesFor(3)
	ann, bob, eve := uuid.New(), uuid.New(), uuid.New()
	var first []string
	for _, places := range months {
		first = append(first, places[0])
	}
	opened := func(want int) {
		t.Helper()
		if n, err := p.MonthsOpened(t.Context(), first); err != nil || n != want {
			t.Errorf("%d months are opened, %v; want %d", n, err, want)
		}
	}
	opened(0)
	if err := p.AddMonth(t.Context(), ann, first[0], "", ""); err != nil {
		t.Fatal(err)
	}
	opened(1)
	// Bob has months of his own that end later. The one he buys here follows the one that is here.
	for range 3 {
		if err := p.AddMonth(t.Context(), bob, aFingerprint(), "", ""); err != nil {
			t.Fatal(err)
		}
	}
	one := p.paid(t, ann)
	for range 2 {
		if err := p.AddMonth(t.Context(), bob, first[1], first[0], ""); err != nil {
			t.Fatal(err)
		}
	}
	opened(2)
	if on, err := p.JoinMonths(t.Context(), ann, months[:2], "", false); err != nil || len(on) != 1 {
		t.Fatalf("on the month that runs: %v, %v", on, err)
	}
	if until := p.paid(t, ann); !until.Equal(one.AddDate(0, 0, MonthDays)) {
		t.Errorf("two months end on %v, the first one on %v", until, one)
	}
	// With the second month alone there is nothing today.
	if _, err := p.JoinMonths(t.Context(), eve, months[1:2], "", false); err != nil {
		t.Fatal(err)
	}
	if until := p.paid(t, eve); !until.IsZero() {
		t.Errorf("a month that begins in 30 days is paid until %v now", until)
	}
	// Off the first one is off the second one too, and off what comes after, until somebody brings the device back.
	if found, err := p.TakeOffMonths(t.Context(), months, func(one MonthDevice) bool { return one.Place == first[0] }); err != nil || !found {
		t.Fatalf("taken off: %v, %v", found, err)
	}
	if err := p.AddMonth(t.Context(), bob, first[2], first[1], ""); err != nil {
		t.Fatal(err)
	}
	if _, err := p.JoinMonths(t.Context(), ann, months, "", false); !errors.Is(err, ErrTakenOff) {
		t.Errorf("whoever was taken off: %v", err)
	}
	if _, err := p.JoinMonths(t.Context(), ann, months, "mac", true); err != nil {
		t.Fatal(err)
	}
	if until := p.paid(t, ann); !until.Equal(one.AddDate(0, 0, 2*MonthDays)) {
		t.Errorf("back on three months, paid until %v; the first one ended on %v", until, one)
	}
}

// Of a device that is taken off, what it has used on the paid days does not count, and all that comes after it does.
func TestMonthDevices_TakenOff(t *testing.T) {
	tr, p, machine, connect := traffic(t)
	ann, bob, months := uuid.New(), uuid.New(), placesFor(1)
	if err := p.AddMonth(t.Context(), ann, months[0][0], "", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := p.JoinMonths(t.Context(), bob, months, "", false); err != nil {
		t.Fatal(err)
	}
	hers, his := connect(ann), connect(bob)
	add(t, tr, machine, uuid.New(), 1, Measured{SessionID: hers, BytesIn: 100})
	isBob := func(one MonthDevice) bool { return one.Customer == bob }
	add(t, tr, machine, uuid.New(), 1, Measured{SessionID: his, BytesIn: 1000})
	if found, err := p.TakeOffMonths(t.Context(), months, isBob); err != nil || !found {
		t.Fatalf("taken off: %v, %v", found, err)
	}
	over, err := p.GetSession(t.Context(), his)
	if err != nil || over.TerminatedAt == nil || over.ExitReason != ExitReasonTakenOff {
		t.Errorf("his connection goes on: %+v, %v", over, err)
	}
	if on, err := p.GetSession(t.Context(), hers); err != nil || on.TerminatedAt != nil {
		t.Errorf("hers ended as well: %v", err)
	}
	used := func(want uint64) {
		t.Helper()
		if got, err := p.SumCustomerBytesThisMonth(t.Context(), bob); err != nil || got != want {
			t.Errorf("used of the free share: %d, %v; want %d", got, err, want)
		}
	}
	used(0)
	free := connect(bob)
	add(t, tr, machine, uuid.New(), 1, Measured{SessionID: free, BytesIn: 7})
	used(7)
	// A second time changes nothing, and above all does not end what he has for free.
	if found, err := p.TakeOffMonths(t.Context(), months, isBob); err != nil || !found {
		t.Fatalf("a second time: %v, %v", found, err)
	}
	if on, err := p.GetSession(t.Context(), free); err != nil || on.TerminatedAt != nil {
		t.Errorf("his free connection ended: %v", err)
	}
	used(7)
	if !p.paid(t, bob).IsZero() || p.paid(t, ann).IsZero() {
		t.Error("the month is with the wrong one")
	}
}

// Whatever is open after a device was taken off began after it, so it counts against the free share.
func TestMonthDevices_TakenOffWhileItConnects(t *testing.T) {
	tr, p, machine, _ := traffic(t)
	for range 30 {
		ann, months := uuid.New(), placesFor(1)
		if err := p.AddMonth(t.Context(), ann, months[0][0], "", ""); err != nil {
			t.Fatal(err)
		}
		var ids [4]uuid.UUID
		var wg sync.WaitGroup
		for i := range ids {
			ids[i] = uuid.New()
			wg.Go(func() {
				one := &Session{ID: ids[i], CustomerID: ann, Region: "de-frankfurt", PrimaryProvider: machine, CurrentProvider: machine, CreatedAt: time.Now(), LastActivityAt: time.Now()}
				if err := p.CreateSession(t.Context(), one); err != nil {
					t.Error(err)
				}
			})
		}
		wg.Go(func() {
			if found, err := p.TakeOffMonths(t.Context(), months, func(one MonthDevice) bool { return one.Customer == ann }); err != nil || !found {
				t.Errorf("taken off: %v, %v", found, err)
			}
		})
		wg.Wait()
		var open int
		for _, id := range ids {
			s, err := p.GetSession(t.Context(), id)
			if err != nil {
				t.Fatal(err)
			}
			if s.TerminatedAt == nil {
				open++
				add(t, tr, machine, uuid.New(), 1, Measured{SessionID: id, BytesIn: 5})
			}
		}
		if used, err := p.SumCustomerBytesThisMonth(t.Context(), ann); err != nil || used != uint64(5*open) {
			t.Fatalf("%d connections are open and %d bytes count, %v; want %d", open, used, err, 5*open)
		}
	}
}

// A number that was copied to others is one device still.
func TestMonthDevices_OneNumberOnAHundred(t *testing.T) {
	p, ann, bob, machine := newBusyPostgres(t), uuid.New(), uuid.New(), uuid.New()
	if err := p.AddMonth(t.Context(), ann, aFingerprint(), "", ""); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for n := range 100 {
		wg.Go(func() {
			one := &Session{ID: uuid.New(), CustomerID: ann, Region: "de-frankfurt", PrimaryProvider: machine, CurrentProvider: machine, CreatedAt: time.Now(), LastActivityAt: time.Now()}
			if n%10 == 0 {
				one.CustomerID = bob // who has no month, and no limit but his share
			}
			var err error
			if n%2 == 0 {
				one.CustomerWgPublicKey = one.ID.String()
				_, err = p.CreateMobileSession(t.Context(), one)
			} else {
				err = p.CreateSession(t.Context(), one)
			}
			if err != nil {
				t.Error(err)
			}
			if s, err := p.GetSession(t.Context(), one.ID); err != nil || s.TerminatedAt != nil && s.ExitReason != ExitReasonTooMany {
				t.Errorf("%+v, %v", s, err)
			}
		})
	}
	wg.Wait()
	var hers, his int
	if err := p.pool.QueryRow(t.Context(), `SELECT count(*) FILTER (WHERE customer_id = $1), count(*) FILTER (WHERE customer_id = $2) FROM vpn_sessions WHERE terminated_at IS NULL`, ann, bob).Scan(&hers, &his); err != nil {
		t.Fatal(err)
	}
	if hers != MonthConnections || his != 10 {
		t.Errorf("%d connections on the month and %d without; want %d and 10", hers, his, MonthConnections)
	}
}
