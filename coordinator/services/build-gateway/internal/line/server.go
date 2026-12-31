package line

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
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
	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
)

const (
	// AtOnce is how many requests a run takes at the same time, and mostOnLine all runs of one computer.
	AtOnce     = 16
	mostOnLine = 128
	// OwnDevices is the run of the owner's own devices, which no order of a customer ever has. It has places of
	// its own beside these, ownAtOnce, so that a phone takes none that somebody has paid for
	// (docs/contracts/vpn-v1.md, section 4).
	OwnDevices = "6f776e2d646576696365732d76312d31"
	ownAtOnce  = 128
	// helpAtOnce is how many questions for help with signing in a computer takes at the same time beside them,
	// and helpAMinute how many in a minute.
	helpAtOnce  = 4
	helpAMinute = 60
	// perAnswer is how much of an answer waits here for a customer who reads slowly. Then his program has to
	// wait, and nobody else: 256 KB are 40 Mbit/s to a home that is 50 ms away.
	perAnswer = 256 << 10
	// maxAnswerHeaders is the most that the headers of an answer have.
	maxAnswerHeaders = 64 << 10

	// signEvery is how often a line is written down, and takeWithin what the database has for a new one.
	signEvery  = 10 * time.Second
	takeWithin = 5 * time.Second
	// askEvery is how often it is asked whether the credential that has opened a line still counts: a line stays open
	// for days, and meanwhile its computer may get a limit without programs. And after it was set up again the program
	// from before must not go on behind its line.
	askEvery = time.Minute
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
	// ErrBusy: so many requests are open, or came in this minute, that this one was not sent.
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

// Computers is what the lines need of providers-svc. providerauth.Remote has it.
type Computers interface {
	// Key is a providerauth.KeyFunc.
	Key(ctx context.Context, id string) ([]byte, error)
	// Held says whether an administrator has stopped this computer, as Key has heard it last.
	Held(id string) bool
}

// Server has the lines that computers have opened to this pod. It is the handler of Path, and Lines for the
// doors.
type Server struct {
	log       *slog.Logger
	computers Computers
	numbers   Numbers
	requests  *http2.Transport
	began     time.Time
	second    time.Duration // shorter in tests
	stops     atomic.Bool   // it takes no lines any more

	mu     sync.Mutex
	lines  map[string]*held // by the computer: the newest here, while it takes new requests
	places map[Place]*held  // those of them that help with signing in
	came   chan struct{}    // closed, and made anew, when a line is there
}

func NewServer(log *slog.Logger, computers Computers, numbers Numbers) (*Server, error) {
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
		lines: map[string]*held{}, places: map[Place]*held{}, came: make(chan struct{}),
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
	id, ok := providerauth.Authenticate(w, r, s.computers.Key)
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
	if l := s.open(r.Context(), id, ws); l != nil {
		s.keep(l, svcauth.Bearer(r.Header), stop.Done())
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
func (s *Server) open(ctx context.Context, id string, ws *websocket.Conn) *held {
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
		s: s, id: id, place: m.Help, others: bool(m.HelpOthers), back: m.Key != "", number: number, ws: ws, since: time.Now(), gone: make(chan struct{}), runs: map[string]int{},
		log: log.With(slog.Uint64("line", number), slog.String("version", m.Version[:min(len(m.Version), 40)])),
	}
	l.stopped.Store(s.computers.Held(id)) // Authenticate has just asked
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
		l.end(ByeReplaced, aNewer)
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

// put makes a line the one of its computer. The one before ends. It is false when a newer one is there.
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
		// The first computer keeps a place. Another one that names it hears nothing of that, and gets no questions.
		if has := s.places[l.place]; l.place != "" && (has == nil || has.id == l.id) {
			s.places[l.place] = l
		}
		close(s.came)
		s.came = make(chan struct{})
	}
	s.mu.Unlock()
	switch {
	case old == nil:
	case l.back && (l.place != old.place || l.others != old.others):
		// Its owner has switched the help with signing in on or off: it has opened this line beside the old one,
		// and still answers there. Without a change the old one is dead, and nobody has to wait to hear that.
		old.drain()
	default:
		old.end(ByeReplaced, aNewer)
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
	if s.places[l.place] == l {
		delete(s.places, l.place)
	}
}

// keep gives signs of life and returns when the line is over.
func (s *Server) keep(l *held, credential string, stop <-chan struct{}) {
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
	askAgain := time.NewTicker(s.of(askEvery))
	defer askAgain.Stop()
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
			s.askWhetherStopped(l)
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
				l.drain()
			}
		case <-askAgain.C:
			ctx, cancel := context.WithTimeout(context.Background(), takeWithin)
			_, err := providerauth.Verify(providerauth.Newest(ctx), credential, s.computers.Key)
			cancel()
			if errors.Is(err, providerauth.ErrInvalid) {
				l.end("", err.Error())
			}
		case <-over:
			// Without a bye: this may still be the newest line of the computer, which then has to come again.
			l.end("", "its time to move is up")
		}
	}
}

// askWhetherStopped hears whether an administrator has stopped this computer since: a line stays open for days. While
// nobody can say it, its place is not one for other people. The answer is as old as Key lets one be, a minute.
func (s *Server) askWhetherStopped(l *held) {
	if !l.others {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), takeWithin)
	defer cancel()
	_, err := s.computers.Key(ctx, l.id)
	l.stopped.Store(err != nil || s.computers.Held(l.id))
}

// Alive implements Lines.
func (s *Server) Alive(providerID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lines[providerID] != nil
}

// Any says whether any computer at all has a line here.
func (s *Server) Any() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.lines) > 0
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

// Helps implements Lines.
func (s *Server) Helps(place string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.at(place) != nil
}

// at returns the line of the computer that has this place, and nil when there is none. One that helps other people and
// was stopped by an administrator helps nobody: whose iPhone asks, only the computer could say. s.mu is held.
func (s *Server) at(place string) *held {
	l := s.places[Place(place)]
	if l != nil && l.others && l.stopped.Load() {
		return nil
	}
	return l
}

// ForOthers implements Lines.
func (s *Server) ForOthers() (places []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for place, l := range s.places {
		if l.others && !l.stopped.Load() {
			places = append(places, string(place))
		}
	}
	return places
}

// Help implements Lines. It returns ErrGone when no computer has this place, and else what Do returns but ErrNoRun.
// Whoever asks must not end ctx because his own caller has gone: a request that is taken back is a word on the line
// too, and a computer may take many of them for an attack and end the line.
func (s *Server) Help(ctx context.Context, place, what string, question []byte) (*http.Response, error) {
	s.mu.Lock()
	l := s.at(place)
	s.mu.Unlock()
	if l == nil {
		return nil, ErrGone
	}
	return l.help(ctx, HelpPath(place, what), question)
}

func gone(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return ErrGone
}

// onLine makes the request that goes down the line. It is a new one, because r is the caller's.
func onLine(ctx context.Context, runID string, r *http.Request) *http.Request {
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
			Scheme: "http", Host: "localhost",
			Path: RunPath(runID, r.URL.Path), RawPath: RunPath(runID, r.URL.EscapedPath()),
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
