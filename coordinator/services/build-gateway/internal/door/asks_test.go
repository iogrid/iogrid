package door

import (
	"context"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/line"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/programs"
)

func (w *world) Any() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.ContainsFunc(slices.Collect(maps.Values(w.homes)), func(h *home) bool { return h != nil })
}

// book is what is written down of the answers.
type book struct {
	mu   sync.Mutex
	runs []programs.Asked
	good map[string][]time.Time
	bad  map[string][]time.Time
}

func (b *book) Asked(context.Context) ([]programs.Asked, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.runs), nil
}

func (b *book) Answered(_ context.Context, id string, at time.Time) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.good[id] = append(b.good[id], at)
	return nil
}

func (b *book) Unanswered(_ context.Context, id string, at time.Time) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.bad[id] = append(b.bad[id], at)
	return nil
}

// asker is one whose time the test makes.
func (w *world) asker(runs ...programs.Asked) (*Asker, *book, func(time.Duration)) {
	b := &book{runs: runs, good: map[string][]time.Time{}, bad: map[string][]time.Time{}}
	a := NewAsker(slog.New(slog.DiscardHandler), b, w)
	var mu sync.Mutex
	at := time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC)
	a.now = func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return at
	}
	return a, b, func(d time.Duration) {
		for ; d > 0; d -= asksEvery {
			mu.Lock()
			at = at.Add(asksEvery)
			mu.Unlock()
			a.pass(w.t.Context()).Wait()
		}
	}
}

func (b *book) has(t *testing.T, what, run string, good, bad int) {
	t.Helper()
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.good[run]) != good || len(b.bad[run]) != bad {
		t.Errorf("%s: %d good answers and %d without one, want %d and %d", what, len(b.good[run]), len(b.bad[run]), good, bad)
	}
	b.good[run], b.bad[run] = nil, nil
}

// A program that answers is asked once a minute on its path for ready, one that does not every few seconds. What is no
// fault of the computer or of the program is written down nowhere.
func TestWhichProgramsAnswer(t *testing.T) {
	var mu sync.Mutex
	status, asked := http.StatusOK, map[string]int{}
	w := newWorld(t, func(out http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		asked[r.Method+" "+r.URL.String()]++
		out.WriteHeader(status)
	})
	says := func(s int) {
		mu.Lock()
		status = s
		mu.Unlock()
	}
	w.homes = map[string]*home{"one": {}, "two": {}}
	a, b, goes := w.asker(programs.Asked{Run: programs.Run{ID: "r1", ProviderID: "one"}, Ready: "/ready?x=1"},
		programs.Asked{Run: programs.Run{ID: "r2", ProviderID: "two"}})

	goes(5 * time.Minute)
	b.has(t, "with a path for ready", "r1", 5, 0)
	b.has(t, "without one", "r2", 5, 0)
	if asked["GET /ready?x=1"] != 5 || asked["GET /"] != 5 || len(asked) != 2 {
		t.Errorf("asked was %v", asked)
	}

	// Without a path every answer shows that requests get in. With one it has to be 2xx.
	says(http.StatusServiceUnavailable)
	goes(time.Minute)
	b.has(t, "503 on its path for ready", "r1", 0, 10)
	b.has(t, "503 without one", "r2", 1, 0)
	says(http.StatusOK)

	// Everybody is asked with the next pass, so that the numbers below do not hang on what was before.
	due := func() {
		a.mu.Lock()
		clear(a.next)
		a.mu.Unlock()
	}

	// A customer's own answers are as good, and then nobody asks.
	due()
	before := asked["GET /ready?x=1"]
	for range 60 {
		a.answered("r1", http.StatusNotFound)
		goes(asksEvery)
	}
	b.has(t, "a customer gets answers", "r1", 3, 0)
	if asked["GET /ready?x=1"] != before {
		t.Error("it was asked beside its customer's requests")
	}
	goes(2 * time.Minute)
	b.has(t, "the last of those, and then our own again", "r1", 3, 0)
	says(http.StatusServiceUnavailable)
	due()
	goes(time.Minute)
	b.has(t, "it has a fault", "r1", 0, 10)
	due()
	for range 30 {
		a.answered("r1", http.StatusBadGateway)
		goes(asksEvery)
	}
	b.has(t, "and tells its customer so", "r1", 0, 10)
	says(http.StatusOK)
	goes(10 * time.Second)
	b.has(t, "it is well again", "r1", 1, 0)
	b.good["r2"] = nil

	far := func(id string, h *home) {
		w.mu.Lock()
		w.homes[id] = h
		w.mu.Unlock()
	}
	for _, c := range []struct {
		what string
		one  *home
		bad  int
	}{
		{"its computer does not know the run", &home{err: line.ErrNoRun}, 10},
		{"it does not speak HTTP", &home{err: line.ErrProgram}, 10},
		{"its line is gone, another one is there", nil, 10},
		{"all of its places are taken", &home{err: line.ErrBusy}, 0},
	} {
		far("one", c.one)
		due()
		goes(time.Minute)
		b.has(t, c.what, "r1", 0, c.bad)
		far("one", &home{})
		goes(10 * time.Second)
		b.has(t, "after "+c.what, "r1", 1, 0)
		b.has(t, "beside "+c.what, "r2", 2, 0)
	}

	far("one", nil)
	far("two", nil)
	due()
	goes(3 * time.Minute)
	b.has(t, "nobody has a line", "r1", 0, 0)
	b.has(t, "nobody has a line", "r2", 0, 0)

	// What is over is forgotten.
	b.runs = nil
	a.answered("r1", http.StatusOK)
	goes(asksEvery)
	if len(a.next)+len(a.heard) != 0 {
		t.Errorf("it keeps %v and %v", a.next, a.heard)
	}
}

// What a customer gets through the door counts for the run that has answered.
func TestTheDoorHearsTheAnswers(t *testing.T) {
	w := newWorld(t, func(out http.ResponseWriter, _ *http.Request) { out.WriteHeader(http.StatusTeapot) })
	a, b, goes := w.asker(programs.Asked{Run: programs.Run{ID: "r1", ProviderID: "one"}})
	w.door.Asker = a
	if status, _, _ := w.do(w.ask("GET", "/", nil)); status != http.StatusTeapot {
		t.Fatal(status)
	}
	w.mu.Lock()
	w.homes["one"].asked = 0
	w.mu.Unlock()
	goes(asksEvery)
	b.has(t, "it has answered its customer", "r1", 1, 0)
	if w.homes["one"].asked != 0 {
		t.Error("and it was asked")
	}
}
