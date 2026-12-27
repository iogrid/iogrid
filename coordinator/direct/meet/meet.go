// Package meet is the service that introduces a customer's end to the homes that have a copy of the program
// (docs/contracts/direct-v1.md). It knows who both of them are, tells each the other's certificate and the
// addresses that it needs, and passes their packets on until they have found a direct way. It cannot read
// these packets, and it writes no address down.
package meet

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"maps"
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

	books books
	trust trust
}

// ErrNotThere says that a computer cannot do this: its program is older, or the run is not there.
var ErrNotThere = errors.New("meet: this computer has no direct way")

// ErrRefused says that a customer may not come here, or not any more.
var ErrRefused = errors.New("meet: this customer may not come here")

// ErrUnsure says that nobody can say any more whether a customer may still come here.
var ErrUnsure = errors.New("meet: nobody can say whether this customer may still come here")

// To is what a customer wants to reach.
type To struct {
	// Runs returns the copies that are ready now. It is asked every few seconds. ErrRefused: the customer may not
	// come here any more, and every connection is ended, also a direct one. ErrUnsure: the same, but the customer may
	// try again. Any other error changes nothing. It has askWithin for its answer.
	Runs func(ctx context.Context) ([]Run, error)
	// Who names the customer. A home hears only a word that is made from it.
	Who string
	// Counter is set when the use is charged by its amount.
	Counter Counter
	// Direct says that nothing but a direct way is of use, so a home that stays hidden is left alone.
	Direct bool
}

const (
	// lookEvery is how often we look for new copies, and tryAgain how long a home that did not answer is left
	// alone.
	lookEvery = 2 * time.Second
	tryAgain  = 2 * time.Second
	// askWithin is how long the answer may take who may come where. One that hangs must not hold up the next.
	askWithin = 5 * time.Second
	// oldFor is the same for one whose program knows no direct way, and unpaidFor while the customer has no credit for
	// a connection.
	oldFor    = 5 * time.Minute
	unpaidFor = 30 * time.Second
	// silentFor is how long a customer's end may say nothing: it signs every 2 s.
	silentFor = 6 * time.Second
	// mostHomes is how many homes one end reaches at once.
	mostHomes = 32
	// endWithin is how long a home may take to hear that a customer may not come any more.
	endWithin = 2 * time.Second
)

// words is how many messages an end may send. A new link brings the last calls with 32 homes once more, and new looks.
var words = direct.Limit{Most: 4000, Every: 5 * time.Millisecond}

// wordsOfHome is the same for one home.
var wordsOfHome = direct.Limit{Most: 200, Every: 50 * time.Millisecond}

// Serve holds the link of one customer. to is asked as soon as it is known what the customer wants: with "" for the
// program in the path, else with the model. The caller has checked who it is. ErrRefused is for good, any other error
// for now.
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
		bye(ctx, ws, whyNot(err))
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
	all.Go(func() { _ = c.write(ctx); stop() })
	all.Go(func() {
		if err := c.look(ctx); errors.Is(err, ErrRefused) || errors.Is(err, ErrUnsure) {
			bye(ctx, ws, whyNot(err))
		}
		stop()
	})
	_ = c.read(ctx)
}

func whyNot(err error) string {
	if errors.Is(err, ErrRefused) {
		return direct.ByeRefused
	}
	return "later"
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
	limit := words
	for {
		kind, raw, err := c.ws.Read(ctx)
		if err != nil {
			return err
		}
		if kind == websocket.MessageText {
			m, err := direct.Read(raw)
			if err != nil || !limit.Take() {
				bye(ctx, c.ws, "words")
				return errors.Join(err, errFlood)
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

var (
	errFlood  = errors.New("meet: too many messages")
	errUnpaid = errors.New("meet: nobody pays for this connection now")
)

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

// mayCount says whether this customer and that home may count together, if anything is counted.
func (c *customer) mayCount(run Run) bool {
	return c.to.Counter == nil || c.service.trust.has(c.to.Who, run.ProviderID)
}

// slot is the number of a new home on this link: the one after the last, or the next that nobody has.
func (c *customer) slot(last byte) byte {
	for {
		if last++; last != 0 && !slices.ContainsFunc(slices.Collect(maps.Values(c.homes)), func(h *home) bool { return h.slot == last }) {
			return last
		}
	}
}

// look keeps a way to each copy that is ready.
func (c *customer) look(ctx context.Context) error {
	var all sync.WaitGroup
	defer all.Wait()
	for slot := byte(0); ; {
		within, done := context.WithTimeout(ctx, askWithin)
		runs, err := c.to.Runs(within)
		done()
		ends := errors.Is(err, ErrRefused) || errors.Is(err, ErrUnsure)
		if ends {
			runs = nil // so that every home hears of it
		}
		if err != nil && !errors.Is(err, ErrRefused) && ctx.Err() == nil {
			c.service.Log.Warn("cannot look for the copies of a program", slog.String("error", err.Error()))
		}
		if err == nil || ends {
			c.mu.Lock()
			for id, h := range c.homes {
				if !slices.ContainsFunc(runs, func(r Run) bool { return r.ID == id }) || !c.mayCount(h.run) {
					h.finish()
					delete(c.homes, id)
				}
			}
			for _, run := range runs {
				if h := c.homes[run.ID]; h != nil {
					h.isTogether.Store(together(c.from, run.From))
					continue
				}
				if len(c.homes) >= mostHomes || !c.mayCount(run) {
					continue
				}
				slot = c.slot(slot)
				ctx, stop := context.WithCancel(ctx)
				h := &home{
					customer: c, run: run, slot: slot, stop: stop, over: make(chan struct{}),
					words: make(chan []byte, 256), packets: direct.NewWaiting(),
				}
				h.isTogether.Store(together(c.from, run.From))
				c.homes[run.ID] = h
				all.Go(func() { h.keep(ctx) })
			}
			c.mu.Unlock()
		}
		if ends {
			return err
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
	over     chan struct{} // closed by finish
	words    chan []byte
	packets  direct.Waiting

	// isTogether: both ends are in the same home.
	isTogether atomic.Bool

	// What each end may ask of the other. Each has one goroutine.
	asks [2]asks

	mu      sync.Mutex
	counted *counted
}

// asks is what one end has asked of the other: to look for a way, with so many addresses.
type asks struct {
	looks direct.Limit
	round uint32
	told  int
}

func (a *asks) look() bool {
	a.looks.Most, a.looks.Every = direct.LooksAtOnce, direct.LookEvery
	return a.looks.Take()
}

// finish ends every connection of this customer with this home, also a direct one.
func (h *home) finish() {
	close(h.over)
	time.AfterFunc(endWithin, h.stop)
}

func (h *home) keep(ctx context.Context) {
	for {
		err := h.open(ctx)
		wait := tryAgain
		switch {
		case errors.Is(err, ErrNotThere):
			wait = oldFor
		case errors.Is(err, errUnpaid):
			wait = unpaidFor
		}
		h.customer.say(direct.Message{Kind: direct.Gone, Slot: h.slot})
		select {
		case <-ctx.Done():
			return
		case <-h.over:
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
	limit, ready := wordsOfHome, false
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
		// To be ready costs the customer credit, which is held for it. So a home is that once on each pipe.
		if !limit.Take() || ready && m.Kind == direct.Ready {
			return errFlood
		}
		ready = ready || m.Kind == direct.Ready
		if err := h.fromHome(ctx, m); err != nil {
			return err
		}
	}
}

func (h *home) write(ctx context.Context, to io.Writer) error {
	c := h.customer
	first := direct.Message{Kind: direct.Open, Cert: c.cert, Who: c.who(), Stun: c.service.Stun, Counted: c.to.Counter != nil}
	if _, err := to.Write(direct.AppendRecord(nil, direct.RecordText, first.Write())); err != nil {
		return err
	}
	buf := make([]byte, 0, direct.MaxBinary)
	for {
		buf = buf[:0]
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-h.over:
			last := direct.Message{Kind: direct.Finish}
			_, err := to.Write(direct.AppendRecord(buf, direct.RecordText, last.Write()))
			return errors.Join(err, io.EOF)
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

// fromHome hears a home. An error ends its pipe, and the next one comes later.
func (h *home) fromHome(ctx context.Context, m direct.Message) error {
	c := h.customer
	switch m.Kind {
	case direct.Ready:
		if m.Hidden && c.to.Direct {
			return ErrNotThere
		}
		if c.to.Counter != nil {
			id := connectionID(c.cert, m.Cert)
			// A new connection does not begin while so many calls of the ones before are not signed: else somebody
			// would come again and again with another certificate, and never sign. An old one may come back to do it.
			if !c.service.books.has(id) && c.service.trust.owes(c.to.Who, h.run.ProviderID, 0) >= oddCalls {
				return errUnpaid
			}
			units, err := c.to.Counter.Budget(ctx, h.run)
			if err != nil {
				return errors.Join(errUnpaid, err) // the customer's end asks us as before
			}
			k, done := c.service.books.open(id)
			context.AfterFunc(ctx, done)
			h.mu.Lock()
			h.counted = &counted{book: k, cert: m.Cert, budget: units}
			h.mu.Unlock()
			h.sayHome(direct.Message{Kind: direct.Budget, Units: units})
		}
		h.sayCustomer(direct.Message{Kind: direct.Home, Cert: m.Cert, Counted: c.to.Counter != nil, Hidden: m.Hidden})
	case direct.Try, direct.At:
		h.introduce(homesEnd, m, h.sayCustomer)
	case direct.Again:
		if h.asks[homesEnd].look() {
			h.sayCustomer(m)
		}
	case direct.Count:
		h.count(homesEnd, m)
	}
	return nil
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
		h.count(customersEnd, m)
	}
}

// kindOf keeps the names in the numbers to those that there are.
func kindOf(kind string) string {
	if slices.Contains([]string{"host", "srflx", "prflx", direct.Slower, direct.Loses}, kind) {
		return kind
	}
	return ""
}

// introduce passes on what one end says about itself, and nothing that the other has no use for: an address
// inside a home means something to somebody in the same home and to nobody else. The other end sends packets to these
// addresses, so there are only so many of them.
func (h *home) introduce(from int, m direct.Message, say func(direct.Message)) {
	asked := &h.asks[from]
	if m.Kind == direct.Try {
		if !asked.look() {
			return
		}
		asked.round, asked.told = m.Round, 0
		say(m)
		return
	}
	if m.Round != asked.round || asked.told >= direct.MostAddresses {
		return
	}
	candidate, err := ice.UnmarshalCandidate(m.Candidate)
	if err != nil {
		return
	}
	at, err := netip.ParseAddr(candidate.Address())
	if at = at.Unmap(); err != nil || isNobodys(at) || isInside(at) && !h.isTogether.Load() {
		return
	}
	asked.told++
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

func isInside(a netip.Addr) bool { return a.IsPrivate() || shared.Contains(a) }

// isNobodys is an address at which no other computer can be asked.
func isNobodys(a netip.Addr) bool {
	return a.IsLoopback() || a.IsLinkLocalUnicast() || a.IsUnspecified() || a.IsMulticast()
}

// who tells a home that this is the same customer as before, and nothing else: the word holds for one certificate
// only, so it is another one each time that the customer's program starts.
func (c *customer) who() string {
	h := sha256.New()
	h.Write(c.cert)
	h.Write([]byte(c.to.Who))
	return hex.EncodeToString(h.Sum(nil)[:16])
}
