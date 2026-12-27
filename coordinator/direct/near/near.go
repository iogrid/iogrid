// Package near makes the ordinary way quicker: a request that came to our address over HTTPS goes on to the home
// over QUIC instead of the line, as soon as there is a direct way between our service and that home.
//
// Our service is then a customer's end like every other one and uses the same parts. What it gains over the line:
// a lost packet holds up only the request that it belongs to, and the home sends at the speed of its way.
package near

import (
	"context"
	"errors"
	"io"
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
	// idleFor is how long a way is kept for a run that nobody asks for. A request that is still open, for example a
	// WebSocket, asks for it all the time.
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
	// open are the requests that are not over, and idle runs while there are none.
	open int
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
		return meet.To{Who: "near", Direct: true, Runs: func(context.Context) ([]meet.Run, error) { return []meet.Run{to.run}, nil }}, nil
	})
}

// Do takes a request to a run on the direct way. While there is none it is direct.ErrNotNow and nothing was sent:
// the request goes over the line, and the next one may find the way open.
func (n *Near) Do(run meet.Run, r *http.Request) (*http.Response, error) {
	to := n.take(run)
	if to == nil {
		return nil, direct.ErrNotNow
	}
	free := sync.OnceFunc(func() { n.free(to) })
	for _, home := range to.end.Nearest() {
		if now := home.Now(); now != nil && now.Way == direct.ByDirect {
			answer, err := home.RoundTrip(r)
			if err != nil {
				free()
				return nil, err
			}
			answer.Body = until(answer.Body, free)
			return answer, nil
		}
	}
	free()
	return nil, direct.ErrNotNow
}

// take returns the way to a run for one request, and begins one if there is none.
func (n *Near) take(run meet.Run) *way {
	n.mu.Lock()
	defer n.mu.Unlock()
	to := n.runs[run.ID]
	if to == nil {
		if to = n.begin(run); to == nil {
			return nil
		}
	}
	to.open++
	to.idle.Stop()
	return to
}

func (n *Near) free(to *way) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if to.open--; to.open == 0 {
		to.idle.Reset(idleFor)
	}
}

func (n *Near) begin(run meet.Run) *way {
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
	to := &way{run: run, end: end, stop: stop}
	n.add(to)
	n.all.Go(func() {
		_ = end.Run(ctx)
		n.mu.Lock()
		defer n.mu.Unlock()
		n.forget(to)
	})
	return to
}

func (n *Near) add(to *way) {
	n.runs[to.run.ID] = to
	to.idle = time.AfterFunc(idleFor, func() {
		n.mu.Lock()
		defer n.mu.Unlock()
		if to.open == 0 { // else somebody came in this moment
			n.forget(to)
		}
	})
}

func (n *Near) forget(to *way) {
	to.stop()
	to.idle.Stop()
	if n.runs[to.run.ID] == to {
		delete(n.runs, to.run.ID)
	}
}

// until calls over when a body has ended, or is closed. A body in both directions, of a request that became another
// protocol, stays one.
func until(body io.ReadCloser, over func()) io.ReadCloser {
	one := &last{body, over}
	if both, ok := body.(io.ReadWriteCloser); ok {
		return struct {
			*last
			io.Writer
		}{one, both}
	}
	return one
}

type last struct {
	io.ReadCloser
	over func()
}

func (l *last) Read(b []byte) (int, error) {
	n, err := l.ReadCloser.Read(b)
	if errors.Is(err, io.EOF) {
		l.over()
	}
	return n, err
}

func (l *last) Close() error {
	defer l.over()
	return l.ReadCloser.Close()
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
