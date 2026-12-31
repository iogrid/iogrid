package server

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/vpn-svc/internal/store"
)

// holding is the store with one rule more: a computer that gets nothing new, because its owner has
// paused it or an administrator has stopped it by hand, is written down as "stopped" whatever it says
// of itself. Only a healthy one is given to a customer, so it gets no new connection, and those that it
// has go on. Before it is given to a customer it is asked for once more: it may be paused since its
// last report.
type holding struct {
	store.Store
	held    func(providerID string) bool                      // by the last answer
	heldNow func(ctx context.Context, providerID string) bool // by an answer of now
}

const stopped = "stopped"

func (h holding) state(ctx context.Context, id uuid.UUID, says string) string {
	// Whoever goes on is not kept waiting until the last answer is old.
	if h.held != nil && h.held(id.String()) && h.isHeld(ctx, id) {
		return stopped
	}
	return says
}

func (h holding) isHeld(ctx context.Context, id uuid.UUID) bool {
	return h.heldNow != nil && h.heldNow(ctx, id.String())
}

func (h holding) RegisterProvider(ctx context.Context, p *store.ProviderInfo) error {
	p.Status = h.state(ctx, p.ID, p.Status)
	return h.Store.RegisterProvider(ctx, p)
}

func (h holding) UpdateProviderHealth(ctx context.Context, id uuid.UUID, status string, seen time.Time) error {
	return h.Store.UpdateProviderHealth(ctx, id, h.state(ctx, id, status), seen)
}

// first is the first computer that choose names and that may get something new.
func (h holding) first(ctx context.Context, choose func() (uuid.UUID, error)) (uuid.UUID, error) {
	for {
		id, err := choose()
		if err != nil || !h.isHeld(ctx, id) {
			return id, err
		}
		// Written down, so that choose names another one.
		if err := h.Store.UpdateProviderHealth(ctx, id, stopped, time.Now()); err != nil {
			return uuid.Nil, err
		}
	}
}

func (h holding) SelectProviderForSession(ctx context.Context, region string) (uuid.UUID, error) {
	return h.first(ctx, func() (uuid.UUID, error) { return h.Store.SelectProviderForSession(ctx, region) })
}

func (h holding) SelectProviderAcrossRegions(ctx context.Context, clientIP string) (id uuid.UUID, region string, err error) {
	id, err = h.first(ctx, func() (one uuid.UUID, err error) {
		one, region, err = h.Store.SelectProviderAcrossRegions(ctx, clientIP)
		return one, err
	})
	return id, region, err
}

func (h holding) SelectAlternateProvider(ctx context.Context, region string, exclude []uuid.UUID) (uuid.UUID, error) {
	return h.first(ctx, func() (uuid.UUID, error) { return h.Store.SelectAlternateProvider(ctx, region, exclude) })
}
