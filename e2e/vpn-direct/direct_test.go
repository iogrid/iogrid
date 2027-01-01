package vpndirect

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func median(all []time.Duration) time.Duration {
	if len(all) == 0 {
		return 0
	}
	slices.Sort(all)
	return all[len(all)/2]
}

func round(d time.Duration) time.Duration { return d.Round(100 * time.Microsecond) }

// line has the given time there and back in all, half of it in each direction.
func line(half time.Duration, mbit float64, loss float64) (up, down *pipe) {
	one := func() *pipe {
		return &pipe{delay: half / 2, rate: mbit * 1e6 / 8, loss: loss, queue: 60 * time.Millisecond}
	}
	return one(), one()
}

type kind struct {
	name string
	make func(w *world, up, down *pipe) *network
}

var homes = []kind{
	{"router that opens the port", func(w *world, up, down *pipe) *network {
		return w.network(up, down, false, w.router(w.outside(), true, everybody))
	}},
	{"usual router", func(w *world, up, down *pipe) *network {
		return w.network(up, down, false, w.router(w.outside(), true, samePort))
	}},
	{"usual router, with IPv6", func(w *world, up, down *pipe) *network {
		return w.network(up, down, true, w.router(w.outside(), true, samePort))
	}},
	{"new port for everybody", func(w *world, up, down *pipe) *network {
		return w.network(up, down, false, w.router(w.outside(), true, samePort), w.router(w.outside(), false, samePort))
	}},
}

var devices = []kind{
	{"Wi-Fi, usual router", func(w *world, up, down *pipe) *network {
		return w.network(up, down, false, w.router(w.outside(), true, samePort))
	}},
	{"mobile, one port", func(w *world, up, down *pipe) *network {
		return w.network(up, down, false, w.router(w.outside(), true, sameAddress))
	}},
	{"mobile, with IPv6", func(w *world, up, down *pipe) *network {
		return w.network(up, down, true, w.router(w.outside(), false, samePort))
	}},
	{"mobile, new port for everybody", func(w *world, up, down *pipe) *network {
		return w.network(up, down, false, w.router(w.outside(), false, samePort))
	}},
	{"company Wi-Fi without UDP", func(w *world, up, down *pipe) *network {
		n := w.network(up, down, false, w.router(w.outside(), true, samePort))
		n.noUDP = true
		return n
	}},
}

// The way between the ends takes 40 ms there and back, that of each end to our server 30 ms.
const (
	between  = 40 * time.Millisecond
	toServer = 15 * time.Millisecond
)

// byGuessing: no router opens a port, one end has a new one for everybody, and there is no IPv6 at both ends. They find
// each other 99 times in 100, within 3 s.
func byGuessing(home, device int) bool {
	return home == 1 && device >= 2 && device <= 3 || home == 2 && device == 3 || home == 3 && device == 0
}

// Which ends reach each other directly, and how soon.
func TestRouters(t *testing.T) { routers(t, false) }

// The same for a guest. Ports are not guessed for somebody whom the home does not know, so these pairs go through us.
func TestRoutersForAGuest(t *testing.T) { routers(t, true) }

func routers(t *testing.T, guest bool) {
	runs := 5
	places := make(chan struct{}, 8)
	type row struct {
		home, device          int
		direct, runs          int
		first, open, connects []time.Duration
	}
	var mu sync.Mutex
	rows := map[[2]int]*row{}
	t.Run("all", func(t *testing.T) {
		for h, home := range homes {
			for d, phone := range devices {
				r := &row{home: h, device: d}
				rows[[2]int{h, d}] = r
				times, wait := runs, 3*time.Second
				if byGuessing(h, d) && !guest {
					times, wait = 20, 6*time.Second
				}
				for i := range times {
					t.Run(fmt.Sprintf("%d-%d-%d", h, d, i), func(t *testing.T) {
						t.Parallel()
						places <- struct{}{}
						defer func() { <-places }()
						w := newWorld()
						defer close(w.ended)
						up, down := line(between/2, 100, 0)
						s := setUp(t, w, home.make(w, up, down), toServer)
						up, down = line(between/2, 100, 0)
						p, where := newPhone(phone.make(w, up, down)), "203.0.113.80:80"
						start := s.device
						if guest {
							s.opens(false, 1, 10_000_000)
							start, where = s.guest, shop
						}
						dev := start(p)
						c := s.askAt(dev, where, "echo")
						connected := time.Since(dev.began)
						b := []byte("x")
						if _, err := c.Write(b); err != nil {
							t.Fatal(err)
						}
						if _, err := c.Read(b); err != nil {
							t.Fatal(err)
						}
						first := time.Since(dev.began)
						var direct time.Duration
						for time.Since(dev.began) < wait && direct == 0 {
							if dev.Status().Direct {
								direct = time.Since(dev.began)
							}
							_, _ = c.Write(b)
							_, _ = c.Read(b)
						}
						_ = c.Close()
						mu.Lock()
						defer mu.Unlock()
						r.runs++
						r.connects = append(r.connects, connected)
						r.first = append(r.first, first)
						if direct > 0 {
							r.direct++
							r.open = append(r.open, direct)
						}
					})
				}
			}
		}
	})
	var out strings.Builder
	fmt.Fprintf(&out, "%-28s %-32s %8s %12s %12s\n", "home", "device", "direct", "first byte", "direct after")
	for h := range homes {
		for d := range devices {
			r := rows[[2]int{h, d}]
			fmt.Fprintf(&out, "%-28s %-32s %4d/%-3d %12v %12v\n", homes[h].name, devices[d].name, r.direct, r.runs, round(median(r.first)), round(median(r.open)))
			least := r.runs
			switch {
			case byGuessing(h, d) && guest:
				least = 0
			case byGuessing(h, d):
				least = r.runs * 4 / 5
			case d == 4, h == 3 && d != 1:
				least = 0 // there is no direct way
			}
			if r.direct < least {
				t.Errorf("%s, %s: only %d of %d directly", homes[h].name, devices[d].name, r.direct, r.runs)
			}
		}
	}
	t.Log("\n" + out.String())
}

// At home, in the same Wi-Fi, nothing leaves the house.
func TestInTheSameHouse(t *testing.T) {
	w := newWorld()
	defer close(w.ended)
	r := w.router(w.outside(), true, samePort)
	up, down := line(between/2, 100, 0)
	home, phone := w.network(up, down, false, r), w.network(up, down, false, r)
	home.near[phone.v4], phone.near[home.v4] = phone, home
	s := setUp(t, w, home, toServer)
	d := s.device(newPhone(phone))
	s.get(d, 100_000, nil)
	s.until(2*time.Second, "the inner way", func() bool { st := d.Status(); return st.Direct && st.RTT < 10*time.Millisecond })
	t.Logf("there and back %v", d.Status().RTT)
}

func pair(t *testing.T, mbit, loss float64, home, phone int) (*world, *scene, *ends) {
	w := newWorld()
	t.Cleanup(func() { close(w.ended) })
	up, down := line(between/2, 0, 0)
	h := homes[home].make(w, up, down)
	s := setUp(t, w, h, toServer)
	up, down = line(between/2, mbit, loss)
	n := devices[phone].make(w, up, down)
	return w, s, &ends{newPhone(n), h, n}
}

type ends struct {
	*phone
	home, first *network
}

// What the programs themselves add: there and back through the tunnel, against the same line without them.
func TestAddedDelay(t *testing.T) {
	_, s, p := pair(t, 0, 0, 0, 0)
	d := s.device(p.phone)
	s.until(5*time.Second, "a direct way", func() bool { return d.Status().Direct })
	s.echoes(d, 20)
	through := s.echoes(d, 200)
	bare := p.bare(t, 200)
	t.Logf("there and back: the line alone %v, through the VPN %v, so the programs add %v", round(bare), round(through), round(through-bare))
	if through-bare > 3*time.Millisecond {
		t.Errorf("more than 3 ms")
	}
}

// The phone leaves the Wi-Fi in the middle of a transfer. Every byte arrives once.
func TestFromWiFiToMobile(t *testing.T) {
	for _, home := range []int{0, 1} {
		for _, to := range []int{1, 3, 4} {
			t.Run(homes[home].name+", to "+devices[to].name, func(t *testing.T) {
				w, s, p := pair(t, 50, 0, home, 0)
				d := s.device(p.phone)
				s.until(5*time.Second, "a direct way", func() bool { return d.Status().Direct })
				var moved time.Time
				g := s.get(d, 30<<20, func(done int64) {
					if done > 10<<20 && moved.IsZero() {
						moved = time.Now()
						up, down := line(between/2, 50, 0)
						p.move(devices[to].make(w, up, down))
						s.toDevice.hang()
						go d.Moved()
					}
				})
				t.Logf("the longest pause in the download: %v; direct in the end: %v; %v", round(g.gap), d.Status().Direct, round(g.took))
				moved = time.Time{}
				took := s.put(d, 10<<20, func(done int64) {
					if done > 3<<20 && moved.IsZero() {
						moved = time.Now()
						up, down := line(between/2, 50, 0)
						p.move(devices[0].make(w, up, down))
						s.toDevice.hang()
						go d.Moved()
					}
				})
				t.Logf("10 MB up, with the way back into the Wi-Fi: %v", round(took))
				if g.gap > 3*time.Second {
					t.Error("too long")
				}
			})
		}
	}
}

// The direct way dies without a word, and comes back later.
func TestTheWayBreaksInTheMiddle(t *testing.T) {
	_, s, p := pair(t, 50, 0, 0, 0)
	d := s.device(p.phone)
	s.until(5*time.Second, "a direct way", func() bool { return d.Status().Direct })
	var cut, back time.Time
	var after, again time.Duration
	g := s.get(d, 60<<20, func(done int64) {
		switch {
		case done > 10<<20 && cut.IsZero():
			cut = time.Now()
			p.first.setCut(true)
		case !cut.IsZero() && after == 0 && !d.Status().Direct:
			after = time.Since(cut)
		case after > 0 && back.IsZero() && time.Since(cut) > 6*time.Second:
			back = time.Now()
			p.first.setCut(false)
		case !back.IsZero() && again == 0 && d.Status().Direct:
			again = time.Since(back)
		}
	})
	t.Logf("the longest pause %v; only through our server after %v; direct again %v after the line was back; %v in all", round(g.gap), round(after), round(again), round(g.took))
	if g.gap > 2500*time.Millisecond || after == 0 || again == 0 {
		t.Error("not as it should be")
	}
}

// Losses on the line: 100 Mbit/s, 40 ms there and back.
func TestLosses(t *testing.T) {
	for _, loss := range []float64{0, 0.02, 0.05} {
		t.Run(fmt.Sprintf("%.0f in 100", loss*100), func(t *testing.T) {
			_, s, p := pair(t, 100, loss, 0, 0)
			d := s.device(p.phone)
			s.until(10*time.Second, "a direct way", func() bool { return d.Status().Direct })
			const n = 60 << 20
			upload := int64(2 << 20)
			g := s.get(d, n, nil)
			up := s.put(d, upload, nil)
			plain := p.plain(t, upload)
			t.Logf("down %.1f Mbit/s, up %.1f Mbit/s; an ordinary TCP over the same line down %.1f Mbit/s", mbit(n, g.took), mbit(upload, up), mbit(upload, plain))
		})
	}
}

func mbit(n int64, d time.Duration) float64 { return float64(n) * 8 / 1e6 / d.Seconds() }

// How fast the home's end is, and what of the processor it takes: real sockets, one computer.
func TestSpeed(t *testing.T) {
	if os.Getenv("SPEED") == "" {
		t.Skip("SPEED is not set")
	}
	s := setUp(t, nil, nil, 0)
	d := s.device(nil)
	s.until(10*time.Second, "a direct way", func() bool { return d.Status().Direct })
	s.get(d, 20<<20, nil)
	for _, what := range []string{"down", "up"} {
		s.clock()
		time.Sleep(600 * time.Millisecond)
		before := s.says().Processor
		const n = 1 << 30
		var took time.Duration
		if what == "down" {
			began := time.Now()
			c := s.ask(d, fmt.Sprintf("quick %d", n))
			b := make([]byte, 256<<10)
			for left := n; left > 0; {
				part, err := c.Read(b)
				if err != nil {
					t.Fatal(err)
				}
				left -= part
			}
			took = time.Since(began)
			_ = c.Close()
		} else {
			took = s.put(d, n, nil)
		}
		time.Sleep(1100 * time.Millisecond)
		used := time.Duration(s.says().Processor-before) * time.Millisecond
		var steps strings.Builder
		for name, step := range s.clock() {
			fmt.Fprintf(&steps, " %s %.0f ms (%d);", name, step.MS, step.Calls)
		}
		t.Logf("%s: %.0f Mbit/s; the home's program took %v of the processor in %v: %.0f Mbit/s with one core;%s",
			what, mbit(n, took), used, round(took), mbit(n, used), steps.String())
	}
	t.Logf("there and back through all of it on one computer: %v", s.echoes(d, 300))
}
