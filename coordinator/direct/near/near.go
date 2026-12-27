// Package near makes the ordinary way quicker: a request that came to our address over HTTPS goes on to the home
// over QUIC instead of the line, as soon as there is a direct way between our service and that home.
//
// Our service is then a customer's end like every other one and uses the same parts. What it gains over the line:
// a lost packet holds up only the request that it belongs to, and the home sends at the speed of its way.
package near

import (
	"context"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/iogrid/iogrid/coordinator/direct"
	"github.com/iogrid/iogrid/coordinator/direct/meet"
)

const (
	// idleFor is how long a way is kept for a run that nobody asks for.
	idleFor = 10 * time.Minute
	// mostRuns is how many runs have one at a time. The others go over the line.
	mostRuns = 500
)

// Near keeps the direct ways from our service to the runs that are asked for.
type Near struct {
	service *meet.Service
	change  func(*direct.Config)
	server  *http.Server
	conns   pipe
	ctx     context.Context
	stop    context.CancelFunc
	all     sync.WaitGroup

	mu   sync.Mutex
	runs map[string]*way
}

type way struct {
	run  meet.Run
	end  *direct.End
	stop context.CancelFunc
	idle *time.Timer
}

// New begins. change is for what an end needs beyond the address, or nil.
func New(service *meet.Service, change func(*direct.Config)) *Near {
	n := &Near{service: service, change: change, conns: make(pipe), runs: map[string]*way{}}
	n.ctx, n.stop = context.WithCancel(context.Background())
	n.server = &http.Server{Handler: http.HandlerFunc(n.introduce), ReadHeaderTimeout: 10 * time.Second}
	n.all.Go(func() { _ = n.server.Serve(listener{n.conns, n.ctx}) })
	return n
}

// Close ends all ways.
func (n *Near) Close() {
	n.stop()
	_ = n.server.Close()
	n.all.Wait()
}

// introduce is the other half of what an end speaks with, within this program.
func (n *Near) introduce(w http.ResponseWriter, r *http.Request) {
	n.mu.Lock()
	to := n.runs[strings.TrimPrefix(r.URL.Path, "/")]
	n.mu.Unlock()
	if to == nil {
		http.NotFound(w, r)
		return
	}
	n.service.Serve(w, r, func(context.Context, string) (meet.To, error) {
		return meet.To{Runs: func(context.Context) ([]meet.Run, error) { return []meet.Run{to.run}, nil }}, nil
	})
}

// Do takes a request to a run on the direct way. While there is none it is direct.ErrNotNow and nothing was sent:
// the request goes over the line, and the next one may find the way open.
func (n *Near) Do(run meet.Run, r *http.Request) (*http.Response, error) {
	end := n.end(run)
	if end == nil {
		return nil, direct.ErrNotNow
	}
	for _, home := range end.Nearest() {
		if now := home.Now(); now != nil && now.Way == direct.ByDirect {
			return home.RoundTrip(r)
		}
	}
	return nil, direct.ErrNotNow
}

func (n *Near) end(run meet.Run) *direct.End {
	n.mu.Lock()
	defer n.mu.Unlock()
	if to, ok := n.runs[run.ID]; ok {
		to.idle.Reset(idleFor)
		return to.end
	}
	if len(n.runs) >= mostRuns || n.ctx.Err() != nil {
		return nil
	}
	config := direct.Config{
		URL: (&url.URL{Scheme: "http", Host: "near", Path: run.ID}).String(), Version: "near",
		HTTP: &http.Client{Transport: &http.Transport{DialContext: n.conns.dial}},
	}
	if n.change != nil {
		n.change(&config)
	}
	end, err := direct.New(config)
	if err != nil {
		return nil // no socket: the line does it
	}
	ctx, stop := context.WithCancel(n.ctx)
	to := &way{run: run, end: end, stop: stop, idle: time.AfterFunc(idleFor, stop)}
	n.runs[run.ID] = to
	n.all.Go(func() {
		_ = end.Run(ctx)
		stop()
		to.idle.Stop()
		n.mu.Lock()
		defer n.mu.Unlock()
		delete(n.runs, run.ID)
	})
	return end
}

// pipe connects the two halves without a port.
type pipe chan net.Conn

func (p pipe) dial(ctx context.Context, _, _ string) (net.Conn, error) {
	here, there := net.Pipe()
	select {
	case p <- there:
		return here, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

type listener struct {
	pipe
	ctx context.Context
}

func (l listener) Accept() (net.Conn, error) {
	select {
	case c := <-l.pipe:
		return c, nil
	case <-l.ctx.Done():
		return nil, net.ErrClosed
	}
}

func (l listener) Close() error   { return nil }
func (l listener) Addr() net.Addr { return &net.UnixAddr{Name: "near", Net: "pipe"} }
