package ai

import (
	"context"
	"maps"
	"net/http"
	"slices"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/programs"
)

// What the passes need of this door (docs/contracts/direct-v1.md): a customer who talks to a computer directly is let in
// by the same rules as one whose call goes through us, and hears the same words when he is not.

// No is a call that is refused.
type No = failure

// Refused is a No with its own words. again is when it is worth to come back; 0: that is not said.
func Refused(status int, code, message string, again time.Duration) *No {
	return &No{status: status, code: code, message: message, again: again}
}

// Through says that the same call can still be made over our server.
func (f *failure) Through(yes bool) *No {
	no := *f
	no.through = yes
	return &no
}

// Write is the answer to the customer.
func (f *failure) Write(w http.ResponseWriter) { f.write(w) }

// RefusedBy is what the customer hears when the ledger says no, or does not answer.
func RefusedBy(err error) *No { return refusedBy(err) }

// Caller is whose key it is, when the customer may have answers and has something to pay with.
func (d *Door) Caller(r *http.Request) (auth.Identity, *No) { return d.caller(r) }

// Place is a copy of a model that the calls of a customer may go to.
type Place struct {
	Run, Provider, Owner string
	For                  string // the mark of the customer there, see mark
}

// Places are the copies of a model that the calls of a customer may go to now, the best one first. passes says how many
// doors of each workspace have a pass to these runs: each counts as one call in the order, and keeps nobody out. A door
// with a pass may be idle, and the computer itself says no when it has too much to do.
func (d *Door) Places(ctx context.Context, who auth.Identity, model string, passes func(ctx context.Context, runs []string) (map[string]map[string]int, error)) ([]Place, *No) {
	m, _ := find(model)
	m, no := d.model(model, m.Kind)
	if no != nil {
		return nil, no
	}
	runs, owners, no := d.fit(ctx, call{who: who, model: m}, nil)
	if no != nil {
		return nil, no
	}
	var ids []string
	for _, run := range runs {
		ids = append(ids, run.ID)
	}
	standing, err := passes(ctx, ids)
	if err != nil {
		d.Logger.ErrorContext(ctx, "the passes that stand are not known, so no other one is given out", "error", err.Error())
		return nil, noLedger
	}
	ranks := map[string][]int{}
	d.mu.Lock()
	for _, run := range runs {
		s := d.seats[run.ID]
		if !s.takes(who.WorkspaceID, m.AtOnce) {
			continue
		}
		open := maps.Clone(s.open)
		if open == nil {
			open = map[string]int{}
		}
		for workspace, n := range standing[run.ID] {
			open[workspace] += n
		}
		s.open = open
		ranks[run.ID] = s.rank(who.WorkspaceID)
	}
	d.mu.Unlock()
	if len(ranks) == 0 {
		return nil, full
	}
	runs = slices.DeleteFunc(runs, func(r programs.Run) bool { return ranks[r.ID] == nil })
	slices.SortStableFunc(runs, func(a, b programs.Run) int { return slices.Compare(ranks[a.ID], ranks[b.ID]) })
	var places []Place
	for _, run := range runs {
		places = append(places, Place{Run: run.ID, Provider: run.ProviderID, Owner: owners[run.ID], For: mark(run.ID, who.WorkspaceID)})
	}
	return places, nil
}
