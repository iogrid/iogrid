package auth

import (
	"context"
	"errors"
	"slices"

	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/ratelimit"
	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/store"
)

// WantsIn is the wish for an invitation. The other wishes are the names of what is not open yet.
const WantsIn = "invitation"

var (
	notOpenYet = []string{"vpn", "small", "box", "gpu", "home"}
	bringsHim  = []string{"", "phone", "mac", "both", "vpn"} // the first: he has not said
)

// The limits of the wishes. Those of a caller are the ones of the links.
const (
	wishesOfAMailbox = 20  // in an hour, however its address is spelled
	wishesInAll      = 500 // new ones in an hour, for whomever
)

// ErrNoWish refuses a wish that the website does not offer.
var ErrNoWish = errors.New("auth: this cannot be wished for")

// Wish writes down what somebody wants, who may be anybody and may have typed any address. So
// nothing is mailed to it, and nothing that he hears depends on whether the address is known,
// invited, or has asked before. A person reads the list and decides.
func (s *Service) Wish(ctx context.Context, typed, what, wants, sourceIP string) error {
	address, err := plainAddress(typed)
	if err != nil {
		return err
	}
	if (what != WantsIn || !slices.Contains(bringsHim, wants)) && (wants != "" || !slices.Contains(notOpenYet, what)) {
		return ErrNoWish
	}
	if s.reached(ctx, s.perCaller(DoorWish, sourceIP),
		ratelimit.Limit{Key: "ml:" + string(DoorWish) + ":mailbox:" + mailbox(address), Most: wishesOfAMailbox}) != "" {
		return store.ErrTooManyWishes
	}
	return s.Store.AddWish(ctx, store.Wish{Address: address, What: what, Wants: wants}, wishesInAll)
}

// ForgetWishes deletes what was left with an address, for a person who wants that, or because
// it is no wish of anybody.
func (s *Service) ForgetWishes(ctx context.Context, typed string) error {
	address, err := plainAddress(typed)
	if err == nil {
		_, err = s.Store.ForgetWishes(ctx, address)
	}
	return err
}

// WaitsFor names what we tell somebody of on the day it opens.
func (s *Service) WaitsFor(ctx context.Context, typed string) ([]string, error) {
	address, err := plainAddress(typed)
	if err != nil {
		return nil, err
	}
	return s.Store.WaitsFor(ctx, address)
}

// TakeWishBack ends one of these. Who may do it is checked by whoever calls: the address is that of a login.
func (s *Service) TakeWishBack(ctx context.Context, typed, what string) error {
	address, err := plainAddress(typed)
	if err != nil {
		return err
	}
	if !slices.Contains(notOpenYet, what) {
		return ErrNoWish
	}
	return s.Store.TakeWishBack(ctx, address, what)
}
