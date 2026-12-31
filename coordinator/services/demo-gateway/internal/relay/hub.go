// Package relay passes the messages of a demo between the visitor and the device
// (docs/contracts/demo-v1, ADR 0006).
//
// One pod has a demo, by a lease with a number (package control). A socket that comes to
// another pod is passed on to that one. The pictures, touches and texts are in memory only
// until they are written, and never in a log.
package relay

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"regexp"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/go-chi/chi/v5"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/iogrid/iogrid/coordinator/services/demo-gateway/internal/control"
	"github.com/iogrid/iogrid/coordinator/services/demo-gateway/internal/wire"
	"github.com/iogrid/iogrid/coordinator/shared/fault"
	sharedserver "github.com/iogrid/iogrid/coordinator/shared/server"
	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
)

// In seconds. None of them is a limit for a phone that runs. What build-gateway decides (how long
// somebody may be away who waits) comes with its answers.
const (
	renewEvery  = 5
	lineEvery   = 2 // the same while he waits: with it comes whether a Mac can run his phone at all
	warnBefore  = 30
	firstWithin = 5  // the first message of a visitor
	helloWithin = 10 // the first message of a device
	deviceTakes = 10 // one message
	viewerTakes = 15 // one message, a picture of 1 MiB at most
	pingEvery   = 15
	pongWithin  = 20
	backEvery   = 5 // these three for a device that can come back: it loses nothing when its connection is ended by mistake
	backWithin  = 5
	backRounds  = 3
	askEvery    = 2 // and each time it answers. One that says nothing for quietFor may have a dead line
	quietFor    = 6
	afterBye    = 30  // to open a page again that was closed
	awayAfter   = 120 // the visitor is told that the line of his phone may take a while

	visitorRate = 120     // messages a second
	deviceBytes = 2 << 20 // a second
)

// Control is what this package needs of build-gateway.
type Control interface {
	Hold(ctx context.Context, id string, req control.Request) (*control.Answer, error)
}

// Options of a Hub. A 0 takes the default.
//
// No limit counts the address of a visitor, and nothing here reads it: our entries hide it,
// so all visitors can come with the same one, and one of them could shut out the others.
type Options struct {
	Control Control
	Self    string   // host:port where the other pods reach this one
	Token   string   // that the pods show each other
	Origins []string // of the pages that may show a demo
	Logger  *slog.Logger

	Sockets   int // that have shown a key, at a time, 400
	PerDemo   int // of them, 8: a visitor has one, or two for a moment
	Strangers int // visitors who have not shown a key yet, 100; the oldest one makes room
	Checks    int // of keys, at a time, 10, and as many of those whose demo is here already

	Second     time.Duration // shorter in tests
	Registerer prometheus.Registerer
}

// Hub has the demos of this pod.
type Hub struct {
	Options
	log   *slog.Logger
	count counters

	// Nobody can guess the id of a demo. So the sockets of a demo that is here already have places
	// of their own, and a flood of made-up ones does not hold them up.
	checks, checksOfOurs chan struct{}
	devices              chan struct{} // of demos that are not here, while their key is not checked yet

	stops chan struct{} // closed when this pod stops

	mu        sync.Mutex
	sessions  map[string]*session
	stopping  bool
	sockets   int
	perDemo   map[string]int
	strangers []*socket // the one that has been silent the longest is the first
}

type counters struct {
	ended, pictures, tries, lines      *prometheus.CounterVec
	bytes, directPictures, directBytes prometheus.Counter
}

// New makes a Hub.
func New(o Options) (*Hub, error) {
	if o.Control == nil || o.Self == "" || o.Token == "" {
		return nil, errors.New("relay: build-gateway, the own address and the token are needed")
	}
	o.Sockets, o.PerDemo, o.Strangers, o.Checks = cmp.Or(o.Sockets, 400), cmp.Or(o.PerDemo, 8), cmp.Or(o.Strangers, 100), cmp.Or(o.Checks, 10)
	o.Second = cmp.Or(o.Second, time.Second)
	h := &Hub{Options: o, stops: make(chan struct{}), log: cmp.Or(o.Logger, slog.Default()), checks: make(chan struct{}, o.Checks), checksOfOurs: make(chan struct{}, o.Checks),
		devices:  make(chan struct{}, o.Strangers),
		sessions: map[string]*session{}, perDemo: map[string]int{}, count: counters{
			ended:    prometheus.NewCounterVec(prometheus.CounterOpts{Name: "demo_gateway_demos_ended_total", Help: "Demos that ended in this pod, by reason."}, []string{"reason"}),
			pictures: prometheus.NewCounterVec(prometheus.CounterOpts{Name: "demo_gateway_pictures_total", Help: "Pictures: sent, dropped for a slow visitor, or of the wrong kind."}, []string{"result"}),
			bytes:    prometheus.NewCounter(prometheus.CounterOpts{Name: "demo_gateway_picture_bytes_total", Help: "Bytes of the pictures that were sent."}),
			tries: prometheus.NewCounterVec(prometheus.CounterOpts{Name: "demo_gateway_direct_tries_total",
				Help: "Tries of a direct way: begun, direct (the visitor sees the picture), failed before that, or lost after it. One that ends with its visitor is neither."}, []string{"result"}),
			lines: prometheus.NewCounterVec(prometheus.CounterOpts{Name: "demo_gateway_device_lines_total",
				Help: "Lines of devices that broke, and those that came back. The rest ends as device_lost."}, []string{"result"}),
			directPictures: prometheus.NewCounter(prometheus.CounterOpts{Name: "demo_gateway_direct_pictures_total", Help: "Pictures that went directly, as the devices say."}),
			directBytes:    prometheus.NewCounter(prometheus.CounterOpts{Name: "demo_gateway_direct_picture_bytes_total", Help: "Bytes of the pictures that went directly, as the devices say."}),
		}}
	if o.Registerer != nil {
		gauge := func(name, help string, v func() int) prometheus.Collector {
			return prometheus.NewGaugeFunc(prometheus.GaugeOpts{Name: name, Help: help}, func() float64 {
				h.mu.Lock()
				defer h.mu.Unlock()
				return float64(v())
			})
		}
		for _, c := range []prometheus.Collector{h.count.ended, h.count.pictures, h.count.bytes, h.count.tries, h.count.lines, h.count.directPictures, h.count.directBytes,
			gauge("demo_gateway_demos", "Demos that this pod has.", func() int { return len(h.sessions) }),
			gauge("demo_gateway_sockets", "Sockets of visitors and devices, those passed on included.", func() int { return h.sockets }),
			gauge("demo_gateway_strangers", "Visitors who have not shown a key yet.", func() int { return len(h.strangers) }),
		} {
			if err := o.Registerer.Register(c); err != nil {
				return nil, err
			}
		}
	}
	return h, nil
}

func (h *Hub) seconds(n int) time.Duration { return time.Duration(n) * h.Second }

// known keeps the label of a metric to words of ours.
func known(reason string) string {
	if isWord(reason) {
		return reason
	}
	return "other"
}

var (
	isWord = regexp.MustCompile(`^[a-z_]{1,30}$`).MatchString
	isID   = regexp.MustCompile(`^[0-9a-f]{32}$`).MatchString
)

// Public has the two sockets for the outside.
func (h *Hub) Public(r chi.Router) {
	r.Get("/v1/demos/{id}/view", h.view)
	r.Get("/v1/demos/{id}/device", h.fromVM)
}

// Internal is for the other pods. It has a listener of its own, which stays open while the
// pod stops: the visitor of a demo that goes on here may have to connect again.
func (h *Hub) Internal() http.Handler {
	r := chi.NewRouter()
	// As Run of shared/server has them for the other listener. The time stands first, because
	// BodySize itself reads a body that does not say its length.
	r.Use(sharedserver.BodyWithin(h.seconds(firstWithin)), sharedserver.BodySize(nil))
	r.Get("/internal/v1/demos/{id}/{as}", h.passedOn)
	r.Post("/internal/v1/demos/{id}/moved", h.moved)
	return r
}

// stranger takes a visitor in who has not shown a key. When there are too many, the one
// that has been silent the longest has to go: the page of a real visitor shows its key at
// once, so nobody can shut him out with sockets that say nothing.
func (h *Hub) stranger(conn *socket) (known func()) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.strangers) >= h.Strangers {
		// At once and without a word. Close waits up to 5 s for an answer, which a stranger need
		// not give, and a flood would hold as many sockets as come in that time.
		oldest := h.strangers[0]
		oldest.gone()
		_ = oldest.tcp.Close()
		h.strangers = slices.Delete(h.strangers, 0, 1)
	}
	h.strangers = append(h.strangers, conn)
	return func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		if i := slices.Index(h.strangers, conn); i >= 0 {
			h.strangers = slices.Delete(h.strangers, i, i+1)
		}
	}
}

// place takes one for a socket that belongs to a demo.
func (h *Hub) place(id string) (free func(), ok bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.sockets >= h.Sockets || h.perDemo[id] >= h.PerDemo {
		return nil, false
	}
	h.sockets++
	h.perDemo[id]++
	return func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		h.sockets--
		if h.perDemo[id]--; h.perDemo[id] == 0 {
			delete(h.perDemo, id)
		}
	}, true
}

func refuse(w http.ResponseWriter, status int, code, text string) {
	if status == http.StatusTooManyRequests || status == http.StatusServiceUnavailable {
		w.Header().Set("Retry-After", "5")
	}
	svcauth.Error(w, status, code, text)
}

// mayConnect looks at everything that can be seen before there is a socket.
func (h *Hub) mayConnect(w http.ResponseWriter, r *http.Request, origins []string) bool {
	origin := r.Header.Values("Origin")
	switch {
	case !isID(chi.URLParam(r, "id")):
		refuse(w, http.StatusNotFound, "not_found", "there is no such demo")
	case !slices.Contains(websocketProtocols(r), wire.Protocol):
		refuse(w, http.StatusBadRequest, "wrong_protocol", "this is a WebSocket with the sub-protocol "+wire.Protocol)
	case len(origin) > 1 || len(origin) == 1 && !slices.Contains(origins, origin[0]):
		refuse(w, http.StatusForbidden, "wrong_origin", "this website may not connect here")
	default:
		return true
	}
	return false
}

func accept(w http.ResponseWriter, r *http.Request, limit int64) (*socket, error) {
	taken := &hijacked{ResponseWriter: w}
	conn, err := websocket.Accept(taken, r, &websocket.AcceptOptions{
		Subprotocols: []string{wire.Protocol}, CompressionMode: websocket.CompressionDisabled,
		InsecureSkipVerify: true, // mayConnect has looked at the Origin, with an exact list
	})
	if err != nil {
		return nil, err
	}
	conn.SetReadLimit(limit)
	return &socket{Conn: conn, tcp: taken.tcp, wire: taken.wire}, nil
}

// hijacked remembers the connection under a WebSocket.
type hijacked struct {
	http.ResponseWriter
	tcp  net.Conn
	wire *heardOn
}

// heardOn knows when the last bytes came: a picture may be on its way for a while, and until then no message has come.
type heardOn struct {
	net.Conn
	at atomic.Int64
}

func (c *heardOn) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	if n > 0 {
		c.at.Store(time.Now().UnixNano())
	}
	return n, err
}

func (h *hijacked) Hijack() (conn net.Conn, b *bufio.ReadWriter, err error) {
	conn, b, err = http.NewResponseController(h.ResponseWriter).Hijack()
	if err != nil {
		return nil, nil, err
	}
	h.tcp, h.wire = conn, &heardOn{Conn: conn}
	return h.wire, b, nil
}

// socket is a connection that knows how many messages came in.
type socket struct {
	*websocket.Conn
	tcp   net.Conn // to end it while a Close waits: CloseNow does nothing then
	wire  *heardOn // nil: only a message proves that its other end is there
	gone  func()   // of a stranger: ends what still goes on for him
	heard atomic.Int64
	last  atomic.Int64              // when the last message came
	quiet atomic.Bool               // it has not answered the last ping in time
	pong  atomic.Pointer[time.Time] // the last answer to one
	sign  atomic.Pointer[time.Time] // the same, of a connection that alive has ended
}

// lastSign is when the other end was surely there, for a connection that has just ended.
func (s *socket) lastSign() time.Time {
	if t := s.sign.Load(); t != nil {
		return *t
	}
	return time.Now()
}

// lastPong is the same for a connection that is dead, and nobody has noticed.
func (s *socket) lastPong() time.Time {
	if t := s.pong.Load(); t != nil {
		return *t
	}
	return time.Time{}
}

// lastHeard is when the other end has sent something.
func (s *socket) lastHeard() time.Time {
	at := s.last.Load()
	if s.wire != nil {
		at = max(at, s.wire.at.Load())
	}
	return time.Unix(0, at)
}

func (s *socket) Read(ctx context.Context) (websocket.MessageType, []byte, error) {
	kind, raw, err := s.Conn.Read(ctx)
	if err == nil {
		s.heard.Add(1)
		s.last.Store(time.Now().UnixNano())
	}
	return kind, raw, err
}

// view is the socket of a visitor. His key comes with the first message: a browser cannot
// set a header, and a path or a sub-protocol is written to logs.
func (h *Hub) view(w http.ResponseWriter, r *http.Request) {
	if !h.mayConnect(w, r, h.Origins) {
		return
	}
	conn, err := accept(w, r, wire.MaxShort)
	if err != nil {
		return
	}
	ctx, cancel := context.WithCancel(context.WithoutCancel(r.Context()))
	conn.gone = cancel
	known := h.stranger(conn)
	defer known() // the last of all: he counts until his connection is closed
	defer func() { _ = conn.CloseNow() }()
	defer cancel()

	late := time.AfterFunc(h.seconds(firstWithin), func() { _ = conn.Close(wire.CloseNoFirst, "") })
	kind, raw, err := conn.Read(ctx)
	if !late.Stop() || err != nil {
		return
	}
	key, err := wire.ViewerKey(raw)
	if err != nil || kind != websocket.MessageText {
		_ = conn.Close(wire.CloseBroken, "")
		return
	}
	id := chi.URLParam(r, "id")
	s, holder, a, err := h.find(ctx, id, control.AsViewer, key)
	switch {
	case errors.Is(err, control.ErrUnknown):
		_ = conn.Close(wire.CloseUnknown, "")
		return
	case err != nil:
		if !notNow(err) {
			h.log.Error("cannot ask who has a demo", slog.String("demo_id", id), slog.String("error", err.Error()))
		}
		_ = conn.Close(websocket.StatusServiceRestart, "")
		return
	}
	free, ok := h.place(id)
	if !ok {
		_ = conn.Close(websocket.StatusTryAgainLater, "")
		return
	}
	defer free()
	if s != nil || holder != "" { // who only reads how his demo ended stays among the strangers
		known()
	}
	go h.alive(ctx, conn, never)
	switch {
	case s != nil:
		s.serveViewer(ctx, conn)
	case holder != "":
		h.passOn(ctx, conn, holder, a, id, control.AsViewer)
	default:
		to, cancel := context.WithTimeout(ctx, h.seconds(viewerTakes))
		defer cancel()
		_ = conn.Write(to, websocket.MessageText, stateMessage(a.State))
		_ = conn.Close(websocket.StatusNormalClosure, "")
	}
}

// fromVM is the socket of a device. No website may open it: no Origin is allowed.
func (h *Hub) fromVM(w http.ResponseWriter, r *http.Request) {
	if !h.mayConnect(w, r, nil) {
		return
	}
	ctx, cancel := context.WithCancel(context.WithoutCancel(r.Context()))
	defer cancel()
	id := chi.URLParam(r, "id")
	leave, ok := h.knock(id)
	if !ok {
		refuse(w, http.StatusServiceUnavailable, "busy", "try again")
		return
	}
	s, holder, a, err := h.find(ctx, id, control.AsDevice, svcauth.Bearer(r.Header))
	leave()
	switch {
	case errors.Is(err, control.ErrUnknown):
		refuse(w, http.StatusUnauthorized, "unauthorized", "no such demo, or the wrong key")
		return
	case errors.Is(err, control.ErrSpent):
		refuse(w, http.StatusConflict, "key_spent", "the demo has its device already")
		return
	case notNow(err):
		refuse(w, http.StatusServiceUnavailable, "busy", "try again")
		return
	case err != nil:
		no := fault.New(r, fmt.Errorf("who has the demo %s: %w", id, err), fault.TryAgain)
		refuse(w, no.Status, no.Code, no.Message)
		return
	case s == nil && holder == "":
		refuse(w, http.StatusGone, "over", "the demo is over")
		return
	}
	free, ok := h.place(id)
	if !ok {
		refuse(w, http.StatusTooManyRequests, "too_many", "too many connections, try again")
		return
	}
	defer free()
	returns := func() bool { return a.Again } // of a phone in another pod nobody here knows more than its key
	if s != nil {
		returns = s.comesBack
	}
	if s != nil && s.takesBack() {
		w.Header().Set(saysKept, "yes")
	}
	conn, err := accept(w, r, wire.MaxPicture)
	if err != nil {
		return
	}
	defer func() { _ = conn.CloseNow() }()
	go h.alive(ctx, conn, returns)
	switch {
	case s != nil:
		s.serveDevice(ctx, conn, a.Again)
	case a.Again:
		h.passOn(ctx, conn, holder, a, id, control.AsReturning)
	default:
		h.passOn(ctx, conn, holder, a, id, control.AsDevice)
	}
}

// knock takes a device in whose key is not checked yet. So many wait for that and no more: each
// one is a call that stays open for up to 5 s, also when its caller has gone. The device of a
// demo that is here waits behind nobody but whoever knows the same demo, and every real one
// tries again by itself.
func (h *Hub) knock(id string) (leave func(), ok bool) {
	if s := h.here(id); s != nil {
		if s.knocking.Add(1) > int64(h.PerDemo) {
			s.knocking.Add(-1)
			return nil, false
		}
		return func() { s.knocking.Add(-1) }, true
	}
	select {
	case h.devices <- struct{}{}:
		return func() { <-h.devices }, true
	default:
		return nil, false
	}
}

// passedOn is a socket that another pod got. That pod has checked the key.
func (h *Hub) passedOn(w http.ResponseWriter, r *http.Request) {
	id, as := chi.URLParam(r, "id"), chi.URLParam(r, "as")
	if !svcauth.Allowed(r, h.Token) {
		refuse(w, http.StatusUnauthorized, "unauthorized", "missing or wrong token")
		return
	}
	s := h.here(id)
	if s == nil || !slices.Contains([]string{control.AsViewer, control.AsDevice, control.AsReturning}, as) {
		refuse(w, http.StatusConflict, "not_here", "this pod does not have the demo")
		return
	}
	free, ok := h.place(id)
	if !ok {
		refuse(w, http.StatusTooManyRequests, "too_many", "too many connections, try again")
		return
	}
	defer free()
	limit := int64(wire.MaxPicture)
	if as == control.AsViewer {
		limit = wire.MaxShort
	}
	conn, err := accept(w, r, limit)
	if err != nil {
		return
	}
	conn.wire = nil // that pod lives, whatever is behind it
	defer func() { _ = conn.CloseNow() }()
	ctx, cancel := context.WithCancel(context.WithoutCancel(r.Context()))
	defer cancel()
	if as == control.AsViewer {
		go h.alive(ctx, conn, never)
		s.serveViewer(ctx, conn)
	} else {
		go h.alive(ctx, conn, s.comesBack)
		s.serveDevice(ctx, conn, as == control.AsReturning)
	}
}

// These are no faults: the next try finds a place, or another pod.
var (
	errFull  = errors.New("too many keys to check")
	errStops = errors.New("this pod stops")
)

func notNow(err error) bool { return errors.Is(err, errFull) || errors.Is(err, errStops) }

// find checks the key of a socket and says who has its demo: a session of this pod, or the
// address of another one. Neither: the demo is over. While build-gateway does not answer, a demo
// that is here opens for the keys that have opened it before.
func (h *Hub) find(ctx context.Context, id, as, key string) (s *session, holder string, a *control.Answer, err error) {
	limit, cancel := context.WithTimeout(ctx, h.seconds(firstWithin))
	defer cancel()
	checks := h.checks
	if h.here(id) != nil {
		checks = h.checksOfOurs
	}
	select {
	case checks <- struct{}{}:
	case <-limit.Done():
		return nil, "", nil, errFull
	}
	hash := control.Hash(key)
	// Not cut off when he has to go: the lease may be ours by then, and nobody would have it.
	a, err = h.Control.Hold(context.WithoutCancel(ctx), id, control.Request{Relay: h.Self, As: as, KeySHA256: hash})
	<-checks
	if err != nil {
		if s := h.here(id); s != nil && !errors.Is(err, control.ErrUnknown) && !errors.Is(err, control.ErrSpent) && s.knows(as, hash) {
			return s, "", &control.Answer{Again: as == control.AsDevice}, nil
		}
		return nil, "", nil, err
	}
	if a.State.State == control.Ended {
		return nil, "", a, nil
	}
	if !a.Mine {
		if a.Holder != h.Self {
			return nil, a.Holder, a, nil
		}
		// The other socket of this demo has just got the lease, or this program was started
		// anew at the same address. Then there is nothing here until the old lease is over.
		for end := time.Now().Add(h.Second); time.Now().Before(end); time.Sleep(h.Second / 50) {
			if s := h.session(id, a.Epoch); s != nil {
				s.learns(as, hash)
				return s, "", a, nil
			}
		}
		return nil, "", nil, fault.Away("this pod has a lease without a session")
	}
	s = newSession(h, id, a)
	s.learns(as, hash)
	h.mu.Lock()
	old, stopping := h.sessions[id], h.stopping
	if !stopping {
		h.sessions[id] = s
	}
	h.mu.Unlock()
	if old != nil { // it lost its lease without noticing yet
		old.closeAll(websocket.StatusServiceRestart)
	}
	if stopping {
		_, _ = s.hold(control.Request{Release: true})
		return nil, "", nil, errStops
	}
	s.log.Info("demo taken", slog.Int64("epoch", a.Epoch))
	go func() {
		if !s.fetch() {
			s.log.Info("the pod that had a demo does not answer")
		}
	}()
	go s.loop()
	return s, "", a, nil
}

func (h *Hub) session(id string, epoch int64) *session {
	h.mu.Lock()
	defer h.mu.Unlock()
	if s := h.sessions[id]; s != nil && s.epoch == epoch {
		return s
	}
	return nil
}

// here is the session of a demo that this pod has, whatever its number.
func (h *Hub) here(id string) *session {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.sessions[id]
}

func (h *Hub) forget(s *session) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.sessions[s.id] == s {
		delete(h.sessions, s.id)
	}
}

// Stop gives every demo away. Both ends connect again, and another pod has it. Only a device that
// cannot come back keeps its demo here until that ends, as long as ctx allows. So does each while
// build-gateway does not answer: nobody else could have it.
func (h *Hub) Stop(ctx context.Context) {
	h.mu.Lock()
	if !h.stopping {
		close(h.stops)
	}
	h.stopping = true
	all := make([]*session, 0, len(h.sessions))
	for _, s := range h.sessions {
		all = append(all, s)
	}
	h.mu.Unlock()
	for _, s := range all {
		s.stop()
	}
	for _, s := range all {
		select {
		case <-s.done:
		case <-ctx.Done():
			s.log.Error("demo cut off: the pod had to stop")
			s.closeAll(websocket.StatusServiceRestart)
		}
	}
	// The last messages and the end of the sockets.
	for end := time.Now().Add(5 * h.Second); ctx.Err() == nil && time.Now().Before(end) && h.open() > 0; {
		time.Sleep(h.Second / 20)
	}
}

func patience(returns bool) (every, within, rounds int) {
	if returns {
		return backEvery, backWithin, backRounds
	}
	return pingEvery, pongWithin, 2
}

func never() bool { return false }

func (h *Hub) open() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.sockets
}

// alive ends a connection whose other end does not answer any more. It asks twice: on a
// slow line a ping can wait for a while behind a large picture. One that comes back whenever it is
// ended is asked more often and has less time: the sooner its visitor knows that nobody hears him.
func (h *Hub) alive(ctx context.Context, conn *socket, returns func() bool) {
	last := time.Now()
	asked := last
	for silent := 0; ; {
		every, _, _ := patience(returns())
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Until(asked.Add(h.seconds(every)))):
		}
		asked = time.Now()
		_, within, rounds := patience(returns()) // its hello may have come while this waited
		heard := conn.heard.Load()
		to, cancel := context.WithTimeout(ctx, h.seconds(within))
		err := conn.Ping(to)
		cancel()
		// On a slow line the answer waits behind what the other end has sent before.
		if silent++; err == nil || conn.heard.Load() > heard {
			now := time.Now()
			silent, last = 0, now
			conn.pong.Store(&now)
			conn.quiet.Store(false)
		} else if silent >= rounds || errors.Is(err, net.ErrClosed) {
			conn.sign.Store(&last)
			_ = conn.CloseNow()
			return
		} else {
			conn.quiet.Store(true)
		}
	}
}
