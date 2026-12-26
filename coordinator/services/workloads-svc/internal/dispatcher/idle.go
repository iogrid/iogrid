package dispatcher

import (
	"context"
	"log/slog"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/store"
)

// A Mac can say that all is right with it, and still no order ever comes: its images are not those that customers ask for, or none of them
// starts there. Its owner shares it for nothing then, and nobody notices.

const (
	askedWithin = 7 * 24 * time.Hour // what customers have ordered in this time says what they will order
	askedAgain  = 10 * time.Minute   // so long one look at that holds
	heardWithin = 5 * time.Minute    // a Mac asks every ten seconds
	saidAgain   = 24 * time.Hour     // the line in our log about one Mac
)

// noOrder is what does not pass by itself, in the words for its owner. When the orders differ in that he reads the first one of noOrders. A Mac
// that builds without a virtual machine is not in it: the orders of its owner do come.
var (
	noOrders = []fit{cannotBuild, noRoom, oldProgram, oldMacOS}
	noOrder  = map[fit]string{
		cannotBuild: "no virtual machine starts on it with an image that it has; its program tries again by itself", // before 0.1.7 it did not say so
		noRoom:      "no order of the last 7 days could run with the images that it has",
		oldMacOS:    "its macOS is too old for all orders of the last 7 days",
		oldProgram:  "its program is too old for all orders",
	}
)

// NoOrderFor tells why no order can come to a Mac that says of itself that it can take one. It is empty if one can, if the Mac says itself what
// is wrong, and while nobody has ordered anything.
func (d *D) NoOrderFor(ctx context.Context, m store.Mac) (string, error) {
	if m.CannotBuild != "" {
		return "", nil
	}
	asked, err := d.askedFor(ctx)
	if err != nil {
		return "", err
	}
	found := map[fit]bool{}
	for _, w := range asked {
		for _, one := range w.AnyOf() {
			if !m.Takes(w.Platform()) {
				continue
			}
			f := d.fitsWith(m, w, one.Image)
			if noOrder[f] == "" {
				return "", nil // it fits, or will once something has ended
			}
			found[f] = true
		}
	}
	for _, f := range noOrders {
		if found[f] {
			return noOrder[f], nil
		}
	}
	return "", nil
}

// askedFor returns one build for each kind that customers have ordered lately. They are only for fitsWith.
func (d *D) askedFor(ctx context.Context) ([]*store.Workload, error) {
	d.askedMu.Lock()
	defer d.askedMu.Unlock()
	if now := d.now(); d.askedAt.IsZero() || now.Sub(d.askedAt) >= askedAgain {
		asked, err := d.Store.KindsOfBuilds(ctx, now.Add(-askedWithin))
		if err != nil {
			return nil, err
		}
		d.asked, d.askedAt = asked, now
	}
	return d.asked, nil
}

// SayIdle writes a line into our log for each Mac that asks for orders and can get none, once a day. Each replica does.
func (d *D) SayIdle(ctx context.Context) error {
	now := d.now()
	macs, err := d.Store.Macs(ctx, now.Add(-heardWithin))
	if err != nil {
		return err
	}
	for _, m := range macs {
		if now.Sub(d.saidIdle[m.ProviderID]) < saidAgain {
			continue
		}
		why, err := d.NoOrderFor(ctx, m)
		if err != nil {
			return err
		}
		if why != "" {
			d.saidIdle[m.ProviderID] = now
			d.Log.Warn("this Mac asks for orders and can get none: "+why, slog.String("provider_id", m.ProviderID), slog.Int("macos", int(m.MacOS)),
				slog.Any("images", m.Images), slog.Any("cannot_start", m.CannotStart), slog.String("cannot_fetch", m.CannotFetch))
		}
	}
	return nil
}
