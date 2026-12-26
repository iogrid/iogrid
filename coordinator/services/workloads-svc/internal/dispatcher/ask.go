package dispatcher

import (
	"context"
	"slices"

	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/store"
)

// told is what a Mac has heard with the last answer of this pod: the attempts that it has, and
// those among them that it was to begin.
type told struct{ active, handed []string }

// Ask is Poll for a Mac that can wait (a long poll): an answer with nothing new in it waits until there
// is something, or until ends. So an order goes to a free Mac at once, and a phone that is closed ends
// there at once, though the program of the Mac asks only every ten seconds. It holds no connection to
// the database while it waits.
//
// What it does not see is what the Mac itself has decided meanwhile: m stays what it said when
// it asked. Whoever pauses his Mac may still get an order for as long as this question waits.
func (d *D) Ask(ctx, until context.Context, m store.Mac) (active []string, handovers []Handover, err error) {
	// Before the first look, so that nothing falls in between.
	news, forget := d.Store.Watch(m.ProviderID)
	defer forget()
	for {
		active, handovers, err = d.Poll(ctx, m)
		if err != nil || m.Protocol < minProtocol || d.isNew(m.ProviderID, active, handovers) {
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
	d.tell(m.ProviderID, active, handovers, err == nil && ctx.Err() == nil)
	return active, handovers, err
}

// isNew reports whether the Mac does not know this answer yet. What another pod has told it counts as not known.
func (d *D) isNew(mac string, active []string, handovers []Handover) bool {
	d.toldMu.Lock()
	defer d.toldMu.Unlock()
	last, ok := d.told[mac]
	return !ok || !slices.Equal(slices.Sorted(slices.Values(active)), last.active) ||
		slices.ContainsFunc(handovers, func(h Handover) bool { return !slices.Contains(last.handed, h.Attempt.ID) })
}

func (d *D) tell(mac string, active []string, handovers []Handover, heard bool) {
	d.toldMu.Lock()
	defer d.toldMu.Unlock()
	if !heard {
		delete(d.told, mac)
		return
	}
	t := told{active: slices.Sorted(slices.Values(active))}
	for _, h := range handovers {
		t.handed = append(t.handed, h.Attempt.ID)
	}
	d.told[mac] = t
}
