package direct

import (
	"context"
	"io"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pion/interceptor/pkg/rtpfb"
	"github.com/pion/rtcp"
	"github.com/pion/webrtc/v4"
	"golang.org/x/time/rate"

	"github.com/iogrid/iogrid/demo-device/internal/wire"
)

const (
	aliveEvery = wire.AliveEvery * time.Millisecond
	silent     = wire.Silent * time.Millisecond
	tellEvery  = 5 * time.Second
)

// tryFor is the time from `direct` until the visitor sees something. The page gives up after 10 s; this is for one
// that forgets it.
var tryFor = 15 * time.Second // another one in tests

// try is one connection to the visitor's browser, from his wish to its end.
type try struct {
	ways   *Ways
	number int
	begun  time.Time
	film   *film

	ctx   context.Context // until the try is over
	stop  context.CancelFunc
	rests chan struct{}

	in     chan wire.Message // the answer and the candidates of the visitor
	open   chan struct{}     // the channel is there
	failed chan string       // why it cannot go on
	heard  atomic.Int64      // when the last message came over the channel
	pace   *rate.Limiter     // for what the visitor does

	toldPictures, toldBytes int // under the lock of the Ways
}

func newTry(w *Ways, number int) *try {
	t := &try{ways: w, number: number, begun: time.Now(), film: newFilm(), rests: make(chan struct{}),
		in: make(chan wire.Message, 1+wire.Candidates), open: make(chan struct{}, 1), failed: make(chan string, 1),
		pace: rate.NewLimiter(wire.HandsASecond, wire.HandsASecond)}
	t.ctx, t.stop = context.WithCancel(context.Background())
	return t
}

// take never waits. The relay lets one answer and eight candidates through; what is more is dropped.
func (t *try) take(m wire.Message) {
	select {
	case t.in <- m:
	default:
	}
}

func (t *try) fail(why string) {
	select {
	case t.failed <- why:
	default:
	}
}

// say gives the relay a message of this try, as long as it goes on.
func (t *try) say(message []byte) { t.ways.with(t, func() { t.ways.phone.Say(message) }) }

// run makes the connection, and returns when nothing of it is left. When the try cannot go on everybody hears that
// first: the end of a connection takes time.
func (t *try) run(stun []string) {
	defer t.stop()
	if t.ctx.Err() != nil {
		return
	}
	c, err := connect(stun)
	if err != nil {
		t.over("there is no connection to be had") // never err itself: it may name an address
		return
	}
	var beside sync.WaitGroup
	defer func() {
		_ = c.peer.GracefulClose()
		beside.Wait()
	}()
	t.listen(c)
	t.say(wire.Offer(t.number, c.end))
	if err := c.begin(); err != nil {
		t.over("the offer cannot be made")
		return
	}
	beside.Go(func() { t.feedback(c) })
	beside.Go(func() {
		switch err := t.film.play(t.ctx, c.track); err {
		case nil:
		case errBlind:
			t.fail(err.Error())
		default:
			t.fail("no picture can be sent any more")
		}
	})
	if why := t.hold(c); why != "" {
		t.over(why)
	}
}

func (t *try) over(why string) { t.ways.with(t, func() { t.ways.end(why, true) }) }

// listen says what is done with all that comes from the connection. None of it waits for the connection.
func (t *try) listen(c *connection) {
	said := make(map[string]bool)
	c.peer.OnICECandidate(func(found *webrtc.ICECandidate) {
		// One after the other. Those inside of the house stay here.
		if at, ok := outer(found); ok && len(said) < wire.Candidates && !said[at.String()] {
			said[at.String()] = true
			t.say(wire.Candidate(t.number, at))
		}
	})
	c.peer.OnConnectionStateChange(func(s webrtc.PeerConnectionState) {
		if s == webrtc.PeerConnectionStateFailed || s == webrtc.PeerConnectionStateClosed {
			t.fail("the connection has ended")
		}
	})
	c.peer.OnDataChannel(func(*webrtc.DataChannel) { t.fail("the visitor opens a channel of his own") })
	c.hands.OnOpen(func() { t.open <- struct{}{} })
	c.hands.OnClose(func() { t.fail("the channel has ended") })
	c.hands.OnMessage(t.message)
}

// message is one that came over the channel. Nobody has checked it before.
func (t *try) message(x webrtc.DataChannelMessage) {
	m, known, err := wire.ReadDirect(x.Data)
	if err != nil || !x.IsString {
		t.fail("a broken message")
		return
	}
	t.heard.Store(time.Now().UnixNano())
	if !known || m.T == "alive" || !t.pace.Allow() { // what is too much comes through the relay
		return
	}
	m.Till = time.Now().Add(ofUse) // it may have to wait for one before it, which only the relay brings
	t.ways.with(t, func() { t.ways.do(t.ways.order.Direct(m)) })
}

// hold goes on until the try is over. It returns why, or nothing when somebody else has ended it.
func (t *try) hold(c *connection) (why string) {
	tick := time.NewTicker(aliveEvery)
	defer tick.Stop()
	var (
		answered bool
		early    []wire.Message // candidates that came before the answer
		stands   bool
		n        uint32
		told     time.Time
		wish     wishes
	)
	for {
		select {
		case <-t.ctx.Done():
			return ""
		case why := <-t.failed:
			return why
		case m := <-t.in:
			switch {
			case m.T == "answer" && !answered:
				if c.answer(wire.End{Ufrag: m.Ufrag, Pwd: m.Pwd, Fingerprint: m.Fingerprint}) != nil {
					return "the answer of the visitor cannot be used"
				}
				answered = true
				for _, m := range early {
					c.reach(m)
				}
			case m.T == "candidate" && wire.Reachable(m) && !answered:
				early = append(early, m)
			case m.T == "candidate" && wire.Reachable(m):
				c.reach(m)
			}
		case <-t.open:
			stands, told = true, time.Now()
			t.heard.Store(told.UnixNano())
			wish.asked = told // going to Both asks for one
			t.ways.with(t, t.stands)
		case <-t.film.wants:
			wish.wants(time.Now())
		case now := <-tick.C:
			if !stands {
				if now.Sub(t.begun) > tryFor {
					return "no way was found"
				}
				continue
			}
			if now.Sub(time.Unix(0, t.heard.Load())) > silent {
				return "nothing comes from the visitor any more"
			}
			if t.ways.alone() {
				return "the relay is silent"
			}
			n++
			if c.hands.SendText(string(wire.Alive(n))) != nil {
				return "the channel takes nothing any more"
			}
			t.ways.with(t, func() {
				t.ways.skips()
				if t.ways.way == Both && now.Sub(t.begun) > tryFor {
					why = "the visitor sees nothing"
				}
				if now.Sub(told) >= tellEvery {
					t.ways.sent(t)
					told = now
				}
			})
			if why != "" {
				return why
			}
		}
		if wish.due(time.Now(), t.film.newestKey()) {
			t.ways.with(t, t.ways.phone.KeyFrame)
		}
	}
}

// stands is the moment in which the visitor's browser is there, and is the one that the relay has spoken of.
func (t *try) stands() {
	w := t.ways
	w.log("direct: the way stands after %.1f s", time.Since(t.begun).Seconds())
	w.film.Store(t.film)
	w.turn(Both)
	w.phone.Rate(t.film.kbps())
}

// feedback reads what the browser says about the pictures.
func (t *try) feedback(c *connection) {
	line := newLine(time.Now())
	for {
		packets, more, err := c.sender.ReadRTCP()
		if err != nil {
			if t.ctx.Err() == nil && err != io.EOF {
				t.fail("the feedback cannot be read")
			}
			return
		}
		now := time.Now()
		if seen, ok := more.Get(rtpfb.CCFBAttributesKey).(rtpfb.Report); ok {
			t.film.arrived(seen.PacketReports)
			if kbps, changed := line.report(now, seen.PacketReports); changed {
				t.film.pace(kbps)
				t.ways.with(t, func() { t.ways.phone.Rate(kbps) })
			}
		}
		for _, p := range packets {
			switch p := p.(type) {
			case *rtcp.TransportLayerNack:
				t.film.again(c.track, p)
			case *rtcp.PictureLossIndication, *rtcp.FullIntraRequest:
				if !t.film.still(now) {
					t.film.want()
				}
			}
		}
	}
}

// wishes makes one wish a second of all that want a key frame.
type wishes struct {
	since time.Time // the oldest that has no answer; zero: none
	asked time.Time
}

func (w *wishes) wants(now time.Time) {
	if w.since.IsZero() {
		w.since = now
	}
}

// due says that the phone has to be asked now. key is when the last key frame came: a younger one is the answer.
func (w *wishes) due(now, key time.Time) bool {
	if w.since.IsZero() || now.Sub(w.asked) < time.Second {
		return false
	}
	answered := key.After(w.since)
	w.since = time.Time{}
	if !answered {
		w.asked = now
	}
	return !answered
}
