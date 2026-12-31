package server

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/vpn-svc/internal/store"
)

// holding is the store with one rule more: a computer that an administrator has stopped by hand is
// written down as "stopped" whatever it says of itself. Only a healthy one is given to a customer, so
// it gets no new connection, and those that it has go on.
type holding struct {
	store.Store
	held func(providerID string) bool
}

func (h holding) state(id uuid.UUID, says string) string {
	if h.held != nil && h.held(id.String()) {
		return "stopped"
	}
	return says
}

func (h holding) RegisterProvider(ctx context.Context, p *store.ProviderInfo) error {
	p.Status = h.state(p.ID, p.Status)
	return h.Store.RegisterProvider(ctx, p)
}

func (h holding) UpdateProviderHealth(ctx context.Context, id uuid.UUID, status string, seen time.Time) error {
	return h.Store.UpdateProviderHealth(ctx, id, h.state(id, status), seen)
}
