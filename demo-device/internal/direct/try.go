package direct

import (
	"context"
	"io"
	"net/netip"
	"slices"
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

// keepFor is how long a connection waits for a visitor who may come back over another way. The page knows it too (web/src/lib/demo/ways.ts).
var keepFor = 30 * time.Second // another one in tests

// tryFor is the time from `direct` until the visitor sees something. The page gives up after 10 s; this is for one
// that forgets it.
var tryFor = 15 * time.Second // another one in tests

// try is one connection to the visitor's browser, from his wish to its end. When he comes back from another network the next try goes on
// with it.
type try struct {
	ways *Ways
	id   int // the number of the try that has made the connection
	film *film

	// Under the lock of the Ways.
	number                  int
	begun                   time.Time
	stood                   bool      // once at least
	takes                   bool      // what he does over the channel counts
	since                   time.Time // it is over, and may go on
	toldPictures, toldBytes int
	rate                    int // that the phone knows

	ctx  context.Context // until the connection is over
	stop context.CancelFunc
	gone chan struct{} // closed when nothing of it is left

	in      chan wire.Message // the answer and the candidates of the visitor
	goesOn  chan struct{}     // with another way
	open    chan struct{}     // the connection stands
	channel atomic.Bool       // and the channel in it
	failed  chan string       // why it cannot go on
	heard   atomic.Int64      // when the last message came over the channel
	fresh   atomic.Bool       // what is known about the line counts no more
	pace    *rate.Limiter     // for what the visitor does

	naming sync.Mutex
	offers int              // the try whose offer is out, 0: none
	places []netip.AddrPort // where we can be reached. He hears it after the offer
}

func newTry(w *Ways, number int) *try {
	t := &try{ways: w, id: number, number: number, begun: time.Now(), film: newFilm(w.first()), gone: make(chan struct{}),
		in: make(chan wire.Message, 1+wire.Candidates), goesOn: make(chan struct{}, 1), open: make(chan struct{}, 1), failed: make(chan string, 1),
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
		t.stop()
		_ = c.peer.GracefulClose()
		beside.Wait()
	}()
	t.listen(c)
	if !t.offer(c, false) {
		t.over("the offer cannot be made")
		return
	}
	beside.Go(func() { t.feedback(c) })
	beside.Go(func() { t.film.repeat(t.ctx, c.track) })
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

// over is for something that has ended the connection.
func (t *try) over(why string) {
	w := t.ways
	w.mu.Lock()
	defer w.mu.Unlock()
	switch t {
	case w.try:
		w.end(why, true)
	case w.rested:
		w.rested = nil
	}
}

// offer tells the visitor our end, and then where it can be reached. again: over another way.
func (t *try) offer(c *connection, again bool) bool {
	t.naming.Lock()
	t.offers = 0
	if !c.unanswered() {
		t.places = nil
	}
	t.naming.Unlock()
	end, err := c.begin(again)
	if err != nil {
		return false
	}
	t.naming.Lock()
	defer t.naming.Unlock()
	t.ways.with(t, func() {
		goesOn := 0
		if again {
			goesOn = t.id
		}
		t.offers = t.number
		t.ways.phone.Say(wire.Offer(t.number, goesOn, end))
	})
	for _, at := range t.places {
		t.names(at)
	}
	return true
}

// names tells him one address. It needs the lock naming.
func (t *try) names(at netip.AddrPort) {
	t.ways.with(t, func() {
		if t.number == t.offers {
			t.ways.phone.Say(wire.Candidate(t.number, at))
		}
	})
}

// listen says what is done with all that comes from the connection. None of it waits for the connection.
func (t *try) listen(c *connection) {
	c.peer.OnICECandidate(func(found *webrtc.ICECandidate) {
		// Those inside of the house stay here.
		at, ok := outer(found)
		t.naming.Lock()
		defer t.naming.Unlock()
		if ok && len(t.places) < wire.Candidates && !slices.Contains(t.places, at) {
			t.places = append(t.places, at)
			t.names(at)
		}
	})
	c.peer.OnConnectionStateChange(func(s webrtc.PeerConnectionState) {
		switch s {
		case webrtc.PeerConnectionStateConnected: // he is the one that the relay has spoken of: his certificate says so
			select {
			case t.open <- struct{}{}:
			default:
			}
		case webrtc.PeerConnectionStateFailed, webrtc.PeerConnectionStateClosed:
			t.fail("the connection has ended")
		}
	})
	c.peer.OnDataChannel(func(*webrtc.DataChannel) { t.fail("the visitor opens a channel of his own") })
	c.hands.OnOpen(func() {
		t.heard.Store(time.Now().UnixNano())
		t.channel.Store(true)
	})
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
	t.ways.with(t, func() {
		if t.takes && (m.Try == 0 || m.Try == t.number) {
			t.ways.do(t.ways.order.Direct(m))
		}
	})
}

// hold goes on until the try is over. It returns why, or nothing when somebody else has ended it.
func (t *try) hold(c *connection) (why string) {
	tick := time.NewTicker(aliveEvery)
	defer tick.Stop()
	begun := time.Now()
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
		case <-t.goesOn:
			if t.resting() { // he is gone again already
				continue
			}
			answered, early, stands, begun = false, nil, false, time.Now()
			for len(t.in) > 0 { // of the way before
				<-t.in
			}
			if !t.offer(c, true) {
				return "the offer cannot be made again"
			}
		case <-t.open:
			if !answered || stands {
				continue // that was the way before
			}
			stands, told = true, time.Now()
			t.heard.Store(told.UnixNano())
			wish.asked = told // going to Both asks for one
			t.fresh.Store(true)
			t.ways.with(t, t.stands)
		case <-t.film.wants:
			wish.wants(time.Now())
		case now := <-tick.C:
			if t.resting() {
				if t.waited(now) > keepFor {
					return "he has not come back"
				}
				stands = false
				continue
			}
			if !stands {
				if now.Sub(begun) > tryFor {
					return "no way was found"
				}
				continue
			}
			if t.ways.alone() {
				return "the relay is silent"
			}
			if !t.channel.Load() && now.Sub(begun) > tryFor {
				return "the channel does not open"
			}
			if t.channel.Load() {
				if now.Sub(time.Unix(0, t.heard.Load())) > silent {
					t.ways.with(t, func() { t.ways.rest("nothing comes from the visitor any more", true) })
					continue
				}
				n++
				if c.hands.SendText(string(wire.Alive(n))) != nil {
					return "the channel takes nothing any more"
				}
			}
			t.ways.with(t, func() {
				t.ways.skips()
				if t.ways.way == Both && now.Sub(begun) > tryFor {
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

// resting says whether the try is over, and its connection waits for him.
func (t *try) resting() bool {
	t.ways.mu.Lock()
	defer t.ways.mu.Unlock()
	return t.ways.rested == t
}

func (t *try) waited(now time.Time) time.Duration {
	t.ways.mu.Lock()
	defer t.ways.mu.Unlock()
	return now.Sub(t.since)
}

// stands is the moment in which the visitor's browser is there, and is the one that the relay has spoken of.
func (t *try) stands() {
	w := t.ways
	t.stood, t.takes = true, true
	w.log("direct: the way stands after %.1f s", time.Since(t.begun).Seconds())
	// By now the way through the relay may have found out how narrow the line is, and both go over the same one.
	t.rate = w.first()
	carries := 0.0
	if t.rate < usualKbps {
		carries = float64(t.rate) * 1.25
	}
	t.film.pace(t.rate, carries)
	w.film.Store(t.film)
	w.turn(Both)
	w.phone.Rate(t.rate)
}

// feedback reads what the browser says about the pictures.
func (t *try) feedback(c *connection) {
	line := newLine(time.Now(), t.film.kbps())
	for {
		packets, more, err := c.sender.ReadRTCP()
		if err != nil {
			if t.ctx.Err() == nil && err != io.EOF {
				t.fail("the feedback cannot be read")
			}
			return
		}
		now := time.Now()
		t.heard.Store(now.UnixNano()) // his browser is there
		if t.fresh.CompareAndSwap(true, false) {
			line = newLine(now, t.film.kbps())
		}
		if seen, ok := more.Get(rtpfb.CCFBAttributesKey).(rtpfb.Report); ok {
			all, missing := t.film.arrived(seen)
			kbps, changed := line.report(now, all)
			t.film.fills(line.queue)
			if changed {
				t.film.pace(kbps, line.known(now))
				t.tells(kbps)
			}
			t.film.again(c.track, missing, false)
		}
		for _, p := range packets {
			switch p := p.(type) {
			case *rtcp.TransportLayerNack:
				for _, pair := range p.Nacks {
					t.film.again(c.track, pair.PacketList(), true)
				}
			case *rtcp.PictureLossIndication, *rtcp.FullIntraRequest:
				if !t.film.still(now) {
					t.film.want()
				}
			}
		}
	}
}

// tells the phone the rate, when it is another one by more than a little: the encoder begins to count anew with each.
func (t *try) tells(kbps int) {
	t.ways.with(t, func() {
		if t.rate == 0 || kbps < t.rate*19/20 || kbps > t.rate*11/10 {
			t.rate = kbps
			t.ways.phone.Rate(kbps)
		}
	})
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
