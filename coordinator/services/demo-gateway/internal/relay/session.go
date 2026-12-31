package relay

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"golang.org/x/time/rate"

	"github.com/iogrid/iogrid/coordinator/services/demo-gateway/internal/control"
	"github.com/iogrid/iogrid/coordinator/services/demo-gateway/internal/wire"
)

// session is one demo in the pod that has its lease. The sockets come from outside or
// from another pod, which makes no difference here.
//
// Four kinds of goroutines work on it: one that reads the visitor and writes each of his
// messages to the device; one that writes to the visitor from his line; one that reads
// the device; and run, which looks at the time and renews the lease.
type session struct {
	hub   *Hub
	id    string
	epoch int64
	log   *slog.Logger
	kick  chan struct{} // run has something to do
	done  chan struct{}

	idle, away time.Duration

	mu       sync.Mutex
	viewer   *viewer
	device   *device
	viewers  int  // that there were
	direct   bool // the direct way is switched on (direct.go)
	stun     []string
	hello    []byte // the last ones, for a visitor who comes again
	stateMsg []byte
	keyboard []byte
	zone     []byte // the last one of a visitor, for a device that comes after him
	kbps     int    // what the device was told last, 0: nothing
	jpeg     bool
	stills   bool // the device answers what is on the glass, and starts an app
	state    control.State
	shown    string    // the state that the visitor was told last
	reason   string    // it is over, and this is why
	ended    bool      // its machine has ended, whatever build-gateway knows
	leave    bool      // the pod stops and has nothing to lose here
	begun    time.Time // the session
	seen     time.Time // the visitor was there
	bye      bool      // and has closed the page
	touched  time.Time // the visitor did something
	picture  time.Time // the first one was sent to him, or came while nobody looked
	warned   string    // the warning that he sees
	warnedOf time.Time // and the end that it tells
	ends     time.Time // build-gateway will end the phone then: its owner has no more credit, or wants it
	endsWhy  string    // empty: no end in sight
	closed   bool
	silent   bool // build-gateway does not answer; only loop writes it
	plain    bool // it did not know a field of the last call, and the next one has none of the newer ones; only loop
	comeback      // back.go

	knocking atomic.Int64 // devices of this demo whose key is not checked yet
}

type viewer struct {
	conn   *socket
	line   *line
	flow   *flow
	number int  // each comes after the ones before
	bye    bool // his browser has closed the connection itself

	may    bool // he was told that he may try the direct way
	try    try
	misses string // what he was told last about the line to the device, when that broke
	asks   uint32 // the number of his question what is on the glass, until it has its answer
}

type device struct {
	conn *socket
	ask  chan struct{} // for a key frame
	rate chan struct{} // there is a new kbps
	kbps atomic.Int32
	why  websocket.StatusCode // it broke the rules, and has to hear this code, whoever closes
	bye  bool                 // it has ended the connection itself, or said yes to our end: it does not come back
	told bool                 // that its demo is over
	yes  chan bool            // its answer to that, when Close has read it
	shut bool                 // it was this side that has ended the connection
	full atomic.Bool          // it took nothing any more, and the library has ended the connection for that
	from time.Time            // its connection

	asked bool // each two seconds, see asks
	again bool // it has shown the key to come back with
	listener
}

func newSession(h *Hub, id string, a *control.Answer) *session {
	now := time.Now()
	s := &session{
		hub: h, id: id, epoch: a.Epoch, log: h.log.With(slog.String("demo_id", id)),
		kick: make(chan struct{}, 1), done: make(chan struct{}), state: a.State, begun: now, seen: now,
		idle: h.seconds(a.IdleSeconds), away: h.seconds(a.State.Away),
	}
	s.returns, s.had, s.kept, s.before = a.Returns, a.Had, a.Had, a.Before
	if a.Had { // it is on its way, from the pod that had the demo before
		s.missing = now
		if a.AwaySince != nil {
			s.missing, s.gaps = *a.AwaySince, []gap{{control.Gap{From: *a.AwaySince}, true}}
		}
		s.counts(now)
		if a.State.State == control.Running {
			s.picture = now // so what the maker of the link wants for a phone that nobody touches counts at once
		}
	}
	s.may(a)
	s.endsLocked(a, now)
	return s
}

// loop looks at the time and keeps the lease, until the demo is over or another pod has it.
//
// No answer is no reason to let go. The lease says from when on build-gateway may give the demo to
// another pod, and it can do that only when it answers: then this pod hears of it too, from
// build-gateway or from the other pod (moved). So a demo outlives every outage of build-gateway and
// its database.
func (s *session) loop() {
	defer close(s.done)
	defer s.hub.forget(s)
	tick := time.NewTicker(s.hub.Second / 2)
	defer tick.Stop()
	renew := time.Now().Add(s.renews())
	for {
		var kicked bool
		select {
		case <-tick.C:
		case <-s.kick:
			kicked = true
		}
		now := time.Now()
		if s.hasMoved() {
			if req := s.seenNow(); req.End == control.EndedByVisitor {
				_, _ = s.hold(req) // his "End" counts, whichever pod brings it
			}
			s.log.Warn("demo dropped: another pod has it, and says so")
			s.closeAll(websocket.StatusServiceRestart)
			return
		}
		if s.silent {
			s.endsAlone()
		}
		s.look(now)
		if !kicked && now.Before(renew) {
			continue
		}
		renew = now.Add(s.renews())
		if !kicked {
			go s.fetch()
		}
		req := s.seenNow()
		a, err := s.hold(req)
		s.hears(err)
		switch {
		case errors.Is(err, control.ErrLost) || errors.Is(err, control.ErrUnknown):
			s.log.Warn("demo dropped: another pod has it")
			s.closeAll(websocket.StatusServiceRestart)
			return
		case err != nil:
			s.plain = s.plain || errors.Is(err, control.ErrField)
			renew = now.Add(s.hub.Second)
		case s.tell(a.State):
			return
		case req.Release:
			s.closeAll(websocket.StatusServiceRestart)
			s.log.Info("demo released, the pod stops")
			return
		default:
			s.plain = false // its answer says what it takes
			s.mu.Lock()
			s.told(req.Gaps)
			if req.AgainSHA256 != "" && !a.Had {
				// build-gateway was one of before when this device came, and takes no second key any more. So it
				// cannot come back, and nobody shall wait for it.
				s.key = ""
			}
			s.keeps(a)
			s.may(a)
			s.sayWays()
			s.endsLocked(a, now)
			if idle := s.hub.seconds(a.IdleSeconds); idle != s.idle {
				s.idle, s.touched = idle, now // the maker of the link has set it: it counts from now
			}
			s.mu.Unlock()
		}
	}
}

// renews is after how long the next renewal comes.
func (s *session) renews() time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state.State == control.Waiting {
		return s.hub.seconds(lineEvery)
	}
	return s.hub.seconds(renewEvery)
}

// endsAlone is for a demo that has ended here while build-gateway does not answer. The visitor reads that it is over when it is true,
// and not before: when its machine has ended, which hears it here, or when build-gateway has taken it down. A machine that is away would come
// back to a phone that nobody has ended, and this pod may be gone by then. His page waits, and says it again to whichever pod it finds.
// The session goes on until build-gateway knows it, in any case.
func (s *session) endsAlone() {
	s.mu.Lock()
	over, d := s.state, s.device
	over.State, over.Reason = control.Ended, s.reason
	ends := s.reason != "" && !s.closed
	sure := s.ended
	if ends && !sure && d != nil && !d.told {
		d.told = true
		go func() { d.yes <- d.conn.Close(websocket.StatusNormalClosure, "") == nil && !d.full.Load() }() // for agreed
	}
	s.mu.Unlock()
	if ends && sure {
		s.tell(over)
	}
}

// agreed says whether the device has said yes to the end of its demo. The library gives that word to whoever reads first: to readDevice,
// which has set d.bye then, or to the Close of endsAlone. A pod in between says yes by itself, and that proves nothing.
func (s *session) agreed(d *device) bool {
	s.mu.Lock()
	told := d.told
	s.mu.Unlock()
	if !told {
		return d.bye
	}
	return d.conn.wire != nil && (d.bye || d.shut && <-d.yes)
}

// hears takes down whether build-gateway answers.
func (s *session) hears(err error) {
	silent := err != nil && !errors.Is(err, control.ErrLost) && !errors.Is(err, control.ErrUnknown)
	if silent == s.silent {
		return
	}
	s.silent = silent
	if silent {
		s.log.Warn("cannot renew the lease of a demo, it goes on without that", slog.String("error", err.Error()))
		return
	}
	s.log.Info("the lease of a demo can be renewed again")
}

func (s *session) hold(req control.Request) (*control.Answer, error) {
	req.Relay, req.Epoch = s.hub.Self, s.epoch
	ctx, cancel := context.WithTimeout(context.Background(), s.hub.seconds(renewEvery))
	defer cancel()
	return s.hub.Control.Hold(ctx, s.id, req)
}

// seenNow is what build-gateway learns with the next renewal.
func (s *session) seenNow() control.Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := control.Request{Viewer: s.viewer != nil && !s.viewer.conn.quiet.Load(), Device: s.had, Picture: !s.picture.IsZero(), End: s.reason,
		Release: s.leave && s.reason == ""}
	if s.plain {
		return r
	}
	r.Gaps = s.untold()
	if s.returns && !s.kept {
		r.AgainSHA256 = s.key
	}
	return r
}

// look ends a demo that nobody waits for any more, and one that nobody touches where the maker of
// its link wants that; it warns before, also of the end that build-gateway makes. Nothing here ends a phone because of the time that
// it runs, or that the line of its machine is broken.
func (s *session) look(now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.reason != "" {
		return
	}
	s.stands(now)
	s.counts(now)
	s.sayMissing()
	if s.viewer != nil {
		s.seen = now
	} else if s.away > 0 { // 0: a Mac works for him, and a closed page ends nothing
		away := s.away
		if s.bye {
			away = min(away, s.hub.seconds(afterBye))
		}
		if now.Sub(s.seen) >= away {
			s.endLocked(control.Left)
			return
		}
	}
	if s.picture.IsZero() {
		return
	}
	warning, till := "none", now
	if s.idle > 0 {
		last := s.picture
		if s.touched.After(last) {
			last = s.touched
		}
		still := last.Add(s.idle).Sub(now)
		if still <= 0 {
			s.endLocked(control.Idle)
			return
		}
		if still < s.hub.seconds(warnBefore) {
			warning, till = control.Idle, now.Add(still)
		}
	}
	if s.endsWhy != "" && (warning == "none" || s.ends.Before(till)) {
		warning, till = s.endsWhy, s.ends
	}
	// Once for each end that it tells: the time that is left comes anew with each lease, and the
	// seconds of two answers never fit exactly.
	moved := warning != "none" && till.Sub(s.warnedOf).Abs() > s.hub.seconds(3)
	if (warning != s.warned || moved) && (warning != "none" || s.warned != "") {
		s.warned, s.warnedOf = warning, till
		in := max(0, till.Sub(now))
		s.toViewer([]byte(`{"t":"warning","reason":"`+warning+`","seconds":`+strconv.Itoa(int((in+s.hub.Second-1)/s.hub.Second))+`}`), false)
	}
}

// endsLocked takes over when build-gateway will end the phone, if it says so.
func (s *session) endsLocked(a *control.Answer, now time.Time) {
	s.endsWhy = ""
	if a.EndsInSeconds != nil {
		s.ends, s.endsWhy = now.Add(s.hub.seconds(*a.EndsInSeconds)), a.EndsWhy
	}
}

// endLocked is the wish of one of the goroutines, which has the lock. The first reason counts.
func (s *session) endLocked(reason string) {
	if s.reason == "" {
		s.reason = reason
		s.wake()
	}
}

func (s *session) wake() {
	select {
	case s.kick <- struct{}{}:
	default:
	}
}

// stop: the pod stops. A demo whose device cannot come back goes on, every other one can move.
func (s *session) stop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.device == nil || s.mayReturn() {
		s.leave = true
		s.wake()
	}
}

// tell passes the state on to the visitor when it is a new one. It reports whether the
// demo is over; then everything is closed.
func (s *session) tell(st control.State) (over bool) {
	s.mu.Lock()
	told := s.closed // by endsAlone
	s.state = st
	s.away = s.hub.seconds(st.Away) // none once a Mac works for him
	if key := changes(st); key != s.shown {
		s.shown = key
		s.toViewer(stateMessage(st), false)
	}
	s.mu.Unlock()
	if st.State != control.Ended {
		return false
	}
	if told {
		return true
	}
	s.hub.count.ended.WithLabelValues(known(st.Reason)).Inc()
	s.log.Info("demo over", slog.String("reason", st.Reason))
	s.closeAll(websocket.StatusNormalClosure)
	return true
}

// changes is what has to change in a state before it is told again: seconds go on by themselves.
func changes(st control.State) string {
	st.Waited = 0
	b, _ := json.Marshal(st)
	return string(b)
}

func stateMessage(st control.State) []byte {
	b, _ := json.Marshal(struct {
		T string `json:"t"`
		control.State
	}{"demo", st})
	return b
}

func (s *session) closeAll(code websocket.StatusCode) {
	s.mu.Lock()
	s.closed = true
	v, d := s.viewer, s.device
	deviceCode := code
	if d != nil && d.why != 0 {
		deviceCode = d.why
	}
	s.mu.Unlock()
	if v != nil {
		v.line.end(code)
	}
	if d != nil {
		go func() { _ = d.conn.Close(deviceCode, "") }()
	}
}

// toViewer needs the lock. A visitor who has let dozens of short messages pile up takes
// nothing at all.
func (s *session) toViewer(data []byte, fresh bool) {
	if v := s.viewer; v != nil && !v.line.short(data, fresh) {
		v.line.end(websocket.StatusPolicyViolation)
	}
}

// askKey asks the device for a key frame. It needs the lock.
func (s *session) askKey() {
	if s.device != nil {
		select {
		case s.device.ask <- struct{}{}:
		default:
		}
	}
}

// serveViewer passes the messages of a visitor on until his connection ends.
func (s *session) serveViewer(ctx context.Context, conn *socket) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	v := &viewer{conn: conn, line: newLine(s.hub.Second / 2)}
	s.mu.Lock()
	v.flow = newFlow(s.kbps, func(kbps int) {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.viewer == v && !v.try.direct {
			s.rates(kbps)
		}
	})
	if s.closed {
		s.mu.Unlock()
		_ = conn.Close(websocket.StatusServiceRestart, "")
		return
	}
	old, d := s.viewer, s.device
	s.viewers++
	v.number = s.viewers
	s.viewer, s.shown, s.warned = v, changes(s.state), ""
	s.toViewer(stateMessage(s.state), false)
	for _, m := range [][]byte{s.hello, s.stateMsg, s.keyboard} {
		if m != nil {
			s.toViewer(m, false)
		}
	}
	s.sayMissing()
	s.sayWays()
	s.askKey()
	s.wake()
	s.mu.Unlock()
	if old != nil {
		old.line.end(wire.CloseReplaced)
		if d != nil {
			// Not only when his browser has answered: as long as the pictures go to him directly this one gets none.
			go s.gone(ctx, d, old)
		}
	}

	written := make(chan struct{})
	go func() {
		defer close(written)
		s.write(ctx, v)
	}()
	code := s.readViewer(ctx, v)
	s.mu.Lock()
	if s.viewer == v {
		s.viewer = nil
		s.seen, s.bye = conn.lastSign(), v.bye
		if v.bye && s.stills {
			// A phone of somebody's own, not one behind a link: the owner has looked at it and closed the page. Whoever has set a limit
			// for it, a program that works with it, gets the whole of it from here on. A line that breaks is no such sign.
			s.touched = time.Now()
		}
	}
	s.mu.Unlock()
	if code != 0 {
		v.line.end(code)
	} else {
		cancel()
	}
	<-written
}

// write sends what is in the line of the visitor.
func (s *session) write(ctx context.Context, v *viewer) {
	out := newPaced(v.conn.Conn, s.hub.Second, v.flow.heard)
	out.begins(ctx)
	v.line.waitsFor(out.behind)
	for {
		err := out.ready(ctx)
		var it item
		var code websocket.StatusCode
		if err == nil {
			if v.line.empty() {
				out.rests()
			}
			it, code, err = v.line.next(ctx)
		}
		if err != nil {
			_ = v.conn.CloseNow()
			return
		}
		if code != 0 {
			_ = v.conn.Close(code, "")
			return
		}
		kind := websocket.MessageText
		if it.picture || it.still {
			kind = websocket.MessageBinary
		}
		at := time.Now()
		if out.write(ctx, kind, it.data) != nil {
			return // the connection is closed by that, and readViewer ends
		}
		if it.key {
			out.keyed(at)
		}
		if it.picture {
			s.hub.count.pictures.WithLabelValues("sent").Inc()
			s.hub.count.bytes.Add(float64(len(it.data)))
			s.firstPicture()
		}
	}
}

func (s *session) firstPicture() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.showsLocked()
}

// showsLocked: the app is there. Only the first time counts.
func (s *session) showsLocked() {
	if s.picture.IsZero() {
		s.picture = time.Now()
		s.wake()
	}
}

// readViewer writes each message to the device before it reads the next one: nothing
// piles up here, and a visitor who sends too much slows himself down. It returns the code
// to close with, 0 when the connection is gone.
func (s *session) readViewer(ctx context.Context, v *viewer) websocket.StatusCode {
	pace := rate.NewLimiter(rate.Limit(visitorRate/s.hub.Second.Seconds()), visitorRate)
	defer func() {
		s.mu.Lock()
		d := s.device
		s.mu.Unlock()
		if d != nil {
			s.gone(ctx, d, v)
		}
	}()
	for {
		kind, raw, err := v.conn.Read(ctx)
		if err != nil {
			// The page was closed or is loaded again. A phone that sleeps, or a line that breaks, says nothing.
			code := websocket.CloseStatus(err)
			v.bye = code == websocket.StatusGoingAway || code == websocket.StatusNormalClosure
			return 0
		}
		if kind != websocket.MessageText {
			return wire.CloseBroken
		}
		m, err := wire.FromVisitor(raw)
		if err != nil {
			return wire.CloseBroken
		}
		if pace.Wait(ctx) != nil {
			return 0
		}
		if m == nil {
			continue
		}
		m.At = time.Now()
		s.mu.Lock()
		d := s.device
		if s.viewer != v || s.reason != "" { // the page is open somewhere else, or it is over
			s.mu.Unlock()
			continue
		}
		switch m.Kind {
		case wire.End:
			s.endLocked(control.EndedByVisitor)
			d = nil
		case wire.KeyFrame:
			s.askKey()
			d = nil
		case wire.Line: // the page does that by itself too, and wants to hear it back
			s.toViewer(wire.Paces, false)
			d = nil
		case wire.Stay:
			s.touched = time.Now()
			d = nil
		case wire.Quality: // the page does that by itself
			kbps := v.flow.asks(m.Kbps)
			if v.try.direct {
				kbps = m.Kbps
			}
			s.kbps, m.Out = kbps, wire.Kbps(kbps)
		case wire.Codec: // and this
		case wire.Zone: // and this, mostly before there is a device
			s.zone = m.Out
		case wire.Direct, wire.Answer, wire.Candidate, wire.Way: // and so does it these
			if m.Out = s.fromHim(v, m); m.Out == nil {
				d = nil
			}
			s.sayWays()
			s.sayMissing()
		default:
			s.touched = m.At
			if m.Kind == wire.Still {
				v.asks = m.ID
			}
			if (m.Kind == wire.Still || m.Kind == wire.Start) && !s.stills {
				d = nil // one that would not know it
			}
			if !s.missing.IsZero() && !v.try.direct && m.Phase != "up" {
				d = nil // nobody hears it now, and later he does not want it any more
			}
		}
		s.mu.Unlock()
		if d != nil {
			s.hand(ctx, d, v, m)
		}
	}
}

// toDevice writes to the device. One that takes nothing is lost.
func (s *session) toDevice(ctx context.Context, d *device, data []byte) {
	s.written(ctx, d, data, time.Now())
}

// written is toDevice for something that began at that time. The device sees by these numbers what comes too late: after a line that stood
// still for a while all that he did in that time arrives at once.
func (s *session) written(ctx context.Context, d *device, data []byte, at time.Time) {
	if d.asked {
		data = wire.At(data, max(at.Sub(d.from).Milliseconds(), 1))
	}
	to, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.hub.seconds(deviceTakes))
	defer cancel()
	if err := d.conn.Write(to, websocket.MessageText, data); err != nil {
		if to.Err() != nil {
			d.full.Store(true)
		}
		_ = d.conn.CloseNow() // and serveDevice sees that
	}
}

// serveDevice passes the messages of a device on until its connection ends. The first one
// that says hello is the device of the demo. again: it has shown the key to come back with.
func (s *session) serveDevice(ctx context.Context, conn *socket, again bool) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	d := &device{conn: conn, from: time.Now(), ask: make(chan struct{}, 1), rate: make(chan struct{}, 1), yes: make(chan bool, 1), again: again}
	var tooLate websocket.StatusCode = wire.CloseNoFirst
	if again {
		tooLate = websocket.StatusServiceRestart // a bad line, and no reason to end a phone
	}
	late := time.AfterFunc(s.hub.seconds(helloWithin), func() { _ = conn.Close(tooLate, "") })
	defer late.Stop()
	// Before the hello nobody else knows of this connection, so it has to watch the session itself.
	go func() {
		select {
		case <-s.done:
			s.mu.Lock()
			mine := s.device == d
			s.mu.Unlock()
			if !mine { // closeAll has the other one
				_ = conn.Close(websocket.StatusServiceRestart, "")
			}
		case <-ctx.Done():
		}
	}()
	go s.askDevice(ctx, d)
	go s.ratesDevice(ctx, d)

	code := s.readDevice(ctx, d, late)
	bye := s.agreed(d)
	s.mu.Lock()
	if s.device == d && !s.closed && (code != 0 || bye || !s.breaks(conn.lastSign())) {
		d.why, s.ended = code, true
		s.endLocked(control.DeviceLost)
	}
	s.mu.Unlock()
	if code != 0 {
		_ = conn.Close(code, "")
	}
	_ = conn.CloseNow()
}

func (s *session) readDevice(ctx context.Context, d *device, late *time.Timer) websocket.StatusCode {
	pace := rate.NewLimiter(rate.Limit(deviceBytes/s.hub.Second.Seconds()), 2*deviceBytes)
	for hello := false; ; {
		kind, raw, err := d.conn.Read(ctx)
		if err != nil {
			d.bye, d.shut = websocket.CloseStatus(err) == websocket.StatusNormalClosure, errors.Is(err, net.ErrClosed)
			return 0
		}
		if pace.WaitN(ctx, len(raw)+100) != nil { // so that empty messages count too
			return 0
		}
		if kind == websocket.MessageBinary {
			p, err := wire.ReadPicture(raw)
			if err != nil {
				return wire.CloseBroken
			}
			if p != nil && hello {
				s.fromDevice(p)
			}
			continue
		}
		if len(raw) > wire.MaxShort {
			return websocket.StatusMessageTooBig
		}
		m, err := wire.FromDevice(raw)
		if err != nil {
			return wire.CloseBroken
		}
		if m == nil || !hello && m.Kind != wire.Hello {
			continue
		}
		s.mu.Lock()
		if aside(m.Kind) {
			s.fromIt(m)
			s.mu.Unlock()
			continue
		}
		if !hello {
			if code := s.enters(ctx, d, m); code != 0 {
				s.mu.Unlock()
				return code
			}
			hello = true
			late.Stop()
			if d.asked {
				go s.asks(ctx, d)
			}
			s.askKey()
			s.wake() // build-gateway takes down that the key is spent
		}
		switch m.Kind {
		case wire.Hello:
			s.hello, s.jpeg, s.stills = m.Out, m.JPEG, m.Stills
			d.direct.Store(m.Direct)
		case wire.State:
			s.stateMsg = m.Out
		case wire.Keyboard:
			s.keyboard = m.Out
		}
		s.toViewer(m.Out, m.Kind == wire.Hello)
		s.sayWays()
		s.mu.Unlock()
	}
}

func (s *session) fromDevice(p *wire.Picture) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if p.Still != 0 {
		// It goes to the one who has asked, once, and is not a picture of the film: nothing of that is dropped for it, and it never for the film.
		if v := s.viewer; v != nil && v.asks == p.Still {
			v.asks = 0
			if !v.line.still(p.Out) {
				v.line.end(websocket.StatusPolicyViolation)
			}
		}
		return
	}
	if p.JPEG != s.jpeg {
		s.hub.count.pictures.WithLabelValues("wrong").Inc()
		return
	}
	if s.viewer == nil { // he has closed the page, and the phone goes on: the start has worked all the same
		s.showsLocked()
		return
	}
	if s.viewer.try.direct { // he has it already
		return
	}
	dropped, ask := s.viewer.line.picture(p)
	if dropped > 0 {
		s.hub.count.pictures.WithLabelValues("dropped").Add(float64(dropped))
	}
	if ask {
		s.askKey()
	}
}

// askDevice asks for key frames, once a second at most.
func (s *session) askDevice(ctx context.Context, d *device) {
	for {
		select {
		case <-d.ask:
		case <-ctx.Done():
			return
		}
		s.toDevice(ctx, d, wire.Simple(wire.KeyFrame).Out)
		select {
		case <-time.After(s.hub.Second):
		case <-ctx.Done():
			return
		}
	}
}
