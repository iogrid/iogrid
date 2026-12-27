package builds

import (
	"context"
	"fmt"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit"
	"github.com/iogrid/iogrid/coordinator/shared/phoneday"
)

// Spent is what an order has cost so far.
type Spent struct {
	Minutes int
	Amount  credit.Amount
}

// Spent says it for these orders of a workspace, by their ids: what the ledger has booked, and for one that runs what it has
// used until now, counted as for the balance. An order that took no credit is left out, and so is one of another workspace.
// It is for orders that are no phone of "My phones": each of their minutes has the one price.
func (s *Service) Spent(ctx context.Context, workspaceID string, ids []string) (map[string]Spent, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	holds, err := s.store.Holds(ctx, workspaceID, ids)
	if err != nil {
		return nil, fmt.Errorf("what orders have cost: %w", err)
	}
	all, now := make(map[string]Spent, len(holds)), s.now()
	for id, h := range holds {
		if !h.Open {
			all[id] = Spent{Minutes: h.ChargedMinutes, Amount: h.Charged - h.RefundedAmount}
			continue
		}
		b, err := s.store.Get(ctx, workspaceID, id)
		if err != nil {
			return nil, fmt.Errorf("what an order has cost: %w", err)
		}
		c, err := s.counts(ctx, b, now)
		if err != nil {
			return nil, err
		}
		if b.Hold == nil {
			continue
		}
		if !b.Hold.Open { // it was booked in between
			all[id] = Spent{Minutes: b.Hold.ChargedMinutes, Amount: b.Hold.Charged - b.Hold.RefundedAmount}
			continue
		}
		minutes := b.used(c)
		amount, _ := b.Hold.Used(minutes, time.Time{}, phoneday.Days{})
		all[id] = Spent{Minutes: minutes, Amount: amount}
	}
	return all, nil
}
