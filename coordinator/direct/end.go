package direct

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/pion/transport/v5"
)

// Config says where an end comes from.
type Config struct {
	// URL is where our service introduces: https://…/v1/programs/{id}/direct, or /v1/ai/direct with a Model.
	URL string
	// Header has the ioGrid key.
	Header  http.Header
	Model   string
	Version string // of the program that this is in
	HTTP    *http.Client
	// Hidden looks for no direct way. No STUN server is asked, and no home learns the address of this computer: it
	// sees that of our service. The connection is encrypted from end to end as every other one.
	Hidden bool
	// Changed is called when a home was reached or lost, or has another way now. It returns at once.
	Changed func()

	// Listen and Net are for tests: a network that is made up.
	Listen func() (net.PacketConn, error)
	Net    transport.Net
}

// End is one end of the connections to all homes that have a copy of a program.
type End struct {
	config   Config
	key      *Key
	socket   *socket
	sessions atomic.Uint32 // how many there ever were
	rounds   atomic.Uint32 // the same: a later one has a higher number, whatever connection it is for

	over  atomic.Bool // no home will come any more
	link  atomic.Pointer[wire]
	mu    sync.Mutex
	stun  []string
	homes []*kept
}

// kept is a home that our service has named.
type kept struct {
	cert    []byte
	counted bool
	hidden  bool
	slot    byte
	session *Session
	tally   *tally // the numbers of calls go on, for the two certificates stay the same
	looks   *Limit // and the home gets no more looks by a new connection
	stop    context.CancelFunc
}

// ErrRefused says that our service does not introduce this end, or not any more: the key or the program is wrong.
var ErrRefused = errors.New("direct: our service has refused")

// New makes an end. Run brings it to life.
func New(config Config) (*End, error) {
	// QUIC would tell the customer on his screen how to change his system.
	_ = os.Setenv("QUIC_GO_DISABLE_RECEIVE_BUFFER_WARNING", "true")
	key, err := NewKey()
	if err != nil {
		return nil, err
	}
	socket, err := listen(config.Listen, config.Net, config.Hidden)
	if err != nil {
		return nil, fmt.Errorf("direct: %w", err)
	}
	return &End{config: config, key: key, socket: socket}, nil
}

func (e *End) changed() {
	if e.config.Changed != nil {
		e.config.Changed()
	}
}

func (e *End) stunServers() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.stun
}

// Run keeps the link to our service and with it the connections to the homes, until ctx ends or our service
// says that it knows neither the key nor the program. The connections outlive the link.
func (e *End) Run(ctx context.Context) error {
	defer e.over.Store(true)
	defer e.socket.close()
	var all sync.WaitGroup
	defer all.Wait()
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	all.Go(func() { e.lookAtNetwork(ctx) })
	for wait := time.Duration(0); ; {
		began := time.Now()
		if err := e.keepLink(ctx, &all); errors.Is(err, ErrRefused) {
			return err
		}
		if time.Since(began) > time.Minute {
			wait = 0
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
		wait = min(max(2*wait, 250*time.Millisecond), 30*time.Second)
	}
}

const (
	// signEvery and goneAfter: a link without a sign of life is given up, for a TCP connection whose network
	// has gone away stays for minutes.
	signEvery = 2 * time.Second
	goneAfter = 4 * time.Second
	// goneSoon is the same when this computer has just changed its network.
	goneSoon = time.Second
	// lookEvery is how often it looks whether it has.
	lookEvery = 500 * time.Millisecond
)

// wire is the WebSocket to our service.
type wire struct {
	ws      *websocket.Conn
	words   chan []byte
	packets Waiting
	moved   chan struct{}
}

func (w *wire) Say(m Message) {
	select {
	case w.words <- m.Write():
	default: // the link is stuck and ends within goneAfter; what matters is said again on the next one
	}
}

func (w *wire) Carry(slot byte, packet []byte) {
	w.packets.Put(AppendRecord(make([]byte, 0, recordHead+len(packet)), slot, packet))
}

func (w *wire) write(ctx context.Context) error {
	buf := make([]byte, 0, MaxBinary)
	for {
		var err error
		select { // words first
		case word := <-w.words:
			err = w.ws.Write(ctx, websocket.MessageText, word)
		default:
			select {
			case <-ctx.Done():
				return ctx.Err()
			case word := <-w.words:
				err = w.ws.Write(ctx, websocket.MessageText, word)
			case packet := <-w.packets:
				err = w.ws.Write(ctx, websocket.MessageBinary, w.packets.Drain(buf[:0], packet))
			}
		}
		if err != nil {
			return err
		}
	}
}

func (w *wire) signs(ctx context.Context) error {
	for {
		wait := goneAfter
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-w.moved:
			wait = goneSoon
		case <-time.After(signEvery):
		}
		within, done := context.WithTimeout(ctx, wait)
		err := w.ws.Ping(within)
		done()
		if err != nil {
			return err
		}
	}
}

func (e *End) keepLink(ctx context.Context, all *sync.WaitGroup) error {
	within, done := context.WithTimeout(ctx, 10*time.Second)
	defer done()
	ws, answer, err := websocket.Dial(within, e.config.URL, &websocket.DialOptions{
		HTTPClient: e.config.HTTP, HTTPHeader: e.config.Header, Subprotocols: []string{Protocol},
	})
	if err != nil {
		if answer != nil && slices.Contains([]int{http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound}, answer.StatusCode) {
			return ErrRefused
		}
		return err
	}
	defer func() { _ = ws.CloseNow() }()
	if ws.Subprotocol() != Protocol {
		return ErrRefused
	}
	ws.SetReadLimit(MaxBinary + recordHead)
	hello := Message{Kind: Hello, Version: e.config.Version, Cert: e.key.Cert(), Model: e.config.Model}
	if err := ws.Write(within, websocket.MessageText, hello.Write()); err != nil {
		return err
	}
	w := &wire{ws: ws, words: make(chan []byte, 256), packets: NewWaiting(), moved: make(chan struct{}, 1)}
	e.link.Store(w)
	linkCtx, stop := context.WithCancel(ctx)
	defer stop()
	var both sync.WaitGroup
	defer both.Wait()
	defer stop()
	for _, part := range []func(context.Context) error{w.write, w.signs} {
		both.Go(func() {
			if part(linkCtx) != nil {
				stop()
			}
		})
	}
	defer e.unlink()
	for {
		kind, raw, err := ws.Read(linkCtx)
		if err != nil {
			return err
		}
		if kind == websocket.MessageBinary {
			if err := e.packets(raw); err != nil {
				return err
			}
			continue
		}
		m, err := Read(raw)
		if err != nil {
			return err
		}
		switch m.Kind {
		case Welcome:
			e.mu.Lock()
			e.stun = m.Stun
			e.mu.Unlock()
		case Home:
			e.home(ctx, all, w, m)
		case Gone:
			e.gone(m.Slot)
		case Bye:
			if m.Why == ByeRefused {
				return ErrRefused
			}
			return errors.New("direct: our service has ended the link: " + m.Why)
		default:
			if s := e.at(m.Slot); s != nil {
				s.hear(m)
			}
		}
	}
}

func (e *End) packets(raw []byte) error {
	for len(raw) > 0 {
		slot, packet, rest, err := CutRecord(raw)
		if err != nil {
			return err
		}
		if s := e.at(slot); s != nil {
			s.relay.deliver(packet)
		}
		raw = rest
	}
	return nil
}

func (e *End) at(slot byte) *Session {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, k := range e.homes {
		if slot != 0 && k.slot == slot {
			return k.session
		}
	}
	return nil
}

// gone: our service has no way to that home now. A direct one stays.
func (e *End) gone(slot byte) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, k := range e.homes {
		if k.slot == slot {
			k.slot = 0
			k.session.relay.link.Store(nil)
		}
	}
}

// unlink: the link is gone. The connections stay, and wait for the next one or live on their direct way.
func (e *End) unlink() {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, k := range e.homes {
		k.slot = 0
		k.session.relay.link.Store(nil)
	}
}

// home takes a home that our service names. The same certificate means the same connection, which goes on.
func (e *End) home(ctx context.Context, all *sync.WaitGroup, w *wire, m Message) {
	e.mu.Lock()
	defer e.mu.Unlock()
	link := &linked{Link: w, slot: m.Slot}
	for _, k := range e.homes {
		if bytes.Equal(k.cert, m.Cert) {
			k.slot = m.Slot
			k.session.relay.link.Store(link)
			knock(k.session.fresh)
			return
		}
	}
	ctx, stop := context.WithCancel(ctx)
	k := &kept{cert: m.Cert, counted: m.Counted, hidden: m.Hidden, slot: m.Slot, stop: stop, tally: &tally{end: e, home: m.Cert}, looks: &Limit{Most: LooksAtOnce, Every: LookEvery}}
	k.session = e.newSession(k)
	k.session.relay.link.Store(link)
	e.homes = append(e.homes, k)
	all.Go(func() { e.keep(ctx, k) })
}

// keep connects to a home, and again for as long as our service has a way to it.
func (e *End) keep(ctx context.Context, k *kept) {
	defer k.stop()
	for wait := time.Second; ; wait = min(2*wait, time.Minute) {
		began := time.Now()
		_ = k.session.run(ctx)
		if time.Since(began) > time.Minute {
			wait = time.Second
		}
		e.mu.Lock()
		if ctx.Err() != nil || k.slot == 0 {
			e.homes = slices.DeleteFunc(e.homes, func(other *kept) bool { return other == k })
			e.mu.Unlock()
			return
		}
		link := k.session.relay.link.Load()
		k.session = e.newSession(k)
		k.session.relay.link.Store(link)
		e.mu.Unlock()
		select {
		case <-ctx.Done():
		case <-time.After(wait):
		}
	}
}

// lookAtNetwork sees that this computer has other addresses than before.
func (e *End) lookAtNetwork(ctx context.Context) {
	last := e.addresses()
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(lookEvery):
		}
		now := e.addresses()
		if now == last {
			continue
		}
		last = now
		if link := e.link.Load(); link != nil {
			knock(link.moved)
		}
		for _, s := range e.all() {
			knock(s.moved)
		}
	}
}

func (e *End) addresses() string {
	var list []string
	if e.config.Net != nil {
		faces, _ := e.config.Net.Interfaces()
		for _, face := range faces {
			at, _ := face.Addrs()
			for _, a := range at {
				list = append(list, a.String())
			}
		}
	} else {
		at, _ := net.InterfaceAddrs()
		for _, a := range at {
			list = append(list, a.String())
		}
	}
	slices.Sort(list)
	return strings.Join(list, " ")
}

func (e *End) all() []*Session {
	e.mu.Lock()
	defer e.mu.Unlock()
	all := make([]*Session, 0, len(e.homes))
	for _, k := range e.homes {
		all = append(all, k.session)
	}
	return all
}

// atOnce is how many connections one copy gets before the next one is asked as well: as many as the way over
// our service allows for a program.
const atOnce = 16

// Nearest returns the homes that are connected, the best first: those with a place free, and of them the
// nearest.
func (e *End) Nearest() []*Session {
	type choice struct {
		s   *Session
		now *Now
	}
	var choices []choice
	for _, s := range e.all() {
		if now := s.Now(); now != nil {
			choices = append(choices, choice{s, now})
		}
	}
	slices.SortStableFunc(choices, func(a, b choice) int {
		if fullA, fullB := a.now.Open/atOnce, b.now.Open/atOnce; fullA != fullB {
			return fullA - fullB
		}
		return int(a.now.Time - b.now.Time)
	})
	sessions := make([]*Session, len(choices))
	for i, c := range choices {
		sessions[i] = c.s
	}
	return sessions
}

// Dial opens a connection to the port of the nearest copy.
func (e *End) Dial() (net.Conn, error) {
	for _, s := range e.Nearest() {
		if conn, err := s.Dial(); err == nil {
			return conn, nil
		}
	}
	return nil, ErrNotNow
}
