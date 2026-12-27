package relay

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/coder/websocket"
	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/services/demo-gateway/internal/control"
	"github.com/iogrid/iogrid/coordinator/services/demo-gateway/internal/wire"
	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
)

// The way back of a device whose line broke (docs/contracts/demo-v1, "A line that breaks"). The
// phone is in its machine, not here. So the device makes a second key, whose hash comes with its
// first hello, and comes back with that: to this pod, or to the next one that has the demo.
//
// Two numbers see to it that there is one device and one pod. The number of a connection, which the
// device counts: an older one never takes the place of a newer one. And the epoch of the lease, for
// the pods.

// comeback is the part of a session about that. It is under its lock.
type comeback struct {
	had     bool      // the device was there, in this pod or another one
	key     string    // the hash of its second key; "" for a program that has none
	kept    bool      // build-gateway has that hash: from here on the first key is worth nothing
	line    int       // the number of its last connection
	came    time.Time // that one
	missing time.Time // since when it is away, or says nothing (stands); zero: it is there, or never was
	returns bool      // build-gateway lets it come back
	heard   *viewer   // of whom the last connection knew, if the direct way to him goes on
	page    string    // the hash of the key of the visitor, when it came through this pod
	moved   bool      // another pod has the demo
	before  string    // the pod that had it, for as long as the device may still be there
	gaps    []gap     // that build-gateway has not taken down yet, and the open one
}

// gap is a time in which nobody could use the phone. Its owner does not pay for that.
type gap struct {
	control.Gap
	told bool // build-gateway has it as it is
}

// mostGaps wait for build-gateway. Behind them the last one goes on.
const mostGaps = 100

// saysKept is in the answer to a device whose demo is in this pod: it will hear `kept`, and until then
// its first key may still be good. Not when the demo is in another pod: that may be one of before.
const saysKept = "Iogrid-Demo-Kept"

func (s *session) takesBack() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.returns
}

// comesBack is for whoever looks whether the device is there.
func (s *session) comesBack() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.mayReturn()
}

// learns takes down which key has opened this demo, for a time in which nobody can be asked.
func (s *session) learns(as, hash string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if as == control.AsViewer {
		s.page = hash
	}
}

// knows says whether this key opens the demo while build-gateway does not answer. The first key of a
// device never does.
func (s *session) knows(as, hash string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.closed && (as == control.AsViewer && s.page == hash || as == control.AsDevice && s.returns && s.key == hash)
}

// These need the lock of the session, up to told.

func (s *session) mayReturn() bool { return s.key != "" && s.returns }

// keeps: build-gateway has the hash. The device may use its second key from here on, and what is in
// its app may read the first one.
func (s *session) keeps(a *control.Answer) {
	s.returns = a.Returns
	if a.Had && !s.kept {
		s.kept = true
		if d := s.device; d != nil {
			go s.toDevice(context.Background(), d, wire.Simple(wire.Kept).Out)
		}
	}
}

// enters decides about the first hello of a connection. 0: this is the device from now on.
func (s *session) enters(ctx context.Context, d *device, m *wire.Short) websocket.StatusCode {
	switch {
	case s.closed:
		return websocket.StatusServiceRestart
	case d.again && m.Line > s.line:
	case d.again, s.had && s.key == "":
		return wire.CloseReplaced
	case s.had:
		// The first key a second time. Its owner has not heard yet that the second one counts, and will
		// at his next try. Whoever else has seen it gets no further than this.
		return websocket.StatusServiceRestart
	}
	if old := s.device; old != nil { // dead, and nobody has noticed that yet
		go func() { _ = old.conn.Close(wire.CloseReplaced, "") }()
		s.breaks(old.conn.lastPong())
	}
	if d.again && s.line == 0 {
		defer s.rates(usualKbps) // another pod may have told it to take less, and this one would never tell it more
	}
	s.device, s.had, s.line, s.came, s.missing, s.before = d, true, m.Line, time.Now(), time.Time{}, ""
	d.asked = m.Again != ""
	s.counts(s.came)
	if s.key == "" {
		s.key = m.Again
	}
	v := s.viewer
	if v != nil {
		v.misses = ""
	}
	var first [][]byte // nothing of a visitor comes before these
	if d.again {
		s.log.Info("the device of a demo is back", slog.Int("line", m.Line))
		s.hub.count.lines.WithLabelValues("back").Inc()
		if v != nil && v == s.heard && v.try.direct {
			d.hears, d.fingers = v, map[int]*wire.Short{} // he has seen the phone all the time
		} else {
			// Whoever it has heard before is not there any more, or begins anew.
			d.part = true
			first = append(first, wire.Simple(wire.Gone).Out)
		}
	} else {
		s.log.Info("the device of a demo is there")
	}
	if s.zone != nil { // the visitor has mostly said it before there was a device
		first = append(first, s.zone)
	}
	if len(first) > 0 {
		d.mu.Lock()
		go func() {
			defer d.mu.Unlock()
			for _, m := range first {
				s.toDevice(ctx, d, m)
			}
		}()
	}
	return 0
}

// breaks: the line to the device broke, and at is when the device was surely there. It reports whether that is
// expected back: whenever it comes. It tries as long as its machine runs, and when that is over, or its Mac is
// not heard of any more, build-gateway says so. So no time here ends a phone that somebody pays for.
func (s *session) breaks(at time.Time) bool {
	if !s.mayReturn() {
		return false
	}
	if at.Before(s.came) {
		at = s.came
	}
	if !s.missing.IsZero() { // it has said nothing for a while already
		at = s.missing
	}
	s.device, s.missing, s.heard = nil, at, nil
	if v := s.viewer; v != nil && v.try.direct {
		s.heard = v
	}
	s.counts(at)
	s.log.Warn("the line to the device of a demo broke")
	s.hub.count.lines.WithLabelValues("lost").Inc()
	s.sayWays()
	s.sayMissing()
	return true
}

// stands looks whether the line of the device is dead without a word of that, as it is when a router starts anew. It asks the device
// each two seconds (asks), and one that lives answers, or sends pictures. Its connection is not ended for that: it may go on in a moment.
func (s *session) stands(now time.Time) {
	d := s.device
	if d == nil || !d.asked {
		return
	}
	heard := d.conn.lastHeard()
	quiet := now.Sub(heard) >= s.hub.seconds(quietFor)
	if quiet == !s.missing.IsZero() {
		return
	}
	if quiet {
		s.missing = heard
		s.log.Warn("the device of a demo says nothing")
	} else {
		s.missing = time.Time{}
		if v := s.viewer; v != nil && v.misses != "" && s.stateMsg != nil {
			v.misses = ""
			s.toViewer(s.stateMsg, false)
		}
	}
	s.counts(heard)
}

// asks is for the time of one connection. The numbers say how old the rest is that comes to the device (toDevice).
func (s *session) asks(ctx context.Context, d *device) {
	tick := time.NewTicker(s.hub.seconds(askEvery))
	defer tick.Stop()
	for {
		s.toDevice(ctx, d, wire.Simple(wire.Clock).Out)
		select {
		case <-tick.C:
		case <-ctx.Done():
			return
		}
	}
}

// sayMissing tells the visitor that nothing he does gets to the phone, and once more when that takes long. With
// the direct way it does.
func (s *session) sayMissing() {
	v := s.viewer
	if v == nil || v.try.direct || s.missing.IsZero() {
		return
	}
	word := wire.Reconnecting
	if time.Since(s.missing) >= s.hub.seconds(awayAfter) {
		word = wire.Away
	}
	if v.misses != word {
		v.misses = word
		s.toViewer([]byte(word), false)
	}
}

// counts takes down from when until when nobody can use the phone: its machine is away, and no direct way to it
// goes on. at is when that has changed.
func (s *session) counts(at time.Time) {
	at = at.UTC().Truncate(time.Microsecond) // as the database has it: the beginning is its key there
	away := !s.missing.IsZero() && (s.viewer == nil || !s.viewer.try.direct)
	last := len(s.gaps) - 1
	open := last >= 0 && s.gaps[last].Until == nil
	switch {
	case away == open:
		return
	case !away:
		s.gaps[last].Until, s.gaps[last].told = &at, false
	case len(s.gaps) < mostGaps:
		s.gaps = append(s.gaps, gap{Gap: control.Gap{From: at}})
	default:
		s.gaps[last].Until, s.gaps[last].told = nil, false
	}
	s.wake()
}

// untold are the gaps for the next call to build-gateway.
func (s *session) untold() (say []control.Gap) {
	if !s.returns {
		return nil
	}
	for _, g := range s.gaps {
		if !g.told {
			say = append(say, g.Gap)
		}
	}
	return say
}

// told: build-gateway has these. Without its answer they go out again, which changes nothing there.
func (s *session) told(said []control.Gap) {
	for i := range s.gaps {
		if slices.Contains(said, s.gaps[i].Gap) {
			s.gaps[i].told = true
		}
	}
	s.gaps = slices.DeleteFunc(s.gaps, func(g gap) bool { return g.told && g.Until != nil })
}

func (s *session) hasMoved() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.moved
}

// fetch says so to the pod that had the demo, for as long as the device may be there and not here. It reports false when that
// pod did not hear it. Then loop says it again: without that word the device would stay where it is, for as long as it runs.
func (s *session) fetch() bool {
	s.mu.Lock()
	pod := s.before
	if s.device != nil || s.closed {
		pod = ""
	}
	s.mu.Unlock()
	if pod == "" {
		return true
	}
	if !s.hub.tellMoved(pod, s.id, s.epoch) {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.before = ""
	return true
}

// tellMoved tells the pod that had a demo that this one has it. Mostly it knows that: it has given
// it away, or is gone. But when build-gateway did not answer that one alone, it would go on with
// the demo, and the device would stay with it. It reports whether that pod has heard it.
func (h *Hub) tellMoved(pod, id string, epoch int64) bool {
	ctx, cancel := context.WithTimeout(context.Background(), h.seconds(firstWithin))
	defer cancel()
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+pod+"/internal/v1/demos/"+id+"/moved?epoch="+strconv.FormatInt(epoch, 10), nil)
	if err != nil {
		return false
	}
	r.Header.Set("Authorization", "Bearer "+h.Token)
	res, err := toPods.Do(r)
	if err != nil {
		return false
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4<<10))
	_ = res.Body.Close()
	return res.StatusCode == http.StatusNoContent
}

// moved is that call. The number of the lease keeps a late one from ending a newer session.
func (h *Hub) moved(w http.ResponseWriter, r *http.Request) {
	if !svcauth.Allowed(r, h.Token) {
		refuse(w, http.StatusUnauthorized, "unauthorized", "missing or wrong token")
		return
	}
	epoch, err := strconv.ParseInt(r.URL.Query().Get("epoch"), 10, 64)
	if err != nil {
		refuse(w, http.StatusBadRequest, "bad_request", "epoch is no number")
		return
	}
	if s := h.here(chi.URLParam(r, "id")); s != nil && s.epoch < epoch {
		s.mu.Lock()
		s.moved = true
		s.wake()
		s.mu.Unlock()
	}
	w.WriteHeader(http.StatusNoContent)
}
