package phones

import (
	"context"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit"
	"github.com/iogrid/iogrid/coordinator/shared/phoneday"
)

// Cost is the price of a phone, in full before it is opened: the page only writes it out.
type Cost struct {
	// Price is that of the first minutes of its day, and Low of all others. They are the same as long as there is only one price.
	Price credit.Amount `json:"price_per_minute,string"`
	Low   credit.Amount `json:"low_price_per_minute,string"`
	// First is how many minutes of a day cost Price. Of the present day Left are left, until DayEnds. A day begins with the
	// first minute that is paid: before that there is no DayEnds.
	First   int        `json:"first_minutes"`
	Left    int        `json:"first_minutes_left"`
	DayEnds *time.Time `json:"day_ends_at,omitempty"`
	// Minutes is how long the credit is enough: for this phone, and for those that are open beside it. At most 90 days.
	Minutes int `json:"minutes"`
	// Free: it is open on a Mac of its owner, where its minutes cost nothing.
	Free bool `json:"free,omitempty"`
	// Storage is what its saved data costs a day, and GB as what it counts. Both are 0 as long as there is none.
	Storage credit.Amount `json:"storage_per_day,string"`
	GB      int64         `json:"storage_gb"`
	// GBDay is what each started GB costs.
	GBDay credit.Amount `json:"gb_day,string"`
	// UsedMinutes and Used are those of its present opening.
	UsedMinutes int           `json:"used_minutes,omitempty"`
	Used        credit.Amount `json:"used,omitempty,string"`
	// DayMinutes and Day are those of all its openings since its present day has begun. Only the list for a program has them.
	DayMinutes int           `json:"day_minutes,omitempty"`
	Day        credit.Amount `json:"day,omitempty,string"`
}

// Together is what all open phones of a workspace cost that are not on a Mac of their owner, those of demo links, too.
type Together struct {
	Phones  int           `json:"phones"`
	Price   credit.Amount `json:"price_per_minute,string"` // of the next minute
	Minutes int           `json:"minutes"`                 // as Cost.Minutes
}

// costs sets the Cost of each phone, and returns that of a new one, by platform, and of the open ones together. There is none
// where billing-svc does not say a price, and for a phone that is open since before phones had two prices.
func costs(all []Phone, platforms []string, b builds.Balance, now time.Time) (fresh map[string]Cost, together *Together) {
	byPhone, older := map[string]builds.OpenPhone{}, false
	for _, o := range b.Open {
		if o.Ended { // it is only being saved: its price is that of the next opening
			continue
		}
		older = older || o.PhoneID == ""
		byPhone[o.PhoneID] = o
		if o.Free {
			continue
		}
		if together == nil {
			together = &Together{Minutes: b.Lasts()}
		}
		together.Phones++
		together.Price += credit.Amount(o.Next.Cost(1))
	}
	cost := func(p phoneday.Phone) Cost {
		c := Cost{Price: credit.Amount(p.Price.Full), Low: credit.Amount(p.Price.Low), First: phoneday.First, GBDay: b.Phones.GBDay}
		c.Left, c.DayEnds = p.Days.Left(p.From)
		return c
	}

	for i := range all {
		p := &all[i]
		one, known := b.Phone(p.Platform, p.ID, now)
		o, isOpen := byPhone[p.ID]
		if !known || p.State == Deleted || p.State == Running && !isOpen && older {
			continue
		}
		var c Cost
		switch {
		case isOpen && o.Free:
			c = cost(one)
			c.Free = true
		case isOpen:
			c = cost(o.Next)
			c.Minutes = together.Minutes
		default:
			c = cost(one)
			c.Minutes = b.Lasts(one)
		}
		if isOpen {
			for _, r := range b.Runs {
				if r.BuildID == o.BuildID {
					c.UsedMinutes, c.Used = r.Minutes, r.Amount
				}
			}
		}
		if p.Keeps && p.Data != nil {
			c.GB = phoneday.StartedGB(p.Data.Bytes)
			c.Storage = b.Phones.GBDay * credit.Amount(c.GB)
			if p.UnpaidSince != nil && !b.Frozen && b.Available >= c.Storage {
				p.UnpaidSince = nil // there is credit again: it is paid within minutes
			}
		}
		p.Cost = &c
	}
	fresh = map[string]Cost{}
	for _, platform := range platforms {
		if one, known := b.Phone(platform, "", now); known {
			c := cost(one)
			c.Minutes = b.Lasts(one)
			fresh[platform] = c
		}
	}
	return fresh, together
}

// costsToday adds to the cost of each phone what it has cost since its day has begun.
func (s *Service) costsToday(ctx context.Context, workspaceID string, all []Phone, b builds.Balance) error {
	begins := map[string]time.Time{}
	for _, p := range all {
		if p.Cost != nil && p.Cost.DayEnds != nil {
			begins[p.ID] = p.Cost.DayEnds.Add(-phoneday.Length)
		}
	}
	minutes, err := s.builds.MinutesSince(ctx, workspaceID, begins, b)
	if err != nil {
		return err
	}
	for i := range all {
		if c := all[i].Cost; c != nil && c.DayEnds != nil {
			full := c.First - c.Left // so many had the first price, whatever was booked while this was read
			c.DayMinutes = max(minutes[all[i].ID], full)
			c.Day = credit.Amount(phoneday.Price{Full: int64(c.Price), Low: int64(c.Low)}.Of(c.DayMinutes, c.DayMinutes-full))
		}
	}
	return nil
}
