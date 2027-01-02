package computer

import (
	"context"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"golang.zx2c4.com/wireguard/device"
)

// way is one tunnel: a card of its own, WireGuard, and the computer at the other end. Another place, or another computer
// of the same one, is another way: it is built and tried beside the old one, and then takes over.
type way struct {
	session
	asked    string // the place that somebody chose
	turn     int    // counts the tunnels one after another
	name     string // of its card
	wg       *device.Device
	out      *outside
	isDouble bool // both ends have mixed in the second key
	settings string
	dress    *disguise
	ends     time.Time
	pulse    pulse
}

const (
	lasts = 23 * time.Hour // our server keeps it for 24
	tries = 20 * time.Second
)

// open builds the way. Nothing of this computer goes into it yet.
func open(s system, c card, got session, turn int, mine []byte, second []byte) (*way, error) {
	t, err := s.tunnel(got.own, turn)
	if err != nil {
		return nil, err
	}
	w := &way{session: got, turn: turn, out: &outside{}, isDouble: second != nil, dress: disguiseFor(got.peer), ends: wall().Add(lasts)}
	w.out.on(s.tie(c))
	w.wg = device.NewDevice(t, w.out, device.NewLogger(device.LogLevelSilent, ""))
	if w.name, err = t.Name(); err == nil {
		err = w.wg.IpcSet("private_key=" + hex.EncodeToString(mine) + "\n")
	}
	if err != nil {
		w.wg.Close()
		return nil, err
	}
	// Both kinds of addresses. The way has IPv4 alone; what is sent over IPv6 ends in the tunnel and does not pass beside it.
	w.settings = fmt.Sprintf("replace_peers=true\npublic_key=%x\nendpoint=%s\npersistent_keepalive_interval=25\nallowed_ip=0.0.0.0/0\nallowed_ip=::/0\n",
		got.peer, got.at)
	if second != nil {
		w.settings = strings.Replace(w.settings, "endpoint=", fmt.Sprintf("preshared_key=%x\nendpoint=", second), 1)
	}
	return w, nil
}

// shake waits until the other side has proved who it is: only then the VPN is on. A computer hears of a new one a moment
// later than this one does, and WireGuard repeats its first word only after five seconds. So this one begins anew sooner,
// and each time leaves the answer more time than before: it throws away what is still on its way.
// Every second time in disguise, because the network may stop a VPN. A computer with an old version does not answer that.
func (w *way) shake(ctx context.Context, disguised bool) error {
	until := time.Now().Add(tries)
	if err := w.wg.Up(); err != nil {
		return err
	}
	for pause := 1500 * time.Millisecond; time.Now().Before(until); pause = min(pause*8/5, 6*time.Second) {
		w.out.wear(w.dress, disguised)
		if err := w.wg.IpcSet(w.settings); err != nil {
			return err
		}
		for begun := time.Now(); time.Since(begun) < pause; {
			if w.counters().shaken {
				return nil
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(100 * time.Millisecond):
			}
		}
		disguised = !disguised
	}
	return NoAnswer
}

// answers: the other end is there from here too. In eight seconds shake tries it three times, with the disguise and without.
func (w *way) answers(ctx context.Context, disguised bool) bool {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	return w.shake(ctx, disguised) == nil
}

func (w *way) routes(c card) routes { return routes{tunnel: w.name, own: w.own, card: c, turn: w.turn} }

// isGone: its card is not there any more, and what went into it goes out as without a VPN.
func (w *way) isGone() bool {
	select {
	case <-w.wg.Wait():
		return true
	default:
		return false
	}
}

func (w *way) counters() counters {
	text, err := w.wg.IpcGet()
	if err != nil {
		return counters{}
	}
	c := read(text)
	c.sent = w.out.sent.Load()
	return c
}

// move goes out at another card: new sockets, and a word to the other end so that it knows the new address.
func (w *way) move(to control) error {
	w.out.on(to)
	if err := w.wg.BindUpdate(); err != nil {
		return err
	}
	w.wg.SendKeepalivesToPeersWithCurrentKeypair()
	return nil
}

// wall is the time of the clock on the wall. The one that Go measures with stands still while a computer sleeps.
func wall() time.Time { return time.Now().Round(0) }
