package server

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/vpn-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/uplink"
)

// holding is the store with what providers-svc knows about a computer. A computer that gets nothing new, because its owner has
// paused it or an administrator has stopped it by hand, is written down as "stopped" whatever it says
// of itself. Only a healthy one is given to a customer, so it gets no new connection, and those that it
// has go on. Before it is given to a customer it is asked for once more: it may be paused since its
// last report. What its internet connection counts as is written down with every report.
//
// A computer that may be no exit is written down as "offline", so that nobody gets it and no list has it, also when it said
// that it is one before that was asked.
type holding struct {
	store.Store
	held     func(providerID string) bool                      // by the last answer
	heldNow  func(ctx context.Context, providerID string) bool // by an answer of now
	uplinkOf func(providerID string) (uplink.Uplink, bool)     // by the last answer
	isExit   func(ctx context.Context, id uuid.UUID) (bool, error)
}

const (
	stopped = "stopped"
	offline = "offline"
)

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
	if err := h.Store.RegisterProvider(ctx, p); err != nil {
		return err
	}
	return h.noteUplink(ctx, p.ID)
}

func (h holding) UpdateProviderHealth(ctx context.Context, id uuid.UUID, status string, seen time.Time) error {
	if err := h.Store.UpdateProviderHealth(ctx, id, h.state(ctx, id, status), seen); err != nil {
		return err
	}
	return h.noteUplink(ctx, id)
}

// noteUplink leaves what is there when the last answer did not say it.
func (h holding) noteUplink(ctx context.Context, id uuid.UUID) error {
	if h.uplinkOf == nil {
		return nil
	}
	u, ok := h.uplinkOf(id.String())
	if !ok {
		return nil
	}
	return h.Store.SetUplink(ctx, id, u)
}

// first is the first computer that choose names and that may get something new.
func (h holding) first(ctx context.Context, choose func() (uuid.UUID, error)) (uuid.UUID, error) {
	for {
		id, err := choose()
		if err != nil {
			return uuid.Nil, err
		}
		exit, err := h.isExit(ctx, id)
		if err != nil {
			return uuid.Nil, fmt.Errorf("whose computer %v is: %w", id, err)
		}
		if exit && !h.isHeld(ctx, id) {
			return id, nil
		}
		is := stopped
		if !exit {
			is = offline
		}
		// Written down, so that choose names another one.
		if err := h.Store.UpdateProviderHealth(ctx, id, is, time.Now()); err != nil {
			return uuid.Nil, err
		}
	}
}

// ListRegions leaves out the computers that may be no exit. One of which nobody knows that now stays in the list: before
// somebody gets it, that is asked again.
func (h holding) ListRegions(ctx context.Context) ([]*store.RegionSummary, error) {
	ids, err := h.HealthyProviders(ctx)
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		if exit, err := h.isExit(ctx, id); err == nil && !exit {
			if err := h.Store.UpdateProviderHealth(ctx, id, offline, time.Now()); err != nil {
				return nil, err
			}
		}
	}
	return h.Store.ListRegions(ctx)
}

func (h holding) GetProvidersInRegion(ctx context.Context, region string) ([]*store.ProviderInfo, error) {
	all, err := h.Store.GetProvidersInRegion(ctx, region)
	return slices.DeleteFunc(all, func(p *store.ProviderInfo) bool { return h.isNone(ctx, p.ID) }), err
}

func (h holding) SelectTopProvidersInRegion(ctx context.Context, region string, limit int) ([]*store.ProviderProbe, error) {
	all, err := h.Store.SelectTopProvidersInRegion(ctx, region, limit)
	return slices.DeleteFunc(all, func(p *store.ProviderProbe) bool { return h.isNone(ctx, p.ProviderID) }), err
}

func (h holding) isNone(ctx context.Context, id uuid.UUID) bool {
	exit, err := h.isExit(ctx, id)
	return err == nil && !exit
}

func (h holding) SelectProviderForSession(ctx context.Context, region, kind string) (uuid.UUID, error) {
	return h.first(ctx, func() (uuid.UUID, error) { return h.Store.SelectProviderForSession(ctx, region, kind) })
}

func (h holding) SelectProviderAcrossRegions(ctx context.Context, kind, clientIP string, exclude ...uuid.UUID) (id uuid.UUID, region string, err error) {
	id, err = h.first(ctx, func() (one uuid.UUID, err error) {
		one, region, err = h.Store.SelectProviderAcrossRegions(ctx, kind, clientIP, exclude...)
		return one, err
	})
	return id, region, err
}

func (h holding) SelectAlternateProvider(ctx context.Context, region, kind string, exclude []uuid.UUID) (uuid.UUID, error) {
	return h.first(ctx, func() (uuid.UUID, error) { return h.Store.SelectAlternateProvider(ctx, region, kind, exclude) })
}
