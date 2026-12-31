package dispatcher

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/providerauth"
)

// ErrNotRemoved is returned by Release for a machine that its owner still has.
var ErrNotRemoved = errors.New("dispatcher: its owner has not removed the machine")

// Removed reports whether the owner of a machine has removed it from his account. If nobody can
// say so now, it is not: its key, which is asked for as well, decides then.
func (d *D) Removed(ctx context.Context, providerID string) bool {
	t, err := d.trust(ctx, providerID)
	return err == nil && t.Removed
}

// Allowed says whether the stream of a machine may stay, and whether it gets new traffic. It may not
// stay when the owner has removed the machine, or when it has to get a new version of our program
// at once (docs/adr/0012). If it has to get one before it takes new orders, or its owner or an administrator
// lets it rest, what it has goes on. If nobody can say it now, it stays, and what held it back last goes on to.
//
// A stream that is still here of the program that was there before the machine was set up again ends now: Register
// would give the new one what the old one could do, and its owner has said yes to nothing of that there.
func (d *D) Allowed(ctx context.Context, providerID string) (stays, takesNew bool) {
	t, err := d.trust(ctx, providerID)
	if c := d.ConnectionByProviderID(providerID); err == nil && c != nil && c.ofBefore(ctx, t) {
		d.Drop(c)
	}
	return err != nil || !t.Removed && !t.Cut, t.nothingNew() == ""
}

// LimitNow is the limit of a machine whose stream opens. If nobody can say it now, the machine may do
// nothing until Check has heard it.
func (d *D) LimitNow(ctx context.Context, providerID string) providerauth.Limit {
	limit, err := d.limit(ctx, providerID)
	if err != nil {
		d.Log.Warn("not known what the machine may do", slog.String("provider_id", providerID), slog.String("error", err.Error()))
		return providerauth.Limit{}
	}
	return limit
}

func (d *D) limit(ctx context.Context, providerID string) (providerauth.Limit, error) {
	if d.Limit == nil {
		return nil, nil
	}
	return d.Limit(ctx, providerID)
}

// Check is Allowed and LimitNow for a stream that is open. If nobody can say it now, all stays as it is. It also ends
// the stream of the program from before.
func (d *D) Check(ctx context.Context, c *Connection) (stays bool) {
	if limit, err := d.limit(ctx, c.ProviderID); err == nil {
		d.mu.Lock()
		c.Limit = limit
		d.mu.Unlock()
	}
	t, err := d.trust(ctx, c.ProviderID)
	if err != nil {
		return true
	}
	if t.Removed || t.Cut || c.ofBefore(ctx, t) {
		d.Drop(c)
		return false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	c.NothingNew = t.nothingNew() != ""
	return true
}

// ofBefore: the stream is of a program whose key does not count any more. Its credential is asked for beside the time,
// because a cache lets the old key in for up to a minute after the machine was set up again.
func (c *Connection) ofBefore(ctx context.Context, t Trust) bool {
	return c.connectedAt.Before(t.SetUpAt) || c.Counts != nil && !c.Counts(ctx)
}

// Release takes everything from a machine that its owner has removed. gateway-bff calls it right
// after the removal, and each later poll of the machine does it again:
//
//   - Its stream ends, so it gets no new traffic.
//   - A build goes back into the queue, or ends free if it came back before: see takeAway.
//   - A customer's program goes on elsewhere, as if the machine had gone away.
//   - A phone in use ends. The one who had it pays the minutes until now, and the owner gets his
//     share of them. A phone that has not begun gets another Mac.
//   - Where it was is forgotten: its address, its country, and the hours in which it was there.
//
// The machine learns it with its next poll, which names no attempt any more, and deletes its
// virtual machines.
func (d *D) Release(ctx context.Context, providerID string) error {
	t, err := d.trust(ctx, providerID)
	if err != nil {
		return err
	}
	if !t.Removed {
		return ErrNotRemoved
	}
	return d.takenOut(ctx, providerID)
}

func (d *D) takenOut(ctx context.Context, providerID string) error {
	if err := d.release(ctx, providerID, "the owner of the %s has taken it out of ioGrid"); err != nil {
		return err
	}
	// Last: the copies of a program that it still has are kept apart by the address.
	return d.Store.ForgetPlace(ctx, providerID)
}

// release takes everything from a machine. why is for its customers: %s is "Mac" or "machine".
func (d *D) release(ctx context.Context, providerID, why string) error {
	if c := d.ConnectionByProviderID(providerID); c != nil {
		d.Drop(c)
	}
	live, err := d.Store.DeliverAssignments(ctx, providerID, store.PartAll, nil)
	if err != nil {
		return err
	}
	return d.takeAll(ctx, live, why)
}

// setUpAgain takes away what a machine got before it was set up again, and returns the rest of live. The new program
// polls under the same id, so without this a build of the one before would wait until its time is over.
func (d *D) setUpAgain(ctx context.Context, providerID string, t Trust, live []*store.Assignment) (rest []*store.Assignment, err error) {
	if c := d.ConnectionByProviderID(providerID); c != nil && c.connectedAt.Before(t.SetUpAt) {
		d.Drop(c)
	}
	var old []*store.Assignment
	for _, a := range live {
		if a.DeliveredAt.Before(t.SetUpAt) {
			old = append(old, a)
		} else {
			rest = append(rest, a)
		}
	}
	return rest, d.takeAll(ctx, old, "the %s was set up again")
}

// takeAll takes these attempts from their machine.
func (d *D) takeAll(ctx context.Context, live []*store.Assignment, why string) error {
	var failed error
	for _, a := range live {
		w, err := d.Store.GetWorkload(ctx, a.WorkloadID)
		if err != nil {
			failed = errors.Join(failed, err)
			continue
		}
		why := fmt.Sprintf(why, w.Host())
		if !w.Demo() || a.LatestStatus != store.StatusRunning {
			d.takeAway(ctx, w, a, why)
			continue
		}
		if err := d.Report(ctx, w.ID, a.ID, store.StatusFailed, why, &store.Result{ExitCode: -1}); err != nil {
			failed = errors.Join(failed, err)
			continue
		}
		// Somebody looks at this phone. Without this call he learns it when the build-gateway asks next.
		if id := w.Labels["build_id"]; id != "" && d.Tell != nil {
			if err := d.Tell(ctx, id, a.ProviderID, string(store.StatusFailed), why, -1); err != nil {
				d.Log.Warn("end of a phone not passed on", slog.String("workload_id", w.ID), slog.String("error", err.Error()))
			}
		}
	}
	return failed
}

// Drop ends the stream of a home that is not to have one any more: it gets nothing new, and its
// handler ends the open tunnels.
func (d *D) Drop(c *Connection) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.connections[c.ProviderID] == c {
		delete(d.connections, c.ProviderID)
	}
	select {
	case <-c.dropped:
	default:
		close(c.dropped)
	}
}

// Dropped is closed by Drop.
func (c *Connection) Dropped() <-chan struct{} { return c.dropped }
