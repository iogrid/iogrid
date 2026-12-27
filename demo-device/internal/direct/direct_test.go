package direct

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"

	"github.com/iogrid/iogrid/demo-device/internal/visitor"
	"github.com/iogrid/iogrid/demo-device/internal/wire"
)

func TestMain(m *testing.M) {
	wire.InnerToo = true // both ends are on this machine
	os.Exit(m.Run())
}

// madeUp is a phone that writes down what it is told.
type madeUp struct {
	mu    sync.Mutex
	did   []string
	said  []string
	ways  []Way
	keys  int
	rates []int
	log   []string
	out   func([]byte) // gets what it says
}

func (p *madeUp) note(do func()) {
	p.mu.Lock()
	defer p.mu.Unlock()
	do()
}

func (p *madeUp) Do(m wire.Message) {
	p.note(func() { p.did = append(p.did, m.T+m.Phase+m.Key+m.Text) })
}
func (p *madeUp) Way(w Way)     { p.note(func() { p.ways = append(p.ways, w) }) }
func (p *madeUp) KeyFrame()     { p.note(func() { p.keys++ }) }
func (p *madeUp) Rate(kbps int) { p.note(func() { p.rates = append(p.rates, kbps) }) }
func (p *madeUp) Say(b []byte) {
	var out func([]byte)
	p.note(func() { p.said, out = append(p.said, string(b)), p.out })
	if out != nil {
		out(b)
	}
}
func (p *madeUp) logf(format string, args ...any) {
	p.note(func() { p.log = append(p.log, fmt.Sprintf(format, args...)) })
}

// has waits until yes says so.
func (p *madeUp) has(t *testing.T, what string, yes func() bool) {
	t.Helper()
	for until := time.Now().Add(20 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		ok := false
		p.note(func() { ok = yes() })
		if ok {
			return
		}
		if time.Now().After(until) {
			p.note(func() { t.Fatalf("not seen: %s; did %q, said %q, ways %v, log %q", what, p.did, p.said, p.ways, p.log) })
		}
	}
}

// demo is a phone and a visitor, with nothing between them that would be a relay: what one says the other gets.
type demo struct {
	*testing.T
	phone *madeUp
	ways  *Ways
	him   *visitor.Visitor

	stun    []string
	between func([]byte) []byte // what becomes of his messages on the way
	deaf    atomic.Bool         // he hears nothing
}

func (d *demo) relay(raw string) {
	d.Helper()
	m, err := wire.Read([]byte(raw))
	if err != nil {
		d.Errorf("the machine cannot read %s: %v", raw, err)
		return
	}
	if !d.ways.Relayed(m) {
		d.Errorf("not taken: %s", raw)
	}
}

func begun(t *testing.T, stun ...string) *demo {
	t.Helper()
	d := &demo{T: t, phone: &madeUp{}, stun: stun}
	d.ways = New(d.phone, d.phone.logf)
	t.Cleanup(d.ways.Close)
	d.meet(1)
	return d
}

func (d *demo) meet(try int) {
	d.Helper()
	toHim, toIt := make(chan []byte, 100), make(chan []byte, 100)
	over := make(chan struct{})
	var both sync.WaitGroup
	him, err := visitor.Meet(try, d.stun, func(b []byte) { toIt <- b })
	if err != nil {
		d.Fatal(err)
	}
	d.him = him
	d.phone.note(func() { d.phone.out = func(b []byte) { toHim <- b } })
	carry := func(from chan []byte, to func([]byte)) {
		both.Go(func() {
			for {
				select {
				case b := <-from:
					to(b)
				case <-over:
					return
				}
			}
		})
	}
	carry(toIt, func(b []byte) {
		if d.between != nil {
			b = d.between(b)
		}
		d.relay(string(b))
	})
	carry(toHim, func(b []byte) {
		if d.deaf.Load() {
			return
		}
		if err := him.Take(b); err != nil {
			d.Errorf("he cannot take %s: %v", b, err)
		}
	})
	d.Cleanup(func() { him.Close(); close(over); both.Wait() })
}

func (d *demo) opens() {
	d.Helper()
	select {
	case <-d.him.Open:
	case <-time.After(20 * time.Second):
		d.phone.note(func() { d.Fatalf("no direct way: said %q, log %q", d.phone.said, d.phone.log) })
	}
	d.phone.has(d.T, "both ways", func() bool { return slices.Contains(d.phone.ways, Both) })
}

func (d *demo) direct() {
	d.Helper()
	d.opens()
	d.him.Sees()
	d.phone.has(d.T, "the direct way alone", func() bool { return d.phone.ways[len(d.phone.ways)-1] == Direct })
}

// films is a glass that moves, up to the end of the test. The visitor's browser speaks of each packet, whatever his page does.
func (d *demo) films() {
	over := make(chan struct{})
	var film sync.WaitGroup
	film.Go(func() {
		for i := 1; ; i++ {
			d.ways.Show(picture(i%30 == 1, 3000, i))
			select {
			case <-over:
				return
			case <-time.After(33 * time.Millisecond):
			}
		}
	})
	d.Cleanup(func() { close(over); film.Wait() })
}

// back waits until all goes through the relay again, and says how long that took.
func (d *demo) back() time.Duration {
	d.Helper()
	at := time.Now()
	d.phone.has(d.T, "the relay again", func() bool { return len(d.phone.ways) > 1 && d.phone.ways[len(d.phone.ways)-1] == Relay })
	return time.Since(at)
}

// why is the reason in the log.
func (d *demo) why(want string) {
	d.Helper()
	d.phone.has(d.T, want, func() bool {
		return slices.ContainsFunc(d.phone.log, func(l string) bool { return strings.Contains(l, want) })
	})
}

// picture is one that a decoder would throw away. For the way it is like a real one.
func picture(key bool, size, number int) Picture {
	data := []byte{0, 0, 0, 1}
	if key {
		data = append(data, 0x67, 0x42, 0xe0, 0x1f, 1, 2, 3, 0, 0, 0, 1, 0x68, 1, 2, 3, 0, 0, 0, 1, 0x65)
	} else {
		data = append(data, 0x41)
	}
	body := make([]byte, size)
	for i := range body {
		body[i] = byte(i%200) + 5 // no start code in it
	}
	body[4], body[5] = byte(number%200)+5, byte(number/200)+5
	return Picture{Key: key, At: time.Now(), Data: append(data, body...)}
}

func TestDirect_PicturesAndTouches(t *testing.T) {
	d := begun(t)
	d.opens()

	// A picture before the first key frame is of no use to anybody.
	d.ways.Show(picture(false, 500, 0))
	const film = 60
	var sent []Picture
	for i := range film {
		p := picture(i%20 == 0, map[bool]int{true: 40000, false: 3000}[i%20 == 0], i+1)
		sent = append(sent, p)
		d.ways.Show(p)
		time.Sleep(10 * time.Millisecond)
	}
	for i, want := range sent {
		select {
		case got := <-d.him.Pictures:
			if string(got.Data) != string(want.Data) || got.Key != want.Key {
				t.Fatalf("picture %d: %d bytes, key %t; want %d bytes, key %t", i, len(got.Data), got.Key, len(want.Data), want.Key)
			}
			if at := uint32(want.At.UnixMicro() * 90 / 1000); got.Stamp-at > 90 {
				t.Errorf("picture %d has the time %d, want %d", i, got.Stamp, at)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("picture %d did not arrive", i)
		}
	}
	d.him.Sees()
	d.phone.has(t, "direct", func() bool { return d.phone.ways[len(d.phone.ways)-1] == Direct })

	// Each touch comes over both ways, and counts once, in its order.
	all := []string{
		`{"t":"touch","phase":"down","x":0.5,"y":0.5,"id":0,"n":1}`,
		`{"t":"touch","phase":"move","x":0.6,"y":0.5,"id":0,"n":2}`,
		`{"t":"touch","phase":"up","x":0.6,"y":0.5,"id":0,"n":3}`,
		`{"t":"text","text":"hello","n":4}`,
		`{"t":"key","key":"enter","n":5}`,
	}
	want := []string{"touchdown", "touchmove", "touchup", "texthello", "keyenter"}
	for n, m := range all { // one after the other: the channel does not keep an order
		if err := d.him.Hand(m); err != nil {
			t.Fatal(err)
		}
		d.phone.has(t, m, func() bool { return slices.Equal(d.phone.did, want[:n+1]) })
	}
	for _, m := range all {
		d.relay(m)
	}
	d.relay(`{"t":"key","key":"tab","n":6}`) // the channel has lost this one
	want = append(want, "keytab")
	d.phone.has(t, "all of the relay", func() bool { return slices.Equal(d.phone.did, want) })

	d.relay(`{"t":"gone"}`)
	d.back()
	d.ways.Close()
	d.phone.note(func() {
		if want := []Way{Both, Direct, Relay}; !slices.Equal(d.phone.ways, want) {
			t.Errorf("ways %v, want %v", d.phone.ways, want)
		}
		if len(d.phone.rates) == 0 || d.phone.rates[0] != usualKbps {
			t.Errorf("rates %v", d.phone.rates)
		}
		if last := d.phone.said[len(d.phone.said)-1]; !strings.Contains(last, fmt.Sprintf(`"pictures":%d`, film)) {
			t.Errorf("the relay hears %s", last)
		}
	})
	d.quiet()
}

// quiet: no log names an address, or what he has done.
func (d *demo) quiet() {
	d.Helper()
	d.phone.note(func() {
		for _, l := range d.phone.log {
			if strings.ContainsAny(l, "[]") || strings.Count(l, ".") > 1 || strings.Contains(l, "127") || strings.Contains(l, "hello") {
				d.Errorf("the log says %q", l)
			}
		}
	})
}

// Whoever ends it, all goes through the relay again within 2 s, and the visitor hears it.
func TestDirect_Ends(t *testing.T) {
	for name, c := range map[string]struct {
		do   func(*demo)
		why  string
		says bool // the machine has to tell him
	}{
		"the visitor wants the relay":    {func(d *demo) { d.him.GivesUp() }, "wants the relay", false},
		"the relay's socket is cut":      {func(d *demo) { d.relay(`{"t":"gone"}`) }, "not there any more", false},
		"his line is cut":                {func(d *demo) { d.him.Quiet() }, "nothing comes from the visitor", true},
		"his browser closes":             {func(d *demo) { d.him.Close() }, "", true},
		"a broken message":               {func(d *demo) { _ = d.him.Hand(`{"t":"touch"}`) }, "a broken message", true},
		"a message that is much too big": {func(d *demo) { _ = d.him.Hand(strings.Repeat("x", 60000)) }, "", true},
		"a message of the relay":         {func(d *demo) { _ = d.him.Hand(`{"t":"alive","n":-1}`) }, "a broken message", true},
		"another channel": {func(d *demo) {
			if _, err := d.him.Peer().CreateDataChannel("more", &webrtc.DataChannelInit{}); err != nil {
				d.Error(err)
			}
		}, "a channel of his own", true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			d := begun(t)
			d.direct()
			_ = d.him.Hand(`{"t":"touch","phase":"down","x":0.5,"y":0.5,"id":0,"n":1}`)
			d.phone.has(t, "a finger", func() bool { return len(d.phone.did) == 1 })
			d.films()
			<-d.him.Pictures
			c.do(d)
			if took := d.back(); took > 2*time.Second {
				t.Errorf("it took %v", took)
			}
			if c.why != "" {
				d.why(c.why)
			}
			if c.says {
				select {
				case <-d.him.Over:
				case <-time.After(5 * time.Second):
					t.Error("he was not told")
				}
			}
			d.phone.has(t, "what has gone", func() bool {
				return slices.ContainsFunc(d.phone.said, func(s string) bool { return strings.Contains(s, `"t":"sent"`) })
			})
			d.ways.Close()
			d.phone.note(func() {
				if want := []string{"touchdown", "touchup"}; !slices.Equal(d.phone.did, want) {
					t.Errorf("the finger: %v, want %v", d.phone.did, want)
				}
			})
			d.quiet()
		})
	}
}

// After a try comes another one, and there is never more than one.
func TestDirect_Again(t *testing.T) {
	d := begun(t)
	d.direct()
	first := d.him
	d.meet(2)
	d.phone.has(t, "a second time", func() bool { return len(d.phone.ways) == 4 && d.phone.ways[3] == Both })
	d.why("another try")
	select {
	case <-first.Over:
		t.Error("the one who has begun another try does not have to be told")
	default:
	}
	d.phone.note(func() { d.phone.did = nil })
	<-d.him.Open
	_ = d.him.Hand(`{"t":"key","key":"tab","n":1}`) // counted from 1 again
	d.phone.has(t, "a key", func() bool { return slices.Equal(d.phone.did, []string{"keytab"}) })
	d.relay(`{"t":"way","try":1,"way":"relay"}`) // is about the first
	d.relay(`{"t":"direct","try":2,"stun":[]}`)  // was there already
	d.back()
	d.phone.has(t, "a no", func() bool { return strings.Contains(d.phone.said[len(d.phone.said)-1], `"try":2,"way":"relay"`) })
}

// Off is off, whoever asks.
func TestDirect_Off(t *testing.T) {
	for _, v := range []string{"off", "no", "ON", "0"} {
		t.Setenv("DEMO_DIRECT", v)
		p := &madeUp{}
		w := New(p, p.logf)
		m, _ := wire.Read([]byte(`{"t":"direct","try":1,"stun":[]}`))
		w.Relayed(m)
		w.Close()
		if Allowed() || !slices.Equal(p.said, []string{`{"t":"way","try":1,"way":"relay"}`}) || len(p.ways) > 0 {
			t.Errorf("%q: %t %v %v", v, Allowed(), p.said, p.ways)
		}
	}
	for _, v := range []string{"", "on"} {
		if t.Setenv("DEMO_DIRECT", v); !Allowed() {
			t.Errorf("%q is a no", v)
		}
	}
}

// Nobody comes, or he does not see anything, or the relay is silent.
func TestDirect_NoWay(t *testing.T) {
	defer func(a, b time.Duration) { tryFor, relaySilent = a, b }(tryFor, relaySilent)
	t.Run("nobody answers", func(t *testing.T) {
		tryFor = 500 * time.Millisecond
		p := &madeUp{}
		w := New(p, p.logf)
		m, _ := wire.Read([]byte(`{"t":"direct","try":1,"stun":[]}`))
		w.Relayed(m)
		p.has(t, "the end", func() bool { return len(p.said) > 1 && strings.Contains(p.said[len(p.said)-1], `"way":"relay"`) })
		w.Close()
		if !strings.Contains(p.said[0], `"t":"offer"`) || len(p.ways) > 0 {
			t.Errorf("said %q, ways %v", p.said, p.ways)
		}
		if n := len(p.said) - 2; n < 1 || n > wire.Candidates {
			t.Errorf("%d candidates", n)
		}
	})
	t.Run("he sees nothing", func(t *testing.T) {
		tryFor = 3 * time.Second
		d := begun(t)
		d.opens()
		d.why("the visitor sees nothing")
		d.back()
		d.ways.Close()
	})
	t.Run("the relay is silent", func(t *testing.T) {
		tryFor, relaySilent = 15*time.Second, 2*time.Second
		d := begun(t)
		d.direct()
		d.why("the relay is silent")
		d.back()
		d.ways.Close()
	})
}

// The connection to the relay is lost. A visitor who sees the picture directly goes on; when his way ends
// meanwhile, the relay hears that later. Everybody else begins anew.
func TestDirect_Lost(t *testing.T) {
	t.Run("he sees it", func(t *testing.T) {
		d := begun(t)
		d.direct()
		d.phone.note(func() { d.phone.did, d.phone.said = nil, nil })
		d.ways.Lost()
		_ = d.him.Hand(`{"t":"key","key":"tab","n":1}`)
		d.phone.has(t, "a key", func() bool { return slices.Equal(d.phone.did, []string{"keytab"}) })
		// Two get lost on the way, and one of them is a finger that comes down.
		_ = d.him.Hand(`{"t":"touch","phase":"move","x":0.5,"y":0.5,"id":0,"n":4}`)
		_ = d.him.Hand(`{"t":"key","key":"enter","n":5}`)
		d.phone.has(t, "what comes behind a gap", func() bool { return slices.Equal(d.phone.did, []string{"keytab", "keyenter"}) })
		d.ways.Back()
		d.relay(`{"t":"key","key":"tab","n":2}`) // too late
		_ = d.him.Hand(`{"t":"key","key":"tab","n":7}`)
		time.Sleep(3 * aliveEvery)
		d.phone.note(func() {
			if len(d.phone.did) != 2 {
				t.Errorf("with the relay a gap waits for that: %q", d.phone.did)
			}
		})
		d.phone.note(func() {
			if len(d.phone.said) != 0 {
				t.Errorf("said %q", d.phone.said)
			}
		})
		d.ways.Lost()
		_ = d.him.Hand(`{"t":"touch","phase":"down","x":0.5,"y":0.5,"id":0,"n":8}`)
		d.phone.has(t, "his finger", func() bool { return strings.Contains(strings.Join(d.phone.did, " "), "down") })
		d.him.Close()
		d.back()
		// Both ways to him are gone. A finger that stays down would hold on to what is under it until one of them is back.
		d.phone.has(t, "the finger goes up", func() bool { return strings.Contains(d.phone.did[len(d.phone.did)-1], "up") })
		d.phone.note(func() { d.phone.said = nil })
		d.ways.Back()
		d.ways.Back()
		d.phone.note(func() {
			if !slices.Equal(d.phone.said, []string{`{"t":"way","try":1,"way":"relay"}`}) {
				t.Errorf("said %q", d.phone.said)
			}
		})
		d.ways.Close()
	})
	t.Run("he does not see it yet", func(t *testing.T) {
		d := begun(t)
		d.opens()
		d.ways.Lost()
		d.why("the connection to the relay is gone")
		d.back()
		d.phone.note(func() { d.phone.said, d.phone.out = nil, func([]byte) {} })
		d.relay(`{"t":"direct","try":1,"stun":[]}`) // the page counts anew
		d.phone.has(t, "an offer", func() bool { return len(d.phone.said) > 0 && strings.Contains(d.phone.said[0], `"t":"offer"`) })
		d.ways.Close()
	})
}

// One is lost on the direct way, and the line of the relay stands still just then. What came after it does not wait for ever.
func TestDirect_WaitsTooLong(t *testing.T) {
	d := begun(t)
	d.direct()
	d.phone.note(func() { d.phone.did = nil })
	_ = d.him.Hand(`{"t":"key","key":"enter","n":2}`)
	time.Sleep(ofUse + 200*time.Millisecond)
	_ = d.him.Hand(`{"t":"key","key":"escape","n":3}`)
	time.Sleep(200 * time.Millisecond)
	d.relay(`{"t":"key","key":"tab","n":1}`)
	d.phone.has(t, "what is not too late", func() bool { return slices.Equal(d.phone.did, []string{"keytab", "keyescape"}) })
	d.ways.Close()
}

// Addresses inside of the house stay there. The machines of the tests have no others.
func TestDirect_InnerAddresses(t *testing.T) {
	defer func(d time.Duration) { wire.InnerToo, tryFor = true, d }(tryFor)
	wire.InnerToo, tryFor = false, 500*time.Millisecond
	p := &madeUp{}
	w := New(p, p.logf)
	m, _ := wire.Read([]byte(`{"t":"direct","try":1,"stun":[]}`))
	w.Relayed(m)
	p.has(t, "the end", func() bool { return len(p.said) > 1 && strings.Contains(p.said[len(p.said)-1], `"way":"relay"`) })
	w.Close()
	for _, s := range p.said {
		if strings.Contains(s, `"10.`) || strings.Contains(s, `"127.`) || strings.Contains(s, `"192.168.`) || strings.Contains(s, `"::1`) || strings.Contains(s, `"fe80`) {
			t.Errorf("said %s", s)
		}
	}
}

// He who floods the channel does not get more through than he may. The rest comes through the relay.
func TestDirect_Flood(t *testing.T) {
	d := begun(t)
	d.direct()
	from := time.Now()
	for n := 1; n <= 3000; n++ {
		if d.him.Hand(fmt.Sprintf(`{"t":"key","key":"tab","n":%d}`, n)) != nil {
			break
		}
	}
	time.Sleep(300 * time.Millisecond)
	most := int(time.Since(from).Seconds()+1)*wire.HandsASecond + wire.HandsASecond
	d.phone.note(func() {
		if n := len(d.phone.did); n == 0 || n > most {
			t.Errorf("%d of 3000 have come through, want 1 to %d", n, most)
		}
	})
	d.ways.Close()
}

// He asks for key frames all the time. One a second is enough, and none when nothing moves.
func TestDirect_KeyFrames(t *testing.T) {
	d := begun(t)
	d.direct()
	d.ways.Show(picture(true, 30000, 1))
	<-d.him.Pictures
	time.Sleep(300 * time.Millisecond) // the feedback
	d.phone.note(func() { d.phone.keys = 0 })
	d.ways.Show(picture(false, 300, 2)) // something moves
	<-d.him.Pictures
	for range 25 {
		d.him.Plead()
		time.Sleep(100 * time.Millisecond)
	}
	d.phone.note(func() {
		if d.phone.keys < 1 || d.phone.keys > 3 {
			t.Errorf("%d key frames in 2.5 s", d.phone.keys)
		}
	})
	d.ways.Show(picture(true, 30000, 3))
	<-d.him.Pictures
	time.Sleep(resting + 1200*time.Millisecond)
	d.phone.note(func() { d.phone.keys = 0 })
	d.him.Plead()
	time.Sleep(500 * time.Millisecond)
	d.phone.note(func() {
		if d.phone.keys > 0 {
			t.Error("another key frame, and he has what is on the glass")
		}
	})
}

type nothing struct{}

func (nothing) Do(wire.Message) {}
func (nothing) Say([]byte)      {}
func (nothing) Way(Way)         {}
func (nothing) KeyFrame()       {}
func (nothing) Rate(int)        {}

// Many at once: this is for the race detector, and for a lock that waits for itself.
func TestWays_AtOnce(t *testing.T) {
	w := New(nothing{}, func(string, ...any) {})
	var all sync.WaitGroup
	for i := range 4 {
		all.Go(func() {
			for n := range 20 {
				for _, raw := range []string{
					fmt.Sprintf(`{"t":"direct","try":%d,"stun":[]}`, 1+(i*20+n)%99),
					`{"t":"touch","phase":"down","x":0.5,"y":0.25,"id":0,"n":1}`,
					`{"t":"gone"}`,
				} {
					if m, err := wire.Read([]byte(raw)); err == nil {
						w.Relayed(m)
					}
					w.Show(picture(n%3 == 0, 200, n))
					w.Heard()
				}
			}
		})
	}
	all.Wait()
	w.Close()
	w.Close()
	w.Show(picture(true, 200, 1))
	w.Relayed(wire.Message{T: "direct", Try: 99})
}

func TestRelayed(t *testing.T) {
	p := &madeUp{}
	w := New(p, t.Logf)
	for _, raw := range []string{
		`{"t":"key","key":"tab"}`,
		`{"t":"direct","try":1,"stun":["203.0.113.1:3478"]}`,
		`{"t":"touch","phase":"down","x":0.5,"y":0.25,"id":0,"n":1}`,
		`{"t":"touch","phase":"down","x":0.5,"y":0.25,"id":0,"n":1}`,
		`{"t":"gone"}`,
	} {
		m, err := wire.Read([]byte(raw))
		if err != nil || !w.Relayed(m) {
			t.Errorf("%s: not taken, %v", raw, err)
		}
	}
	for _, own := range []string{"keyframe", "quality", "codec", "back", ""} {
		if w.Relayed(wire.Message{T: own}) {
			t.Errorf("%q belongs to the program", own)
		}
	}
	want := []string{"keytab", "touchdown", "touchup"} // `gone` has lifted the finger
	if !slices.Equal(p.did, want) {
		t.Errorf("%v, want %v", p.did, want)
	}
	w.Relayed(wire.Message{T: "touch", Phase: "down", ID: 1})
	w.Close()
	if want = append(want, "touchdown", "touchup"); !slices.Equal(p.did, want) {
		t.Errorf("at the end %v, want %v", p.did, want)
	}
}
