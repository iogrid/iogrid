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
	"sort"
	"time"
)

const (
	First  = 20             // minutes of a day at the full price
	Length = 24 * time.Hour // of a day
	// Told is up to which age billing-svc tells build-gateway every day: a minute that is not
	// charged yet belongs to a day that began up to one Length before it, and is itself hardly
	// older than a slice. Where nobody knows whose Mac a phone runs on, none of its minutes is
	// charged before its end: of a phone that is open longer it tells the older days too, from one
	// Length before its opening.
	Told = 2 * Length
)

// StartedGB is how many GB began in so many bytes: each costs one amount a day as long as the
// data of a phone is kept. It is the GB of the pages, 1024 MB.
func StartedGB(bytes int64) int64 { return (bytes + 1<<30 - 1) >> 30 }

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
	i := sort.Search(len(d), func(i int) bool { return t.Before(d[i].Begins.Add(Length)) })
	if i < len(d) && d[i].Begins.Before(t.Add(Length)) {
		return i
	}
	return -1
}

// Count says how many of the minutes in a row from t on have the low price, and the days after
// them. No more than full of them have the full price: the others are low and begin no day.
func (d Days) Count(t time.Time, minutes, full int) (low int, after Days) {
	after = slices.Clone(d)
	for minutes > 0 && full > 0 {
		i := after.at(t)
		if i < 0 {
			// The database keeps microseconds: a day that is read again is the same day.
			after = append(after, Day{Begins: t.Truncate(time.Microsecond)})
			slices.SortFunc(after, func(a, b Day) int { return a.Begins.Compare(b.Begins) })
			i = after.at(t)
		}
		// Those that begin in this day: first the ones at the full price, as many as it still has.
		n := int((after[i].Begins.Add(Length).Sub(t) + time.Minute - 1) / time.Minute)
		n = min(n, minutes)
		paid := max(0, min(n, full, First-after[i].Full))
		after[i].Full += paid
		full -= paid
		low += n - paid
		minutes -= n
		t = t.Add(time.Duration(n) * time.Minute)
	}
	return low + minutes, after
}

// Pays says how many minutes in a row from t on an amount pays for, at most so many.
func (d Days) Pays(p Price, t time.Time, minutes int, amount int64) int {
	return Together([]Phone{{Price: p, Days: d, From: t}}, minutes, amount)
}

// Phone is one that runs from its next minute on, which begins at From.
type Phone struct {
	Price Price
	Days  Days
	From  time.Time
}

// Cost is the price of its next minutes.
func (p Phone) Cost(minutes int) int64 {
	low, _ := p.Days.Count(p.From, minutes, minutes)
	return p.Price.Of(minutes, low)
}

// Together says how many minutes an amount pays for when all these phones run side by side, at
// most so many.
func Together(phones []Phone, minutes int, amount int64) int {
	return sort.Search(minutes, func(paid int) bool {
		var cost int64
		for _, p := range phones {
			cost += p.Cost(paid + 1)
		}
		return cost > amount
	})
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
