package direct

import (
	"testing"
	"time"

	"github.com/quic-go/quic-go"
)

func TestWhichWayIsSlower(t *testing.T) {
	const ms = time.Millisecond
	for _, one := range []struct {
		direct, relay time.Duration
		want          bool
	}{
		{20 * ms, 60 * ms, false},
		{60 * ms, 60 * ms, false},
		{84 * ms, 60 * ms, false}, // a little does not count
		{86 * ms, 60 * ms, true},
		{11 * ms, 1 * ms, false}, // nor what nobody feels
		{200 * ms, 0, false},     // we do not know yet
	} {
		if got := isSlower(one.direct, one.relay); got != one.want {
			t.Errorf("%s, and %s over our service: %v", one.direct, one.relay, got)
		}
	}
}

// inOne is what a way did in one second.
type inOne struct{ sent, lost, got uint64 }

func measured(all ...inOne) *meter {
	m, now, s := &meter{}, time.Now(), quic.ConnectionStats{PacketsSent: 1e6, PacketsLost: 1e5, BytesSent: 1e9, BytesLost: 1e8}
	m.look(now, s)
	for _, one := range all {
		s.PacketsSent += one.sent
		s.PacketsLost += one.lost
		s.BytesSent += 1000 * one.sent
		s.BytesLost += 1000 * one.lost
		s.BytesReceived += 1000 * one.got
		now = now.Add(500 * time.Millisecond)
		m.look(now, s) // not yet
		now = now.Add(500 * time.Millisecond)
		m.look(now, s)
	}
	return m
}

func TestWhatAMeterSees(t *testing.T) {
	for name, one := range map[string]struct {
		seconds []inOne
		loses   bool
		best    float64
	}{
		"no loss":                    {[]inOne{{sent: 1000}, {sent: 1000}, {sent: 1000}}, false, 1e6},
		"1 in 100":                   {[]inOne{{sent: 1000, lost: 10}, {sent: 1000, lost: 10}}, true, 0.99e6},
		"1 in 200":                   {[]inOne{{sent: 1000, lost: 5}, {sent: 1000, lost: 5}}, false, 0.995e6},
		"once is chance":             {[]inOne{{sent: 1000, lost: 90}, {sent: 1000}, {sent: 1000, lost: 90}}, false, 0.91e6},
		"too few to say":             {[]inOne{{sent: 50, lost: 20}, {sent: 50, lost: 20}, {sent: 50, lost: 20}}, false, 3e4},
		"few, for longer":            {[]inOne{{sent: 100, lost: 2}, {sent: 100, lost: 2}, {sent: 100, lost: 2}, {sent: 100, lost: 2}}, true, 9.8e4},
		"what comes counts as well":  {[]inOne{{sent: 10, got: 5000}}, false, 5.01e6},
		"it was quick some time ago": {[]inOne{{got: 1000}, {}, {}}, false, 0.81e6},
	} {
		m := measured(one.seconds...)
		if m.loses() != one.loses || m.best < 0.999*one.best || m.best > 1.001*one.best {
			t.Errorf("%s: loses %v, best %.0f", name, m.loses(), m.best)
		}
	}
	if isWorth(1.2e6, 1e6) || !isWorth(1.3e6, 1e6) {
		t.Error("the direct way is left for a little, or not for much")
	}
}
