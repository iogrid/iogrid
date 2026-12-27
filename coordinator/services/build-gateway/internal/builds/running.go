package builds

import (
	"context"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit"
)

// Running is a build, a phone or a customer's program that runs on a computer now, as the owner of that
// computer reads it. It does not say who ordered it or what it is.
type Running struct {
	BuildID    string `json:"build_id"`
	ProviderID string `json:"provider_id"`
	Phone      bool   `json:"phone"`
	Program    bool   `json:"program,omitempty"`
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
		c, err := s.counts(ctx, b, now)
		if err != nil {
			return nil, err
		}
		if c != nil {
			r.Minutes = startedMinutes(c.ran())
		}
		if !r.Own && b.HoldsCredit() { // the hold does not know the owner in the first minutes
			r.Charged = b.Hold.Charge(b.used(c))
		}
		out = append(out, r)
	}
	return out, nil
}
