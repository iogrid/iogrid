package way

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"golang.zx2c4.com/wireguard/device"

	"github.com/iogrid/iogrid/vpn/inside"
)

func getsOut(context.Context, Dial) error { return nil }

func (m *MemoryGuests) since(account string) time.Duration {
	d, _ := m.SharedSince(context.Background(), account, 7)
	return d
}

// until waits for something that comes with one of the next looks.
func (w *world) until(what string, is func() bool) {
	w.t.Helper()
	for deadline := time.Now().Add(10 * time.Second); !is(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			w.t.Fatal(what)
		}
	}
}

// A machine that says it is ten homes of ten accounts has the time of one. Nobody else loses anything for that.
func TestHomesAtOneLineShareTheirTime(t *testing.T) {
	w, guests := guestWorld(t, func(c *Config) { c.Visit = getsOut })
	w.address = "203.0.113.7"
	began := time.Now()
	for i := range 10 {
		w.shares(fmt.Sprintf("pc-%d", i), fmt.Sprintf("account-%d", i), byte(20+i), 1).next("welcome")
	}
	w.address = "203.0.113.8"
	w.shares("honest", "ann", 9, 1).next("welcome")
	w.until("the time of an honest home is not counted", func() bool { return guests.since("ann") > 2*time.Second })
	var all, most time.Duration
	for i := range 10 {
		d := guests.since(fmt.Sprintf("account-%d", i))
		all, most = all+d, max(most, d)
	}
	if took := time.Since(began); all > took*11/10 || most > took/3 {
		t.Errorf("within %v one machine has %v, and one of its accounts %v", took, all, most)
	}
}

// What a caller writes himself changes nothing: neither has one machine ten lines, nor is a home at the line of another.
func TestNobodyInventsALine(t *testing.T) {
	w, guests := guestWorld(t, func(c *Config) { c.Visit = getsOut })
	w.address = "203.0.113.8"
	began := time.Now()
	w.shares("honest", "ann", 9, 1).next("welcome")
	w.address = "203.0.113.7"
	for i := range 10 {
		if w.says = fmt.Sprintf("198.51.100.%d, ", i); i%2 == 0 {
			w.says = "203.0.113.8, "
		}
		w.shares(fmt.Sprintf("pc-%d", i), fmt.Sprintf("account-%d", i), byte(20+i), 1).next("welcome")
	}
	w.until("somebody else takes its time away", func() bool { return guests.since("ann") > 2*time.Second })
	honest, took := guests.since("ann"), time.Since(began)
	if honest < took/2 {
		t.Errorf("within %v the honest home has %v", took, honest)
	}
	var all time.Duration
	for i := range 10 {
		all += guests.since(fmt.Sprintf("account-%d", i))
	}
	if took := time.Since(began); all > took*11/10 {
		t.Errorf("within %v one machine has %v", took, all)
	}
}

// An entry in front of us that does not pass the address on makes all lines look the same. Then nothing counts, and
// everything else goes on.
func TestNoTimeCountsWhereNoLineIsKnown(t *testing.T) {
	var visits atomic.Int32
	w, guests := guestWorld(t, func(c *Config) {
		c.Visit = func(context.Context, Dial) error { visits.Add(1); return nil }
	})
	for i, address := range []string{"10.0.0.7", "10.0.0.7", "100.64.0.1", ""} {
		w.address = address
		w.shares(fmt.Sprintf("pc-%d", i), fmt.Sprintf("account-%d", i), byte(20+i), 1).next("welcome")
	}
	w.until("nobody looks whether they are open", func() bool { return visits.Load() == 4 })
	time.Sleep(500 * time.Millisecond)
	for i := range 4 {
		if d := guests.since(fmt.Sprintf("account-%d", i)); d != 0 {
			t.Errorf("%v is counted", d)
		}
	}
	if _, err := w.hub.Pick(t.Context(), uuid.NewString(), ""); err != nil {
		t.Error(err)
	}
}

func TestTheLineOfACaller(t *testing.T) {
	h := New(Config{})
	for forwarded, want := range map[string]string{
		"203.0.113.7":                       "203.0.113.7",
		"198.51.100.1, 203.0.113.7":         "203.0.113.7",
		"::ffff:203.0.113.7":                "203.0.113.7",
		"2001:db8:1234:56ab:1:2:3:4":        "2001:db8:1234:5600::/56",
		"203.0.113.7, 2001:db8:1234:5601::": "2001:db8:1234:5600::/56",
		"203.0.113.7, 10.0.0.1":             "",
		"":                                  "",
	} {
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = "10.42.0.1:5555"
		r.Header.Set("X-Forwarded-For", forwarded)
		r.Header.Set("X-Real-Ip", "198.51.100.1")
		if got := h.caller(r); got != want {
			t.Errorf("%q: %q, and not %q", forwarded, got, want)
		}
	}
}

func TestTwoComputersOfOneAccountHaveTheTimeOfOne(t *testing.T) {
	w, guests := guestWorld(t, func(c *Config) { c.Visit = getsOut })
	began := time.Now()
	for i, address := range []string{"203.0.113.7", "203.0.113.7", "203.0.113.8"} {
		w.address = address
		w.shares(fmt.Sprintf("pc-%d", i), "ann", byte(20+i), 1).next("welcome")
	}
	w.until("it has less than the time of one", func() bool { return guests.since("ann") > time.Second })
	if d, took := guests.since("ann"), time.Since(began); d > took*11/10 {
		t.Errorf("%v within %v", d, took)
	}
}

// Nobody is brought first to a home that lets nobody out, and its time does not count; also not that before it does.
func TestAHomeThatLetsNobodyOut(t *testing.T) {
	var out atomic.Bool
	var visits atomic.Int32
	w, guests := guestWorld(t, func(c *Config) {
		c.Visit = func(context.Context, Dial) error {
			visits.Add(1)
			if !out.Load() {
				return errors.New("nobody gets out")
			}
			return nil
		}
	})
	w.shares("pc-1", "ann", 9, 50).next("welcome")
	w.until("nobody looks again", func() bool { return visits.Load() == 3 })
	if d := guests.since("ann"); d != 0 {
		t.Fatalf("%v is counted", d)
	}
	// It is not left out either: our own look may be what does not work.
	if _, err := w.hub.Pick(t.Context(), uuid.NewString(), ""); err != nil {
		t.Error(err)
	}
	opened := time.Now()
	out.Store(true)
	w.until("its time is not counted after that", func() bool { return guests.since("ann") > 0 })
	if d, most := guests.since("ann"), time.Since(opened); d > most {
		t.Errorf("%v is counted, and it lets people out for %v", d, most)
	}

	out.Store(false)
	w.address = "203.0.113.7"
	w.shares("pc-2", "bob", 8, 50).next("welcome")
	w.until("nobody looks at the second one", func() bool { return visits.Load() > 4 })
	for range 5 {
		if at, err := w.hub.Pick(t.Context(), uuid.NewString(), ""); err != nil || at.Computer != "pc-1" {
			t.Errorf("%+v, %v", at, err)
		}
	}
}

// An honest home does not wait for its time because we are late with our look.
func TestTheTimeBeforeTheFirstVisitCounts(t *testing.T) {
	look := make(chan struct{})
	w, guests := guestWorld(t, func(c *Config) {
		c.Visit = func(context.Context, Dial) error { <-look; return nil }
	})
	w.shares("pc-1", "ann", 9, 2).next("welcome")
	time.Sleep(time.Second)
	if d := guests.since("ann"); d != 0 {
		t.Fatalf("%v is counted, and nobody has looked", d)
	}
	close(look)
	w.until("the time before is lost", func() bool { return guests.since("ann") > 900*time.Millisecond })
}

// Where a home is full we cannot look. Somebody who stays there has surely found a way out.
func TestAGuestWhoStaysShowsThatAHomeIsOpen(t *testing.T) {
	w, guests := guestWorld(t, nil)
	home := w.shares("pc-1", "ann", 9, 1)
	home.next("welcome")
	_, credential, _ := w.guest(guests, 1)
	guest := w.end(credential, asDevice)
	guest.next("welcome")
	guest.say(`{"t":"connect"}`)
	home.next("meet")
	came := time.Now()
	w.until("its time is not counted", func() bool { return guests.since("ann") > 0 })
	if stayed := time.Since(came); stayed < 400*time.Millisecond {
		t.Errorf("already after %v", stayed)
	}
}

// What a visit is made of: a guest like any other for the home, who goes through us, and is gone afterwards.
func TestAVisit(t *testing.T) {
	said := make(chan error, 1)
	w, guests := guestWorld(t, func(c *Config) {
		c.Recheck = time.Hour
		c.Visit = func(ctx context.Context, dial Dial) error {
			c, err := dial(ctx, "tcp", net.JoinHostPort(homeAt.String(), "443"))
			if err == nil {
				_, _ = c.Write(make([]byte, 100_000))
				_, err = io.ReadFull(c, make([]byte, 100_000))
				_ = c.Close()
			}
			said <- err
			return err
		}
	})
	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	h := w.hub
	home := &line{home: true, hasLists: true, id: "pc-1", account: "ann", key: key.PublicKey().Bytes(), ready: make(chan struct{}, 1), close: func(error) {}}
	h.place(home, nil)
	h.homeTakes(t.Context(), home, 1, "")
	var meet words
	w.until("the home hears of nobody", func() bool {
		_, text := home.next()
		return json.Unmarshal(text, &meet) == nil && meet.T == "meet"
	})
	if !meet.Guest || meet.Name != "" || uuid.Validate(meet.Device) != nil {
		t.Errorf("the home sees that it is no usual guest: %+v", meet)
	}
	if _, err := h.Pick(t.Context(), uuid.NewString(), ""); !errors.Is(err, ErrNoHome) {
		t.Errorf("there is a place while we have it: %v", err)
	}
	within, err := inside.New(homeAt, homeAt, 1280)
	if err != nil {
		t.Fatal(err)
	}
	tunnel := device.NewDevice(oneByOne{within}, &throughUs{h: h, us: home, conn: meet.Conn}, device.NewLogger(device.LogLevelError, ""))
	defer tunnel.Close()
	l, err := within.Listen(443)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		if c, err := l.Accept(); err == nil {
			_, _ = io.Copy(c, c)
		}
	}()
	theirs, _ := base64.StdEncoding.DecodeString(meet.Key)
	psk, _ := base64.StdEncoding.DecodeString(meet.PSK)
	if err := tunnel.IpcSet(fmt.Sprintf("private_key=%x\npublic_key=%x\npreshared_key=%x\nendpoint=visitor\nallowed_ip=0.0.0.0/0\n", key.Bytes(), theirs, psk)); err != nil {
		t.Fatal(err)
	}
	if err := tunnel.Up(); err != nil {
		t.Fatal(err)
	}
	if err := <-said; err != nil {
		t.Fatal(err)
	}
	w.until("we do not leave", func() bool {
		h.mu.Lock()
		defer h.mu.Unlock()
		return home.isOpen && len(h.devices) == 0
	})
	if _, err := h.Pick(t.Context(), uuid.NewString(), ""); err != nil {
		t.Errorf("the place is not free again: %v", err)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.meetings) != 0 || len(home.guests) != 0 {
		t.Errorf("left are %v %v", h.meetings, home.guests)
	}
	if next := time.Until(home.visitAt); next < 179*time.Hour || next > 360*time.Hour {
		t.Errorf("the next one is in %v", next)
	}
	if ids, _ := guests.GuestsOf(t.Context(), "pc-1"); len(ids) != 0 {
		t.Error(ids)
	}
}

// Somebody at the home who answers in the name of a website has no certificate for it.
func TestAWebsiteThatIsNone(t *testing.T) {
	srv := httptest.NewTLSServer(nil)
	defer srv.Close()
	var asked []string
	err := VisitWebsite(t.Context(), func(ctx context.Context, network, address string) (net.Conn, error) {
		asked = append(asked, address)
		return new(net.Dialer).DialContext(ctx, network, srv.Listener.Addr().String())
	})
	if err == nil {
		t.Error("it counts as one")
	}
	if slices.Sort(asked); len(slices.Compact(asked)) != 2 {
		t.Errorf("it has asked %v", asked)
	}
}
