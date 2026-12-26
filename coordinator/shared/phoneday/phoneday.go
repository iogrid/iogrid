// Package phoneday counts the day of a phone (docs/adr/0004-paying-for-builds.md, section 5):
// its first minutes have the full price, each further one a low price. The day begins with a
// minute that is paid for, not at midnight, and counts for the phone, over all its openings and
// on whatever Mac it runs.
//
// billing-svc charges by it and build-gateway says by it how long the credit lasts, so that a
// page never promises another number than the ledger books.
package phoneday

import (
	"slices"
	"time"
)

const (
	First  = 20             // minutes of a day at the full price
	Length = 24 * time.Hour // of a day
	inDay  = int(Length / time.Minute)
)

// Price is what a minute costs, in whole numbers of 0.000000001 GRID. Both are above 0.
type Price struct{ Full, Low int64 }

// Of is the price of so many minutes, of which so many are low.
func (p Price) Of(minutes, low int) int64 {
	return p.Full*int64(minutes-low) + p.Low*int64(low)
}

// Day is one day of a phone: when it began, and how many of its minutes had the full price.
type Day struct {
	Begins time.Time
	Full   int
}

// Days are the days of one phone, the oldest first. Two of them never overlap.
type Days []Day

// at finds the day of a minute that begins at t, or -1 if that minute begins a day. Minutes may
// be counted late, after those of a later opening: then a day may have begun already that would
// overlap with one from t on, and the minute belongs to that day.
func (d Days) at(t time.Time) int {
	return slices.IndexFunc(d, func(day Day) bool {
		return t.Before(day.Begins.Add(Length)) && day.Begins.Before(t.Add(Length))
	})
}

// take counts the minute that begins at t, and reports whether it has the full price.
func (d *Days) take(t time.Time) bool {
	i := d.at(t)
	if i < 0 {
		// The database keeps microseconds: a day that is read again is the same day.
		*d = append(*d, Day{Begins: t.Truncate(time.Microsecond), Full: 1})
		slices.SortFunc(*d, func(a, b Day) int { return a.Begins.Compare(b.Begins) })
		return true
	}
	if (*d)[i].Full >= First {
		return false
	}
	(*d)[i].Full++
	return true
}

// Count says how many of the minutes in a row from t on have the low price, and the days after
// them. No more than full of them have the full price: the others are low and begin no day.
func (d Days) Count(t time.Time, minutes, full int) (low int, after Days) {
	after = slices.Clone(d)
	for i := range minutes {
		if full > 0 && after.take(t.Add(time.Duration(i)*time.Minute)) {
			full--
		} else {
			low++
		}
	}
	return low, after
}

// Pays says how many minutes in a row from t on an amount pays for, at most so many.
func (d Days) Pays(p Price, t time.Time, minutes int, amount int64) int {
	days, paid := slices.Clone(d), 0
	for paid < minutes {
		now := t.Add(time.Duration(paid) * time.Minute)
		// After the last day that is known one day is like the other.
		if n := len(days); n == 0 || !now.Before(days[n-1].Begins.Add(Length)) {
			day := p.Of(inDay, inDay-First)
			if whole := min(amount/day, int64((minutes-paid)/inDay)); whole > 0 {
				amount -= whole * day
				paid += int(whole) * inDay
				days = nil
				continue
			}
		}
		price := p.Low
		if days.take(now) {
			price = p.Full
		}
		if amount < price {
			break
		}
		amount -= price
		paid++
	}
	return paid
}

// Left says how many minutes from t on have the full price before the low one counts, and when
// the day ends in which that is so. No day: the next minute begins one.
func (d Days) Left(t time.Time) (full int, ends *time.Time) {
	i := d.at(t)
	if i < 0 {
		return First, nil
	}
	end := d[i].Begins.Add(Length)
	return max(First-d[i].Full, 0), &end
}
