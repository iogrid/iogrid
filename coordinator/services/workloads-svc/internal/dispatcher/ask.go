package dispatcher

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/store"
)

// told is what a Mac has heard with the last answer of this pod: the attempts that it has, and
// those among them that it was to begin.
type told struct{ active, handed []string }

// Off is what the owner of a Mac has switched off on the website and it has not done yet. Order 0: nothing.
type Off struct {
	Order     int64
	Platforms []string
}

// Ask is Poll for a Mac that can wait (a long poll): an answer with nothing new in it waits until there
// is something, or until ends. So an order goes to a free Mac at once, and a phone that is closed ends
// there at once, though the program of the Mac asks only every ten seconds. It holds no connection to
// the database while it waits. What its owner switches off is answered at once too, and again with each
// question until the Mac says that it is done. From the first time on it gets nothing new.
//
// What it does not see is what the Mac itself has decided meanwhile: m stays what it said when
// it asked. Whoever pauses his Mac may still get an order for as long as this question waits, and
// its program gives that back before anything begins. A newer program ends its question then.
func (d *D) Ask(ctx, until context.Context, m store.Mac) (active []string, handovers []Handover, off Off, err error) {
	// Before the first look, so that nothing falls in between.
	news, forget := d.Store.Watch(m.ProviderID)
	defer forget()
	for {
		if off, err = d.switchedOff(ctx, m); err != nil {
			break
		}
		its := m
		its.Renews = m.Renews || off.Order > 0
		active, handovers, err = d.Poll(ctx, its)
		if err != nil || off.Order > 0 || m.Protocol < minProtocol || d.isNew(who(m), active, handovers) {
			break
		}
		select {
		case <-news:
			continue
		case <-until.Done():
		}
		break
	}
	// Whoever has gone has not heard it, and the next question has to be answered at once.
	d.tell(who(m), active, handovers, err == nil && ctx.Err() == nil)
	return active, handovers, off, err
}

// who has asked: a computer may have one that asks for builds and phones, and one that asks for programs.
func who(m store.Mac) string { return m.ProviderID + " " + string(m.Part()) }

// switchedOff is for the one that asks for builds and phones: only that one can do it.
func (d *D) switchedOff(ctx context.Context, m store.Mac) (off Off, err error) {
	if m.Part() == store.PartPrograms {
		return off, nil
	}
	known, err := d.Store.Mac(ctx, m.ProviderID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return off, fmt.Errorf("what is switched off: %w", err)
	}
	known.OffDone = max(known.OffDone, m.OffDone)
	off.Order, off.Platforms = known.Off()
	return off, nil
}

// isNew reports whether the Mac does not know this answer yet. What another pod has told it counts as not known.
func (d *D) isNew(who string, active []string, handovers []Handover) bool {
	d.toldMu.Lock()
	defer d.toldMu.Unlock()
	last, ok := d.told[who]
	return !ok || !slices.Equal(slices.Sorted(slices.Values(active)), last.active) ||
		slices.ContainsFunc(handovers, func(h Handover) bool { return !slices.Contains(last.handed, h.Attempt.ID) })
}

func (d *D) tell(who string, active []string, handovers []Handover, heard bool) {
	d.toldMu.Lock()
	defer d.toldMu.Unlock()
	if !heard {
		delete(d.told, who)
		return
	}
	t := told{active: slices.Sorted(slices.Values(active))}
	for _, h := range handovers {
		t.handed = append(t.handed, h.Attempt.ID)
	}
	d.told[who] = t
}
