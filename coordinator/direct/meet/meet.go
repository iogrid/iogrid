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
	"time"

	"github.com/coder/websocket"
	"github.com/pion/ice/v4"

	"github.com/iogrid/iogrid/coordinator/direct"
)

// Run is one copy of a program that is ready.
type Run struct{ ID, ProviderID string }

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
	Log  *slog.Logger
}

// ErrNotThere says that a computer cannot do this: its program is older, or the run is not there.
var ErrNotThere = errors.New("meet: this computer has no direct way")

// To is what a customer wants to reach.
type To struct {
	// Runs returns the copies that are ready now. It is asked every few seconds.
	Runs func(ctx context.Context) ([]Run, error)
	// Counter is set when the use is charged by its amount.
	Counter Counter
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
				if c.homes[run.ID] != nil || len(c.homes) >= mostHomes {
					continue
				}
				if slot++; slot == 0 {
					slot = 1
				}
				ctx, stop := context.WithCancel(ctx)
				h := &home{customer: c, run: run, slot: slot, stop: stop, words: make(chan []byte, 256), packets: direct.NewWaiting()}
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

	mu     sync.Mutex
	cert   []byte
	round  uint32
	seen   [2][]netip.Addr // the public addresses of both ends in this round
	hidden [2][]direct.Message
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

// The two ends, in seen and hidden.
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
		h.introduce(homesEnd, m, h.sayCustomer)
	case direct.Again:
		h.sayCustomer(m)
	case direct.Count:
		h.count(ctx, homesEnd, m)
	}
}

func (h *home) fromCustomer(m direct.Message) {
	switch m.Kind {
	case direct.Try, direct.At:
		h.introduce(customersEnd, m, h.sayHome)
	case direct.Way:
		if used := h.customer.service.Used; used != nil {
			used(m.Way, kindOf(m.Type))
		}
	case direct.Count:
		h.count(context.Background(), customersEnd, m)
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
// inside a home means something to somebody in the same home and to nobody else. Both are in the same one when
// the internet sees them under the same address. Until that is known such an address waits here.
func (h *home) introduce(from int, m direct.Message, say func(direct.Message)) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if m.Round > h.round { // the customer's end begins each round
		h.round, h.seen, h.hidden = m.Round, [2][]netip.Addr{}, [2][]direct.Message{}
	}
	if m.Round != h.round {
		return
	}
	if m.Kind == direct.Try {
		say(m)
		return
	}
	candidate, err := ice.UnmarshalCandidate(m.Candidate)
	if err != nil {
		return
	}
	at, err := netip.ParseAddr(candidate.Address())
	if err != nil {
		return
	}
	if at = at.Unmap(); !isInside(at) {
		h.seen[from] = append(h.seen[from], at)
		say(m)
		if h.areTogether() {
			for _, m := range h.hidden[customersEnd] {
				h.sayHome(m)
			}
			for _, m := range h.hidden[homesEnd] {
				h.sayCustomer(m)
			}
			h.hidden = [2][]direct.Message{}
		}
		return
	}
	if h.areTogether() {
		say(m)
	} else if len(h.hidden[from]) < 16 {
		h.hidden[from] = append(h.hidden[from], m)
	}
}

func (h *home) areTogether() bool {
	return slices.ContainsFunc(h.seen[customersEnd], func(a netip.Addr) bool {
		return a.Is4() && slices.Contains(h.seen[homesEnd], a)
	})
}

// shared is what carriers use between their customers and themselves (RFC 6598).
var shared = netip.MustParsePrefix("100.64.0.0/10")

func isInside(a netip.Addr) bool {
	return a.IsPrivate() || a.IsLoopback() || a.IsLinkLocalUnicast() || a.IsUnspecified() || a.IsMulticast() || shared.Contains(a)
}
