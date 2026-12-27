package builds

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit"
	"github.com/iogrid/iogrid/coordinator/shared/phoneday"
)

// Balance is the credit of a workspace at this moment.
type Balance struct {
	// Balance is what the workspace owns: Available and Reserved without Used.
	Balance credit.Amount `json:"balance,string"`
	// Available pays for the next order.
	Available credit.Amount `json:"available,string"`
	// Reserved is kept back for the builds and phones that wait or run.
	Reserved credit.Amount `json:"reserved,string"`
	// Used is what they have used of Reserved so far. It is charged when they end.
	Used credit.Amount `json:"used,string"`
	// ProgramsUsed is the part of Used that is of the customer's programs, up to the last slice of each. Their routes
	// have more of them.
	ProgramsUsed credit.Amount `json:"programs_used,omitempty,string"`
	// Runs are the others that have used it, one by one: together with the programs they are Used. They are left out when the ledger
	// has booked one of them in between, because nobody can say here which one.
	Runs   []Run `json:"runs,omitempty"`
	Frozen bool  `json:"frozen"`
	// Prices are for a started minute of a build, or of a phone in the browser.
	Prices credit.Prices `json:"prices_per_minute,omitzero"`
	// Phones is what else is to be known for the price of a phone of "My phones", with the minutes of Runs in their days,
	// and Open are all phones that run. The list of the phones says what follows for each one.
	Phones credit.Phones `json:"-"`
	Open   []OpenPhone   `json:"-"`
	// Minutes is how long it is enough for phones.
	Minutes Lasting `json:"minutes,omitzero"`
}

// Lasting is how many minutes the credit of a workspace is enough for, at most 90 days.
type Lasting struct {
	// Open is for all phones together that are open and cost something. It is nil while there is none.
	Open *int `json:"open,omitempty"`
	// Phone is for one beside them that has not been open today.
	Phone int `json:"phone"`
}

// longest is where the minutes of a credit end: nobody counts further than 90 days.
const longest = 90 * 24 * 60

// OpenPhone is a phone in the browser that runs, or starts: one of "My phones", or of a demo link.
type OpenPhone struct {
	BuildID, PhoneID string // a demo link has no PhoneID
	// Free: it runs on a Mac of its owner.
	Free bool
	// Ended: somebody has closed it, and its order goes on only until its data is saved. It has no minutes any more, and what is
	// held for it comes back.
	Ended bool
	// Next is what its minutes cost from the next one on, and Held is what is kept back for them already.
	Next phoneday.Phone
	Held credit.Amount
}

// Run is what a build or a phone that runs has cost so far. The ledger has an entry for it only when it has ended, so without
// these the entries would not add up to the balance.
type Run struct {
	BuildID string `json:"build_id"`
	Phone   bool   `json:"phone,omitempty"`
	PhoneID string `json:"-"` // of "My phones"
	// Since is when it began to cost something.
	Since   time.Time     `json:"since"`
	Minutes int           `json:"minutes"`
	Amount  credit.Amount `json:"amount,string"`
}

// Balance returns the credit of a workspace. It goes down with each minute that a build or a
// phone runs, not only when billing-svc books it.
func (s *Service) Balance(ctx context.Context, workspaceID string) (Balance, error) {
	// The ones that run, however old they are, and the ones that have just ended and whose
	// charge is still on its way.
	open := map[string]*Build{}
	for _, status := range []Status{StatusRunning, ""} {
		found, err := s.store.List(ctx, workspaceID, status, s.limits.List)
		if err != nil {
			return Balance{}, fmt.Errorf("list the builds of a balance: %w", err)
		}
		for _, b := range found {
			open[b.ID] = b
		}
	}
	ask, cancel := context.WithTimeout(ctx, billingWait)
	defer cancel()
	account, err := s.credit.Account(ask, workspaceID)
	if err != nil {
		return Balance{}, fmt.Errorf("%w: %w", ErrBillingUnavailable, err)
	}
	var used credit.Amount
	var runs []Run
	var goesOn []OpenPhone
	phones, now := account.Phones, s.now()
	// The oldest first: two openings of one phone share its day, and the one before may have ended a moment ago.
	for _, b := range slices.SortedFunc(maps.Values(open), func(a, b *Build) int {
		return cmp.Or(a.SubmittedAt.Compare(b.SubmittedAt), strings.Compare(a.ID, b.ID))
	}) {
		c, err := s.counts(ctx, b, now)
		if err != nil {
			return Balance{}, err
		}
		var amount credit.Amount
		minutes, next := b.used(c), now
		if minutes > 0 {
			// Without a time that counts it is what slices of the release before have charged, and it may have no Mac any more.
			r, from := Run{BuildID: b.ID, Phone: b.endless(), PhoneID: b.Hold.PhoneID, Since: b.SubmittedAt, Minutes: minutes}, b.SubmittedAt
			if c != nil {
				r.Since, from = c.from, c.from.Add(c.away)
			}
			var days phoneday.Days
			amount, days = b.Hold.Used(minutes, from, phones.Of(b.Hold.PhoneID))
			phones, next = phones.With(b.Hold.PhoneID, days), from.Add(time.Duration(minutes)*time.Minute)
			r.Amount = amount
			runs = append(runs, r)
			used += amount
		}
		if b.endless() && b.FinishedAt == nil && b.Hold != nil {
			ended, err := s.closed(ctx, b)
			if err != nil {
				return Balance{}, err
			}
			p := OpenPhone{BuildID: b.ID, PhoneID: b.Hold.PhoneID, Free: b.onOwnMac(), Ended: ended}
			if !p.Free {
				p.Next = phoneday.Phone{Price: b.Hold.Prices(), Days: phones.Of(b.Hold.PhoneID), From: next}
			}
			if b.HoldsCredit() {
				p.Held = max(0, b.Hold.Reserved-amount)
			}
			goesOn = append(goesOn, p)
		}
	}
	if most := account.Reserved - account.ProgramsUsed; used > most { // a charge that was booked in between
		used, runs = most, nil
	}
	used += account.ProgramsUsed
	slices.SortFunc(runs, func(a, b Run) int { return b.Since.Compare(a.Since) }) // the newest first, as in the ledger
	b := Balance{
		Balance: account.Available + account.Reserved - used, Available: account.Available,
		Reserved: account.Reserved, Used: used, ProgramsUsed: account.ProgramsUsed, Runs: runs, Frozen: account.Frozen, Prices: account.Prices, Phones: phones, Open: goesOn,
	}
	b.Minutes = b.lasting(now)
	return b, nil
}

// Lasts is for how many minutes the credit is enough for the phones that are open and for those beside them.
func (b Balance) Lasts(beside ...phoneday.Phone) int {
	money, phones := b.Available, slices.Clone(beside)
	for _, o := range b.Open {
		if o.Free {
			continue
		}
		money += o.Held
		if !o.Ended {
			phones = append(phones, o.Next)
		}
	}
	if b.Frozen || len(phones) == 0 {
		return 0
	}
	return phoneday.Together(phones, longest, int64(money))
}

// Phone is what the minutes of a phone of "My phones" cost when it is opened at from. Without an id it is a new one.
// Nobody knows it for a platform that has no price.
func (b Balance) Phone(platform, id string, from time.Time) (p phoneday.Phone, known bool) {
	full := b.Prices.Android
	if platform == PlatformIOS {
		full = b.Prices.IOS
	}
	low := b.Phones.LowPrice
	if low == 0 { // a billing-svc that knows only one price
		low = full
	}
	return phoneday.Phone{Price: phoneday.Price{Full: int64(full), Low: int64(low)}, Days: b.Phones.Of(id), From: from}, full > 0
}

// lasting is Minutes. A phone beside is counted at the platform that costs more: then it is true for both.
func (b Balance) lasting(now time.Time) (l Lasting) {
	if slices.ContainsFunc(b.Open, func(o OpenPhone) bool { return !o.Free && !o.Ended }) {
		l.Open = new(b.Lasts())
	}
	platform := PlatformIOS
	if b.Prices.Android > b.Prices.IOS {
		platform = PlatformAndroid
	}
	if p, known := b.Phone(platform, "", now); known {
		l.Phone = b.Lasts(p)
	}
	return l
}

// used is how many minutes an open hold is charged if b ends now, or for b as it ended, for the time that counts. That is never less than
// what the slices of a phone have charged, and nothing more on somebody's own Mac.
func (b *Build) used(c *counted) int {
	if !b.HoldsCredit() {
		return 0
	}
	minutes := b.Hold.EarnedMinutes
	if c != nil && !b.onOwnMac() && (b.Hold.End == "" || b.Hold.End == EndCharged) {
		minutes = max(minutes, min(startedMinutes(c.ran()), b.Hold.ReservedMinutes))
	}
	return minutes
}
