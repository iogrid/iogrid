package builds

import (
	"context"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit"
)

// Running is a build or a phone that runs on a Mac now, as the owner of that Mac reads it. It does
// not say who ordered it or which app it is.
type Running struct {
	BuildID    string `json:"build_id"`
	ProviderID string `json:"provider_id"`
	Phone      bool   `json:"phone"`
	// Minutes counts the one that has begun. 0: none counts yet.
	Minutes int `json:"minutes"`
	// Charged is what its customer pays if it ends now, with what is booked already.
	Charged credit.Amount `json:"charged,string"`
	// Own: the owner of the Mac has ordered it himself, so nobody pays and he earns nothing.
	Own bool `json:"own"`
}

// RunningOn returns what runs on these Macs of an owner, the newest first. The minutes and the price
// are those of the customer's balance.
func (s *Service) RunningOn(ctx context.Context, owner string, macs []string) ([]Running, error) {
	found, err := s.store.ListRunningOn(ctx, macs)
	if err != nil {
		return nil, err
	}
	now := s.now()
	out := make([]Running, 0, len(found))
	for _, b := range found {
		r := Running{BuildID: b.ID, ProviderID: b.ProviderID, Phone: b.DemoID != "", Own: b.orderedBy(owner)}
		if b.StartedAt != nil {
			away, err := s.awayFor(ctx, b, now)
			if err != nil {
				return nil, err
			}
			r.Minutes = startedMinutes(now.Sub(*b.StartedAt) - away)
			if !r.Own { // the hold does not know the owner in the first minutes
				r.Charged = b.used(now, away)
			}
		}
		out = append(out, r)
	}
	return out, nil
}
