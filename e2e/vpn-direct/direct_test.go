package vpndirect

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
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

// meets: a direct way between the two can be found. Behind two routers that give everybody a new port there is none, nor
// without UDP.
func meets(home, device int) bool { return device != 4 && (home != 3 || device < 2) }

// byGuessing: no router opens a port, one end has a new one for everybody, and there is no IPv6 at both ends. They find
// each other 99 times in 100, within 3 s.
func byGuessing(home, device int) bool {
	return home == 1 && device >= 2 && device <= 3 || home == 2 && device == 3 || home == 3 && device == 0
}

// Which ends reach each other directly, and how soon; where none can, both are told so. Nobody's packets go through our
// server, whichever two they are: setUp looks at that.
func TestRouters(t *testing.T) { routers(t, "own") }

// The same for a guest, whom the home does not know.
func TestRoutersForAGuest(t *testing.T) { routers(t, "guest") }

// The same for the program of a customer.
func TestRoutersForADoor(t *testing.T) { routers(t, "door") }

func routers(t *testing.T, who string) {
	const noWay = "no_direct_way"
	places := make(chan struct{}, 8)
	type row struct {
		direct, runs     int
		first, open, not []time.Duration
	}
	var mu sync.Mutex
	rows := map[[2]int]*row{}
	t.Run("all", func(t *testing.T) {
		for h, home := range homes {
			for d, phone := range devices {
				r := &row{}
				rows[[2]int{h, d}] = r
				times := 4
				if byGuessing(h, d) {
					times = 20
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
						p := newPhone(phone.make(w, up, down))
						var dev *device
						where := "203.0.113.80:80"
						switch who {
						case "own":
							dev = s.device(p)
						case "guest":
							s.opens(false, 1, 10_000_000)
							dev, where = s.guest(p), shop
						case "door":
							dev, where = s.door(p, nil), desk
						}
						s.until(12*time.Second, "a way, or the word that there is none", func() bool {
							is := dev.Status()
							return dev.isReady() && is.Direct || is.Problem == noWay
						})
						took := time.Since(dev.began)
						is := dev.Status()
						isOpen := is.Problem != noWay
						var first time.Duration
						if isOpen {
							c := s.askAt(dev, where, "echo")
							if !answers(c, 5*time.Second) {
								t.Error("no answer")
							}
							first = time.Since(dev.began)
							_ = c.Close()
							if s.seen.words.Load() == 0 {
								t.Error("what comes to our server is not seen here")
							}
						} else if dev.isReady() || is.Connected || is.Way != "" {
							t.Errorf("there is no way, and it says %+v", is)
						}
						mu.Lock()
						defer mu.Unlock()
						r.runs++
						if isOpen {
							r.direct++
							r.first, r.open = append(r.first, first), append(r.open, took)
						} else {
							r.not = append(r.not, took)
						}
					})
				}
			}
		}
	})
	var out strings.Builder
	fmt.Fprintf(&out, "%-28s %-32s %8s %12s %12s %12s\n", "home", "device", "direct", "direct after", "first byte", "none after")
	for h := range homes {
		for d := range devices {
			r := rows[[2]int{h, d}]
			fmt.Fprintf(&out, "%-28s %-32s %4d/%-3d %12v %12v %12v\n", homes[h].name, devices[d].name, r.direct, r.runs,
				round(median(r.open)), round(median(r.first)), round(median(r.not)))
			least := r.runs
			switch {
			case !meets(h, d):
				least = 0
				if r.direct > 0 {
					t.Errorf("%s, %s: %d of %d directly, and there is no way", homes[h].name, devices[d].name, r.direct, r.runs)
				}
			case byGuessing(h, d):
				least = r.runs * 4 / 5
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

// The phone leaves the Wi-Fi in the middle of a transfer. Every byte arrives once. In a network without UDP there is no
// way, and it goes on when the phone has left that again.
func TestFromWiFiToMobile(t *testing.T) {
	for _, home := range []int{0, 1} {
		for _, to := range []int{1, 3, 4} {
			t.Run(homes[home].name+", to "+devices[to].name, func(t *testing.T) {
				w, s, p := pair(t, 50, 0, home, 0)
				d := s.device(p.phone)
				s.until(5*time.Second, "a direct way", func() bool { return d.Status().Direct })
				move := func(to int) {
					up, down := line(between/2, 50, 0)
					p.move(devices[to].make(w, up, down))
					s.toDevice.hang()
					go d.Moved()
				}
				var moved time.Time
				var none atomic.Int64
				g := s.get(d, 30<<20, func(done int64) {
					if done <= 10<<20 || !moved.IsZero() {
						return
					}
					moved = time.Now()
					move(to)
					if to != 4 {
						return
					}
					go func() {
						for began := time.Now(); d.Status().Problem != "no_direct_way" && time.Since(began) < 15*time.Second; {
							time.Sleep(time.Millisecond)
						}
						none.Store(int64(time.Since(moved)))
						move(1)
					}()
				})
				most := 4 * time.Second
				if to == 4 {
					told := time.Duration(none.Load())
					t.Logf("it is told that there is no way after %v", round(told))
					if told > 10*time.Second {
						t.Error("too late")
					}
					most = told + 8*time.Second
				}
				t.Logf("the longest pause in the download: %v; direct in the end: %v; %v", round(g.gap), d.Status().Direct, round(g.took))
				if g.gap > most || !d.Status().Direct {
					t.Error("too long")
				}
				moved = time.Time{}
				took := s.put(d, 10<<20, func(done int64) {
					if done > 3<<20 && moved.IsZero() {
						moved = time.Now()
						move(0)
					}
				})
				t.Logf("10 MB up, with the way back into the Wi-Fi: %v", round(took))
			})
		}
	}
}

// The direct way dies without a word, and comes back later: what was going on goes on.
func TestTheWayBreaksInTheMiddle(t *testing.T) {
	for _, long := range []time.Duration{2 * time.Second, 12 * time.Second} {
		t.Run(long.String(), func(t *testing.T) {
			_, s, p := pair(t, 50, 0, 0, 0)
			d := s.device(p.phone)
			s.until(5*time.Second, "a direct way", func() bool { return d.Status().Direct })
			var once sync.Once
			told := make(chan time.Duration, 1)
			g := s.get(d, 30<<20, func(done int64) {
				if done < 10<<20 {
					return
				}
				once.Do(func() {
					p.first.setCut(true)
					go func() {
						var after time.Duration
						for cut := time.Now(); time.Since(cut) < long; time.Sleep(time.Millisecond) {
							is := d.Status()
							if is.Problem != "" { // with our server away as well, this says nothing about the two networks
								t.Errorf("%+v", is)
							}
							if after == 0 && !is.Direct {
								after = time.Since(cut)
							}
						}
						p.first.setCut(false)
						told <- after
					}()
				})
			})
			after := <-told
			t.Logf("the line was cut for %v: the longest pause %v; it says so after %v; %v in all", long, round(g.gap), round(after), round(g.took))
			if g.gap > long+6*time.Second || long > 10*time.Second && (after == 0 || after > 5*time.Second) {
				t.Error("not as it should be")
			}
		})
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
