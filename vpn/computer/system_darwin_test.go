package computer

import (
	"errors"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
	"golang.zx2c4.com/wireguard/tun"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/header"
)

// These change the network of the computer and need root: test/on-a-mac.sh runs them on a Mac that is thrown away.

// A hotel before the sign-in: macOS knows the router of the card, and does not take it for everybody yet.
func TestOnAMacANetworkThatIsNotTrustedYet(t *testing.T) {
	if os.Getenv("ON_A_MAC_TO_THROW_AWAY") == "" {
		t.Skip("only on a Mac that is thrown away")
	}
	m := &mac{}
	c, err := m.card()
	if err != nil {
		t.Fatal(err)
	}
	route := func(what ...string) {
		if err := run("", "/sbin/route", append([]string{"-q", "-n"}, what...)...); err != nil {
			t.Error(err)
		}
	}
	route("delete", "default")
	if now, err := m.card(); !errors.Is(err, errNoCard) {
		t.Errorf("no router at all: %v, %v", now, err)
	}
	route("add", "-ifscope", c.name, "default", c.router.String())
	now, err := m.card()
	route("delete", "-ifscope", c.name, "default")
	route("add", "default", c.router.String())
	if err != nil || now != c {
		t.Errorf("%v, not %v, %v", now, c, err)
	}
	if now, err = m.card(); err != nil || now != c {
		t.Errorf("as before: %v, not %v, %v", now, c, err)
	}
}

// far is a tunnel whose other end is the test itself.
type far struct {
	t    *testing.T
	m    *mac
	r    routes
	tun  tun.Device
	came chan []byte
}

func dig(t *testing.T) *far {
	t.Helper()
	if os.Getenv("ON_A_MAC_TO_THROW_AWAY") == "" {
		t.Skip("only on a Mac that is thrown away")
	}
	f := &far{t: t, m: &mac{left: filepath.Join(t.TempDir(), "firewall")}, came: make(chan []byte, 1000)}
	c, err := f.m.card()
	if err != nil {
		t.Fatal(err)
	}
	f.r = routes{own: netip.MustParseAddr("10.66.77.77"), card: c, turn: 1}
	if f.tun, err = f.m.tunnel(f.r.own, 1); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := f.m.release(); err != nil {
			t.Error(err)
		}
		_ = f.tun.Close()
	})
	f.r.tunnel, _ = f.tun.Name()
	go func() {
		for {
			b, sizes := make([]byte, 2048), []int{0}
			if _, err := f.tun.Read([][]byte{b}, sizes, 16); err != nil {
				return
			}
			f.came <- b[16 : 16+sizes[0]]
		}
	}()
	return f
}

func (f *far) send(from, to netip.AddrPort, flags header.TCPFlags, ack uint32) {
	f.t.Helper()
	if _, err := f.tun.Write([][]byte{append(make([]byte, 16), segment(from, to, flags, ack)...)}, 16); err != nil {
		f.t.Fatal(err)
	}
}

// segment is a packet of TCP with nothing in it.
func segment(from, to netip.AddrPort, flags header.TCPFlags, ack uint32) []byte {
	b := make([]byte, 40)
	src, dst := tcpip.AddrFrom4(from.Addr().As4()), tcpip.AddrFrom4(to.Addr().As4())
	ip, tcp := header.IPv4(b), header.TCP(b[20:])
	ip.Encode(&header.IPv4Fields{TotalLength: 40, TTL: 64, Protocol: uint8(header.TCPProtocolNumber), SrcAddr: src, DstAddr: dst})
	ip.SetChecksum(^ip.CalculateChecksum())
	tcp.Encode(&header.TCPFields{SrcPort: from.Port(), DstPort: to.Port(), SeqNum: 7, AckNum: ack, DataOffset: 20, Flags: flags, WindowSize: 65535})
	tcp.SetChecksum(^tcp.CalculateChecksum(header.PseudoHeaderChecksum(header.TCPProtocolNumber, src, dst, 20)))
	return b
}

// comes waits for a packet of this computer that begins a connection with this address (or with any), or takes one. macOS has
// connections of its own all the time.
func (f *far) comes(to netip.Addr, flags header.TCPFlags, within time.Duration) header.IPv4 {
	for end := time.After(within); ; {
		select {
		case <-end:
			return nil
		case b := <-f.came:
			ip := header.IPv4(b)
			if b[0]>>4 == 4 && (!to.IsValid() || ip.DestinationAddress().As4() == to.As4()) && ip.Protocol() == uint8(header.TCPProtocolNumber) && header.TCP(ip.Payload()).Flags()&(header.TCPFlagSyn|header.TCPFlagAck) == flags {
				return ip
			}
		}
	}
}

func TestOnAMacNobodyComesIn(t *testing.T) {
	f := dig(t)
	l, err := net.Listen("tcp4", ":0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	at := netip.AddrPortFrom(f.r.own, uint16(l.Addr().(*net.TCPAddr).Port))
	stranger := netip.MustParseAddr("10.66.0.1")
	if err := run("", "/sbin/route", "-q", "-n", "add", "-inet", stranger.String()+"/32", "-interface", f.r.tunnel); err != nil {
		t.Fatal(err)
	}
	port := uint16(40000)
	isLetIn := func() bool {
		port++ // a new connection each time
		f.send(netip.AddrPortFrom(stranger, port), at, header.TCPFlagSyn, 0)
		return f.comes(stranger, header.TCPFlagSyn|header.TCPFlagAck, time.Second) != nil
	}
	if isLetIn() {
		t.Error("before anything goes into the tunnel, the other end comes in")
	}
	if err := f.m.take(f.r); err != nil {
		t.Fatal(err)
	}
	if isLetIn() {
		t.Error("the other end comes in")
	}

	// The answer to what this computer asks comes in.
	site := netip.MustParseAddrPort("198.51.100.7:80")
	done := make(chan error, 1)
	go func() {
		c, err := net.DialTimeout("tcp4", site.String(), 5*time.Second)
		if err == nil {
			_ = c.Close()
		}
		done <- err
	}()
	if ask := f.comes(site.Addr(), header.TCPFlagSyn, 4*time.Second); ask != nil {
		tcp := header.TCP(ask.Payload())
		f.send(site, netip.AddrPortFrom(f.r.own, tcp.SourcePort()), header.TCPFlagSyn|header.TCPFlagAck, tcp.SequenceNumber()+1)
	}
	if err := <-done; err != nil {
		t.Error("an answer does not come in: ", err)
	}

	// Without the rules it does come in. Otherwise this test would prove nothing.
	if err := run("", "/sbin/pfctl", "-a", anchor, "-F", "rules"); err != nil {
		t.Fatal(err)
	}
	if !isLetIn() {
		t.Error("the test does not see it when somebody comes in")
	}
}

// Another program of the system asks for the card, and does not get out there. This service does.
func TestOnAMacOnlyTheServiceGetsOut(t *testing.T) {
	f := dig(t)
	if err := f.m.take(f.r); err != nil {
		t.Fatal(err)
	}
	d := net.Dialer{Timeout: 8 * time.Second, Control: f.m.tie(f.r.card)}
	if c, err := d.Dial("tcp4", "1.1.1.1:443"); !errors.Is(err, unix.ECONNREFUSED) {
		t.Error("another program of the system gets out at the card: ", c, err)
	}
	if err := unix.Setegid(group); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = unix.Setegid(0) }()
	c, err := d.Dial("tcp4", "1.1.1.1:443")
	if err != nil {
		t.Fatal("the service does not get out at the card: ", err)
	}
	_ = c.Close()
}

// An address that is in no network of this computer: the other end could pretend to have it.
func TestOnAMacNobodyAnswersForAnotherNetwork(t *testing.T) {
	f := dig(t)
	if err := f.m.take(f.r); err != nil {
		t.Fatal(err)
	}
	const outside = "203.0.113.9" // the last one, and it has to come
	came := map[string]bool{}
	for _, address := range []string{"10.88.1.1", "192.168.222.1", "172.30.1.1", "100.99.1.1", outside} {
		if c, err := net.DialTimeout("tcp4", address+":80", 300*time.Millisecond); err == nil {
			t.Error("somebody answers at ", address)
			_ = c.Close()
		}
	}
	for !came[outside] {
		ip := f.comes(netip.Addr{}, header.TCPFlagSyn, 3*time.Second)
		if ip == nil {
			t.Fatal("nothing comes to the other end")
		}
		came[ip.DestinationAddress().String()] = true
	}
	for address := range came {
		if netip.MustParseAddr(address).IsPrivate() || address == "100.99.1.1" {
			t.Error("the other end is asked for ", address)
		}
	}
}

// The name servers of the network are still known while ours come first.
func TestOnAMacTheNameServersOfTheNetwork(t *testing.T) {
	f := dig(t)
	before := f.m.nameServers(f.r.card)
	if err := f.m.take(f.r); err != nil {
		t.Fatal(err)
	}
	if now := f.m.nameServers(f.r.card); len(before) == 0 || !slices.Equal(now, before) {
		t.Errorf("before %v, now %v", before, now)
	}
}

// The service ended before it knew its token: the next start gives it back all the same.
func TestOnAMacATokenThatNobodyHasKept(t *testing.T) {
	f := dig(t)
	c := exec.Command("/sbin/pfctl", "-E")
	if err := c.Run(); err != nil {
		t.Fatal(err)
	}
	pid := strconv.Itoa(c.Process.Pid)
	said, err := output("", "/sbin/pfctl", "-s", "References")
	if err != nil || tokenOf(pid) == "" {
		t.Fatalf("no token of %s: %v\n%s", pid, err, said)
	}
	next := &mac{left: filepath.Join(t.TempDir(), "firewall"), isLeft: true}
	if err := errors.Join(write(next.left, []byte(asked+pid)), next.release()); err != nil {
		t.Fatal(err)
	}
	if tokenOf(pid) != "" {
		t.Error("its token is still there")
	}
	// The one that is on has its own.
	if err := f.m.take(f.r); err != nil {
		t.Fatal(err)
	}
	if kept, err := os.ReadFile(f.m.left); err != nil || f.m.token == "" || string(kept) != f.m.token || !f.m.holds(f.r) {
		t.Errorf("%q, not %q: %v", kept, f.m.token, err)
	}
}

// Somebody deletes the folder of the service while the card is closed.
func TestOnAMacTheRulesGoWithoutTheFile(t *testing.T) {
	f := dig(t)
	for _, next := range []*mac{f.m, {left: f.m.left, isLeft: true}} { // "off", and the next start
		if err := f.m.take(f.r); err != nil {
			t.Fatal(err)
		}
		if said, err := output("", "/sbin/pfctl", "-a", anchor, "-s", "rules"); err != nil || !strings.Contains(said, "block") {
			t.Fatal("there are no rules, so this test would prove nothing: ", said, err)
		}
		if err := os.Remove(f.m.left); err != nil {
			t.Fatal(err)
		}
		if err := next.release(); err != nil {
			t.Error(err)
		}
		if said, err := output("", "/sbin/pfctl", "-a", anchor, "-s", "rules"); err == nil && strings.Contains(said, "block") {
			t.Error("the card is still closed: ", said)
		}
	}
}

func TestOnAMacSomebodyChangesIt(t *testing.T) {
	f := dig(t)
	if err := f.m.take(f.r); err != nil {
		t.Fatal(err)
	}
	for what, one := range map[string][]string{
		"the firewall is off": {"", "/sbin/pfctl", "-d"},
		"our rules are gone":  {"", "/sbin/pfctl", "-a", anchor, "-F", "rules"},
		"the names are gone":  {"remove " + names + "\n", "/usr/sbin/scutil"},
	} {
		if !f.m.holds(f.r) {
			t.Fatal("nobody has changed anything, and it does not hold")
		}
		if err := run(one[0], one[1], one[2:]...); err != nil {
			t.Fatal(err)
		}
		if f.m.holds(f.r) {
			t.Error("it does not notice: ", what)
		}
		if err := f.m.take(f.r); err != nil {
			t.Fatal(what, err)
		}
	}
	if !f.m.holds(f.r) {
		t.Error("it is not as before")
	}
}
