package ai

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/programs"
)

// A program on a Mac belongs to one customer at a time: what is left of the calls in its memory never meets another
// customer. For the next one iogridd begins a fresh program, which takes some seconds, and also when nothing has come
// for a minute (daemon/crates/workload-ai/src/gate.rs). So the door sends a workspace to the copy that it was at
// before, or to one that nobody has used, and to the copy of another one only when there is nothing else. There the
// call waits in line, and iogridd sees to it that the wait has an end.

// forWhom is the header by which iogridd tells the customers of a program apart.
const forWhom = "Iogrid-For"

// quiet is how long a program of iogridd stays that of its last customer when nothing comes.
const quiet = time.Minute

// mark is what stands in forWhom: the same for all calls of a workspace at a run, and another one at every other run. It
// does not say to the owner of the computer which workspace that is.
func mark(run, workspace string) string {
	sum := sha256.Sum256([]byte("iogrid-for\n" + run + "\n" + workspace))
	return hex.EncodeToString(sum[:16])
}

// seat is what the door knows of a copy.
type seat struct {
	open   map[string]int // the calls that each workspace has there now
	last   string         // the workspace whose call went there last
	at     time.Time      // when a call there was over last
	failed bool           // that call: the computer went away or its program broke
}

func (s seat) calls() (all int) {
	for _, n := range s.open {
		all += n
	}
	return all
}

// takes is whether one more call may go there. atOnce calls fill a copy, but not for a workspace that has none there:
// nobody is kept out by the calls of another one.
func (s seat) takes(workspace string, atOnce int) bool {
	return s.open[workspace] == 0 || s.calls() < atOnce
}

// rank is how well a copy suits a workspace, the best one first: one that is not another one's, then the one with the
// fewest calls, and of those the one where it was before. One that has just failed comes behind its equals.
func (s seat) rank(workspace string) []int {
	was := s.last == workspace || s.open[workspace] > 0
	rank := []int{0, s.calls(), 1}
	if !was && (len(s.open) > 0 || time.Since(s.at) < quiet) {
		rank[0] = 1
	}
	switch {
	case s.failed:
		rank[2] = 2
	case was:
		rank[2] = 0
	}
	return rank
}

// sit chooses one of the runs and counts the call there. ok is false when all of them are full.
func (d *Door) sit(workspace string, atOnce int, runs []programs.Run) (best programs.Run, ok bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	var rank []int
	for _, run := range runs {
		s := d.seats[run.ID]
		if !s.takes(workspace, atOnce) {
			continue
		}
		if r := s.rank(workspace); rank == nil || slices.Compare(r, rank) < 0 {
			best, rank = run, r
		}
	}
	if rank == nil {
		return best, false
	}
	s := d.seats[best.ID]
	if s.open == nil {
		s.open = map[string]int{}
	}
	s.open[workspace]++
	s.last = workspace
	d.seats[best.ID] = s
	return best, true
}

// leave is the end of a call that sit has counted.
func (d *Door) leave(run, workspace string, failed bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	s := d.seats[run]
	if s.open[workspace]--; s.open[workspace] <= 0 {
		delete(s.open, workspace)
	}
	s.at, s.failed = time.Now(), failed
	d.seats[run] = s
	for id, s := range d.seats {
		if len(s.open) == 0 && time.Since(s.at) >= quiet {
			delete(d.seats, id)
		}
	}
}
