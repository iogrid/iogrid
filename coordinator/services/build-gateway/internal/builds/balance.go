package builds

import (
	"context"
	"fmt"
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
	Used   credit.Amount `json:"used,string"`
	Frozen bool          `json:"frozen"`
	// Prices are for a started minute of a build, or of a phone in the browser.
	Prices credit.Prices `json:"prices_per_minute,omitzero"`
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
	now := s.now()
	for _, b := range open {
		away, err := s.awayFor(ctx, b, now)
		if err != nil {
			return Balance{}, err
		}
		used += b.used(now, away)
	}
	used = min(used, account.Reserved) // a charge that was booked in between
	return Balance{
		Balance: account.Available + account.Reserved - used, Available: account.Available,
		Reserved: account.Reserved, Used: used, Frozen: account.Frozen, Prices: account.Prices,
	}, nil
}

// used is what an open hold is charged if b ends now, or for b as it ended. That is never less than
// what the slices of a phone have charged, and nothing more on somebody's own Mac.
func (b *Build) used(now time.Time, away time.Duration) credit.Amount {
	if !b.HoldsCredit() {
		return 0
	}
	minutes := b.Hold.EarnedMinutes
	if b.StartedAt != nil && !b.onOwnMac() && (b.Hold.End == "" || b.Hold.End == EndCharged) {
		if b.FinishedAt != nil {
			now = *b.FinishedAt
		}
		minutes = max(minutes, min(startedMinutes(now.Sub(*b.StartedAt)-away), b.Hold.ReservedMinutes))
	}
	return b.Hold.Price * credit.Amount(minutes)
}
