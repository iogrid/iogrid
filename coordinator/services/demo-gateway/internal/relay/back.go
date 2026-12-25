package relay

import (
	"context"
	"io"
	"log/slog"
	"net/http"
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
	had     bool          // the device was there, in this pod or another one
	key     string        // the hash of its second key; "" for a program that has none
	kept    bool          // build-gateway has that hash: from here on the first key is worth nothing
	line    int           // the number of its last connection
	missing time.Time     // since when it is away; zero: it is there, or never was
	returns time.Duration // for so long it may be. 0: it may not
	heard   *viewer       // of whom the last connection knew, if the direct way to him goes on
	page    string        // the hash of the key of the visitor, when it came through this pod
	moved   bool          // another pod has the demo
}

// saysKept is in the answer to a device whose demo is in this pod: it will hear `kept`, and until then
// its first key may still be good. Not when the demo is in another pod: that may be one of before.
const saysKept = "Iogrid-Demo-Kept"

func (s *session) takesBack() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.returns > 0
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
	return !s.closed && (as == control.AsViewer && s.page == hash || as == control.AsDevice && s.returns > 0 && s.key == hash)
}

// These need the lock of the session, up to sayMissing.

func (s *session) mayReturn() bool { return s.key != "" && s.returns > 0 }

// keeps: build-gateway has the hash. The device may use its second key from here on, and what is in
// its app may read the first one.
func (s *session) keeps(a *control.Answer) {
	s.returns = s.hub.seconds(a.ReturnSeconds)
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
	case s.closed || s.leave:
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
		s.breaks()
	}
	s.device, s.had, s.line, s.missing = d, true, m.Line, time.Time{}
	if s.key == "" {
		s.key = m.Again
	}
	v := s.viewer
	if v != nil {
		v.misses = false
	}
	if !d.again {
		s.log.Info("the device of a demo is there")
		return 0
	}
	s.log.Info("the device of a demo is back", slog.Int("line", m.Line))
	s.hub.count.lines.WithLabelValues("back").Inc()
	if v != nil && v == s.heard && v.try.direct {
		d.hears, d.fingers = v, map[int]*wire.Short{} // he has seen the phone all the time, and his fingers are where they are
	} else {
		// Whoever it has heard before is not there any more, or begins anew. Nothing of him comes before that.
		d.part = true
		d.mu.Lock()
		go func() {
			defer d.mu.Unlock()
			s.toDevice(ctx, d, wire.Simple(wire.Gone).Out)
		}()
	}
	return 0
}

// breaks: the line to the device broke. It reports whether the device is expected back.
func (s *session) breaks() bool {
	if !s.mayReturn() {
		return false
	}
	s.device, s.missing, s.heard = nil, time.Now(), nil
	if v := s.viewer; v != nil && v.try.direct {
		s.heard = v
	}
	s.log.Warn("the line to the device of a demo broke")
	s.hub.count.lines.WithLabelValues("lost").Inc()
	s.sayWays()
	s.sayMissing()
	return true
}

// sayMissing tells the visitor that nothing he does gets to the phone. With the direct way it does.
func (s *session) sayMissing() {
	if v := s.viewer; v != nil && s.device == nil && s.had && !v.try.direct && !v.misses {
		v.misses = true
		s.toViewer(wire.Reconnecting, false)
	}
}

func (s *session) hasMoved() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.moved
}

// tellMoved tells the pod that had a demo that this one has it. Mostly it knows that: it has given
// it away, or is gone. But when build-gateway did not answer that one alone, it would go on with
// the demo, and the device would stay with it.
func (h *Hub) tellMoved(pod, id string, epoch int64) {
	ctx, cancel := context.WithTimeout(context.Background(), h.seconds(firstWithin))
	defer cancel()
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+pod+"/internal/v1/demos/"+id+"/moved?epoch="+strconv.FormatInt(epoch, 10), nil)
	if err != nil {
		return
	}
	r.Header.Set("Authorization", "Bearer "+h.Token)
	res, err := toPods.Do(r)
	if err != nil {
		h.log.Info("the pod that had a demo does not answer", slog.String("demo_id", id))
		return
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4<<10))
	_ = res.Body.Close()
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
