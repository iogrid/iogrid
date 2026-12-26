package builds

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit"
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
	// Runs are the ones that have used it, one by one: together they are Used. They are left out when the ledger
	// has booked one of them in between, because nobody can say here which one.
	Runs   []Run `json:"runs,omitempty"`
	Frozen bool  `json:"frozen"`
	// Prices are for a started minute of a build, or of a phone in the browser.
	Prices credit.Prices `json:"prices_per_minute,omitzero"`
}

// Run is what a build or a phone that runs has cost so far. The ledger has an entry for it only when it has ended, so without
// these the entries would not add up to the balance.
type Run struct {
	BuildID string `json:"build_id"`
	Phone   bool   `json:"phone,omitempty"`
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
	now := s.now()
	for _, b := range open {
		c, err := s.counts(ctx, b, now)
		if err != nil {
			return Balance{}, err
		}
		if minutes := b.used(c); minutes > 0 {
			// Without a time that counts it is what slices of the release before have charged, and it may have no Mac any more.
			r := Run{BuildID: b.ID, Phone: b.endless(), Since: b.SubmittedAt, Minutes: minutes, Amount: b.Hold.Price * credit.Amount(minutes)}
			if c != nil {
				r.Since = c.from
			}
			runs = append(runs, r)
			used += r.Amount
		}
	}
	if used > account.Reserved { // a charge that was booked in between
		used, runs = account.Reserved, nil
	}
	slices.SortFunc(runs, func(a, b Run) int { return b.Since.Compare(a.Since) }) // the newest first, as in the ledger
	return Balance{
		Balance: account.Available + account.Reserved - used, Available: account.Available,
		Reserved: account.Reserved, Used: used, Runs: runs, Frozen: account.Frozen, Prices: account.Prices,
	}, nil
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
