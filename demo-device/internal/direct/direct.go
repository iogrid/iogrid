// Package direct is the direct way between this machine and the browser of the visitor, beside the relay
// (docs/contracts/demo-v1, "The direct way"; ADR 0006, section 12). It knows nothing of the phone: pictures go
// in, what the visitor does comes out, for an iPhone as for an Android phone.
//
// One try is one connection (try.go), and there is never more than one. It lives until somebody ends it: the
// visitor, the relay, the owner of the machine, or this side, when it hears nothing any more. Then everything goes
// through the relay again, and nobody has to wait for the end of the connection.
package direct

import (
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/iogrid/iogrid/demo-device/internal/wire"
)

// Way says who needs the pictures now.
type Way int

const (
	// Relay alone: nobody tries, a try has not come far enough, or it is over.
	Relay Way = iota
	// Both: the direct way stands, and the visitor does not see its picture yet.
	Both
	// Direct alone: the visitor sees it. The relay gets no pictures.
	Direct
)

// Phone is what the direct way needs of the program around it. Its calls come one at a time. They must not wait, and
// must not call the Ways: put what they say into a queue. A lock that they take must not be held by whoever calls the
// Ways, but for Show and Heard.
type Phone interface {
	// Do is a thing that the visitor does: each once and in his order, whichever way it came.
	Do(wire.Message)
	// Say gives the relay a short message, behind those that wait for it already.
	Say(message []byte)
	// Way comes with each change. At Both, and back at Relay, the next picture has to be a key frame. From Both on
	// the pictures are H.264, also when the visitor's page had asked for JPEG: a hello says so before the first
	// one. Back at Relay it is again what the page had asked for.
	Way(Way)
	// KeyFrame asks for one of what is on the glass now, also when nothing moves. Once a second at most.
	KeyFrame()
	// Rate is what the direct way carries, in kbit/s. It counts from Both on; at Relay the phone's own pace does.
	Rate(kbps int)
}

// Picture is one of H.264 Constrained Baseline: an access unit in Annex B, with the parameter sets in front of
// a key frame, and without B-frames.
type Picture struct {
	Key  bool
	At   time.Time // when it was on the glass
	Data []byte    // not changed by anybody after this
}

// The relay sends a ping every 15 s. Without any word for relaySilent nobody says any more whether the demo is over.
var relaySilent = 40 * time.Second // another one in tests

// Allowed says whether this machine may be reached directly: its hello says the same. The owner can switch it off,
// because a visitor sees the address of his home then. A word that nobody knows is a no.
func Allowed() bool {
	v := os.Getenv("DEMO_DIRECT")
	return v == "" || v == "on"
}

// Ways are both ways to the visitor.
type Ways struct {
	phone   Phone
	log     func(format string, args ...any)
	allowed bool

	heard   atomic.Int64         // when the relay was there
	film    atomic.Pointer[film] // that needs the pictures
	through atomic.Int32         // kbit/s that the way through the relay carries

	mu     sync.Mutex // also around each call of the phone
	order  wire.Order
	delay  delay
	late   bool // the last thing that he did came too late
	way    Way
	try    *try          // the one that goes on
	rested *try          // one that is over, whose connection waits for the visitor to come back from another network
	last   int           // the number of the last one in this connection of the visitor
	rests  chan struct{} // closed when nothing is left of the last one
	away   bool          // there is no connection to the relay
	untold int           // the number of a try that has ended since then
	closed bool
}

// New makes the Ways of one demo. log never gets an address, a touch or a text: the maker of the app reads it.
func New(p Phone, log func(format string, args ...any)) *Ways {
	w := &Ways{phone: p, log: log, allowed: Allowed()}
	w.Heard()
	return w
}

// Relayed takes each message that the relay's socket brings, in its order. false: this one is not about the
// ways or the fingers (keyframe, quality, codec), and the program does it itself.
func (w *Ways) Relayed(m wire.Message) bool {
	now := time.Now()
	w.Heard()
	w.mu.Lock()
	defer w.mu.Unlock()
	var old time.Duration
	if m.At > 0 {
		old = w.delay.of(m.At, now)
		m.Till = now.Add(ofUse - old)
	}
	switch m.T {
	case "touch", "text", "key", "button", "rotate", "restart", "link", "start", "still":
		if late := old > ofUse; late != w.late {
			if w.late = late; late {
				w.log("what the visitor does comes %.1f s late, and is not done", old.Seconds())
			}
		}
		w.do(w.order.Relay(m))
	case "gone":
		w.rest("the visitor is not there any more", false)
		w.do(w.order.Gone())
		w.last = 0
	case "direct":
		w.rest("another try", false)
		w.order.Begin() // the page counts from 1 now, whatever comes of it
		if !w.closed {
			w.begin(m)
		}
	case "answer", "candidate":
		if w.try != nil && w.try.number == m.Try {
			w.try.take(m)
		}
	case "way":
		switch {
		case w.try == nil || w.try.number != m.Try:
		case m.Way == "relay":
			w.rest("the visitor wants the relay", false)
		case m.Way == "direct" && w.way == Both:
			w.log("direct: the visitor sees the picture after %.1f s", time.Since(w.try.begun).Seconds())
			w.turn(Direct)
		}
	default:
		return false
	}
	return true
}

func (w *Ways) do(all []wire.Message) {
	if w.closed {
		return
	}
	for _, m := range all {
		w.phone.Do(m)
	}
}

// turn needs the lock, as all that begins with a small letter here.
func (w *Ways) turn(to Way) {
	if w.way == to {
		return
	}
	w.way = to
	w.phone.Way(to)
}

func (w *Ways) begin(m wire.Message) {
	if !w.allowed || m.Try <= w.last {
		w.phone.Say(wire.ByRelay(m.Try))
		return
	}
	w.last = m.Try
	if t := w.rested; t != nil {
		w.rested = nil
		if m.GoesOn == t.id {
			w.try, t.number, t.begun = t, m.Try, time.Now()
			t.film.anew(w.first())
			select {
			case t.goesOn <- struct{}{}:
			default: // it has not come to that yet, and looks at the number then
			}
			return
		}
		t.stop()
	}
	t := newTry(w, m.Try)
	before := w.rests
	w.try, w.rests = t, t.gone
	go func() {
		defer close(t.gone)
		if before != nil {
			<-before // so there is never a second connection
		}
		t.run(m.Stun)
	}()
}

// end is the end of the try that goes on, if there is one, and of its connection. tell: this side ends it, and the visitor has to hear that.
func (w *Ways) end(why string, tell bool) {
	if t := w.try; t != nil {
		w.over(t, why, tell)
		t.stop()
	}
}

// rest is the end of a try whose connection had stood. It may be that only the way is gone, because the visitor has walked out of his Wi-Fi.
// So for keepFor the two ends still know each other: no picture goes to him and nothing that comes from him counts, and when he says that he
// goes on they only have to look for another way.
func (w *Ways) rest(why string, tell bool) {
	t := w.try
	if t == nil || !t.stood {
		w.end(why, tell)
		return
	}
	w.over(t, why, tell)
	t.takes, t.since = false, time.Now()
	t.film.anew(w.first())
	if w.rested != nil {
		w.rested.stop()
	}
	w.rested = t
}

func (w *Ways) over(t *try, why string, tell bool) {
	w.try = nil
	w.film.Store(nil)
	pictures, bytes := w.sent(t)
	if tell {
		w.phone.Say(wire.ByRelay(t.number))
	}
	if w.away {
		w.untold = t.number
		w.do(w.order.Gone()) // nobody is left who could lift his fingers
	}
	w.log("direct: over after %.1f s: %s; %d pictures, %d KB", time.Since(t.begun).Seconds(), why, pictures, bytes>>10)
	w.turn(Relay)
}

// sent tells the relay what has gone directly since the last time, and gives what it was in all.
func (w *Ways) sent(t *try) (pictures, bytes int) {
	pictures, bytes = t.film.counts()
	if pictures > t.toldPictures {
		w.phone.Say(wire.Sent(t.number, pictures-t.toldPictures, bytes-t.toldBytes))
		t.toldPictures, t.toldBytes = pictures, bytes
	}
	return pictures, bytes
}

// with does something for the try t, if it is still the one that goes on.
func (w *Ways) with(t *try, do func()) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.try == t {
		do()
	}
}

// Show takes each picture. It does nothing with one that nobody needs directly.
func (w *Ways) Show(p Picture) {
	if f := w.film.Load(); f != nil {
		f.put(p)
	}
}

// Through says what the way through the relay carries, in kbit/s. A try begins with that: often both ways share one narrow line.
func (w *Ways) Through(kbps int) { w.through.Store(int32(min(kbps, mostKbps))) }

// first is the rate with which a try begins.
func (w *Ways) first() int {
	if known := int(w.through.Load()); known > 0 {
		return max(leastKbps, min(known, usualKbps))
	}
	return usualKbps
}

// Heard says that the relay is there: a message or a ping has come. After 40 s without one the direct way is closed.
func (w *Ways) Heard() { w.heard.Store(time.Now().UnixNano()) }

// skips is with each tick of a try.
func (w *Ways) skips() {
	if w.away {
		w.do(w.order.Skip())
	}
}

func (w *Ways) alone() bool {
	return time.Since(time.Unix(0, w.heard.Load())) > relaySilent
}

// Lost says that the connection to the relay is gone, and another one is on its way. When the visitor
// sees the picture directly he goes on, for as long as alone allows: what he does still comes, over
// that way. Else his fingers go up, and a try is over.
func (w *Ways) Lost() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.away = true
	if w.way == Direct {
		return
	}
	w.end("the connection to the relay is gone", false)
	w.do(w.order.Gone())
	w.last = 0
}

// Back says that there is a connection again. The relay hears of a try that has ended meanwhile: it may
// still take the visitor for one who sees the picture directly. All fingers go up, also when the direct way goes on: the word
// that he has lifted one may be lost there, and the relay has not told it to anybody.
func (w *Ways) Back() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.away, w.delay = false, delay{}
	w.do(w.order.Lift())
	if w.untold > 0 {
		w.phone.Say(wire.ByRelay(w.untold))
		w.untold = 0
	}
}

// Close ends the direct way, and returns when nothing of it is left. It also lifts the fingers. Nothing of the phone is
// called after that.
func (w *Ways) Close() {
	w.mu.Lock()
	w.end("the connection to the relay is over", false)
	if w.rested != nil {
		w.rested.stop()
		w.rested = nil
	}
	w.do(w.order.Gone())
	w.closed = true
	rests := w.rests
	w.mu.Unlock()
	if rests != nil {
		<-rests
	}
}
