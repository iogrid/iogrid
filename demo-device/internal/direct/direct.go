// Package direct is the direct way between this machine and the browser of the visitor, beside the relay
// (docs/contracts/demo-v1, "The direct way"; ADR 0006, section 12). It knows nothing of the phone: pictures go
// in, what the visitor does comes out, for an iPhone as for an Android phone.
//
// NOT DONE YET: no connection is made here so far, all goes through the relay. What is outside of this
// package stays as it is when that comes, so a phone's program can be built on it now. It must not say
// `direct` in its hello before.
package direct

import (
	"sync"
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
// must not call the Ways: put what they say into a queue.
type Phone interface {
	// Do is a thing that the visitor does: each once and in his order, whichever way it came.
	Do(wire.Message)
	// Say gives the relay a short message, behind those that wait for it already.
	Say(message []byte)
	// Way comes with each change. The next picture has to be a key frame then, whoever needs it. From Both on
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

// Ways are both ways to the visitor.
type Ways struct {
	phone Phone

	mu    sync.Mutex
	order wire.Order
}

// New makes the Ways of one demo. log never gets an address, a touch or a text: the maker of the app reads it.
func New(p Phone, _ func(format string, args ...any)) *Ways {
	return &Ways{phone: p}
}

// Relayed takes each message that the relay's socket brings, in its order. false: this one is not about the
// ways or the fingers (keyframe, quality, codec), and the program does it itself.
func (w *Ways) Relayed(m wire.Message) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	switch m.T {
	case "touch", "text", "key", "button", "rotate", "restart":
		w.do(w.order.Relay(m))
	case "gone":
		w.do(w.order.Gone())
	case "direct":
		w.order.Begin()
	case "answer", "candidate", "way":
	default:
		return false
	}
	return true
}

func (w *Ways) do(all []wire.Message) {
	for _, m := range all {
		w.phone.Do(m)
	}
}

// Show takes each picture. It does nothing with one that nobody needs directly.
func (w *Ways) Show(Picture) {}

// Heard says that the relay is there: a message or a ping has come. After 40 s without one the direct way is closed.
func (w *Ways) Heard() {}

// Close ends the direct way, and returns when nothing of it is left. Nothing of the phone is called after that.
func (w *Ways) Close() {}
