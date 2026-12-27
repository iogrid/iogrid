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

// MinutesSince says how many minutes phones of "My phones" were paid for since the day of each has begun (phoneday), by the ids of the phones: what
// the ledger has booked, and what the balance says of those that are open.
func (s *Service) MinutesSince(ctx context.Context, workspaceID string, begins map[string]time.Time, b Balance) (map[string]int, error) {
	if len(begins) == 0 {
		return nil, nil
	}
	var oldest time.Time
	for _, at := range begins {
		if oldest.IsZero() || at.Before(oldest) {
			oldest = at
		}
	}
	holds, err := s.store.PhoneHolds(ctx, workspaceID, oldest)
	if err != nil {
		return nil, fmt.Errorf("what phones have cost today: %w", err)
	}
	all, now := map[string]int{}, s.now()
	add := func(phone string, minutes int, until time.Time) {
		if at, is := begins[phone]; is && until.After(at) {
			all[phone] += min(minutes, startedMinutes(until.Sub(at))) // the others are of the day before
		}
	}
	for _, r := range b.Runs {
		delete(holds, r.BuildID) // it was booked in between
		add(r.PhoneID, r.Minutes, now)
	}
	for _, h := range holds {
		add(h.PhoneID, h.ChargedMinutes, *h.CountsUntil)
	}
	return all, nil
}
