// Package meet is the service that introduces a customer's end to the homes that have a copy of his program
// (docs/contracts/direct-v1.md). It knows who both of them are, tells each the other's certificate and the
// addresses that it needs, and passes their packets on until they have found a direct way. It cannot read
// these packets, and it writes no address down.
package meet

import (
	"bufio"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/pion/ice/v4"

	"github.com/iogrid/iogrid/coordinator/direct"
)

// Run is one copy of a program that is ready.
type Run struct {
	ID, ProviderID string
	// From is the address from which the line of its computer comes to us, as far as we know it.
	From netip.Addr
}

// Service introduces.
type Service struct {
	// Open begins POST /v1/runs/{run}/direct on the line to a computer and returns its answer as soon as that
	// begins. ErrNotThere: the program on that computer knows no direct way.
	Open func(ctx context.Context, run Run, up io.Reader) (io.ReadCloser, error)
	// Stun are the servers that tell an end how the internet sees it, as host:port.
	Stun []string
	// Used hears which way a connection takes, for the numbers: relay, or direct with the kind of the home's
	// address.
	Used func(way, kind string)
	// From is the address from which a customer comes to us. Without it nobody is told an address inside a home.
	From func(*http.Request) netip.Addr
	Log  *slog.Logger

	calls calls
	trust trust
}

// ErrNotThere says that a computer cannot do this: its program is older, or the run is not there.
var ErrNotThere = errors.New("meet: this computer has no direct way")

// To is what a customer wants to reach.
type To struct {
	// Runs returns the copies that are ready now. It is asked every few seconds.
	Runs func(ctx context.Context) ([]Run, error)
	// Counter is set when the use is charged by its amount, and Who then names the customer who pays.
	Counter Counter
	Who     string
}

const (
	// lookEvery is how often we look for new copies, and tryAgain how long a home that did not answer is left
	// alone.
	lookEvery = 2 * time.Second
	tryAgain  = 2 * time.Second
	// oldFor is the same for one whose program knows no direct way.
	oldFor = 5 * time.Minute
	// silentFor is how long a customer's end may say nothing: it signs every 2 s.
	silentFor = 6 * time.Second
	// mostHomes is how many homes one end reaches at once.
	mostHomes = 32
)

// Serve holds the link of one customer. to is asked once he has said what he wants: with "" for the program
// in the path, else with the model. The caller has checked who he is.
func (s *Service) Serve(w http.ResponseWriter, r *http.Request, to func(ctx context.Context, model string) (To, error)) {
	if !slices.Contains(r.Header.Values("Sec-WebSocket-Protocol"), direct.Protocol) {
		http.Error(w, "this address speaks "+direct.Protocol, http.StatusBadRequest)
		return
	}
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{direct.Protocol}})
	if err != nil {
		return
	}
	defer func() { _ = ws.CloseNow() }()
	ws.SetReadLimit(direct.MaxBinary + 16)
	ctx, stop := context.WithCancel(r.Context())
	defer stop()

	within, done := context.WithTimeout(ctx, direct.HelloWithin)
	kind, raw, err := ws.Read(within)
	done()
	hello, wrong := direct.Read(raw)
	if err != nil || kind != websocket.MessageText || wrong != nil || hello.Kind != direct.Hello {
		bye(ctx, ws, "words")
		return
	}
	target, err := to(ctx, hello.Model)
	if err != nil {
		bye(ctx, ws, "unknown")
		return
	}
	c := &customer{
		service: s, ws: ws, cert: hello.Cert, to: target, homes: map[string]*home{},
		words: make(chan []byte, 256), packets: direct.NewWaiting(),
	}
	if s.From != nil {
		c.from = s.From(r)
	}
	c.say(direct.Message{Kind: direct.Welcome, Stun: s.Stun})
	var all sync.WaitGroup
	defer all.Wait()
	defer stop()
	for _, part := range []func(context.Context) error{c.write, c.look} {
		all.Go(func() { _ = part(ctx); stop() })
	}
	_ = c.read(ctx)
}

func bye(ctx context.Context, ws *websocket.Conn, why string) {
	within, done := context.WithTimeout(ctx, 2*time.Second)
	defer done()
	_ = ws.Write(within, websocket.MessageText, direct.Message{Kind: direct.Bye, Why: why}.Write())
	_ = ws.Close(websocket.StatusPolicyViolation, why)
}

// customer is the link of one customer's end.
type customer struct {
	service *Service
	ws      *websocket.Conn
	cert    []byte
	from    netip.Addr
	to      To
	words   chan []byte
	packets direct.Waiting

	mu    sync.Mutex
	homes map[string]*home // by run
}

func (c *customer) say(m direct.Message) {
	select {
	case c.words <- m.Write():
	default:
	}
}

func (c *customer) write(ctx context.Context) error {
	buf := make([]byte, 0, direct.MaxBinary)
	for {
		var err error
		select {
		case <-ctx.Done():
			return ctx.Err()
		case word := <-c.words:
			err = c.ws.Write(ctx, websocket.MessageText, word)
		case packet := <-c.packets:
			err = c.ws.Write(ctx, websocket.MessageBinary, c.packets.Drain(buf[:0], packet))
		}
		if err != nil {
			return err
		}
	}
}

func (c *customer) read(ctx context.Context) error {
	// The other end pings us. A ping is no message, so we ping as well, and one that nobody answers ends it.
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	go func() {
		defer stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-time.After(silentFor / 3):
			}
			within, done := context.WithTimeout(ctx, silentFor)
			err := c.ws.Ping(within)
			done()
			if err != nil {
				return
			}
		}
	}()
	for {
		kind, raw, err := c.ws.Read(ctx)
		if err != nil {
			return err
		}
		if kind == websocket.MessageText {
			m, err := direct.Read(raw)
			if err != nil {
				bye(ctx, c.ws, "words")
				return err
			}
			if h := c.at(m.Slot); h != nil {
				h.fromCustomer(m)
			}
			continue
		}
		for len(raw) > 0 {
			slot, packet, rest, err := direct.CutRecord(raw)
			if err != nil {
				bye(ctx, c.ws, "words")
				return err
			}
			if h := c.at(slot); h != nil && len(packet) <= direct.MaxDatagram {
				h.packets.Put(direct.AppendRecord(make([]byte, 0, len(packet)+3), direct.RecordPacket, packet))
			}
			raw = rest
		}
	}
}

func (c *customer) at(slot byte) *home {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, h := range c.homes {
		if h.slot == slot {
			return h
		}
	}
	return nil
}

// look keeps a way to each copy that is ready.
func (c *customer) look(ctx context.Context) error {
	var all sync.WaitGroup
	defer all.Wait()
	for slot := byte(0); ; {
		runs, err := c.to.Runs(ctx)
		if err == nil {
			c.mu.Lock()
			for id, h := range c.homes {
				if !slices.ContainsFunc(runs, func(r Run) bool { return r.ID == id }) {
					h.stop()
					delete(c.homes, id)
				}
			}
			for _, run := range runs {
				if h := c.homes[run.ID]; h != nil {
					h.isTogether.Store(together(c.from, run.From))
					continue
				}
				if len(c.homes) >= mostHomes || c.to.Counter != nil && !c.service.trust.has(c.to.Who, run.ProviderID) {
					continue
				}
				if slot++; slot == 0 {
					slot = 1
				}
				ctx, stop := context.WithCancel(ctx)
				h := &home{customer: c, run: run, slot: slot, stop: stop, words: make(chan []byte, 256), packets: direct.NewWaiting()}
				h.isTogether.Store(together(c.from, run.From))
				c.homes[run.ID] = h
				all.Go(func() { h.keep(ctx) })
			}
			c.mu.Unlock()
		} else if ctx.Err() == nil {
			c.service.Log.Warn("cannot look for the copies of a program", slog.String("error", err.Error()))
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(lookEvery):
		}
	}
}

// home is the way from one customer's end to one copy.
type home struct {
	customer *customer
	run      Run
	slot     byte
	stop     context.CancelFunc
	words    chan []byte
	packets  direct.Waiting

	// isTogether: both ends are in the same home.
	isTogether atomic.Bool

	mu   sync.Mutex
	cert []byte
}

func (h *home) keep(ctx context.Context) {
	for {
		err := h.open(ctx)
		wait := tryAgain
		if errors.Is(err, ErrNotThere) {
			wait = oldFor
		}
		h.customer.say(direct.Message{Kind: direct.Gone, Slot: h.slot})
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

// open opens the way to the home and passes on what comes, until it breaks.
func (h *home) open(ctx context.Context) error {
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	up, out := io.Pipe()
	var writer sync.WaitGroup
	defer writer.Wait()
	defer func() { _ = up.Close() }()
	defer stop()
	c := h.customer
	writer.Go(func() { _ = out.CloseWithError(h.write(ctx, out)) })
	from, err := c.service.Open(ctx, h.run, up)
	if err != nil {
		return err
	}
	defer func() { _ = from.Close() }()
	stream, buf := bufio.NewReaderSize(from, direct.MaxBinary), make([]byte, direct.MaxBinary)
	for {
		kind, record, err := direct.ReadRecord(stream, buf)
		if err != nil {
			return err
		}
		if kind == direct.RecordPacket {
			if len(record) <= direct.MaxDatagram {
				c.packets.Put(direct.AppendRecord(make([]byte, 0, len(record)+3), h.slot, record))
			}
			continue
		}
		m, err := direct.Read(record)
		if err != nil {
			return err
		}
		h.fromHome(ctx, m)
	}
}

func (h *home) write(ctx context.Context, to io.Writer) error {
	c := h.customer
	first := direct.Message{Kind: direct.Open, Cert: c.cert, Stun: c.service.Stun, Counted: c.to.Counter != nil}
	if _, err := to.Write(direct.AppendRecord(nil, direct.RecordText, first.Write())); err != nil {
		return err
	}
	buf := make([]byte, 0, direct.MaxBinary)
	for {
		buf = buf[:0]
		select {
		case <-ctx.Done():
			return ctx.Err()
		case word := <-h.words:
			buf = direct.AppendRecord(buf, direct.RecordText, word)
		case packet := <-h.packets:
			buf = h.packets.Drain(buf, packet)
		}
		if _, err := to.Write(buf); err != nil {
			return err
		}
	}
}

func (h *home) sayHome(m direct.Message) {
	m.Slot = 0
	select {
	case h.words <- m.Write():
	default:
	}
}

func (h *home) sayCustomer(m direct.Message) {
	m.Slot = h.slot
	h.customer.say(m)
}

// The two ends of a call.
const (
	customersEnd = 0
	homesEnd     = 1
)

func (h *home) fromHome(ctx context.Context, m direct.Message) {
	c := h.customer
	switch m.Kind {
	case direct.Ready:
		h.mu.Lock()
		h.cert = m.Cert
		h.mu.Unlock()
		if c.to.Counter != nil {
			units, err := c.to.Counter.Budget(ctx, h.run)
			if err != nil {
				return // without a budget the home serves nothing, and the customer's end asks us as before
			}
			h.sayHome(direct.Message{Kind: direct.Budget, Units: units})
		}
		h.sayCustomer(direct.Message{Kind: direct.Home, Cert: m.Cert, Counted: c.to.Counter != nil})
	case direct.Try, direct.At:
		h.introduce(m, h.sayCustomer)
	case direct.Again:
		h.sayCustomer(m)
	case direct.Count:
		h.count(homesEnd, m)
	}
}

func (h *home) fromCustomer(m direct.Message) {
	switch m.Kind {
	case direct.Try, direct.At:
		h.introduce(m, h.sayHome)
	case direct.Way:
		if used := h.customer.service.Used; used != nil {
			used(m.Way, kindOf(m.Type))
		}
	case direct.Count:
		h.count(customersEnd, m)
	}
}

// kindOf keeps the names in the numbers to those that there are.
func kindOf(kind string) string {
	if slices.Contains([]string{"host", "srflx", "prflx"}, kind) {
		return kind
	}
	return ""
}

// introduce passes on what one end says about itself, and nothing that the other has no use for: an address
// inside a home means something to somebody in the same home and to nobody else.
func (h *home) introduce(m direct.Message, say func(direct.Message)) {
	if m.Kind == direct.At {
		candidate, err := ice.UnmarshalCandidate(m.Candidate)
		if err != nil {
			return
		}
		at, err := netip.ParseAddr(candidate.Address())
		if err != nil || isInside(at.Unmap()) && !h.isTogether.Load() {
			return
		}
	}
	say(m)
}

// together says whether two addresses from which somebody comes to us belong to one home: one IPv4 address, or
// one network of IPv6. It is what we see and not what an end says, for anybody can say anything.
func together(a, b netip.Addr) bool {
	a, b = a.Unmap(), b.Unmap()
	if !a.IsValid() || a.BitLen() != b.BitLen() {
		return false
	}
	bits := 32
	if a.Is6() {
		bits = 64
	}
	network, err := a.Prefix(bits)
	return err == nil && network.Contains(b)
}

// shared is what carriers use between their customers and themselves (RFC 6598).
var shared = netip.MustParsePrefix("100.64.0.0/10")

func isInside(a netip.Addr) bool {
	return a.IsPrivate() || a.IsLoopback() || a.IsLinkLocalUnicast() || a.IsUnspecified() || a.IsMulticast() || shared.Contains(a)
}
