package direct

import (
	"context"
	"math"
	"time"

	"github.com/quic-go/quic-go"
)

// A direct way is not always the better one: two providers may be connected badly, or a radio link loses packets. So
// the tool compares it with the way over our service, by the time there and back and by what arrives
// (docs/contracts/direct-v1.md, section 6).

// The kinds of the way over our service when a direct one is there and not taken, or not looked for.
const (
	Slower = "slower" // it takes longer
	Loses  = "loses"  // it loses packets, and less arrives than over our service
	Hidden = "hidden" // one of the two ends keeps its address to itself. Our service is not told this kind
)

const (
	// compareEvery is how often the way over our service is timed while a direct one is used, and compareSoon how
	// soon again when it was the quicker one: once may be by chance.
	compareEvery = 30 * time.Second
	compareSoon  = 5 * time.Second
	// settleFor is how long a new way is not judged: what was on its way over the old one counts as lost.
	settleFor = 2 * time.Second
	// tryFor is how long the way over our service is tried when the direct one loses packets.
	tryFor = 4 * time.Second
	// lossOf is one packet of so many that a sender loses before it says so, and lossIn in how many it is counted,
	// two times one after the other. The usual control of the tool is several times slower with 1 in 100 lost. That
	// of the home holds until about 1 in 20 (daemon/crates/direct/src/loss.rs).
	lossOf = 100
	lossIn = 200
)

// lossy is what the home sends in a datagram when it loses packets.
const lossy = 1

// isSlower says whether a direct way that takes this long is worse than the way over our service. A little does not
// count, for the direct one is the one to take.
func isSlower(direct, relay time.Duration) bool {
	return relay > 0 && direct > stillGood(relay)
}

func stillGood(relay time.Duration) time.Duration { return relay + relay/4 + 10*time.Millisecond }

// timed checks a way and says how long it takes there and back: the shortest of up to three times, for one packet may
// be lost or wait. It stops when it is short enough.
func timed(ctx context.Context, path *quic.Path, enough time.Duration) (time.Duration, error) {
	best := time.Duration(math.MaxInt64)
	for range 3 {
		began := time.Now()
		if err := path.Probe(ctx); err != nil {
			return 0, err
		}
		if best = min(best, time.Since(began)); best <= enough {
			break
		}
	}
	return best, nil
}

// meter sees how much arrives in a second on the way that is used, in both directions, and how much of what this end
// sends is lost.
type meter struct {
	at         time.Time
	last       quic.ConnectionStats
	best       float64
	sent, lost int64
	bad        int
}

func (m *meter) look(now time.Time, s quic.ConnectionStats) {
	if m.at.IsZero() {
		m.at, m.last = now, s
		return
	}
	took := now.Sub(m.at)
	if took < time.Second {
		return
	}
	since := func(now, before uint64) int64 { return int64(now - before) } //nolint:gosec // a lost packet may come later: below 0
	came := since(s.BytesReceived, m.last.BytesReceived) + since(s.BytesSent, m.last.BytesSent) - since(s.BytesLost, m.last.BytesLost)
	// The best second of late, for nobody has something to send all the time.
	m.best = max(float64(came)/took.Seconds(), m.best*0.9)
	m.sent += since(s.PacketsSent, m.last.PacketsSent)
	m.lost += since(s.PacketsLost, m.last.PacketsLost)
	if m.sent >= lossIn {
		if m.bad++; m.lost*lossOf < m.sent {
			m.bad = 0
		}
		m.sent, m.lost = 0, 0
	}
	m.at, m.last = now, s
}

func (m *meter) loses() bool { return m.bad >= 2 }

// isWorth says whether so much more arrives over our service that the direct way is left for it.
func isWorth(relay, direct float64) bool { return relay > 1.25*direct }

// trial is the time in which the way over our service is tried because the direct one loses packets.
type trial struct {
	until  time.Time
	direct float64 // what arrived on the direct way
}

// timeBoth times the way over our service, and the direct one while that is used. Its number has to be of now: when
// none has come after the time that would still be good, that is the answer.
func timeBoth(ctx context.Context, conn *quic.Conn, relay *quic.Path) (p probe) {
	before, began := conn.ConnectionStats().LatestRTT, time.Now()
	_ = conn.SendDatagram([]byte{0}) // the other end has to say that it came
	if p.took, p.err = timed(ctx, relay, 0); p.err != nil {
		return p
	}
	select {
	case <-time.After(time.Until(began.Add(stillGood(p.took) + 10*time.Millisecond))):
	case <-ctx.Done():
	}
	if p.direct = conn.ConnectionStats().LatestRTT; p.direct == before {
		p.direct = time.Since(began)
	}
	return p
}

// compare is called when both ways have been timed.
func (w *ways) compare(ctx context.Context, p probe) {
	if !isSlower(p.direct, p.took) {
		w.slower = 0
		return
	}
	if w.slower++; w.slower < 2 {
		w.timer.Reset(compareSoon)
		return
	}
	w.leave(ctx, Slower)
}

// leave goes back to our service although the direct way is open. It is tried again later: the internet changes.
func (w *ways) leave(ctx context.Context, why string) {
	if w.round != nil {
		w.round.close()
		w.round = nil
	}
	w.trial = nil
	w.overUs(ctx)
	w.tell(ByRelay, why)
	w.next.Reset(again[len(again)-1])
}

// judge looks at what arrives, once in a second.
func (w *ways) judge(ctx context.Context) {
	now := time.Now()
	if now.Sub(w.since) < settleFor {
		w.homeLoses = false
		return
	}
	if !w.isDirect() && w.trial == nil {
		return
	}
	w.meter.look(now, w.conn.ConnectionStats())
	switch {
	case w.trial != nil && now.Before(w.trial.until):
	case w.trial != nil:
		w.judged = now
		if isWorth(w.meter.best, w.trial.direct) {
			w.leave(ctx, Loses)
			return
		}
		w.trial = nil
		if w.direct.Switch() != nil {
			w.soon()
			return
		}
		w.nowDirect()
	case (w.meter.loses() || w.homeLoses) && now.Sub(w.judged) > again[len(again)-1] && w.relay.Switch() == nil:
		w.trial = &trial{now.Add(settleFor + tryFor), w.meter.best}
		w.due = false
		w.moved()
		w.tell(ByRelay, "")
	}
}

// moved begins to measure anew.
func (w *ways) moved() {
	w.since, w.meter, w.homeLoses, w.slower = time.Now(), meter{}, false, 0
}

func (w *ways) nowDirect() {
	w.next.Stop()
	w.due = false
	w.moved()
	w.timer.Reset(compareEvery)
	w.tell(ByDirect, w.kind)
}
