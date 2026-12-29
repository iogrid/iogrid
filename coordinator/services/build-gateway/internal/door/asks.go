package door

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/line"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/programs"
)

const (
	// asksEvery is how often the Asker looks for runs that are due.
	asksEvery = 2 * time.Second
	// askAgain is when one that gave no good answer is asked again. One that did waits for programs.AskEvery.
	askAgain = 5 * time.Second
	// askWithin is what a program has for the begin of its answer.
	askWithin = 10 * time.Second
	// asksAtOnce is how many are asked beside each other.
	asksAtOnce = 64
)

// Answers is where it stands which run answers. programs.Tables is one.
type Answers interface {
	Asked(ctx context.Context) ([]programs.Asked, error)
	Answered(ctx context.Context, runID string, at time.Time) error
	Unanswered(ctx context.Context, runID string, at time.Time) error
}

// AllLines are the lines, and whether any computer has one at all.
type AllLines interface {
	line.Lines
	Any() bool
}

// Asker sees for itself which programs answer, for only that time is charged (programs/proof.go). It sends each of
// them a request of its own now and then, down the line that the customer's requests take. While those get answers
// it sends none.
type Asker struct {
	log     *slog.Logger
	answers Answers
	lines   AllLines
	now     func() time.Time
	places  chan struct{}

	mu    sync.Mutex
	next  map[string]time.Time // when a run is asked, by its id
	heard map[string]time.Time // when a customer got an answer of it, until that is written down
}

func NewAsker(log *slog.Logger, answers Answers, lines AllLines) *Asker {
	return &Asker{log: log, answers: answers, lines: lines, now: time.Now, places: make(chan struct{}, asksAtOnce),
		next: map[string]time.Time{}, heard: map[string]time.Time{}}
}

// Run asks until ctx ends.
func (a *Asker) Run(ctx context.Context) {
	tick := time.NewTicker(asksEvery)
	defer tick.Stop()
	for {
		a.pass(ctx)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// answered hears of each answer that a customer's request has got. One that says that something is broken at the
// program is no good one.
func (a *Asker) answered(runID string, status int) {
	if a == nil || status >= http.StatusInternalServerError {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.heard[runID] = a.now()
}

// pass begins to ask all runs that are due, and returns what waits for their answers.
func (a *Asker) pass(ctx context.Context) *sync.WaitGroup {
	var all sync.WaitGroup
	runs, err := a.answers.Asked(ctx)
	if err != nil {
		if ctx.Err() == nil {
			a.log.Warn("nobody knows which programs have to answer", slog.String("error", err.Error()))
		}
		return &all
	}
	for _, r := range a.due(runs) {
		all.Go(func() {
			select {
			case a.places <- struct{}{}:
				defer func() { <-a.places }()
			case <-ctx.Done():
				return
			}
			next, err := a.ask(ctx, r)
			if err != nil && ctx.Err() == nil {
				a.log.Warn("whether a program answers was not written down", slog.String("run_id", r.ID), slog.String("error", err.Error()))
			}
			a.mu.Lock()
			defer a.mu.Unlock()
			if _, there := a.next[r.ID]; there {
				a.next[r.ID] = a.now().Add(next)
			}
		})
	}
	return &all
}

// due are the runs that are to be asked now. Nobody asks one of them a second time meanwhile.
func (a *Asker) due(runs []programs.Asked) (due []programs.Asked) {
	a.mu.Lock()
	defer a.mu.Unlock()
	next, heard := make(map[string]time.Time, len(runs)), map[string]time.Time{}
	for _, r := range runs {
		at := a.next[r.ID]
		if when, ok := a.heard[r.ID]; ok {
			heard[r.ID] = when
		}
		if !at.After(a.now()) {
			due, at = append(due, r), a.now().Add(time.Hour)
		}
		next[r.ID] = at
	}
	a.next, a.heard = next, heard
	return due
}

// ask sees whether a run answers, writes it down, and says how long nobody has to ask it again.
func (a *Asker) ask(ctx context.Context, r programs.Asked) (next time.Duration, err error) {
	a.mu.Lock()
	heard, ok := a.heard[r.ID]
	delete(a.heard, r.ID)
	a.mu.Unlock()
	if ok && a.now().Sub(heard) < programs.AskEvery {
		return programs.AskEvery - a.now().Sub(heard), a.answers.Answered(ctx, r.ID, heard)
	}
	switch good, sure := a.good(ctx, r); {
	case !sure:
		return askAgain, nil
	case good:
		return programs.AskEvery, a.answers.Answered(ctx, r.ID, a.now())
	}
	return askAgain, a.answers.Unanswered(ctx, r.ID, a.now())
}

// good asks a run. It is not sure when the fault may be ours.
func (a *Asker) good(ctx context.Context, r programs.Asked) (good, sure bool) {
	if !a.lines.Alive(r.ProviderID) {
		// Has nobody a line, it is our entry that is broken, or this pod is new.
		return false, a.lines.Any()
	}
	ask, cancel := context.WithTimeout(ctx, askWithin)
	defer cancel()
	path := "/"
	if r.Ready != "" {
		path = r.Ready
	}
	to, err := url.ParseRequestURI(path)
	if err != nil {
		return false, true // build-gateway takes no such order
	}
	resp, err := a.lines.Do(ask, r.ProviderID, r.ID, &http.Request{Method: http.MethodGet, URL: to, Body: http.NoBody,
		Header: http.Header{"User-Agent": {"ioGrid (asks whether the program answers)"}}})
	if err != nil {
		// With so many open requests of its customer it cannot be asked. Their answers count.
		return false, ctx.Err() == nil && !errors.Is(err, line.ErrBusy)
	}
	_, _ = io.CopyN(io.Discard, resp.Body, 4<<10) // so that a short answer ends as it should
	_ = resp.Body.Close()
	return r.Ready == "" || resp.StatusCode/100 == 2, true
}
