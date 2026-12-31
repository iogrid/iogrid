package entry

import (
	"encoding/hex"
	"net"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/blake2s"
)

// listener is a bad exit: a socket that writes down who speaks to it, and can shout at the phone.
type listener struct {
	*net.UDPConn
	mu   sync.Mutex
	from map[string]map[byte]int // sender -> first byte (the kind of message) -> how often
}

func newListener(t testing.TB) *listener {
	c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	l := &listener{UDPConn: c, from: map[string]map[byte]int{}}
	t.Cleanup(func() { c.Close() })
	go func() {
		b := make([]byte, 2000)
		for {
			n, from, err := c.ReadFromUDPAddrPort(b)
			if err != nil {
				return
			}
			if n == 0 {
				continue
			}
			l.mu.Lock()
			if l.from[from.String()] == nil {
				l.from[from.String()] = map[byte]int{}
			}
			l.from[from.String()][b[0]]++
			l.mu.Unlock()
		}
	}()
	return l
}

func (l *listener) others(entry string) map[string]map[byte]int {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := map[string]map[byte]int{}
	for from, kinds := range l.from {
		if from != entry {
			c := map[byte]int{}
			for k, n := range kinds {
				c[k] = n
			}
			out[from] = c
		}
	}
	return out
}

// firstWord is a handshake initiation with a right mac1: all that is needed for it is the public key of the phone.
func firstWord(t testing.TB, phone string) []byte {
	pub, err := hex.DecodeString(phone)
	if err != nil {
		t.Fatal(err)
	}
	m := make([]byte, 148)
	m[0] = 1
	m[4] = 7
	h, _ := blake2s.New256(nil)
	h.Write([]byte("mac1----"))
	h.Write(pub)
	mac, _ := blake2s.New128(h.Sum(nil))
	mac.Write(m[:116])
	copy(m[116:], mac.Sum(nil))
	return m
}

// From two computers to one with another exit. The exit of before must not hear from the phone itself, also when it speaks
// to the phone all the time.
func TestTheOldExitHearsNothingFromThePhone(t *testing.T) {
	mine, mineAtEntry := newKey(t), newKey(t)
	first := newComputer(t, "entry", mineAtEntry, atEntry)
	_, socket := first.forward(t)
	next := newComputer(t, "next exit", mine, "10.66.8.8")
	next.echo(t)
	bad := newListener(t)
	badPeer := "replace_peers=true\npublic_key=" + newKey(t).public + "\nendpoint=" + bad.LocalAddr().String() + "\npersistent_keepalive_interval=1\nallowed_ip=0.0.0.0/0\n"
	two := "private_key=" + mine.private + "\n" + badPeer + "entry=" + atEntry + "\nprivate_key=" + mineAtEntry.private + "\n" + first.asPeer()
	one := "private_key=" + mine.private + "\n" + next.asPeer() + "entry=\n"
	p := newPhoneWith(t, mine, func(key) string { return two })

	to, err := net.ResolveUDPAddr("udp4", socket)
	if err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		bad.mu.Lock()
		heard := len(bad.from[socket]) > 0
		bad.mu.Unlock()
		if heard {
			break
		}
		if time.Now().After(end) {
			t.Fatal("the exit hears nothing through the entry")
		}
	}
	var stop atomic.Bool
	defer stop.Store(true)
	shout := firstWord(t, mine.public)
	for i := 0; i < 2; i++ {
		go func() {
			for !stop.Load() {
				bad.WriteToUDP(shout, to)
			}
		}()
	}
	rounds, hit := 60, 0
	for i := 0; i < rounds; i++ {
		time.Sleep(60 * time.Millisecond)
		before := count(bad.others(socket))
		if err := p.IpcSet(one); err != nil {
			t.Fatal(err)
		}
		time.Sleep(40 * time.Millisecond)
		if count(bad.others(socket)) > before {
			hit++
		}
		if err := p.IpcSet(two); err != nil {
			t.Fatal(err)
		}
	}
	bad.mu.Lock()
	t.Logf("through the entry the old exit got %v", bad.from[socket])
	bad.mu.Unlock()
	if hit > 0 {
		t.Errorf("in %d of %d changes the old exit got a packet from the phone's own socket: %v", hit, rounds, bad.others(socket))
	}
}

func count(m map[string]map[byte]int) (n int) {
	for _, kinds := range m {
		for _, c := range kinds {
			n += c
		}
	}
	return n
}

// From one computer to two, and the settings of the entry fail: then nobody is at the other end, not the one of before.
func TestSettingsThatFail(t *testing.T) {
	mine := newKey(t)
	exit := newComputer(t, "exit", mine, atExit)
	exit.echo(t)
	p := newPhoneWith(t, mine, func(k key) string { return "private_key=" + k.private + "\n" + exit.asPeer() + "entry=\n" })
	if err := p.page(t, atExit, 100); err != nil {
		t.Fatal(err)
	}
	other := newComputer(t, "exit 2", mine, "10.66.8.8")
	err := p.IpcSet("private_key=" + mine.private + "\n" + other.asPeer() + "entry=" + atEntry + "\nprivate_key=xyz\n")
	t.Logf("IpcSet says: %v", err)
	if err == nil {
		t.Fatal("no error")
	}
	if err := p.page(t, atExit, 100); err == nil {
		t.Errorf("after the failed change the traffic still goes out at the old exit, which speaks to the phone itself at %s; handshake in IpcGet: %v",
			endpoint(t, exit.dev), strings.Contains(get(t, p), "last_handshake_time_sec=") && !strings.Contains(get(t, p), "last_handshake_time_sec=0\n"))
	}
}

// From two computers to two others: the new entry must not see where the phone has gone out before.
func TestTheNewEntryDoesNotSeeTheOldExit(t *testing.T) {
	mine, mineAtEntry := newKey(t), newKey(t)
	first, second := newComputer(t, "entry", mineAtEntry, atEntry), newComputer(t, "exit", mine, atExit)
	first.forward(t)
	second.echo(t)
	third, fourth := newComputer(t, "entry 2", mineAtEntry, "10.66.3.4"), newComputer(t, "exit 2", mine, "10.66.8.8")
	seen, _ := third.forward(t)
	fourth.echo(t)
	a := "private_key=" + mine.private + "\n" + second.asPeer() + "entry=" + atEntry + "\nprivate_key=" + mineAtEntry.private + "\n" + first.asPeer()
	b := "private_key=" + mine.private + "\n" + fourth.asPeer() + "entry=10.66.3.4\nprivate_key=" + mineAtEntry.private + "\n" + third.asPeer()
	p := newPhoneWith(t, mine, func(key) string { return a })
	if err := p.page(t, atExit, 1000); err != nil {
		t.Fatal(err)
	}
	var stop atomic.Bool
	defer stop.Store(true)
	go func() {
		q := make([]byte, 1000)
		q[0], q[2], q[3], q[8], q[9] = 0x45, 3, 232, 64, 17
		for !stop.Load() {
			p.tun.Outbound <- append([]byte(nil), q...)
		}
	}()
	old := 0
	for i := 0; i < 10; i++ {
		time.Sleep(50 * time.Millisecond)
		if err := p.IpcSet(b); err != nil {
			t.Fatal(err)
		}
		time.Sleep(150 * time.Millisecond)
		if err := p.IpcSet(a); err != nil {
			t.Fatal(err)
		}
	}
	for _, to := range seen() {
		if to == second.at {
			old++
		}
	}
	if old > 0 {
		t.Errorf("the new entry carried %d packets to the old exit", old)
	}
}

// Everything at once: changes, other networks, off and on, and Close in the middle. No hang, nothing left behind.
func TestAllAtOnceAndClose(t *testing.T) {
	mine, mineAtEntry := newKey(t), newKey(t)
	first, second := newComputer(t, "entry", mineAtEntry, atEntry), newComputer(t, "exit", mine, atExit)
	first.forward(t)
	second.echo(t)
	two := "private_key=" + mine.private + "\n" + second.asPeer() + "entry=" + atEntry + "\nprivate_key=" + mineAtEntry.private + "\n" + first.asPeer()
	one := "private_key=" + mine.private + "\n" + second.asPeer() + "entry=\n"
	time.Sleep(200 * time.Millisecond)
	base := runtime.NumGoroutine()
	for round := 0; round < 25; round++ {
		func() {
			p := newPhoneWith(t, mine, func(key) string { return two })
			var stop atomic.Bool
			var all sync.WaitGroup
			run := func(f func()) {
				all.Add(1)
				go func() {
					defer all.Done()
					for !stop.Load() {
						f()
					}
				}()
			}
			run(func() { p.IpcSet(two) })
			run(func() { p.IpcSet(one) })
			run(func() { p.IpcSet("entry_endpoint=\npublic_key=" + first.public + "\nendpoint=" + first.at + "\n") })
			run(func() { p.BindUpdate() })
			run(func() { p.IpcGet() })
			run(func() {
				select {
				case p.tun.Outbound <- append([]byte{0x45, 0, 0, 60}, make([]byte, 56)...):
				case <-time.After(5 * time.Millisecond):
				}
			})
			time.Sleep(60 * time.Millisecond)
			done := make(chan struct{})
			go func() {
				p.Close() // while the others go on
				time.Sleep(5 * time.Millisecond)
				stop.Store(true)
				all.Wait()
				close(done)
			}()
			select {
			case <-done:
			case <-time.After(20 * time.Second):
				b := make([]byte, 1<<20)
				t.Fatalf("round %d hangs:\n%s", round, b[:runtime.Stack(b, true)])
			}
			if p.entry != nil {
				t.Errorf("round %d: settings that came after Close have opened a new entry, and nobody closes it", round)
				p.entry.Close()
				p.entry, p.door = nil, nil
			}
		}()
	}
	time.Sleep(1500 * time.Millisecond)
	// Each phone of the test leaves the one that empties its tunnel channel.
	if now := runtime.NumGoroutine(); now > base+25*2 {
		b := make([]byte, 1<<20)
		t.Errorf("%d goroutines before, %d after 25 phones\n%s", base, now, b[:runtime.Stack(b, true)])
	} else {
		t.Logf("%d goroutines before, %d after 25 phones", base, now)
	}
}

// The first settings fail after the entry is up. wgTurnOn closes the device then, and the entry with it.
func TestFirstSettingsThatFail(t *testing.T) {
	mine, mineAtEntry := newKey(t), newKey(t)
	entry := newListener(t)
	p := newPhoneWith(t, mine, func(key) string { return "private_key=" + mine.private + "\n" })
	err := p.IpcSet("private_key=" + mine.private + "\nreplace_peers=true\npublic_key=" + newKey(t).public + "\nendpoint=host.name:1\nentry=" + atEntry +
		"\nprivate_key=" + mineAtEntry.private + "\nreplace_peers=true\npublic_key=" + newKey(t).public + "\nendpoint=" + entry.LocalAddr().String() + "\npersistent_keepalive_interval=1\nallowed_ip=0.0.0.0/0\n")
	if err == nil {
		t.Fatal("taken")
	}
	p.Close()
	before := count(entry.others(""))
	time.Sleep(1500 * time.Millisecond)
	if n := count(entry.others("")) - before; n > 0 {
		t.Errorf("closed, and the phone still speaks to the entry: %d packets", n)
	}
}

// Another network, and no entry that could be told of it: the exit is not named instead.
func TestAnotherNetworkWithoutAnEntry(t *testing.T) {
	mine, exit := newKey(t), newListener(t)
	p := newPhoneWith(t, mine, func(key) string { return "private_key=" + mine.private + "\n" })
	err := p.IpcSet("entry_endpoint=\npublic_key=" + newKey(t).public + "\nendpoint=" + exit.LocalAddr().String() + "\n")
	if err == nil || strings.Contains(get(t, p), "public_key=") {
		t.Errorf("%v: %s", err, get(t, p))
	}
}
