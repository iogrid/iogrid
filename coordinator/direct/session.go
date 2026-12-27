package direct

import (
	"context"
	"errors"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/quic-go/quic-go"
)

const (
	// idleFor is how long a connection lives without a packet: a computer has that long to find a new network.
	idleFor = 60 * time.Second
	// askEvery is how often a silent home is asked for a sign while somebody waits for an answer, and lostAfter
	// how long all of that may stay without one before the way is given up. To give up one that is only slow
	// costs little: the bytes go over our service until the direct way has answered again.
	askEvery  = 250 * time.Millisecond
	lostAfter = 900 * time.Millisecond
)

// again is how long after the last try the next one begins, when nothing has changed on either side.
var again = []time.Duration{time.Second, 5 * time.Second, 30 * time.Second, time.Minute, 5 * time.Minute}

// The codes with which the home ends a stream that it cannot serve.
const (
	codeNoRun   quic.StreamErrorCode = 1
	codeProgram quic.StreamErrorCode = 2
)

var (
	// ErrNoRun says that the program does not run there, or takes no requests now.
	ErrNoRun = errors.New("direct: the program is not there")
	// ErrProgram says that the program did not take the connection.
	ErrProgram = errors.New("direct: the program does not answer")
	// ErrNotNow says that no home can be reached this way now. Nothing was sent.
	ErrNotNow = errors.New("direct: no home is connected")
)

// Now is which way the bytes of a home take at present.
type Now struct {
	Way  string        // ByDirect or ByRelay
	Type string        // of a direct way, the kind of the home's address: host, srflx or prflx; else Slower, Loses, Hidden or ""
	IPv6 bool          // of a direct way
	Time time.Duration // there and back
	Open int           // connections to the program
}

// Session is the connection to one home that has a copy of the program.
type Session struct {
	end     *End
	cert    []byte // the home's
	counted bool
	hidden  bool         // one of the two keeps its address to itself, so the way over our service is the only one
	address *net.UDPAddr // made up, stays the same on every way
	relay   *relayed
	conn    atomic.Pointer[quic.Conn]
	way     atomic.Pointer[Now]
	open    atomic.Int32

	words chan Message // from the home
	poke  chan struct{}
	fresh chan struct{} // the link to our service is a new one
	moved chan struct{} // this computer has other addresses than before
	tally *tally
	looks *Limit
}

func (e *End) newSession(k *kept) *Session {
	s := &Session{
		end: e, cert: k.cert, counted: k.counted, hidden: k.hidden || e.config.Hidden, tally: k.tally, looks: k.looks, address: madeUp(e.sessions.Add(1)),
		words: make(chan Message, 64), poke: make(chan struct{}, 1), fresh: make(chan struct{}, 1), moved: make(chan struct{}, 1),
	}
	s.relay = newRelayed(s.address)
	s.way.Store(&Now{Way: ByRelay})
	k.tally.session.Store(s)
	return s
}

func knock(c chan struct{}) {
	select {
	case c <- struct{}{}:
	default:
	}
}

// say sends a word to the home.
func (s *Session) say(m Message) {
	if l := s.relay.link.Load(); l != nil {
		m.Slot = l.slot
		l.Say(m)
	}
}

func (s *Session) hear(m Message) {
	select {
	case s.words <- m:
	default: // a home that floods us
	}
}

// Now says how things are; nil before the two ends have met.
func (s *Session) Now() *Now {
	conn := s.conn.Load()
	if conn == nil {
		return nil
	}
	now := *s.way.Load()
	now.Time, now.Open = conn.ConnectionStats().SmoothedRTT, int(s.open.Load())
	if s.hidden {
		now.Type = Hidden
	}
	return &now
}

// run holds one connection, from the first packet to the end.
func (s *Session) run(ctx context.Context) error {
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	over := &quic.Transport{Conn: s.relay, ConnectionIDLength: 8}
	defer func() { _ = over.Close() }()
	at := s.end.socket.home(s.address)
	defer s.end.socket.forget(s.address)
	defer s.way.Store(&Now{Way: ByRelay})
	w := &ways{
		s: s, at: at, over: over, looks: s.looks, events: make(chan event, 8), dialed: make(chan dialed, 1),
		probed: make(chan probe, 1), asked: make(chan probe, 1), losses: make(chan struct{}, 1),
	}
	go w.dial(ctx)
	return w.choose(ctx)
}

type dialed struct {
	conn *quic.Conn
	err  error
}

// dial does the handshake, over our service. Meanwhile the two ends look for a direct way already.
func (w *ways) dial(ctx context.Context) {
	s := w.s
	within, done := context.WithTimeout(ctx, 15*time.Second)
	defer done()
	conn, err := w.over.Dial(within, s.address, s.end.key.tls(s.cert), &quic.Config{
		MaxIdleTimeout: idleFor, KeepAlivePeriod: idleFor / 4, EnableDatagrams: true, InitialPacketSize: 1200,
		MaxIncomingStreams: -1, MaxIncomingUniStreams: -1,
		// 100 ms at 1 Gbit/s.
		MaxStreamReceiveWindow: 12 << 20, MaxConnectionReceiveWindow: 16 << 20,
		InitialStreamReceiveWindow: 1 << 20, InitialConnectionReceiveWindow: 2 << 20,
	})
	w.dialed <- dialed{conn, err} // there is room for the only one
}

// begin is called when the two ends have met.
func (w *ways) begin(ctx context.Context, conn *quic.Conn) (err error) {
	if w.relay, err = conn.AddPath(w.over); err != nil {
		return err
	}
	if w.direct, err = conn.AddPath(w.s.end.socket.quic); err != nil {
		return err
	}
	w.conn, w.ended = conn, conn.Context().Done()
	w.ask(ctx) // so that the way back is open at any time
	go func() {
		for {
			b, err := conn.ReceiveDatagram(ctx)
			if err != nil {
				return
			}
			if len(b) > 0 && b[0] == lossy {
				knock(w.losses)
			}
		}
	}()
	w.s.conn.Store(conn)
	w.s.end.changed()
	if w.at.Load() != nil {
		w.probe(ctx)
	}
	return nil
}

// ways moves the connection between the way over our service and the direct one.
type ways struct {
	s             *Session
	over          *quic.Transport // our service
	at            *atomic.Pointer[net.UDPAddr]
	dialed        chan dialed
	conn          *quic.Conn // nil before the two ends have met, as the next three
	ended         <-chan struct{}
	relay, direct *quic.Path

	events  chan event
	next    *time.Timer // of the next look for a direct way
	round   *round
	looks   *Limit
	failed  int       // tries since the last that went well
	since   time.Time // when the way was changed
	kind    string
	probed  chan probe // of the direct way
	probing bool

	// The way over our service, see better.go.
	asked     chan probe
	asking    bool
	due       bool          // it has to be taken as soon as it is checked
	overTook  time.Duration // there and back, 0 before it is known
	timer     *time.Timer   // of the next comparison
	slower    int
	losses    chan struct{} // the home loses packets
	homeLoses bool
	meter     meter
	trial     *trial
	judged    time.Time // the end of the last trial
}

type probe struct {
	round  uint32
	took   time.Duration
	direct time.Duration // of the direct way, when both were timed
	err    error
}

func (w *ways) isDirect() bool { return w.s.way.Load().Way == ByDirect }

// fail plans the next try after one that came to nothing, or after a way that was lost.
func (w *ways) fail() {
	w.next.Reset(again[min(w.failed, len(again)-1)])
	w.failed++
}

func (w *ways) soon() {
	w.failed = 0
	w.next.Reset(0)
}

func (w *ways) choose(ctx context.Context) error {
	w.next, w.timer = time.NewTimer(0), time.NewTimer(compareEvery)
	defer w.next.Stop()
	defer w.timer.Stop()
	defer func() {
		if w.round != nil {
			w.round.close()
		}
		if w.dialed != nil {
			w.conn = (<-w.dialed).conn // its time is over with ctx
		}
		if w.conn != nil {
			w.s.conn.Store(nil)
			_ = w.conn.CloseWithError(0, "")
			w.s.end.changed()
		}
	}()
	tick := time.NewTimer(0)
	defer tick.Stop()
	watch := watch{heard: time.Now()}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case d := <-w.dialed:
			if w.dialed = nil; d.err != nil {
				return d.err
			}
			if err := w.begin(ctx, d.conn); err != nil {
				return err
			}
			watch.packets, watch.heard = 0, time.Now()

		case <-w.ended:
			return context.Cause(w.conn.Context())

		case <-w.next.C:
			if w.isDirect() || w.s.hidden {
				continue
			}
			if !w.looks.Take() {
				w.next.Reset(LookEvery) // the home, or our network, changes all the time
				continue
			}
			w.trial = nil
			if w.round != nil {
				w.round.close()
			}
			r, err := w.s.end.newRound(ctx, w.s.end.rounds.Add(1), w.s.say, w.events)
			if w.round = r; err != nil {
				w.fail()
				continue
			}
			w.next.Reset(roundWithin + 2*time.Second) // if we hear nothing at all of it

		case m := <-w.s.words:
			switch {
			case m.Kind == Again && !w.isDirect():
				w.soon()
			case w.round != nil && m.Round == w.round.n:
				w.round.hear(m)
			}

		case e := <-w.events:
			switch {
			case w.round == nil || e.round != w.round.n:
			case e.at == nil && w.isDirect():
				w.back(ctx)
				w.soon()
			case e.at == nil:
				w.trial = nil
				w.fail()
			default:
				w.kind = e.kind
				w.at.Store(e.at)
				if w.conn != nil && !w.isDirect() && w.trial == nil {
					w.probe(ctx)
				}
			}

		case p := <-w.probed:
			w.probing = false
			switch {
			case w.round == nil || w.isDirect():
			case p.round != w.round.n:
				w.soon() // it was of an older try
			case p.err == nil && isSlower(p.took, w.relayTime()):
				w.leave(ctx, Slower)
			case p.err != nil || w.direct.Switch() != nil:
				w.fail()
			default:
				w.nowDirect()
			}

		case p := <-w.asked:
			w.asking = false
			if p.err == nil {
				w.overTook = p.took
			}
			switch {
			case w.isDirect() && p.err == nil && p.direct > 0:
				w.compare(ctx, p)
			case !w.isDirect() && w.due:
				w.overUs(ctx)
			}

		case <-w.timer.C:
			w.timer.Reset(compareEvery)
			if w.isDirect() && w.s.open.Load() > 0 {
				w.ask(ctx)
			}

		case <-w.losses:
			w.homeLoses = true

		case <-w.s.fresh:
			// What was on its way is lost, and QUIC would wait for longer and longer. To choose the way anew
			// has it send all of that again at once.
			if !w.isDirect() {
				if w.relay != nil {
					w.overUs(ctx)
				}
				w.soon()
			}
			w.tell(w.s.way.Load().Way, w.s.way.Load().Type)
			w.s.tally.again()

		case <-w.s.moved:
			if w.isDirect() {
				watch.hurry()
				tick.Reset(0)
			} else {
				w.soon()
			}

		case <-w.s.poke:
			tick.Reset(0)

		case <-tick.C:
			if w.conn != nil {
				if watch.isGone(w.conn, w.s.open.Load() > 0) && w.isDirect() {
					w.back(ctx)
					w.soon()
				}
				w.judge(ctx)
			}
			if tick.Reset(time.Second); watch.awake {
				tick.Reset(askEvery / 2)
			}
		}
	}
}

// probe has QUIC check the way that ICE has found (RFC 9000, section 8.2).
func (w *ways) probe(ctx context.Context) {
	if w.probing {
		return
	}
	w.probing = true
	go func(n uint32, relay time.Duration) {
		within, done := context.WithTimeout(ctx, checkWithin)
		defer done()
		// Not slower than ours is enough, so the first check is mostly the only one.
		took, err := timed(within, w.direct, relay)
		w.probed <- probe{round: n, took: took, err: err} // there is room for the only one
	}(w.round.n, w.relayTime())
}

// ask checks and times the way over our service. That makes it one that cannot be taken until the answer is here, so
// whoever needs it meanwhile leaves due.
func (w *ways) ask(ctx context.Context) {
	if w.asking || w.conn.Context().Err() != nil {
		return
	}
	w.asking = true
	go func(both bool) {
		within, done := context.WithTimeout(ctx, checkWithin)
		defer done()
		var p probe
		if both {
			p = timeBoth(within, w.conn, w.relay)
		} else {
			p.took, p.err = timed(within, w.relay, 0)
		}
		w.asked <- p // there is room for the only one
	}(w.isDirect())
}

const checkWithin = 3 * time.Second

// relayTime is how long the way over our service takes there and back, as far as it is known.
func (w *ways) relayTime() time.Duration {
	if w.overTook == 0 && !w.isDirect() {
		return w.conn.ConnectionStats().MinRTT
	}
	return w.overTook
}

// overUs has QUIC send over our service, at once or as soon as that way is checked. All that was on its way is sent
// again there.
func (w *ways) overUs(ctx context.Context) {
	if w.due = w.relay.Switch() != nil; w.due {
		w.ask(ctx)
	}
}

// back moves to our service because the direct way is lost.
func (w *ways) back(ctx context.Context) {
	if time.Since(w.since) > time.Minute {
		w.failed = 0
	}
	w.overUs(ctx)
	w.moved()
	w.tell(ByRelay, "")
}

func (w *ways) tell(way, kind string) {
	now := &Now{Way: way, Type: kind}
	if at := w.at.Load(); way == ByDirect && at != nil {
		now.IPv6 = at.IP.To4() == nil
	}
	w.s.way.Store(now)
	w.s.say(Message{Kind: Way, Way: way, Type: now.Type})
	w.s.end.changed()
}

// watch finds out that a home does not answer any more. It asks only while somebody waits for an answer.
type watch struct {
	packets uint64
	heard   time.Time
	asked   int
	awake   bool
	urgent  bool
}

func (w *watch) hurry() { w.urgent, w.asked, w.heard = true, 0, time.Now() }

func (w *watch) isGone(conn *quic.Conn, waits bool) bool {
	stats, now := conn.ConnectionStats(), time.Now()
	if stats.PacketsReceived != w.packets {
		if w.asked > 0 {
			w.urgent = false
		}
		w.packets, w.heard, w.asked = stats.PacketsReceived, now, 0
	}
	if w.awake = waits || w.urgent; !w.awake {
		w.heard, w.asked = now, 0
		return false
	}
	silent := now.Sub(w.heard)
	if w.urgent && w.asked == 0 || silent >= time.Duration(w.asked+1)*askEvery {
		_ = conn.SendDatagram([]byte{0}) // the other end has to say that it came
		w.asked++
	}
	if w.asked < 3 || silent < max(lostAfter, 3*stats.SmoothedRTT+askEvery) {
		return false
	}
	w.urgent = false
	w.heard, w.asked = now, 0
	return true
}

// The kinds of a stream, in its first byte.
const (
	streamPort    byte = 1 // to the port of the program
	streamCounted byte = 2 // the same, and the home counts what the program has used
)

// Dial opens a connection to the port of the program. It costs no round trip.
func (s *Session) Dial() (net.Conn, error) {
	conn := s.conn.Load()
	if conn == nil {
		return nil, ErrNotNow
	}
	stream, err := conn.OpenStream()
	if err != nil {
		return nil, ErrNotNow
	}
	s.open.Add(1)
	knock(s.poke)
	kind := streamPort
	if s.counted {
		kind = streamCounted
	}
	return &port{Stream: stream, s: s, conn: conn, first: []byte{kind}}, nil
}

// port is one stream as a connection to the program.
type port struct {
	*quic.Stream
	s     *Session
	conn  *quic.Conn
	mu    sync.Mutex
	first []byte
	once  sync.Once
}

func (p *port) Write(b []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.first == nil {
		n, err := p.Stream.Write(b)
		return n, said(err)
	}
	first := len(p.first)
	n, err := p.Stream.Write(append(p.first, b...))
	p.first = nil
	return max(0, n-first), said(err)
}

func (p *port) Read(b []byte) (int, error) {
	n, err := p.Stream.Read(b)
	return n, said(err)
}

// CloseWrite says that nothing more comes, as a TCP connection can.
func (p *port) CloseWrite() error { return p.Stream.Close() }

func (p *port) Close() error {
	p.once.Do(func() { p.s.open.Add(-1) })
	p.CancelRead(0)
	return p.Stream.Close()
}

func (p *port) LocalAddr() net.Addr  { return p.conn.LocalAddr() }
func (p *port) RemoteAddr() net.Addr { return p.s.address }

func said(err error) error {
	if e, ok := errors.AsType[*quic.StreamError](err); ok && e.Remote {
		switch e.ErrorCode {
		case codeNoRun:
			return ErrNoRun
		case codeProgram:
			return ErrProgram
		}
	}
	return err
}
