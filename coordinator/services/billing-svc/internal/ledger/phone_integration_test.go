//go:build integration

package ledger

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/phoneday"
)

const (
	lowPrice = Grid / 100
	gbDay    = Grid / 10
)

// base is when the phones of these tests begin: the ledger never takes its own clock for it.
func base() time.Time { return time.Now().Add(-40 * 24 * time.Hour).Truncate(time.Second) }

// owned is a phone of "My phones" that somebody opens on another person's Mac.
type owned struct {
	aPhone
	name  string
	began time.Time
}

// opens reserves for one opening of the phone.
func (l *Ledger) opens(t *testing.T, ws uuid.UUID, name string, began time.Time) owned {
	t.Helper()
	o := order(ws, 10)
	o.Renewable, o.PhoneID = true, name
	if _, err := l.Reserve(t.Context(), o); err != nil {
		t.Fatal(err)
	}
	return owned{aPhone{id: o.BuildID, ws: ws, mac: uuid.New(), owner: uuid.New(), customer: uuid.New()}, name, began}
}

func (o owned) used(minutes int) *Use {
	u := o.aPhone.used(minutes)
	u.Began = o.began
	return u
}

func (o owned) ran(minutes int) *Run {
	return &Run{Started: o.began, Finished: o.began.Add(time.Duration(minutes) * time.Minute), ProviderID: o.mac, OwnerID: &o.owner, OrderedBy: &o.customer}
}

// goesOn lets the phone run so many minutes: its slices as build-gateway asks for them.
func (l *Ledger) goesOn(t *testing.T, o owned, minutes int) (h Hold) {
	t.Helper()
	for slice := 1; slice*10 < minutes; slice++ {
		var err error
		if h, err = l.Extend(t.Context(), o.id, o.ws, slice, slice*10+10, o.used(slice*10-5)); err != nil {
			t.Fatalf("slice %d: %v", slice, err)
		}
	}
	return h
}

// runs is goesOn and the close.
func (l *Ledger) runs(t *testing.T, o owned, minutes int) Hold {
	t.Helper()
	l.goesOn(t, o, minutes)
	h, err := l.Close(t.Context(), o.id, o.ws, o.ran(minutes))
	if err != nil || h.ChargedMinutes != minutes {
		t.Fatalf("closed with %d minutes, %v; want %d", h.ChargedMinutes, err, minutes)
	}
	return h
}

// spent checks what left the balance since a grant, and that nothing is held.
func (l *Ledger) spent(t *testing.T, ws uuid.UUID, grant, want int64) {
	t.Helper()
	var available, reserved int64
	if err := l.pool.QueryRow(t.Context(), `SELECT available, reserved FROM credit_account WHERE workspace_id = $1`, ws).
		Scan(&available, &reserved); err != nil {
		t.Fatal(err)
	}
	if grant-available != want || reserved != 0 {
		t.Errorf("%d was spent and %d is held, want %d and nothing", grant-available, reserved, want)
	}
}

// cost is the price of so many minutes at the full and at the low price.
func cost(full, low int) int64 { return int64(full)*minutePrice + int64(low)*lowPrice }

func TestAPhoneThatRunsAWholeDay(t *testing.T) {
	l := fresh(t, wide)
	ws := l.funded(t, 100)
	o := l.opens(t, ws, "a", base())
	h := l.runs(t, o, 24*60)

	const day = 24*Grid + Grid/5 // 24.2 GRID
	if h.Charged() != day || h.ChargedLow != 24*60-20 {
		t.Errorf("a day costs %d with %d low minutes, want %d", h.Charged(), h.ChargedLow, day)
	}
	l.spent(t, ws, 50*Grid, day)

	var charged, owner, parts int64
	if err := l.pool.QueryRow(t.Context(), `SELECT sum(charged), sum(amount), count(*) FROM earning WHERE build_id = $1`,
		o.id).Scan(&charged, &owner, &parts); err != nil {
		t.Fatal(err)
	}
	if charged != day || owner != day/100*85 || charged-owner != day/100*15 || parts != 144 {
		t.Errorf("%d in %d parts, of it %d for the owner; want %d and 85 %% of it", charged, parts, owner, day)
	}
	his := Sum{Builds: 1, Amount: day / 100 * 85}
	l.shows(t, o.owner, his, map[string]Sum{Payable: his})
}

func TestTheDayOfAPhoneCountsOverItsOpenings(t *testing.T) {
	l := fresh(t, wide)
	ws, start := l.funded(t, 1000), base()
	total := int64(0)
	for _, c := range []struct {
		what      string
		phone     string
		after     time.Duration
		minutes   int
		full, low int
	}{
		{"the first opening", "a", 0, 12, 12, 0},
		{"the second of the day", "a", 3 * time.Hour, 30, 8, 22},
		{"another phone has a day of its own", "b", 4 * time.Hour, 30, 20, 10},
		{"over the end of the day", "a", 24*time.Hour - 10*time.Minute, 40, 20, 20},
		{"the day that began at that end", "a", 47 * time.Hour, 10, 0, 10},
		{"a day later", "a", 48 * time.Hour, 21, 20, 1},
	} {
		h := l.runs(t, l.opens(t, ws, c.phone, start.Add(c.after)), c.minutes)
		if h.Charged() != cost(c.full, c.low) || h.ChargedLow != c.low {
			t.Errorf("%s: %d minutes cost %d, %d of them the low price; want %d and %d",
				c.what, c.minutes, h.Charged(), h.ChargedLow, cost(c.full, c.low), c.low)
		}
		total += cost(c.full, c.low)
	}
	l.spent(t, ws, 500*Grid, total)
	if n := l.count(t, `phone_day`); n != 4 {
		t.Errorf("%d days, want 4", n)
	}
}

// Every minute costs what a simple count says that knows nothing of slices, holds and repeats.
func TestTheMinutesOfAPhoneAgainstASimpleCount(t *testing.T) {
	l := fresh(t, wide)
	r := rand.New(rand.NewPCG(26, 12))
	ws, now := l.funded(t, 100_000), base()
	var total int64
	var day time.Time
	full := 20
	for opening := range 60 {
		now = now.Add(time.Duration(r.IntN(9*3600)) * time.Second)
		o, minutes := l.opens(t, ws, "a", now), 11+r.IntN(200)
		var before Hold
		for slice := 1; slice*10 < minutes; slice++ {
			use, wanted := o.used(slice*10-1-r.IntN(9)), slice*10+10
			switch r.IntN(6) {
			case 0: // The use was not known: a later slice, or the close, charges it.
				use = &Use{Began: o.began}
			case 1: // An older one comes again, late and with other numbers.
				if h, err := l.Extend(t.Context(), o.id, ws, r.IntN(slice), 9000, o.used(9000)); slice > 1 && (err != nil || h.Charged() != 0 || h.Reserved() != before.Reserved() || h.earned() != before.earned()) {
					t.Fatalf("a late slice changed %+v to %+v, %v", before, h, err)
				}
			}
			h, err := l.Extend(t.Context(), o.id, ws, slice, wanted, use)
			if err != nil {
				t.Fatal(err)
			}
			if again, err := l.Extend(t.Context(), o.id, ws, slice, wanted+10, o.used(minutes)); err != nil ||
				again.Reserved() != h.Reserved() || again.earned() != h.earned() {
				t.Fatalf("a repeated slice changed %+v to %+v, %v", h, again, err)
			}
			before = h
		}
		h, err := l.Close(t.Context(), o.id, ws, o.ran(minutes))
		if err != nil {
			t.Fatal(err)
		}
		if again, err := l.Close(t.Context(), o.id, ws, o.ran(minutes)); err != nil || again.Charged() != h.Charged() {
			t.Fatalf("a repeated close changed %+v to %+v, %v", h, again, err)
		}
		if h.ReservedMinutes > minutes {
			_, err = l.Close(t.Context(), o.id, ws, o.ran(minutes+500))
			refused(t, err, OtherContent, "")
		}

		var want int64
		for m := range minutes {
			at := now.Add(time.Duration(m) * time.Minute)
			if day.IsZero() || !at.Before(day.Add(24*time.Hour)) {
				day, full = at, 0
			}
			if full < 20 {
				full++
				want += minutePrice
			} else {
				want += lowPrice
			}
		}
		if h.Charged() != want || h.ChargedMinutes != minutes {
			t.Fatalf("opening %d: %d minutes cost %d, want %d minutes for %d", opening, h.ChargedMinutes, h.Charged(), minutes, want)
		}
		total += want
		now = now.Add(time.Duration(minutes) * time.Minute)
	}
	l.spent(t, ws, 50_000*Grid, total)
}

// Two openings of one phone at once, each call sent twice: together they have the 20 minutes at
// the full price once.
func TestTwoOpeningsOfAPhoneAtOnce(t *testing.T) {
	l := fresh(t, wide)
	for round := range 8 {
		ws, start := l.funded(t, 1000), base()
		both := []owned{l.opens(t, ws, "a", start), l.opens(t, ws, "a", start.Add(time.Minute))}
		for _, err := range l.atOnce(t, 4, func(i int) error {
			o := both[i%2]
			for slice := 1; slice < 5; slice++ {
				if _, err := l.Extend(context.Background(), o.id, ws, slice, slice*10+10, o.used(slice*10-5)); err != nil {
					// The other one of the two may be through already.
					var no *Refusal
					if errors.As(err, &no) && no.Code == HoldClosed {
						return nil
					}
					return err
				}
			}
			_, err := l.Close(context.Background(), o.id, ws, o.ran(45))
			return err
		}) {
			if err != nil {
				t.Error(err)
			}
		}
		l.spent(t, ws, 500*Grid, cost(20, 70))
		var full, minutes int
		if err := l.pool.QueryRow(t.Context(), `
			SELECT sum(charged_minutes - charged_low), sum(charged_minutes) FROM credit_hold WHERE workspace_id = $1`, ws).
			Scan(&full, &minutes); err != nil || full != 20 || minutes != 90 {
			t.Errorf("round %d: %d of %d minutes have the full price (%v), want 20 of 90", round, full, minutes, err)
		}
	}
}

// What a hold keeps back for the first minutes of a day goes back when another opening had them.
func TestAHoldForMinutesThatAnotherOpeningHad(t *testing.T) {
	l := fresh(t, wide)
	ws, start := l.funded(t, 20), base()
	first, second := l.opens(t, ws, "a", start), l.opens(t, ws, "a", start)
	l.has(t, ws, 0, 20)
	if _, err := l.Extend(t.Context(), first.id, ws, 1, 20, first.used(10)); err == nil {
		t.Error("the first one got minutes that nobody has paid for")
	}
	if h, err := l.Close(t.Context(), second.id, ws, second.ran(10)); err != nil || h.Charged() != cost(10, 0) {
		t.Fatalf("%+v, %v", h, err)
	}
	// Ten full ones are left in the day; the hold has them, and nothing more is needed for them.
	h, err := l.Extend(t.Context(), first.id, ws, 1, 10, first.used(10))
	if err != nil || h.earned() != cost(10, 0) || h.Reserved() != cost(10, 0) {
		t.Fatalf("%+v, %v", h, err)
	}
	refused(t, func() error { _, err := l.Extend(t.Context(), first.id, ws, 2, 20, first.used(10)); return err }(), InsufficientCredit, "")
	l.closed(t, first.id, ws, first.ran(10))
	l.spent(t, ws, 10*Grid, cost(20, 0))

	ws = l.funded(t, 60)
	first, second = l.opens(t, ws, "a", start), l.opens(t, ws, "a", start)
	third := l.opens(t, ws, "a", start) // each of the three holds ten minutes at the full price
	l.closed(t, first.id, ws, first.ran(10))
	l.closed(t, second.id, ws, second.ran(10))
	h, err = l.Extend(t.Context(), third.id, ws, 1, 20, third.used(5))
	if err != nil || h.Reserved() != cost(0, 20) || h.earned() != cost(0, 5) || h.grown() >= 0 {
		t.Fatalf("%+v, %v", h, err)
	}
	l.closed(t, third.id, ws, third.ran(20))
	l.spent(t, ws, 30*Grid, cost(20, 20))
}

func TestACreditLastsLongerForAPhone(t *testing.T) {
	l := fresh(t, wide)
	ws := l.funded(t, 21) // 10.5 GRID
	o := order(ws, 1000)
	o.Renewable, o.PhoneID = true, "a"
	h, err := l.Reserve(t.Context(), o)
	if err != nil || h.ReservedMinutes != 70 || h.ReservedLow != 50 {
		t.Fatalf("10.5 GRID hold %d minutes, %d of them low (%v), want 70 and 50", h.ReservedMinutes, h.ReservedLow, err)
	}
	p := owned{aPhone{o.BuildID, ws, uuid.New(), uuid.New(), uuid.New()}, "a", base()}
	refused(t, func() error { _, err := l.Extend(t.Context(), p.id, ws, 1, 80, p.used(65)); return err }(), InsufficientCredit, "")
	l.closed(t, p.id, ws, p.ran(70))
	l.spent(t, ws, 10*Grid+Grid/2, cost(20, 50))

	// The phone is in its day, and what is left opens it for as long as it pays for low minutes.
	if err := l.Grant(t.Context(), uuid.New(), ws, 7*lowPrice, who, "a test"); err != nil {
		t.Fatal(err)
	}
	// This day began long ago, so a minute has the full price again, and the credit is not enough.
	o.BuildID = build()
	_, err = l.Reserve(t.Context(), o)
	refused(t, err, InsufficientCredit, "")
	l.exec(t, `INSERT INTO phone_day VALUES ($1, 'b', now() - interval '1 hour', 20)`, ws)
	o.BuildID, o.PhoneID = build(), "b"
	if h, err = l.Reserve(t.Context(), o); err != nil || h.ReservedMinutes != 7 || h.ReservedLow != 7 {
		t.Errorf("0.07 GRID hold %d minutes, %d of them low (%v), want 7", h.ReservedMinutes, h.ReservedLow, err)
	}
	l.closed(t, o.BuildID, ws, nil)
	l.exec(t, `DELETE FROM phone_day WHERE phone_id = 'b'`) // the books know no opening for it
}

// A Mac that is not heard of any more, or a clock that is wrong: never more than is held.
func TestAPhoneNeverCostsMoreThanItsHold(t *testing.T) {
	l := fresh(t, wide)
	ws, start := l.funded(t, 1000), base()
	o := l.opens(t, ws, "a", start)
	if _, err := l.Extend(t.Context(), o.id, ws, 1, 20, o.used(5)); err != nil {
		t.Fatal(err)
	}
	h, err := l.Close(t.Context(), o.id, ws, o.ran(500))
	if err != nil || h.ChargedMinutes != 20 || h.Charged() != cost(20, 0) {
		t.Errorf("%+v, %v; want the 20 minutes that were held", h, err)
	}

	// The hold of this one is made in a day with no full minute left, and it says at the close
	// that it ran in another: its hold has only the low price for each minute.
	l.exec(t, `INSERT INTO phone_day VALUES ($1, 'b', now() - interval '1 hour', 20)`, ws)
	o = l.opens(t, ws, "b", start)
	if h, err = l.Close(t.Context(), o.id, ws, o.ran(10)); err != nil || h.Charged() != cost(0, 10) {
		t.Errorf("%+v, %v; want ten low minutes", h, err)
	}
	if n := l.count(t, `phone_day WHERE phone_id = 'b'`); n != 1 {
		t.Errorf("%d days of a phone that paid for no full minute", n)
	}
	l.exec(t, `DELETE FROM phone_day WHERE phone_id = 'b'`)
	l.spent(t, ws, 500*Grid, cost(20, 10))
}

func TestAPhoneOnTheMacOfItsOwner(t *testing.T) {
	l := fresh(t, wide)
	ws := l.funded(t, 100)
	o := l.opens(t, ws, "a", base())
	o.owner = o.customer
	for slice := 1; slice < 4; slice++ {
		if h, err := l.Extend(t.Context(), o.id, ws, slice, slice*10+10, o.used(slice*10-5)); err != nil || h.EarnedMinutes != 0 {
			t.Fatalf("%+v, %v", h, err)
		}
	}
	h, err := l.Close(t.Context(), o.id, ws, nil)
	if err != nil || h.Charged() != 0 || l.count(t, `phone_day`) != 0 || l.count(t, `earning`) != 0 {
		t.Errorf("%+v, %v; want no charge, no earning and no day", h, err)
	}
	l.spent(t, ws, 50*Grid, 0)
}

func TestAPhoneIsPaidBack(t *testing.T) {
	l := fresh(t, wide)
	ws, start := l.funded(t, 100), base()
	o := l.opens(t, ws, "a", start)
	l.runs(t, o, 33)
	for range 2 {
		h, err := l.Refund(t.Context(), o.id, who, "a test")
		if err != nil || !h.Refunded || h.RefundedAmount != cost(20, 13) {
			t.Fatalf("%+v, %v", h, err)
		}
	}
	l.spent(t, ws, 50*Grid, 0)
	l.shows(t, o.owner, Sum{}, map[string]Sum{Refunded: {Builds: 1, Amount: cost(20, 13) / 100 * Share}})

	// The day stays: its first minutes were used, and the further ones are the cheap ones.
	h := l.runs(t, l.opens(t, ws, "a", start.Add(2*time.Hour)), 20)
	if h.Charged() != cost(0, 20) {
		t.Errorf("the next opening of the day costs %d, want %d", h.Charged(), cost(0, 20))
	}
}

func TestAPhoneIsNamedOnce(t *testing.T) {
	l := fresh(t, wide)
	ws := l.funded(t, 100)
	o := order(ws, 10)
	o.Renewable, o.PhoneID = true, "a"
	for range 2 {
		if h, err := l.Reserve(t.Context(), o); err != nil || h.PhoneID != "a" || h.LowPrice != lowPrice {
			t.Fatalf("%+v, %v", h, err)
		}
	}
	other := o
	other.PhoneID = "b"
	_, err := l.Reserve(t.Context(), other)
	refused(t, err, OtherContent, "")
	other.PhoneID = "" // what build-gateway sends again to a version that did not know the phone
	if h, err := l.Reserve(t.Context(), other); err != nil || h.PhoneID != "a" {
		t.Errorf("%+v, %v", h, err)
	}
	l.has(t, ws, 90, 10)

	// Without a phone each minute has the full price, as for a demo link.
	other.BuildID = build()
	if h, err := l.Reserve(t.Context(), other); err != nil || h.LowPrice != 0 || h.Reserved() != cost(10, 0) {
		t.Errorf("%+v, %v", h, err)
	}
	l.exec(t, `DELETE FROM price WHERE item = 'phone_low_minute'`)
	o.BuildID = build()
	if _, err := l.Reserve(t.Context(), o); err != ErrNoPrice {
		t.Errorf("without the low price: %v", err)
	}
}

func TestWhatThePhonesOfAWorkspaceCost(t *testing.T) {
	l := fresh(t, wide)
	ws := l.funded(t, 1000)
	l.runs(t, l.opens(t, ws, "old", base()), 30)
	at := time.Now().Add(-time.Hour).Truncate(time.Microsecond)
	l.runs(t, l.opens(t, ws, "a", at.Add(-26*time.Hour)), 7) // a day that has ended
	l.runs(t, l.opens(t, ws, "a", at), 12)
	l.runs(t, l.opens(t, l.funded(t, 100), "of another", at), 12)
	p, err := l.Phones(t.Context(), ws)
	if err != nil {
		t.Fatal(err)
	}
	if p.Low != lowPrice || p.GBDay != gbDay || p.First != 20 || p.Day != 24*time.Hour ||
		len(p.Days) != 2 || p.Days[0].PhoneID != "a" || p.Days[0].Minutes != 7 || !p.Days[0].Begins.Equal(at.Add(-26*time.Hour)) ||
		p.Days[1].PhoneID != "a" || p.Days[1].Minutes != 12 || !p.Days[1].Begins.Equal(at) {
		t.Errorf("%+v", p)
	}
}

// Until the next slice the last minutes of a day that has ended are not charged. What a page counts
// for them with the days that the ledger names is what the ledger charges then.
func TestThePriceAfterTheEndOfADay(t *testing.T) {
	l := fresh(t, wide)
	ws := l.funded(t, 1000)
	now := time.Now().Truncate(time.Second)
	const minutes = 24*60 + 4 // the day ended four minutes ago
	o := l.opens(t, ws, "a", now.Add(-minutes*time.Minute))
	h := l.goesOn(t, o, minutes)
	if h.EarnedMinutes >= 24*60 {
		t.Fatalf("%d minutes are charged, none of the first day is left", h.EarnedMinutes)
	}
	p, err := l.Phones(t.Context(), ws)
	if err != nil {
		t.Fatal(err)
	}
	var told phoneday.Days
	for _, d := range p.Days {
		told = append(told, phoneday.Day{Begins: d.Begins, Full: d.Minutes})
	}
	rest := minutes - h.EarnedMinutes
	low, after := told.Count(o.began.Add(time.Duration(h.EarnedMinutes)*time.Minute), rest, rest)
	if full, ends := after.Left(now); full != 16 || ends == nil || !ends.Equal(o.began.Add(48*time.Hour)) {
		t.Errorf("%d first minutes are left until %v", full, ends)
	}
	shown := h.earned() + h.prices().Of(rest, low)
	closed, err := l.Close(t.Context(), o.id, ws, o.ran(minutes))
	if err != nil || closed.Charged() != shown || shown != cost(24, 24*60-20) {
		t.Errorf("%d is shown and %d charged, %v; want %d", shown, closed.Charged(), err, cost(24, 24*60-20))
	}
}

// Where nobody knows whose Mac a phone runs on, none of its minutes is charged before its end,
// after however many days. A page still shows what the ledger charges then.
func TestThePriceOfAPhoneThatNobodyChargesBeforeItsEnd(t *testing.T) {
	for _, hours := range []int{47, 49, 60} {
		t.Run(fmt.Sprintf("%d hours", hours), func(t *testing.T) {
			l := fresh(t, wide)
			ws := l.funded(t, 100_000)
			now, minutes := time.Now().Truncate(time.Second), hours*60
			began := now.Add(-time.Duration(minutes) * time.Minute)
			// Its day began in another opening, two hours before.
			l.runs(t, l.opens(t, ws, "a", began.Add(-2*time.Hour)), 30)
			o := l.opens(t, ws, "a", began)
			l.exec(t, `UPDATE credit_hold SET created_at = $2 WHERE build_id = $1`, o.id, began)
			for slice := 1; slice*10 < minutes; slice++ {
				if _, err := l.Extend(t.Context(), o.id, ws, slice, slice*10+10, &Use{Began: began}); err != nil {
					t.Fatal(err)
				}
			}
			p, err := l.Phones(t.Context(), ws)
			if err != nil {
				t.Fatal(err)
			}
			var told phoneday.Days
			for _, d := range p.Days {
				told = append(told, phoneday.Day{Begins: d.Begins, Full: d.Minutes})
			}
			low, _ := told.Count(began, minutes, minutes)
			h, err := l.Close(t.Context(), o.id, ws, o.ran(minutes))
			if err != nil {
				t.Fatal(err)
			}
			if shown := h.prices().Of(minutes, low); shown != h.Charged() {
				t.Errorf("%d is shown and %d charged", shown, h.Charged())
			}
		})
	}
}

// ---- the data of a phone ----

func today() time.Time { return time.Now().UTC().Truncate(24 * time.Hour) }

func TestTheDataOfAPhoneCostsOncePerDay(t *testing.T) {
	l := fresh(t, wide)
	ws := l.funded(t, 20) // 10 GRID
	const gb = 1 << 30
	total := int64(0)
	for _, c := range []struct {
		phone string
		day   time.Time
		bytes int64
		want  int64
		first bool
	}{
		{"a", today(), 1, gbDay, true},
		{"a", today(), 1, gbDay, false},
		{"a", today(), 3 * gb, gbDay, false}, // it grew after it was charged: tomorrow counts
		{"b", today(), gb, gbDay, true},
		{"b", today().AddDate(0, 0, -1), gb + 1, 2 * gbDay, true},
		{"a", today().AddDate(0, 0, 1), 3 * gb, 3 * gbDay, true},
	} {
		got, err := l.Storage(t.Context(), ws, c.phone, c.day, c.bytes)
		if err != nil || got != c.want {
			t.Errorf("%+v cost %d, %v", c, got, err)
		}
		if c.first {
			total += c.want
		}
	}
	l.spent(t, ws, 10*Grid, total)
	if n := l.count(t, `earning`); n != 0 {
		t.Errorf("%d owners of a Mac earn with it", n)
	}

	_, err := l.Storage(t.Context(), l.funded(t, 10), "a", today(), 1)
	refused(t, err, OtherContent, "")
	for _, day := range []time.Time{today().AddDate(0, 0, -3), today().AddDate(0, 0, 3)} {
		if _, err := l.Storage(t.Context(), ws, "a", day, 1); err != ErrOtherDay {
			t.Errorf("%s: %v", day, err)
		}
	}

	b, err := l.Balance(t.Context(), ws)
	if err != nil {
		t.Fatal(err)
	}
	sum, n := int64(0), 0
	for _, line := range b.Lines {
		if line.Kind == "storage" {
			n, sum = n+line.GB, sum+line.Amount
		}
	}
	if n != 1+1+2+3 || sum != -total {
		t.Errorf("the lines say %d GB for %d, want 7 for %d", n, sum, -total)
	}
}

// Two copies of build-gateway, and one that starts again and does not know what it asked for.
func TestTheDataOfAPhoneFromManySides(t *testing.T) {
	l := fresh(t, wide)
	ws := l.funded(t, 200)
	for _, err := range l.atOnce(t, 40, func(i int) error {
		got, err := l.Storage(context.Background(), ws, fmt.Sprint("phone ", i%4), today(), int64(1+i))
		if err == nil && got != gbDay {
			err = fmt.Errorf("it cost %d", got)
		}
		return err
	}) {
		if err != nil {
			t.Error(err)
		}
	}
	l.spent(t, ws, 100*Grid, 4*gbDay)
}

// Whoever keeps phones for months still sees what he bought.
func TestTheDataOfPhonesDoesNotHideTheRest(t *testing.T) {
	l := fresh(t, wide)
	ws := l.funded(t, 200)
	for i := range 60 {
		if _, err := l.Storage(t.Context(), ws, fmt.Sprint("phone ", i), today(), 1); err != nil {
			t.Fatal(err)
		}
	}
	b, err := l.Balance(t.Context(), ws)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(b.Lines); n != 51 || b.Lines[49].Kind != "storage" || b.Lines[50].Kind != "grant" {
		t.Errorf("%d lines, the last is %+v", n, b.Lines[n-1])
	}
}

func TestTheDataOfAPhoneWithoutCredit(t *testing.T) {
	l := fresh(t, wide)
	ws := uuid.New()
	give := func(amount int64) {
		t.Helper()
		if err := l.Grant(t.Context(), uuid.New(), ws, amount, who, "a test"); err != nil {
			t.Fatal(err)
		}
	}
	store := func() error { _, err := l.Storage(t.Context(), ws, "a", today(), 1); return err }
	refused(t, store(), InsufficientCredit, "") // nobody ever bought anything
	give(gbDay - 1)
	no := refused(t, store(), InsufficientCredit, "")
	if no.Needed != gbDay || no.Available != gbDay-1 {
		t.Errorf("%+v", no)
	}
	if n := l.count(t, `credit_entry WHERE kind = 'storage'`); n != 0 {
		t.Errorf("%d entries for data that nobody paid for", n)
	}
	give(1)
	if err := l.Freeze(t.Context(), ws, true, who, "a test"); err != nil {
		t.Fatal(err)
	}
	refused(t, store(), AccountFrozen, "")
	if err := l.Freeze(t.Context(), ws, false, who, "a test"); err != nil {
		t.Fatal(err)
	}
	refused(t, store(), "", "")
	refused(t, store(), "", "") // the day is paid, though there is no credit any more
	l.has(t, ws, 0, 0)
}

// ---- the version before, on these tables ----

// before22 books a phone with the statements of the version before 0022: it runs beside the new
// one for the minutes of a roll-out.
type before22 struct{ *Ledger }

func (l before22) reserve(ctx context.Context, ws uuid.UUID, b string) error {
	return l.locked(ctx, ws, func(tx pgx.Tx, _ account) (*Refusal, error) {
		if _, err := tx.Exec(ctx, `
			INSERT INTO credit_hold (build_id, workspace_id, api_key, price, reserved_minutes, first_minutes)
			VALUES ($1, $2, $3, $4, $5::integer, CASE WHEN $6::boolean THEN $5::integer END)`,
			b, ws, "ci", int64(minutePrice), 10, true); err != nil {
			return nil, err
		}
		return nil, post(ctx, tx, entry{ws, "reserve", b, -10 * minutePrice, 10 * minutePrice, buildGateway, ""})
	})
}

func (l before22) extend(ctx context.Context, ws uuid.UUID, b string, slice, used int, mac, owner, person uuid.UUID) error {
	return l.locked(ctx, ws, func(tx pgx.Tx, _ account) (*Refusal, error) {
		if _, err := tx.Exec(ctx, `
			UPDATE credit_hold SET reserved_minutes = reserved_minutes + $2, slice = $3, renewed_at = clock_timestamp()
			 WHERE build_id = $1`, b, 10, slice); err != nil {
			return nil, err
		}
		if used > 0 {
			if _, err := tx.Exec(ctx, `UPDATE credit_hold SET earned_minutes = $2, provider_id = $3 WHERE build_id = $1`, b, used, mac); err != nil {
				return nil, err
			}
			if err := l.earn(ctx, tx, b, slice, used, owner, person); err != nil {
				return nil, err
			}
		}
		return nil, move(ctx, tx, ws, -10*minutePrice, 10*minutePrice)
	})
}

func (l before22) earn(ctx context.Context, tx pgx.Tx, b string, part, minutes int, owner, person uuid.UUID) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO earning (build_id, part, minutes, workspace_id, provider_id, owner_user_id, ordered_by,
		                     charged, share, network, closed_at, payable_from)
		SELECT build_id, $2, $3, workspace_id, provider_id, $4, $5, price * $3::int, $6, $7, at, at + make_interval(secs => $8)
		  FROM (SELECT *, CASE WHEN $2::int = 0 THEN closed_at ELSE renewed_at END AS at
		          FROM credit_hold WHERE build_id = $1) h
		    ON CONFLICT (build_id, part) DO NOTHING`, b, part, minutes, owner, person, Share, Network, l.limits.EarningAge.Seconds())
	return err
}

// close charges 15 of the 20 minutes that are held, of which 5 are in a part already.
func (l before22) close(ctx context.Context, ws uuid.UUID, b string, minutes, earned int, mac, owner, person uuid.UUID) error {
	return l.locked(ctx, ws, func(tx pgx.Tx, _ account) (*Refusal, error) {
		if _, err := tx.Exec(ctx, `UPDATE credit_hold SET closed_at = clock_timestamp(), charged_minutes = $2, provider_id = $3 WHERE build_id = $1`,
			b, minutes, mac); err != nil {
			return nil, err
		}
		if err := move(ctx, tx, ws, 10*minutePrice, -10*minutePrice); err != nil {
			return nil, err
		}
		if err := post(ctx, tx, entry{ws, "close", b, int64(10-minutes) * minutePrice, -10 * minutePrice, buildGateway, ""}); err != nil {
			return nil, err
		}
		if minutes == earned {
			return nil, nil
		}
		return nil, l.earn(ctx, tx, b, 0, minutes-earned, owner, person)
	})
}

// life is a phone from its hold to its close.
func (l before22) life(ctx context.Context, ws, mac, owner uuid.UUID) error {
	b, person := build(), uuid.New()
	if err := l.reserve(ctx, ws, b); err != nil {
		return fmt.Errorf("reserve: %w", err)
	}
	if err := l.extend(ctx, ws, b, 1, 5, mac, owner, person); err != nil {
		return fmt.Errorf("slice: %w", err)
	}
	if err := l.close(ctx, ws, b, 15, 5, mac, owner, person); err != nil {
		return fmt.Errorf("close: %w", err)
	}
	return nil
}

func TestTheVersionBeforeThePriceOfADay(t *testing.T) {
	l := before22{migrated(t, wide, upTo(t, "0022"))}
	ws, owner := l.funded(t, 100_000), uuid.New()

	// It books while the tables change, and goes on.
	var lives atomic.Int64
	stop := make(chan struct{})
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
				}
				if err := l.life(context.Background(), ws, uuid.New(), owner); err != nil {
					t.Error(err)
					return
				}
				lives.Add(1)
			}
		})
	}
	time.Sleep(300 * time.Millisecond)
	was := lives.Load()
	migrate(t, store.Migrations)
	is := lives.Load()
	time.Sleep(300 * time.Millisecond)
	close(stop)
	wg.Wait()
	if t.Failed() || was == 0 || lives.Load() <= is {
		t.Fatalf("%d phones before the change and %d in all", was, lives.Load())
	}

	// It cannot touch the hold of a phone with a day: it would charge each minute at the full price.
	o := l.opens(t, ws, "a", base())
	person := uuid.New()
	if _, err := l.Extend(t.Context(), o.id, ws, 1, 20, o.used(5)); err != nil {
		t.Fatal(err)
	}
	unused := l.opens(t, ws, "b", base())
	for what, err := range map[string]error{
		"a slice":                l.extend(t.Context(), ws, o.id, 2, 0, o.mac, owner, person),
		"a slice that charges":   l.extend(t.Context(), ws, o.id, 2, 15, o.mac, owner, person),
		"a close":                l.close(t.Context(), ws, o.id, 15, 5, o.mac, owner, person),
		"a close without charge": l.close(t.Context(), ws, unused.id, 0, 0, o.mac, owner, person),
	} {
		t.Run(what, func(t *testing.T) { says(t, err, "credit_hold_low") })
	}
	if h := l.runsOn(t, o, 2, 40); h.Charged() != cost(20, 20) {
		t.Errorf("the new one goes on: %+v", h)
	}

	file, err := fs.ReadFile(store.Migrations, "migrations/0022_phone_day.sql")
	if err != nil {
		t.Fatal(err)
	}
	_, down, _ := strings.Cut(string(file), "-- +goose Down")
	_, err = l.pool.Exec(t.Context(), down)
	says(t, err, "0022 is not taken back")
}

// runsOn is runs from a later slice on.
func (l *Ledger) runsOn(t *testing.T, o owned, slice, minutes int) Hold {
	t.Helper()
	for ; slice*10 < minutes; slice++ {
		if _, err := l.Extend(t.Context(), o.id, o.ws, slice, slice*10+10, o.used(slice*10-5)); err != nil {
			t.Fatalf("slice %d: %v", slice, err)
		}
	}
	h, err := l.Close(t.Context(), o.id, o.ws, o.ran(minutes))
	if err != nil {
		t.Fatal(err)
	}
	return h
}
