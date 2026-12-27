package line

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"golang.org/x/net/http2"

	"github.com/iogrid/iogrid/coordinator/shared/providerauth"
	sharedserver "github.com/iogrid/iogrid/coordinator/shared/server"
)

const (
	// AtOnce is how many requests a run takes at the same time, and mostOnLine all runs of one computer.
	AtOnce     = 16
	mostOnLine = 128
	// mostPipes is how many connections of a direct way are introduced over one line at the same time. They are not
	// requests, and take no place of one.
	mostPipes = 128
	// perAnswer is how much of an answer waits here for a customer who reads slowly. Then his program has to
	// wait, and nobody else: 256 KB are 40 Mbit/s to a home that is 50 ms away.
	perAnswer = 256 << 10
	// maxAnswerHeaders is the most that the headers of an answer have.
	maxAnswerHeaders = 64 << 10

	// signEvery is how often a line is written down, and takeWithin what the database has for a new one.
	signEvery  = 10 * time.Second
	takeWithin = 5 * time.Second
	// writeWithin is what a computer has to take one message.
	writeWithin = 15 * time.Second

	// A new pod knows from the database which computers will come to it. In its first newFor a request waits
	// for one of them, awaitAtMost, if it was there in the last seenWithin.
	newFor      = 30 * time.Second
	awaitAtMost = 10 * time.Second
	seenWithin  = time.Minute
)

// What Do returns beside ErrGone and the error of the context.
var (
	// ErrBusy: so many requests are open that this one was not sent.
	ErrBusy = errors.New("line: too many requests at once")
	// ErrNoRun: the computer is there, and does not have this run or lets no requests in to it now.
	ErrNoRun = errors.New("line: the computer does not have this run")
	// ErrProgram: the program did not answer, or not as HTTP asks for.
	ErrProgram = errors.New("line: the program has not answered")
)

// sayHeader is where a computer says that an answer is its own and not the program's.
const sayHeader = "Iogrid-Line"

// Numbers is what the lines need of the database. Store has it.
type Numbers interface {
	Take(ctx context.Context, providerID, key string) (number uint64, next string, err error)
	Sign(ctx context.Context, providerID string, number uint64) (newest bool, err error)
	Seen(ctx context.Context, providerIDs []string) (map[string]time.Time, error)
}

// Server has the lines that computers have opened to this pod. It is the handler of Path, and Lines for the
// doors.
type Server struct {
	log       *slog.Logger
	computers providerauth.KeyFunc
	numbers   Numbers
	requests  *http2.Transport
	began     time.Time
	second    time.Duration // shorter in tests
	stops     atomic.Bool   // it takes no lines any more

	mu    sync.Mutex
	lines map[string]*held // by the computer: the newest here, while it takes new requests
	came  chan struct{}    // closed, and made anew, when a line is there
}

func NewServer(log *slog.Logger, computers providerauth.KeyFunc, numbers Numbers) (*Server, error) {
	requests, err := http2.ConfigureTransports(&http.Transport{
		// An answer goes through as the program has packed it.
		DisableCompression:     true,
		MaxResponseHeaderBytes: maxAnswerHeaders,
		HTTP2:                  &http.HTTP2Config{MaxReceiveBufferPerStream: perAnswer},
	})
	if err != nil {
		return nil, fmt.Errorf("line: %w", err)
	}
	// A request that is one too many for a moment waits instead of failing. We count them ourselves.
	requests.StrictMaxConcurrentStreams = true
	return &Server{
		log: log, computers: computers, numbers: numbers, requests: requests, began: time.Now(), second: time.Second,
		lines: map[string]*held{}, came: make(chan struct{}),
	}, nil
}

// of is a time of the contract, or as much shorter as the seconds of a test are.
func (s *Server) of(d time.Duration) time.Duration {
	return time.Duration(float64(d) * s.second.Seconds())
}

// ServeHTTP takes the line of one computer and returns when it is over.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	stop, forget := sharedserver.UntilStop(r.Context())
	defer forget()
	if stop.Err() != nil || s.stops.Load() {
		http.Error(w, "this pod ends, come again", http.StatusServiceUnavailable)
		return
	}
	if !slices.Contains(protocols(r.Header), Protocol) {
		http.Error(w, "this is for a WebSocket with the subprotocol "+Protocol, http.StatusBadRequest)
		return
	}
	id, ok := providerauth.Authenticate(w, r, s.computers)
	if !ok {
		return
	}
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		Subprotocols: []string{Protocol}, CompressionMode: websocket.CompressionDisabled,
	})
	if err != nil {
		return // it has answered
	}
	ws.SetReadLimit(MaxBinary)
	from, _ := netip.ParseAddr(sharedserver.ClientIP(r.Header, r.RemoteAddr))
	if l := s.open(r.Context(), id, from, ws); l != nil {
		s.keep(l, stop.Done())
	}
}

func protocols(h http.Header) (all []string) {
	for _, field := range h.Values("Sec-WebSocket-Protocol") {
		for p := range strings.SplitSeq(field, ",") {
			all = append(all, strings.TrimSpace(p))
		}
	}
	return all
}

// open hears the hello and gives the line its number. It returns nil when there is no line, and has then
// closed the socket.
func (s *Server) open(ctx context.Context, id string, from netip.Addr, ws *websocket.Conn) *held {
	log := s.log.With(slog.String("provider_id", id))
	hello, cancel := context.WithTimeout(ctx, s.of(HelloWithin))
	defer cancel()
	kind, raw, err := ws.Read(hello)
	if err != nil {
		_ = ws.CloseNow()
		return nil
	}
	m, err := Read(raw)
	if err != nil || kind != websocket.MessageText || m.Kind != Hello {
		s.bye(ws, ByeWords)
		return nil
	}
	take, cancel := context.WithTimeout(ctx, takeWithin)
	defer cancel()
	number, key, err := s.numbers.Take(take, id, m.Key)
	switch {
	case errors.Is(err, ErrKey):
		s.bye(ws, ByeKey)
		return nil
	case err != nil:
		log.Error("a computer gets no line", slog.String("error", err.Error()))
		_ = ws.Close(websocket.StatusTryAgainLater, "")
		return nil
	}

	l := &held{
		s: s, id: id, from: from, number: number, ws: ws, since: time.Now(), gone: make(chan struct{}), runs: map[string]int{},
		log: log.With(slog.Uint64("line", number), slog.String("version", m.Version[:min(len(m.Version), 40)])),
	}
	l.silent = time.AfterFunc(s.of(GoneAfter), func() { l.end("", "it is silent") })
	if err := l.say(Message{Kind: Welcome, Number: number, Key: key}); err != nil {
		l.end("", "it went away at the welcome")
		return nil
	}
	requests, err := s.requests.NewClientConn(pipe{l})
	if err != nil {
		l.end("", "it went away at the welcome")
		return nil
	}
	l.mu.Lock()
	l.requests = requests
	l.mu.Unlock()
	if !s.put(l) {
		l.end(ByeReplaced, "a newer one is here")
		return nil
	}
	l.log.Info("a computer has a line")
	return l
}

// bye ends a socket that has become no line.
func (s *Server) bye(ws *websocket.Conn, why string) {
	_ = write(ws, Message{Kind: Bye, Why: why}, s.of(SignEvery))
	_ = ws.Close(websocket.StatusNormalClosure, "")
}

// put makes a line the one of its computer, and ends the one before. It is false when a newer one is there.
func (s *Server) put(l *held) bool {
	s.mu.Lock()
	old := s.lines[l.id]
	if old != nil && old.number > l.number {
		s.mu.Unlock()
		return false
	}
	select {
	case <-l.gone: // meanwhile
	default:
		s.lines[l.id] = l
		close(s.came)
		s.came = make(chan struct{})
	}
	s.mu.Unlock()
	if old != nil {
		old.end(ByeReplaced, "a newer one is here")
	}
	return true
}

// drop takes a line out: it gets no new requests.
func (s *Server) drop(l *held) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lines[l.id] == l {
		delete(s.lines, l.id)
	}
}

// keep gives signs of life and returns when the line is over.
func (s *Server) keep(l *held, stop <-chan struct{}) {
	go func() {
		every := time.NewTicker(s.of(SignEvery))
		defer every.Stop()
		for {
			select {
			case <-l.gone:
				return
			case <-every.C:
				if l.say(Message{Kind: Alive}) != nil {
					l.end("", "it takes nothing any more")
				}
			}
		}
	}()
	sign := time.NewTicker(s.of(signEvery))
	defer sign.Stop()
	var over <-chan time.Time
	for {
		select {
		case <-l.gone:
			return
		case <-stop:
			stop = nil
			s.stops.Store(true)
			// The edge still sends requests here for some seconds, so this line goes on taking them until it is
			// next written down.
			sign.Reset(s.of(signEvery))
			over = time.After(s.of(MoveWithin))
			if l.say(Message{Kind: Move}) != nil {
				l.end("", "it takes nothing any more")
			}
		case <-sign.C:
			ctx, cancel := context.WithTimeout(context.Background(), takeWithin)
			newest, err := s.numbers.Sign(ctx, l.id, l.number)
			cancel()
			if err != nil {
				// No other pod can give a number now either.
				l.log.Warn("a line was not written down", slog.String("error", err.Error()))
				continue
			}
			if !newest {
				sign.Stop()
				if over == nil {
					over = time.After(s.of(MoveWithin))
				}
				l.drain()
			}
		case <-over:
			// Without a bye: this may still be the newest line of the computer, which then has to come again.
			l.end("", "its time to move is up")
		}
	}
}

// Alive implements Lines.
func (s *Server) Alive(providerID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lines[providerID] != nil
}

// From is the address from which the line of a computer comes. It is not valid when there is none.
func (s *Server) From(providerID string) netip.Addr {
	s.mu.Lock()
	defer s.mu.Unlock()
	if l := s.lines[providerID]; l != nil {
		return l.from
	}
	return netip.Addr{}
}

// Open begins a pipe to what a computer has for the direct way to a run (docs/contracts/direct-v1.md), and returns
// what comes back on it. It ends with the context, with up, with either end or with the line. ErrNoRun: the computer
// knows no direct way, or does not have the run.
func (s *Server) Open(ctx context.Context, providerID, runID string, up io.Reader) (io.ReadCloser, error) {
	s.mu.Lock()
	l := s.lines[providerID]
	s.mu.Unlock()
	if l == nil {
		return nil, gone(ctx)
	}
	return l.pipe(ctx, runID, up)
}

// Await says whether one of these computers is there. When this pod is new and none is, it waits for those
// that had a line to the pod before. Do does the same for its computer.
func (s *Server) Await(ctx context.Context, providerIDs ...string) bool {
	var atMost <-chan time.Time
	for {
		s.mu.Lock()
		came := s.came
		there := slices.ContainsFunc(providerIDs, func(id string) bool { return s.lines[id] != nil })
		s.mu.Unlock()
		if there {
			return true
		}
		if atMost == nil {
			if time.Since(s.began) > s.of(newFor) {
				return false
			}
			seen, err := s.numbers.Seen(ctx, providerIDs)
			if err != nil {
				s.log.Warn("nobody knows which computers will come", slog.String("error", err.Error()))
				return false
			}
			if !slices.ContainsFunc(providerIDs, func(id string) bool { return time.Since(seen[id]) < seenWithin }) {
				return false
			}
			atMost = time.After(s.of(awaitAtMost))
		}
		select {
		case <-came:
		case <-atMost:
			return false
		case <-ctx.Done():
			return false
		}
	}
}

// Do implements Lines. Beside the error of the context and what the body of the request returned, it returns
// ErrGone, ErrBusy, ErrNoRun or ErrProgram. None of them is a reason to send the request again. Closing the body
// of r has to end a Read of it that waits, else Do waits with it when the computer is gone.
func (s *Server) Do(ctx context.Context, providerID, runID string, r *http.Request) (*http.Response, error) {
	if !s.Await(ctx, providerID) {
		return nil, gone(ctx)
	}
	s.mu.Lock()
	l := s.lines[providerID]
	s.mu.Unlock()
	if l == nil {
		return nil, gone(ctx)
	}
	return l.do(ctx, runID, r)
}

func gone(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return ErrGone
}

// onLine makes the request that goes down the line.
func onLine(ctx context.Context, runID string, r *http.Request) *http.Request {
	out := ForProgram(ctx, r)
	out.URL.Path, out.URL.RawPath = RunPath(runID, r.URL.Path), RunPath(runID, r.URL.EscapedPath())
	return out
}

// ForProgram makes the request that a customer's program gets. It is a new one, because r is the caller's.
func ForProgram(ctx context.Context, r *http.Request) *http.Request {
	h := r.Header.Clone()
	if h == nil {
		h = http.Header{}
	}
	EndToEnd(h)
	if _, ok := h["User-Agent"]; !ok {
		h["User-Agent"] = []string{""} // else ours goes there
	}
	return (&http.Request{
		Method: r.Method,
		URL: &url.URL{
			Scheme: "http", Host: "localhost", Path: r.URL.Path, RawPath: r.URL.EscapedPath(),
			RawQuery: cleanQuery(r.URL.RawQuery), ForceQuery: r.URL.ForceQuery,
		},
		Host: "localhost", Header: h, Body: r.Body, ContentLength: r.ContentLength,
	}).WithContext(ctx)
}

// EndToEnd takes out the headers that end at each hop (RFC 9110, 7.6.1), and Expect, which our server has
// answered.
func EndToEnd(h http.Header) {
	for _, field := range h.Values("Connection") {
		for name := range strings.SplitSeq(field, ",") {
			h.Del(strings.TrimSpace(name))
		}
	}
	for _, name := range []string{
		"Connection", "Proxy-Connection", "Keep-Alive", "Proxy-Authenticate", "Proxy-Authorization", "Te", "Trailer",
		"Transfer-Encoding", "Upgrade", "Expect",
	} {
		h.Del(name)
	}
}

// cleanQuery encodes what may not stand in a query and what a computer therefore refuses: it would take that
// for a fault of ours and end the line of everybody. All else stays as the customer wrote it. A path is clean
// already, from url.URL.
func cleanQuery(q string) string {
	bad := func(b byte) bool { return b <= ' ' || b >= 0x7f || strings.IndexByte("\"#<>`", b) >= 0 }
	if strings.IndexFunc(q, func(r rune) bool { return r >= 0x7f || bad(byte(r)) }) < 0 {
		return q
	}
	var b strings.Builder
	for i := range len(q) {
		if bad(q[i]) {
			fmt.Fprintf(&b, "%%%02X", q[i])
		} else {
			b.WriteByte(q[i])
		}
	}
	return b.String()
}
