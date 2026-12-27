// Package directly joins the direct way (docs/adr/0016, docs/contracts/direct-v1.md) to the doors. It says who may come
// to which computer and what that costs. How the two ends find each other is in coordinator/direct.
//
// Without a direct way everything goes through the doors over the line, as before.
package directly

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"

	"github.com/iogrid/iogrid/coordinator/direct"
	"github.com/iogrid/iogrid/coordinator/direct/meet"
	"github.com/iogrid/iogrid/coordinator/direct/near"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/ai"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/line"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/programs"
	sharedserver "github.com/iogrid/iogrid/coordinator/shared/server"
)

// The two addresses to which a customer's end comes. The edge has to know them too.
const (
	ProgramPath = "/v1/programs/{id}/direct"
	AIPath      = "/v1/ai/direct"
)

const (
	// keyEvery is how often a key is checked again while its connection lives. A key that is taken back ends it.
	keyEvery = 30 * time.Second
	// sureFor is how much longer a connection lives when nobody can say whether its key is good. Meanwhile the key is
	// asked for every two seconds. It is not zero because a service is away for a moment with each new version, and one
	// lost request would cut what every customer has running. A new connection never begins without an answer.
	// Today the keys are a list in the settings (internal/keys), which always answers: this is for a service that is
	// asked for them.
	sureFor = 10 * time.Second
	// moveAfter is how long the links stay when this pod is told to stop: the edge first has to know the next one.
	moveAfter = 5 * time.Second
)

var ways = promauto.NewCounterVec(prometheus.CounterOpts{
	Name: "program_gateway_ways_total",
	Help: "How often a direct connection began to use a way: relay is over us. kind is that of the home's address, or why a direct way that is there is not taken.",
}, []string{"way", "kind"})

// Line is what we need of the line beside what the doors need. line.Server has it.
type Line interface {
	line.Lines
	Open(ctx context.Context, providerID, runID string, up io.Reader) (io.ReadCloser, error)
	From(providerID string) netip.Addr
}

// Options are what this is made of.
type Options struct {
	Logger    *slog.Logger
	Customers auth.Validator
	Directory programs.Directory
	Line      Line
	// Stun are the servers that tell each end how the internet sees it.
	Stun []string
}

// Direct introduces customers' ends to homes, and is one itself for the requests that come to the doors.
type Direct struct {
	Options
	meet *meet.Service
	near *near.Near
	ai   *ai.Door
	keep ai.Ledger
	// every is keyEvery, and sure is sureFor; a test has less time.
	every, sure time.Duration
}

func New(o Options) *Direct {
	d := &Direct{Options: o, every: keyEvery, sure: sureFor}
	d.meet = &meet.Service{
		Log: o.Logger, Stun: o.Stun,
		Used: func(way, kind string) { ways.WithLabelValues(way, kind).Inc() },
		From: func(r *http.Request) netip.Addr {
			from, _ := netip.ParseAddr(sharedserver.ClientIP(r.Header, r.RemoteAddr))
			return from
		},
		Open: func(ctx context.Context, run meet.Run, up io.Reader) (io.ReadCloser, error) {
			answer, err := o.Line.Open(ctx, run.ProviderID, run.ID, up)
			if errors.Is(err, line.ErrNoRun) {
				return nil, meet.ErrNotThere
			}
			return answer, err
		},
	}
	d.near = near.New(d.meet, nil)
	return d
}

// Close ends every connection of this program itself.
func (d *Direct) Close() { d.near.Close() }

// ServeAI has the models reached directly as well. Their use is charged in the same ledger as over the door.
func (d *Direct) ServeAI(door *ai.Door, ledger ai.Ledger) { d.ai, d.keep = door, ledger }

// Mount attaches the routes.
func (d *Direct) Mount(r chi.Router) {
	r.Get(ProgramPath, d.program)
	if d.ai != nil {
		r.Get(AIPath, d.model)
	}
}

// program introduces a customer's end to the copies of a program of that customer.
func (d *Direct) program(w http.ResponseWriter, r *http.Request) {
	who, ok := d.customer(w, r)
	if !ok {
		return
	}
	id := chi.URLParam(r, "id")
	switch _, err := d.Directory.Ready(r.Context(), who.WorkspaceID, id); {
	case errors.Is(err, programs.ErrNotFound), errors.Is(err, programs.ErrNoPort):
		http.Error(w, "you have no such program, or it takes no requests", http.StatusNotFound)
		return
	case err != nil:
		d.Logger.ErrorContext(r.Context(), "the runs of a program could not be read", "error", err.Error())
		http.Error(w, "come again", http.StatusServiceUnavailable)
		return
	}
	allowed := d.still(auth.ExtractAPIKey(r), who)
	d.serve(w, r, func(context.Context, string) (meet.To, error) {
		return meet.To{Who: who.WorkspaceID, Runs: func(ctx context.Context) ([]meet.Run, error) {
			if err := allowed(ctx); err != nil {
				return nil, err
			}
			runs, err := d.Directory.Ready(ctx, who.WorkspaceID, id)
			if errors.Is(err, programs.ErrNotFound) || errors.Is(err, programs.ErrNoPort) {
				return nil, meet.ErrRefused
			}
			return d.runs(runs), err
		}}, nil
	})
}

// model introduces a customer's end to the computers that have a model.
func (d *Direct) model(w http.ResponseWriter, r *http.Request) {
	who, ok := d.customer(w, r)
	if !ok {
		return
	}
	allowed := d.still(auth.ExtractAPIKey(r), who)
	d.serve(w, r, func(ctx context.Context, model string) (meet.To, error) {
		if !d.ai.IsDirect(model) {
			return meet.To{}, meet.ErrRefused
		}
		counter := &counter{ledger: d.keep, who: who, log: d.Logger}
		return meet.To{Who: who.WorkspaceID, Counter: counter, Runs: func(ctx context.Context) ([]meet.Run, error) {
			if err := allowed(ctx); err != nil {
				return nil, err
			}
			copies, err := d.ai.Copies(ctx, who.WorkspaceID, model)
			if err != nil {
				return nil, err
			}
			runs := make([]programs.Run, len(copies))
			for i, c := range copies {
				runs[i] = c.Run
				counter.owners.Store(c.ID, c.Owner)
			}
			return d.runs(runs), nil
		}}, nil
	})
}

// runs says from where their computers come. One whose line is away for a moment stays in: to leave it out would end
// its direct connections, which need no line.
func (d *Direct) runs(runs []programs.Run) []meet.Run {
	all := make([]meet.Run, len(runs))
	for i, run := range runs {
		all[i] = meet.Run{ID: run.ID, ProviderID: run.ProviderID, From: d.Line.From(run.ProviderID)}
	}
	return all
}

func (d *Direct) customer(w http.ResponseWriter, r *http.Request) (auth.Identity, bool) {
	who, err := d.Customers.Validate(r.Context(), auth.ExtractAPIKey(r))
	switch {
	case errors.Is(err, auth.ErrInvalidKey):
		http.Error(w, "this needs one of your ioGrid keys", http.StatusUnauthorized)
	case err != nil:
		d.Logger.ErrorContext(r.Context(), "a key could not be checked", "error", err.Error())
		http.Error(w, "come again", http.StatusServiceUnavailable)
	default:
		return who, true
	}
	return who, false
}

// still returns what says whether the key is good as before. When nobody has been able to say so for a while, that is
// meet.ErrUnsure, and the connection ends as if the key were not good. It is for one goroutine.
func (d *Direct) still(key string, who auth.Identity) func(context.Context) error {
	checked := time.Now()
	return func(ctx context.Context) error {
		if time.Since(checked) < d.every {
			return nil
		}
		now, err := d.Customers.Validate(ctx, key)
		switch {
		case errors.Is(err, auth.ErrInvalidKey), err == nil && now.WorkspaceID != who.WorkspaceID:
			return meet.ErrRefused
		case err != nil && time.Since(checked) >= d.every+d.sure:
			return errors.Join(meet.ErrUnsure, err)
		case err != nil:
			return err // that changes nothing yet, and it is asked again at once
		}
		checked = time.Now()
		return nil
	}
}

// serve holds a link until it ends, or this pod has to.
func (d *Direct) serve(w http.ResponseWriter, r *http.Request, to func(context.Context, string) (meet.To, error)) {
	stop, forget := sharedserver.UntilStop(r.Context())
	defer forget()
	if stop.Err() != nil {
		http.Error(w, "this pod ends, come again", http.StatusServiceUnavailable)
		return
	}
	ctx, end := context.WithCancel(r.Context())
	defer end()
	defer context.AfterFunc(stop, func() { time.AfterFunc(moveAfter, end) })()
	d.meet.Serve(w, r.WithContext(ctx), to)
}

// Lines are the computers for the doors: a request goes directly as soon as there is a way, else over the line.
func (d *Direct) Lines() line.Lines { return nearer{d.Line, d.near} }

type nearer struct {
	Line
	near *near.Near
}

func (n nearer) Do(ctx context.Context, providerID, runID string, r *http.Request) (*http.Response, error) {
	if !n.Alive(providerID) {
		return n.Line.Do(ctx, providerID, runID, r) // it says what is the matter
	}
	run := meet.Run{ID: runID, ProviderID: providerID, From: n.From(providerID)}
	answer, err := n.near.Do(run, line.ForProgram(ctx, r))
	switch {
	case errors.Is(err, direct.ErrNotNow): // nothing was sent
		return n.Line.Do(ctx, providerID, runID, r)
	case err == nil:
		return answer, nil
	case ctx.Err() != nil:
		return nil, ctx.Err()
	case errors.Is(err, direct.ErrNoRun):
		return nil, line.ErrNoRun
	case errors.Is(err, direct.ErrProgram):
		return nil, line.ErrProgram
	}
	return nil, errors.Join(line.ErrGone, err)
}

// Stun reads the setting with the servers: host:port, with spaces between. Without one it is the two that the program
// of the homes asks as well.
func Stun(setting string) []string {
	if all := strings.Fields(setting); len(all) > 0 {
		return all
	}
	return []string{"stun.cloudflare.com:3478", "stun.l.google.com:19302"}
}
