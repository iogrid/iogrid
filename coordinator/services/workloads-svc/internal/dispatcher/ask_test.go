package dispatcher

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"testing"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/store"
)

const (
	long   = 20 * time.Second // nobody waits that long in a test that is good
	atOnce = 3 * time.Second  // also on a machine that has much to do
)

// heard is an answer, and how long it took.
type heard struct {
	active []string
	got    []Handover
	off    Off
	err    error
	took   time.Duration
}

// asks sends the question of a Mac that may wait that long.
func asks(ctx context.Context, d *D, m store.Mac, most time.Duration) <-chan heard {
	answer := make(chan heard, 1)
	go func() {
		begun := time.Now()
		until, cancel := context.WithTimeout(ctx, most)
		defer cancel()
		var h heard
		h.active, h.got, h.off, h.err = d.Ask(ctx, until, m)
		h.took = time.Since(begun)
		answer <- h
	}()
	return answer
}

// listening is a replica that hears what the others do.
func (e *buildEnv) listening() *D {
	e.t.Helper()
	d := e.replica()
	go d.Store.Listen(e.t.Context(), slog.New(slog.DiscardHandler))
	news, forget := d.Store.Watch("nobody")
	defer forget()
	for range 100 {
		if err := e.st.CancelWorkload(bg, e.submit(d).ID, "only a sign"); err != nil {
			e.t.Fatal(err)
		}
		select {
		case <-news:
			time.Sleep(100 * time.Millisecond) // for the signs that are still on their way
			return d
		case <-time.After(50 * time.Millisecond):
		}
	}
	e.t.Fatal("it hears nothing")
	return nil
}

// first is the first question of a Mac: nobody has told it anything yet.
func (e *buildEnv) first(d *D, m store.Mac) heard {
	e.t.Helper()
	h := <-asks(bg, d, m, long)
	if h.err != nil || h.took > atOnce {
		e.t.Fatalf("the first question of %s: %+v", m.ProviderID, h)
	}
	return h
}

// waits sees to it that a question has no answer yet.
func waits(t *testing.T, answer <-chan heard) {
	t.Helper()
	select {
	case h := <-answer:
		t.Fatalf("answered after %s, with nothing new: %+v", h.took, h)
	case <-time.After(300 * time.Millisecond):
	}
}

func TestAsk_AnOrderIsAnsweredAtOnce(t *testing.T) {
	e := newBuildEnv(t)
	d := e.listening()
	e.first(d, newMac("mac-1"))
	answer := asks(bg, d, newMac("mac-1"), long)
	waits(t, answer)
	w := e.submit(d) // another replica takes it
	h := <-answer
	if h.err != nil || len(h.got) != 1 || h.got[0].Build.ID != w.ID || h.took > atOnce {
		t.Fatalf("it hears %+v, want build %s at once", h, w.ID)
	}
	if !slices.Equal(h.active, []string{h.got[0].Attempt.ID}) {
		t.Errorf("active %v", h.active)
	}
}

// Its owner switches the iPhones off while its question waits: it hears that at once and with each question until it has done it, and
// gets no order meanwhile.
func TestAsk_SwitchedOff(t *testing.T) {
	const owner = "33333333-3333-4333-8333-333333333333"
	e := newBuildEnv(t)
	d := e.listening()
	d.Trust = func(context.Context, string) (Trust, error) { return Trust{OwnerUserID: owner}, nil }
	e.first(d, newMac("mac-1"))
	answer := asks(bg, d, newMac("mac-1"), long)
	waits(t, answer)
	if err := e.st.SwitchOff(bg, "mac-1", owner, []string{store.PlatformIOS}); err != nil { // at another replica
		t.Fatal(err)
	}
	says := func(when string, h heard) {
		t.Helper()
		if h.err != nil || h.took > atOnce || h.off.Order != 1 || !slices.Equal(h.off.Platforms, []string{store.PlatformIOS}) || len(h.got) != 0 {
			t.Errorf("%s it hears %+v, want the order to switch off at once", when, h)
		}
	}
	says("while it waits", <-answer)
	w := e.submit(d)
	says("before it has done it", <-asks(bg, d, newMac("mac-1"), long))
	done := newMac("mac-1")
	done.OffDone = 1
	if h := <-asks(bg, d, done, long); h.err != nil || h.off.Order != 0 || len(h.got) != 1 || h.got[0].Build.ID != w.ID {
		t.Errorf("after it has done it: %+v, want build %s", h, w.ID)
	}
	d.Store = macUnknown{d.Store}
	if h := <-asks(bg, d, done, long); h.err == nil || h.took > atOnce {
		t.Errorf("nobody knows what is switched off: %+v, want an error", h)
	}
}

type macUnknown struct{ store.Store }

func (macUnknown) Mac(context.Context, string) (store.Mac, error) {
	return store.Mac{}, errors.New("the database is away")
}

// The look has read the queue already when the order comes, and the wait has not begun yet.
func TestAsk_AnOrderInTheMiddleOfALook(t *testing.T) {
	e := newBuildEnv(t)
	d := e.listening()
	e.first(d, newMac("mac-1"))
	var w *store.Workload
	d.Store = &lateOrder{Store: d.Store, comes: func() {
		w = e.submit(d)
		time.Sleep(300 * time.Millisecond) // until the sign of it has come
	}}
	h := <-asks(bg, d, newMac("mac-1"), long)
	if h.err != nil || len(h.got) != 1 || h.got[0].Build.ID != w.ID || h.took > atOnce {
		t.Fatalf("it hears %+v, want build %s at once", h, w.ID)
	}
}

type lateOrder struct {
	store.Store
	comes func()
}

// LastBuildAttempts is asked after the queue was read.
func (s *lateOrder) LastBuildAttempts(ctx context.Context, mac string, n int) ([]store.BuildAttempt, error) {
	if comes := s.comes; comes != nil {
		s.comes = nil
		comes()
	}
	return s.Store.LastBuildAttempts(ctx, mac, n)
}

func TestAsk_NothingNew(t *testing.T) {
	e := newBuildEnv(t)
	d := e.listening()
	e.first(d, newMac("mac-1"))
	looks := &countLooks{Store: d.Store}
	d.Store = looks
	h := <-asks(bg, d, newMac("mac-1"), 400*time.Millisecond)
	if h.err != nil || len(h.got)+len(h.active) != 0 || h.took < 400*time.Millisecond || h.took > atOnce {
		t.Errorf("it hears %+v, want nothing after 400 ms", h)
	}
	if looks.n != 1 {
		t.Errorf("the store was asked %d times for one question", looks.n)
	}
}

type countLooks struct {
	store.Store
	n int
}

func (s *countLooks) SaveMac(ctx context.Context, m *store.Mac) error {
	s.n++
	return s.Store.SaveMac(ctx, m)
}

func TestAsk_OneOrderForTwoMacs(t *testing.T) {
	e := newBuildEnv(t)
	one, other := e.listening(), e.listening()
	e.first(one, newMac("mac-1"))
	e.first(other, newMac("mac-2"))
	const most = 1500 * time.Millisecond
	a, b := asks(bg, one, newMac("mac-1"), most), asks(bg, other, newMac("mac-2"), most)
	time.Sleep(100 * time.Millisecond)
	w := e.submit(one)
	x, y := <-a, <-b
	if x.err != nil || y.err != nil || len(x.got)+len(y.got) != 1 {
		t.Fatalf("one build, and they hear %+v and %+v", x, y)
	}
	if len(x.got) == 0 {
		x, y = y, x
	}
	if x.got[0].Build.ID != w.ID || x.took >= most {
		t.Errorf("who gets it hears %+v", x)
	}
	if len(y.active) != 0 || y.took < most {
		t.Errorf("who gets nothing hears %+v, and could have waited", y)
	}
	if all := e.attempts(w); len(all) != 1 {
		t.Errorf("%d attempts at one build", len(all))
	}
}

func TestAsk_AnEndIsHeardAtOnce(t *testing.T) {
	e := newBuildEnv(t)
	d := e.listening()
	w := e.submit(d)
	a := e.first(d, newMac("mac-1")).got[0].Attempt
	e.report(d, a, store.StatusRunning)
	answer := asks(bg, d, newMac("mac-1"), long)
	waits(t, answer)
	if err := e.st.CancelWorkload(bg, w.ID, "he has closed his phone"); err != nil {
		t.Fatal(err)
	}
	if h := <-answer; h.err != nil || len(h.active) != 0 || h.took > atOnce {
		t.Fatalf("it hears %+v, want at once that it has nothing any more", h)
	}

	// The same when no question waits at that moment.
	w = e.submit(d)
	if h := <-asks(bg, d, newMac("mac-1"), long); len(h.got) != 1 || h.took > atOnce {
		t.Fatalf("the next build: %+v", h)
	}
	if err := e.st.CancelWorkload(bg, w.ID, "that one too"); err != nil {
		t.Fatal(err)
	}
	if h := <-asks(bg, d, newMac("mac-1"), long); h.err != nil || len(h.active) != 0 || h.took > atOnce {
		t.Fatalf("it hears %+v, want at once that it has nothing any more", h)
	}
}

// What a build of another Mac does wakes nobody.
func TestAsk_NotForOthers(t *testing.T) {
	e := newBuildEnv(t)
	d := e.listening()
	e.submit(d)
	a := e.first(d, newMac("mac-1")).got[0].Attempt
	news, forget := d.Store.Watch("mac-2")
	defer forget()
	own, forgetOwn := d.Store.Watch("mac-1")
	defer forgetOwn()
	e.report(d, a, store.StatusRunning)
	select {
	case <-own:
	case <-time.After(atOnce):
		t.Fatal("a Mac hears nothing of its own build")
	}
	select {
	case <-news:
		t.Error("another Mac was woken for it")
	case <-time.After(200 * time.Millisecond):
	}
}

// Its machine starts, and it has not said yet that it runs: that is known to the Mac. A second order is not.
func TestAsk_ASecondOrderWhileTheFirstStarts(t *testing.T) {
	e := newBuildEnv(t)
	d := e.listening()
	d.BuildsPerMac = 2
	m := newMac("mac-1")
	m.MaxBuilds = 2
	first := e.submit(d)
	if h := e.first(d, m); len(h.got) != 1 {
		t.Fatalf("the first one: %+v", h)
	}
	h := <-asks(bg, d, m, 300*time.Millisecond)
	if h.took < 300*time.Millisecond || len(h.got) != 1 || h.got[0].Build.ID != first.ID {
		t.Fatalf("it hears %+v, want the first one once more, after it has waited", h)
	}
	answer := asks(bg, d, m, long)
	waits(t, answer)
	second := e.submit(d)
	h = <-answer
	if h.err != nil || h.took > atOnce || len(h.got) != 2 || h.got[1].Build.ID != second.ID {
		t.Fatalf("it hears %+v, want the second one at once", h)
	}
}

// Whoever has gone may have missed something. A machine in between that ends each long question must
// not keep an order from its Mac for ever.
func TestAsk_WhoeverHasGone(t *testing.T) {
	e := newBuildEnv(t)
	d := e.listening()
	w := e.submit(d)
	if h := e.first(d, newMac("mac-1")); len(h.got) != 1 {
		t.Fatalf("the first question: %+v", h)
	}
	ctx, gone := context.WithCancel(bg)
	answer := asks(ctx, d, newMac("mac-1"), long)
	waits(t, answer)
	gone()
	if h := <-answer; h.took > atOnce {
		t.Fatalf("it went on for %s after its Mac had gone", h.took)
	}
	h := <-asks(bg, d, newMac("mac-1"), long)
	if h.err != nil || h.took > atOnce || len(h.got) != 1 || h.got[0].Build.ID != w.ID {
		t.Fatalf("the next question hears %+v, want its build at once", h)
	}
}

func TestAsk_AnOldProgram(t *testing.T) {
	e := newBuildEnv(t)
	d := e.listening()
	old := store.Mac{ProviderID: "mac-1", Protocol: 1}
	for range 2 {
		if h := <-asks(bg, d, old, long); h.err != nil || h.took > atOnce {
			t.Fatalf("%+v, want an answer at once", h)
		}
	}
}
