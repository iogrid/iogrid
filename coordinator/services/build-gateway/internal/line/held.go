package line

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"golang.org/x/net/http2"
)

// held is one line of one computer.
type held struct {
	s       *Server
	id      string      // of the computer
	place   Place       // where it helps with signing in, if it does
	others  bool        // it helps other people too
	stopped atomic.Bool // by an administrator
	back    bool        // its program was here before, and has come with its key
	number  uint64
	ws      *websocket.Conn
	log     *slog.Logger
	since   time.Time
	silent  *time.Timer // ends the line when nothing has come for GoneAfter
	piece   io.Reader   // the rest of a binary message; only pipe.Read has it

	once sync.Once
	gone chan struct{} // closed when the line is over

	mu       sync.Mutex
	requests *http2.ClientConn
	all      int
	runs     map[string]int // the requests that are open, by run
	helping  int            // the questions for help that are open
	asked    int            // how many of them came since minute
	minute   time.Time
	draining bool // it gets no new ones
}

// say sends a text message.
func (l *held) say(m Message) error { return write(l.ws, m, writeWithin) }

func write(ws *websocket.Conn, m Message, within time.Duration) error {
	raw, err := json.Marshal(m)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), within)
	defer cancel()
	return ws.Write(ctx, websocket.MessageText, raw)
}

// end ends the line: with a bye if there is a why, else without a word. What is open on it fails at once.
func (l *held) end(why, because string) {
	l.once.Do(func() {
		close(l.gone)
		l.silent.Stop()
		l.s.drop(l)
		l.log.Info("the line of a computer is over", slog.String("because", because), slog.Duration("after", time.Since(l.since)))
		go func() {
			l.mu.Lock()
			requests := l.requests
			l.mu.Unlock()
			if requests != nil {
				_ = requests.Close()
			}
			if why != "" {
				l.s.bye(l.ws, why)
			}
			_ = l.ws.CloseNow()
		}()
	})
}

// aNewer is why a line is over, in the log. It does not say more, for that would say whose owner has just switched
// the help with signing in on or off.
const aNewer = "there is a newer one"

// drain lets no new request in and ends the line with the last one that is open, after MoveWithin at the latest.
func (l *held) drain() {
	l.s.drop(l)
	l.mu.Lock()
	first := !l.draining
	l.draining = true
	idle := l.all+l.helping == 0
	l.mu.Unlock()
	switch {
	case idle:
		l.end(ByeReplaced, aNewer)
	case first:
		time.AfterFunc(l.s.of(MoveWithin), func() { l.end(ByeReplaced, aNewer) })
	}
}

// take counts one more request of a run. Who gets in calls the function that it returns when it is over.
func (l *held) take(runID string) (free func(), err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.draining || l.requests == nil {
		return nil, ErrGone
	}
	own, its := l.runs[OwnDevices], l.runs[runID]
	if runID == OwnDevices {
		if own >= ownAtOnce {
			return nil, ErrBusy
		}
	} else if l.all-own >= mostOnLine || its >= AtOnce {
		return nil, ErrBusy
	}
	l.all++
	l.runs[runID]++
	return l.over(func() {
		l.all--
		if l.runs[runID]--; l.runs[runID] == 0 {
			delete(l.runs, runID)
		}
	}), nil
}

// takeHelp is take for a question for help. They have places of their own, so none of a run is gone for them.
func (l *held) takeHelp() (free func(), err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.draining || l.requests == nil {
		return nil, ErrGone
	}
	if now := time.Now(); now.Sub(l.minute) >= l.s.of(time.Minute) {
		l.minute, l.asked = now, 0
	}
	if l.helping >= helpAtOnce || l.asked >= helpAMinute {
		return nil, ErrBusy
	}
	l.helping++
	l.asked++
	return l.over(func() { l.helping-- }), nil
}

// over returns what is to be called when a request is over. The last one ends a line that takes no new ones.
func (l *held) over(count func()) func() {
	return sync.OnceFunc(func() {
		l.mu.Lock()
		count()
		last := l.draining && l.all+l.helping == 0
		l.mu.Unlock()
		if last {
			l.end(ByeReplaced, aNewer)
		}
	})
}

func (l *held) do(ctx context.Context, runID string, r *http.Request) (*http.Response, error) {
	free, err := l.take(runID)
	if err != nil {
		return nil, err
	}
	resp, err := l.requests.RoundTrip(onLine(ctx, runID, r))
	if err != nil {
		free()
		return nil, l.reason(ctx, err)
	}
	switch say := resp.Header.Get(sayHeader); say {
	case "":
		resp.Body = &answer{resp.Body, free}
		return resp, nil
	case "no-run":
		err = ErrNoRun
	default:
		err = ErrProgram
	}
	_ = resp.Body.Close()
	free()
	return nil, err
}

// help sends a question. Nothing in it but its bytes comes from outside: whatever HTTP/2 at the other end takes for
// a fault of ours would end the line, with the requests of customers on it.
func (l *held) help(ctx context.Context, path string, question []byte) (*http.Response, error) {
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://localhost"+path, bytes.NewReader(question))
	if err != nil {
		return nil, err
	}
	r.Header = http.Header{"Content-Type": {"application/json"}, "User-Agent": {""}} // else ours goes there
	free, err := l.takeHelp()
	if err != nil {
		return nil, err
	}
	resp, err := l.requests.RoundTrip(r)
	if err != nil {
		free()
		return nil, l.reason(ctx, err)
	}
	resp.Body = &answer{resp.Body, free}
	return resp, nil
}

// reason says why a request has no answer.
func (l *held) reason(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	select {
	case <-l.gone:
		return ErrGone
	default:
	}
	if !l.requests.CanTakeNewRequest() {
		l.end("", "it takes no requests any more")
		return ErrGone
	}
	if reset := (http2.StreamError{}); errors.As(err, &reset) {
		return ErrProgram
	}
	return err // of the body of the request
}

// answer is the body of an answer. Read to its end, broken or closed it frees the place of the request.
type answer struct {
	io.ReadCloser
	free func()
}

func (a *answer) Read(p []byte) (int, error) {
	n, err := a.ReadCloser.Read(p)
	if err != nil {
		a.free()
	}
	return n, err
}

func (a *answer) Close() error {
	defer a.free()
	return a.ReadCloser.Close()
}

// pipe is a line as the connection of HTTP/2. Whoever reads from it hears the text messages on the way.
type pipe struct{ *held }

func (p pipe) Read(b []byte) (int, error) {
	for {
		p.silent.Reset(p.s.of(GoneAfter))
		n, err := p.next(b)
		// What we do with it is no silence of the computer.
		p.silent.Stop()
		if err != nil {
			return 0, err
		}
		if n > 0 {
			return n, nil
		}
	}
}

// next reads what is there of one message. It may be nothing for HTTP/2.
func (l *held) next(b []byte) (int, error) {
	select {
	case <-l.gone:
		return 0, net.ErrClosed
	default:
	}
	if l.piece != nil {
		n, err := l.piece.Read(b)
		if errors.Is(err, io.EOF) {
			l.piece, err = nil, nil
		}
		if err != nil {
			l.end("", "it is cut")
		}
		return n, err
	}
	kind, piece, err := l.ws.Reader(context.Background())
	if err != nil {
		l.end("", "it is cut")
		return 0, err
	}
	if kind == websocket.MessageBinary {
		l.piece = piece
		return 0, nil
	}
	raw, err := io.ReadAll(piece)
	if err != nil {
		l.end("", "it is cut")
		return 0, err
	}
	if m, err := Read(raw); err != nil || m.Kind != Alive {
		l.end(ByeWords, "a message that is not in the contract")
		return 0, net.ErrClosed
	}
	return 0, nil
}

func (p pipe) Write(b []byte) (int, error) {
	done := 0
	for done < len(b) {
		select {
		case <-p.gone:
			return done, net.ErrClosed
		default:
		}
		piece := b[done:min(len(b), done+MaxBinary)]
		ctx, cancel := context.WithTimeout(context.Background(), writeWithin)
		err := p.ws.Write(ctx, websocket.MessageBinary, piece)
		cancel()
		if err != nil {
			p.end("", "it is cut")
			return done, err
		}
		done += len(piece)
	}
	return done, nil
}

// Close is called by HTTP/2 when it is at its end.
func (p pipe) Close() error {
	p.end("", "HTTP/2 has ended")
	return nil
}

func (pipe) LocalAddr() net.Addr              { return onLineAddr{} }
func (pipe) RemoteAddr() net.Addr             { return onLineAddr{} }
func (pipe) SetDeadline(time.Time) error      { return nil }
func (pipe) SetReadDeadline(time.Time) error  { return nil }
func (pipe) SetWriteDeadline(time.Time) error { return nil }

type onLineAddr struct{}

func (onLineAddr) Network() string { return "line" }
func (onLineAddr) String() string  { return "line" }
