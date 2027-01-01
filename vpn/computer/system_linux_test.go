package computer

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/google/nftables"
	"github.com/google/nftables/expr"
	nl "github.com/mdlayher/netlink"
	"github.com/vishvananda/netlink"
	"golang.org/x/sys/unix"
	"golang.zx2c4.com/wireguard/tun"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/checksum"
	"gvisor.dev/gvisor/pkg/tcpip/header"
)

// These change the network of a computer. Each makes one of its own, in which there is nothing but the test, and needs root
// for that: test/on-linux.sh runs them too.
//
//	internet --- net0 [router] --- eth0 [this computer] br0 --- c0 [a container]
//
// The internet answers at every address, and writes down each packet that comes to it.

const alone = "IN_A_NETWORK_OF_ITS_OWN"

// inItsOwn begins the test anew in that network, and does it there.
func inItsOwn(t *testing.T, test func(*ground)) {
	t.Helper()
	if os.Getenv(alone) != "" {
		// As on a strict Linux (Alpine, the family of Red Hat).
		for _, name := range []string{"all/rp_filter", "default/rp_filter", "all/forwarding"} {
			ok(t, os.WriteFile("/proc/sys/net/ipv4/conf/"+name, []byte("1"), 0o644))
		}
		test(newGround(t))
		return
	}
	if os.Geteuid() != 0 {
		t.Skip("only as root, in a network of its own")
	}
	self, err := os.Executable()
	ok(t, err)
	c := exec.Command(self, "-test.run=^"+t.Name()+"$", "-test.v", "-test.timeout=150s")
	c.Env = append(os.Environ(), alone+"=1", "DBUS_SYSTEM_BUS_ADDRESS=unix:path=/nowhere") // the names of this computer stay
	c.SysProcAttr = &syscall.SysProcAttr{Cloneflags: syscall.CLONE_NEWNET | syscall.CLONE_NEWNS}
	said, err := c.CombinedOutput()
	t.Logf("%s", said)
	if err != nil {
		t.Fail()
	}
}

func ok(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// elsewhere is another network than that of the computer.
type elsewhere int

func newElsewhere(t *testing.T) elsewhere {
	t.Helper()
	made := make(chan int)
	go func() {
		runtime.LockOSThread() // and never unlock: the thread ends here
		if err := unix.Unshare(unix.CLONE_NEWNET); err != nil {
			t.Error(err)
		}
		fd, err := unix.Open("/proc/thread-self/ns/net", unix.O_RDONLY|unix.O_CLOEXEC, 0)
		if err != nil {
			t.Error(err)
		}
		made <- fd
	}()
	return elsewhere(<-made)
}

func (e elsewhere) do(t *testing.T, what func() error) {
	t.Helper()
	done := make(chan error)
	go func() {
		runtime.LockOSThread()
		if err := unix.Setns(int(e), unix.CLONE_NEWNET); err != nil {
			done <- err
			return
		}
		done <- what()
	}()
	ok(t, <-done)
}

func put(name string, addresses ...string) error {
	l, err := netlink.LinkByName(name)
	if err != nil {
		return err
	}
	for _, a := range addresses {
		address, err := netlink.ParseAddr(a)
		if err != nil {
			return err
		}
		if address.IP.To4() == nil {
			address.Flags = unix.IFA_F_NODAD // it may be used at once
		}
		if err := netlink.AddrAdd(l, address); err != nil {
			return fmt.Errorf("%s: %w", a, err)
		}
	}
	return netlink.LinkSetUp(l)
}

func lead(to, router string) error {
	r := netlink.Route{Dst: network(netip.MustParsePrefix(to)), Gw: net.ParseIP(router)}
	return netlink.RouteAdd(&r)
}

// ground is the computer with its network.
type ground struct {
	t         *testing.T
	l         *linux
	names     names
	internet  elsewhere
	container elsewhere
	mu        sync.Mutex
	seen      []string // "tcp 192.168.77.2>198.51.100.7:80"
}

const (
	site    = "198.51.100.7:80"
	site6   = "[2001:db8:100::7]:80"
	dns     = "203.0.113.5:53"
	router  = "192.168.77.1"
	home4   = "192.168.77.2"
	home6   = "2001:db8:77::2"
	inside4 = "172.30.0.2"
)

func newGround(t *testing.T) *ground {
	t.Helper()
	g := &ground{t: t, internet: newElsewhere(t), container: newElsewhere(t)}
	dir := t.TempDir()
	g.names = namesAt(dir+"/resolv.conf", anotherVPN)
	g.l = &linux{names: &g.names}
	ok(t, put("lo"))
	pair := func(here, there string, to elsewhere) {
		ok(t, netlink.LinkAdd(&netlink.Veth{LinkAttrs: netlink.LinkAttrs{Name: here}, PeerName: there, PeerNamespace: netlink.NsFd(to)}))
	}
	pair("eth0", "net0", g.internet)
	g.internet.do(t, func() error {
		err := errors.Join(put("lo"), put("net0", router+"/24", "2001:db8:77::1/64"))
		for _, to := range []string{"198.51.100.0/24", "203.0.113.0/24", "2001:db8:100::/48"} {
			l, _ := netlink.LinkByName("lo")
			every := netlink.Route{Dst: network(netip.MustParsePrefix(to)), LinkIndex: l.Attrs().Index, Table: unix.RT_TABLE_LOCAL, Type: unix.RTN_LOCAL}
			if every.Dst.IP.To4() != nil {
				every.Scope = netlink.SCOPE_HOST
			}
			err = errors.Join(err, netlink.RouteAdd(&every))
		}
		// Somebody in the same network who wants to know the address in the tunnel.
		err = errors.Join(err, lead("10.66.77.77/32", home4))
		all, e := net.Listen("tcp", ":80")
		names, e2 := net.ListenPacket("udp4", dns)
		if err = errors.Join(err, e, e2); err != nil {
			return err
		}
		go answerAll(all)
		go func() {
			for b := make([]byte, 100); ; {
				n, from, err := names.ReadFrom(b)
				if err != nil {
					return
				}
				_, _ = names.WriteTo(b[:n], from)
			}
		}()
		return g.writeDown()
	})
	ok(t, put("eth0", home4+"/24", home6+"/64"))
	ok(t, errors.Join(lead("0.0.0.0/0", router), lead("::/0", "2001:db8:77::1")))

	ok(t, netlink.LinkAdd(&netlink.Bridge{LinkAttrs: netlink.LinkAttrs{Name: "br0"}}))
	ok(t, put("br0", "172.30.0.1/24"))
	pair("v0", "c0", g.container)
	v, err := netlink.LinkByName("v0")
	ok(t, err)
	b, err := netlink.LinkByName("br0")
	ok(t, err)
	ok(t, errors.Join(netlink.LinkSetMaster(v, b), put("v0")))
	g.container.do(t, func() error {
		return errors.Join(put("lo"), put("c0", inside4+"/24"), lead("0.0.0.0/0", "172.30.0.1"))
	})
	return g
}

// answerAll gives back what it gets.
func answerAll(l net.Listener) {
	for {
		c, err := l.Accept()
		if err != nil {
			return
		}
		go func() {
			_, _ = io.Copy(c, c)
			_ = c.Close() // now, and not when Go tidies up: our last packet would come in the middle of something else
		}()
	}
}

func (g *ground) writeDown() error {
	i, err := net.InterfaceByName("net0")
	if err != nil {
		return err
	}
	all := uint16(unix.ETH_P_ALL<<8 | unix.ETH_P_ALL>>8)
	s, err := unix.Socket(unix.AF_PACKET, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC, int(all))
	if err != nil {
		return err
	}
	if err := unix.Bind(s, &unix.SockaddrLinklayer{Protocol: all, Ifindex: i.Index}); err != nil {
		return err
	}
	go func() {
		for b := make([]byte, 4096); ; {
			n, from, err := unix.Recvfrom(s, b, 0)
			if err != nil {
				return
			}
			if l, is := from.(*unix.SockaddrLinklayer); is && l.Pkttype != unix.PACKET_OUTGOING {
				g.mu.Lock()
				g.seen = append(g.seen, lineOf(b[:n]))
				g.mu.Unlock()
			}
		}
	}()
	return nil
}

func lineOf(b []byte) string {
	var from, to tcpip.Address
	var proto uint8
	var rest []byte
	switch {
	case len(b) > 20 && b[0]>>4 == 4:
		ip := header.IPv4(b)
		from, to, proto, rest = ip.SourceAddress(), ip.DestinationAddress(), ip.Protocol(), b[ip.HeaderLength():]
	case len(b) > 40 && b[0]>>4 == 6:
		ip := header.IPv6(b)
		from, to, proto, rest = ip.SourceAddress(), ip.DestinationAddress(), ip.NextHeader(), b[40:]
	default:
		return "something else"
	}
	name := map[uint8]string{6: "tcp", 17: "udp"}[proto]
	if name == "" || len(rest) < 4 {
		return fmt.Sprintf("%d %s>%s", proto, from, to)
	}
	return fmt.Sprintf("%s %s>%s", name, from, net.JoinHostPort(to.String(), fmt.Sprint(int(rest[2])<<8|int(rest[3]))))
}

// at is what has come to the internet since the last question, where it contains what.
func (g *ground) at(what string) []string {
	time.Sleep(50 * time.Millisecond)
	g.mu.Lock()
	defer g.mu.Unlock()
	found := slices.DeleteFunc(slices.Clone(g.seen), func(line string) bool { return !strings.Contains(line, what) })
	g.seen = nil
	return found
}

// far is a tunnel whose other end is the test itself.
type far struct {
	r    routes
	tun  tun.Device
	came chan []byte
}

func (g *ground) dig(own string, turn int) *far {
	g.t.Helper()
	c, err := g.l.card()
	ok(g.t, err)
	f := &far{r: routes{own: netip.MustParseAddr(own), card: c, turn: turn}, came: make(chan []byte, 10000)}
	f.tun, err = g.l.tunnel(f.r.own, turn)
	ok(g.t, err)
	g.t.Cleanup(func() { _ = f.tun.Close() })
	f.r.tunnel, err = f.tun.Name()
	ok(g.t, err)
	go func() {
		n := f.tun.BatchSize()
		all, sizes := make([][]byte, n), make([]int, n)
		for {
			for i := range all {
				all[i] = make([]byte, 2048)
			}
			n, err := f.tun.Read(all, sizes, 16)
			if err != nil {
				return
			}
			for i := range n {
				f.came <- all[i][16 : 16+sizes[i]]
			}
		}
	}()
	return f
}

// segment is a packet of a connection.
func segment(from, to netip.AddrPort, flags header.TCPFlags, number, ack uint32, text string) []byte {
	b := append(make([]byte, 40), text...)
	src, dst := tcpip.AddrFrom4(from.Addr().As4()), tcpip.AddrFrom4(to.Addr().As4())
	ip, tcp := header.IPv4(b), header.TCP(b[20:])
	ip.Encode(&header.IPv4Fields{TotalLength: uint16(len(b)), TTL: 64, Protocol: uint8(header.TCPProtocolNumber), SrcAddr: src, DstAddr: dst})
	ip.SetChecksum(^ip.CalculateChecksum())
	tcp.Encode(&header.TCPFields{SrcPort: from.Port(), DstPort: to.Port(), SeqNum: number, AckNum: ack, DataOffset: 20, Flags: flags, WindowSize: 65535})
	sum := header.PseudoHeaderChecksum(header.TCPProtocolNumber, src, dst, uint16(len(tcp)))
	tcp.SetChecksum(^tcp.CalculateChecksum(checksum.Checksum([]byte(text), sum)))
	return b
}

func datagram(from, to netip.AddrPort, text string) []byte {
	b := append(make([]byte, 28), text...)
	ip, udp := header.IPv4(b), header.UDP(b[20:])
	ip.Encode(&header.IPv4Fields{TotalLength: uint16(len(b)), TTL: 64, Protocol: uint8(header.UDPProtocolNumber),
		SrcAddr: tcpip.AddrFrom4(from.Addr().As4()), DstAddr: tcpip.AddrFrom4(to.Addr().As4())})
	ip.SetChecksum(^ip.CalculateChecksum())
	udp.Encode(&header.UDPFields{SrcPort: from.Port(), DstPort: to.Port(), Length: uint16(len(udp))})
	return b
}

// send puts a packet of a connection into the tunnel, from the other end.
func (f *far) send(t *testing.T, from, to netip.AddrPort, flags header.TCPFlags, ack uint32) {
	t.Helper()
	if _, err := f.tun.Write([][]byte{append(make([]byte, 16), segment(from, to, flags, 7, ack, "")...)}, 16); err != nil {
		t.Fatal(err)
	}
}

// comes waits for a packet out of the computer whose line contains what, and whose flags are these when it is of TCP.
func (f *far) comes(what string, flags header.TCPFlags, within time.Duration) header.IPv4 {
	for end := time.After(within); ; {
		select {
		case <-end:
			return nil
		case b := <-f.came:
			if !strings.Contains(lineOf(b), what) {
				continue
			}
			ip := header.IPv4(b)
			if ip.Protocol() != uint8(header.TCPProtocolNumber) || header.TCP(ip.Payload()).Flags()&(header.TCPFlagSyn|header.TCPFlagAck) == flags {
				return ip
			}
		}
	}
}

// answers lets a connection to the site begin: it is the other end of the next one that comes.
func (f *far) answers(t *testing.T, want string) bool {
	t.Helper()
	return f.accepts(t, want) != nil
}

// accepts gives back how that connection began.
func (f *far) accepts(t *testing.T, want string) header.TCP {
	t.Helper()
	ask := f.comes(want, header.TCPFlagSyn, 3*time.Second)
	if ask == nil {
		return nil
	}
	tcp := header.TCP(ask.Payload())
	from := netip.AddrPortFrom(netip.AddrFrom4(ask.DestinationAddress().As4()), tcp.DestinationPort())
	to := netip.AddrPortFrom(netip.AddrFrom4(ask.SourceAddress().As4()), tcp.SourcePort())
	f.send(t, from, to, header.TCPFlagSyn|header.TCPFlagAck, tcp.SequenceNumber()+1)
	return tcp
}

// connects makes a connection through the tunnel.
func (f *far) connects(t *testing.T) net.Conn {
	t.Helper()
	made := make(chan net.Conn, 1)
	go func() {
		c, _ := call("tcp", site, nil)
		made <- c
	}()
	if !f.answers(t, "tcp "+f.r.own.String()+">"+site) {
		t.Fatal("no connection through the tunnel")
	}
	c := <-made
	if c == nil {
		t.Fatal("no connection through the tunnel")
	}
	return c
}

// ending is what a program hears that waits at its connection.
func ending(c net.Conn) error {
	_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, err := c.Read(make([]byte, 20))
	return err
}

// ended: a program that waits at its connection hears that it is gone. Some kernels cannot do that, as the small one of
// Alpine for arm64.
func ended(t *testing.T, c net.Conn) {
	t.Helper()
	nobody := &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 1}
	if errors.Is(netlink.SocketDestroy(nobody, nobody), unix.EOPNOTSUPP) {
		t.Log("this kernel cannot end a connection of somebody else")
		return
	}
	if err := ending(c); !errors.Is(err, unix.ECONNABORTED) {
		t.Error("a program waits at its connection of a tunnel that is gone: ", err)
	}
}

func call(network, to string, tie control) (net.Conn, error) {
	d := net.Dialer{Timeout: 2 * time.Second, Control: tie}
	return d.Dial(network, to)
}

func (g *ground) reaches(to string) bool {
	c, err := call("tcp", to, nil)
	if err == nil {
		_ = c.Close()
	}
	return err == nil
}

func (g *ground) take(f *far) {
	g.t.Helper()
	ok(g.t, g.l.take(f.r))
	if err := g.l.amiss(f.r); err != nil {
		g.t.Fatal("it is there, and does not hold: ", err)
	}
}

// state is everything in the system that could be another thing after the VPN.
func state(t *testing.T) string {
	t.Helper()
	routes, err := netlink.RouteListFiltered(netlink.FAMILY_ALL, &netlink.Route{Table: unix.RT_TABLE_UNSPEC}, netlink.RT_FILTER_TABLE)
	ok(t, err)
	rules, err := netlink.RuleList(netlink.FAMILY_ALL)
	ok(t, err)
	c, err := nftables.New()
	ok(t, err)
	tables, err := c.ListTables()
	ok(t, err)
	var all []string
	for _, r := range routes {
		all = append(all, r.String())
	}
	for _, r := range rules {
		all = append(all, r.String())
	}
	for _, one := range tables {
		all = append(all, one.Name)
	}
	// The system gives a card its own IPv6 address when it finds the time.
	all = slices.DeleteFunc(all, func(s string) bool { return strings.Contains(s, "fe80") || strings.Contains(s, "ff00") })
	slices.Sort(all)
	return strings.Join(all, "\n")
}

func TestEverythingGoesIntoTheTunnelOnLinux(t *testing.T) {
	inItsOwn(t, func(g *ground) {
		// A network may send narrower routes along (TunnelVision).
		ok(t, lead("198.51.100.0/24", router))
		before := state(t)
		for _, to := range []string{site, site6, dns} {
			c, err := call(map[bool]string{true: "udp", false: "tcp"}[strings.HasSuffix(to, ":53")], to, nil)
			if err != nil {
				t.Fatal("without the VPN it does not go out, so this test would prove nothing: ", err)
			}
			_, _ = c.Write([]byte("names"))
			if len(g.at(to)) == 0 {
				t.Fatal("the internet does not see what goes out, so this test would prove nothing: ", to)
			}
			_ = c.Close()
		}
		open, err := call("tcp", site, nil)
		ok(t, err)
		open6, err := call("tcp", site6, nil)
		ok(t, err)

		f := g.dig("10.66.77.77", 1)
		g.at("")
		g.take(f)

		t.Run("a connection", func(t *testing.T) {
			said := make(chan error, 1)
			go func() {
				c, err := call("tcp", site, nil)
				if err == nil {
					err = c.Close()
				}
				said <- err
			}()
			if !f.answers(t, "tcp 10.66.77.77>"+site) {
				t.Error("it is not in the tunnel")
			}
			if err := <-said; err != nil {
				t.Error("the answer does not come in: ", err)
			}
		})
		t.Run("a question for a name", func(t *testing.T) {
			for to, isIn := range map[string]bool{dns: true, router + ":53": false} {
				c, err := call("udp", to, nil)
				ok(t, err)
				for range 3 {
					_, err = c.Write([]byte("names"))
					time.Sleep(20 * time.Millisecond)
				}
				if got := f.comes(">"+to, 0, time.Second) != nil; got != isIn {
					t.Errorf("%s in the tunnel: %v", to, got)
				}
				if !isIn && err == nil {
					t.Error("the program does not hear that the router may not be asked")
				}
			}
		})
		t.Run("IPv6", func(t *testing.T) {
			begun := time.Now()
			if g.reaches(site6) || time.Since(begun) > time.Second {
				t.Errorf("it goes out, or the program waits: %s", time.Since(begun))
			}
			bound := net.Dialer{Timeout: 2 * time.Second, LocalAddr: &net.TCPAddr{IP: net.ParseIP(home6)}}
			if c, err := bound.Dial("tcp", site6); err == nil {
				_ = c.Close()
				t.Error("a program that takes the address of the card goes out")
			}
		})
		t.Run("a program that chooses the card", func(t *testing.T) {
			for what, do := range map[string]func(int) error{
				"by its name":    func(fd int) error { return unix.BindToDevice(fd, "eth0") },
				"by its address": func(fd int) error { return unix.Bind(fd, &unix.SockaddrInet4{Addr: netip.MustParseAddr(home4).As4()}) },
			} {
				if c, err := call("tcp", site, func(_, _ string, s syscall.RawConn) error {
					var err error
					out := s.Control(func(fd uintptr) { err = do(int(fd)) })
					return errors.Join(out, err)
				}); err == nil {
					_ = c.Close()
					t.Error("it goes out: ", what)
				}
			}
		})
		t.Run("connections from before end", func(t *testing.T) {
			for _, c := range []net.Conn{open, open6} {
				_, _ = c.Write([]byte("still here?"))
				_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
				if _, err := c.Read(make([]byte, 20)); !errors.Is(err, unix.ECONNRESET) && !errors.Is(err, unix.EPERM) && !errors.Is(err, unix.ENETUNREACH) && !errors.Is(err, unix.EHOSTUNREACH) && !errors.Is(err, unix.EACCES) {
					t.Errorf("%s: %v", c.RemoteAddr(), err)
				}
			}
		})
		if past := slices.DeleteFunc(g.at(""), isOfTheNetwork); len(past) > 0 {
			t.Error("the internet has seen: ", past)
		}
		t.Run("the local network", func(t *testing.T) {
			if !g.reaches(router + ":80") {
				t.Error("the router is not there any more")
			}
		})
		t.Run("our own socket", func(t *testing.T) {
			c, err := call("tcp", site, g.l.tie(f.r.card))
			ok(t, err)
			_ = c.Close()
			if len(g.at("tcp "+home4+">"+site)) == 0 {
				t.Error("it went another way")
			}
		})

		over := f.connects(t)
		_ = f.tun.Close() // as in Engine.down
		g.at("")
		ok(t, g.l.release())
		ended(t, over)
		if seen := g.at(f.r.own.String()); len(seen) > 0 {
			t.Error("the network sees where the connections of the tunnel went: ", seen)
		}
		if after := state(t); after != before {
			t.Errorf("something has stayed.\nbefore:\n%s\nafter:\n%s", before, after)
		}
		if !g.reaches(site) || !g.reaches(site6) {
			t.Error("the internet does not come back")
		}
	})
}

// isOfTheNetwork: two computers that stand side by side find each other so.
func isOfTheNetwork(line string) bool {
	return line == "something else" || strings.HasPrefix(line, "58 ") || strings.HasPrefix(line, "0 ") || strings.HasPrefix(line, "2 ")
}

func TestNobodyComesInOnLinux(t *testing.T) {
	inItsOwn(t, func(g *ground) {
		l, err := net.Listen("tcp4", ":0")
		ok(t, err)
		defer func() { _ = l.Close() }()
		f := g.dig("10.66.77.77", 1)
		at := netip.AddrPortFrom(f.r.own, uint16(l.Addr().(*net.TCPAddr).Port))
		port := uint16(40000)
		knocks := func() bool {
			port++ // a new connection each time
			f.send(t, netip.AddrPortFrom(netip.MustParseAddr("198.51.100.9"), port), at, header.TCPFlagSyn, 0)
			return f.comes(">198.51.100.9:", header.TCPFlagSyn|header.TCPFlagAck, time.Second) != nil
		}
		if knocks() {
			t.Error("before anything goes into the tunnel, the other end comes in")
		}
		g.take(f)
		if knocks() {
			t.Error("the other end comes in")
		}
		beside := func() (in bool) {
			g.internet.do(t, func() error {
				c, err := net.DialTimeout("tcp", at.String(), time.Second)
				if in = err == nil; in {
					_ = c.Close()
				}
				return nil
			})
			return in
		}
		if beside() {
			t.Error("somebody in the same network finds the address in the tunnel")
		}

		// Without the rules they do come in. Otherwise this test would prove nothing.
		g.l.fire.conn.FlushTable(ourTable)
		ok(t, g.l.fire.conn.Flush())
		if !knocks() {
			t.Error("the test does not see it when somebody comes in")
		}
		if !beside() {
			t.Error("the test does not see it when somebody in the same network comes in")
		}
	})
}

// forge: somebody in the same network, or its router, sends a packet with a sender that is not his.
func (g *ground) forge(packet []byte) {
	g.t.Helper()
	to := header.IPv4(packet).DestinationAddress().As4()
	g.internet.do(g.t, func() error {
		s, err := unix.Socket(unix.AF_INET, unix.SOCK_RAW|unix.SOCK_CLOEXEC, unix.IPPROTO_RAW)
		if err != nil {
			return err
		}
		defer func() { _ = unix.Close(s) }()
		return unix.Sendto(s, packet, 0, &unix.SockaddrInet4{Addr: to})
	})
}

// CVE-2019-14899: he sends as a website, and has even the right numbers.
func TestNobodySpeaksIntoAConnectionOnLinux(t *testing.T) {
	inItsOwn(t, func(g *ground) {
		asDocker(t)
		g.internet.do(t, func() error { return lead(inside4+"/32", home4) })
		f := g.dig("10.66.77.77", 1)
		g.take(f)
		from, nameServer := netip.MustParseAddrPort(site), netip.MustParseAddrPort("1.1.1.1:53")
		type talk struct {
			net.Conn
			to        netip.AddrPort
			next, ack uint32
		}
		begin := func(to func() (net.Conn, error)) *talk {
			t.Helper()
			made := make(chan net.Conn, 1)
			go func() {
				c, _ := to()
				made <- c
			}()
			ask := f.accepts(t, "tcp "+f.r.own.String()+">"+site)
			c := <-made
			if ask == nil || c == nil {
				t.Fatal("no connection through the tunnel")
			}
			return &talk{c, netip.AddrPortFrom(f.r.own, ask.SourcePort()), 8, ask.SequenceNumber() + 1}
		}
		ours := begin(func() (net.Conn, error) { return call("tcp", site, nil) })
		theirs := begin(func() (c net.Conn, err error) {
			g.container.do(t, func() error { c, err = call("tcp", site, nil); return nil })
			return c, err
		})
		const word = "from somebody else"
		hears := func(c net.Conn) bool {
			b := make([]byte, 100)
			_ = c.SetReadDeadline(time.Now().Add(time.Second))
			n, _ := c.Read(b)
			return string(b[:n]) == word
		}
		says := func(c *talk, to netip.AddrPort) bool {
			g.forge(segment(from, to, header.TCPFlagAck|header.TCPFlagPsh, c.next, c.ack, word))
			heard := hears(c)
			if heard {
				c.next += uint32(len(word))
			}
			return heard
		}
		// At the container's own address he gets nowhere, with or without us: the system gives such a packet another port,
		// because it knows the pair already.
		ways := map[string]func() bool{
			"into a connection":                  func() bool { return says(ours, ours.to) },
			"into the connection of a container": func() bool { return says(theirs, theirs.to) },
			"as the answer about a name": func() bool {
				c, err := call("udp", nameServer.String(), nil)
				ok(t, err)
				defer func() { _ = c.Close() }()
				_, err = c.Write([]byte("names"))
				ok(t, err)
				g.forge(datagram(nameServer, netip.AddrPortFrom(f.r.own, c.LocalAddr().(*net.UDPAddr).AddrPort().Port()), word))
				return hears(c)
			},
			// dnsmasq and others ask from a socket without an address, and that one hears at every address of the computer.
			"as the answer about a name, at the address of the card": func() bool {
				c, err := net.ListenUDP("udp4", nil)
				ok(t, err)
				defer func() { _ = c.Close() }()
				_, err = c.WriteToUDPAddrPort([]byte("names"), nameServer)
				ok(t, err)
				g.forge(datagram(nameServer, netip.AddrPortFrom(netip.MustParseAddr(home4), c.LocalAddr().(*net.UDPAddr).AddrPort().Port()), word))
				return hears(c)
			},
		}
		for what, comes := range ways {
			if comes() {
				t.Error("somebody in the same network speaks ", what)
			}
		}
		// Without the rules he does. Otherwise this test would prove nothing.
		g.l.fire.conn.FlushTable(ourTable)
		ok(t, g.l.fire.conn.Flush())
		for _, name := range []string{"all", "eth0"} {
			ok(t, os.WriteFile("/proc/sys/net/ipv4/conf/"+name+"/rp_filter", []byte("0"), 0o644))
		}
		for what, comes := range ways {
			if !comes() {
				t.Error("the test does not see it when somebody speaks ", what)
			}
		}
	})
}

// Nobody in the same network finds out which address this computer has in the tunnel, by asking around for all of them.
func TestNobodyFindsTheAddressOnLinux(t *testing.T) {
	inItsOwn(t, func(g *ground) {
		asks := func(address string) (answered bool) {
			g.internet.do(t, func() error {
				way := netlink.Route{Dst: network(netip.MustParsePrefix(address + "/32")), Gw: net.ParseIP(home4)}
				_ = netlink.RouteDel(&way) // he may know it already (newGround)
				l, err := netlink.LinkByName("net0")
				if err != nil {
					return err
				}
				beside := netlink.Route{Dst: way.Dst, LinkIndex: l.Attrs().Index, Scope: netlink.SCOPE_LINK}
				if err := netlink.RouteReplace(&beside); err != nil {
					return err
				}
				c, err := net.Dial("udp", address+":9")
				if err != nil {
					return err
				}
				_, _ = c.Write([]byte("x"))
				_ = c.Close()
				time.Sleep(500 * time.Millisecond)
				all, err := netlink.NeighList(l.Attrs().Index, netlink.FAMILY_V4)
				for _, n := range all {
					if n.IP.String() == address {
						answered = answered || len(n.HardwareAddr) > 0
						err = errors.Join(err, netlink.NeighDel(&n))
					}
				}
				return err
			})
			return answered
		}
		f := g.dig("10.66.77.77", 1)
		if asks("10.66.77.77") {
			t.Error("this computer tells its address in the tunnel before it is on")
		}
		g.take(f)
		g.dig("10.66.88.88", 2)
		for _, address := range []string{"10.66.77.77", "10.66.88.88"} {
			if asks(address) {
				t.Error("this computer tells its address in the tunnel: ", address)
			}
		}
		if !asks(home4) {
			t.Error("the test does not see an answer")
		}
		g.l.fire.conn.FlushTable(arpTable)
		ok(t, g.l.fire.conn.Flush())
		if !asks("10.66.77.77") {
			t.Error("without the rules it does not tell it either, so this test proves nothing")
		}
	})
}

// This computer is an exit of ioGrid too: those who go out here have addresses beside ours.
func TestBesideAnExitOnLinux(t *testing.T) {
	inItsOwn(t, func(g *ground) {
		f := g.dig("10.66.77.77", 1)
		g.take(f)
		exit, err := tun.CreateTUN(exits, 1420) // ioGrid's program starts only now
		ok(t, err)
		defer func() { _ = exit.Close() }()
		ok(t, put(exits, "10.66.0.1/16"))
		if g.l.holds(f.r) {
			t.Error("it does not notice the exit")
		}
		g.take(f)
		_ = f.connects(t).Close()
		c, err := call("udp", "1.1.1.1:53", nil)
		ok(t, err)
		defer func() { _ = c.Close() }()
		_, err = c.Write([]byte("names"))
		if f.comes("udp 10.66.77.77>1.1.1.1:53", 0, time.Second) == nil {
			t.Error("a question for a name is not in the tunnel: ", err)
		}
		for _, to := range []string{site, "1.1.1.1:53"} {
			guest := segment(netip.MustParseAddrPort("10.66.5.5:40000"), netip.MustParseAddrPort(to), header.TCPFlagSyn, 7, 0, "")
			_, err = exit.Write([][]byte{append(make([]byte, 16), guest...)}, 16)
			ok(t, err)
			if len(g.at("tcp 10.66.5.5>"+to)) == 0 {
				t.Error("somebody who goes out here does not get to ", to)
			}
		}
	})
}

// The person has a rule that sends every question for a name somewhere else.
func TestTheirRuleForNamesOnLinux(t *testing.T) {
	inItsOwn(t, func(g *ground) {
		c, err := nftables.New()
		ok(t, err)
		theirs := c.AddTable(&nftables.Table{Name: "theirs", Family: nftables.TableFamilyIPv4})
		out := c.AddChain(&nftables.Chain{Name: "out", Table: theirs, Type: nat, Hooknum: nftables.ChainHookOutput, Priority: nftables.ChainPriorityNATDest})
		asks := func(server string) (said string) {
			c.FlushChain(out)
			for _, proto := range []byte{unix.IPPROTO_UDP, unix.IPPROTO_TCP} {
				c.AddRule(&nftables.Rule{Table: theirs, Chain: out, Exprs: then(port(proto, 2, 53), rule{
					&expr.Immediate{Register: 1, Data: netip.MustParseAddr(server).AsSlice()},
					&expr.NAT{Type: expr.NATTypeDestNAT, Family: unix.NFPROTO_IPV4, RegAddrMin: 1},
				})})
			}
			ok(t, c.Flush())
			for _, network := range []string{"udp", "tcp"} {
				if q, err := call(network, "1.1.1.1:53", nil); err == nil {
					_, _ = q.Write([]byte("names"))
					_ = q.SetReadDeadline(time.Now().Add(time.Second))
					b := make([]byte, 20)
					n, _ := q.Read(b)
					_ = q.Close()
					said += string(b[:n])
				}
			}
			return said
		}
		asks(router)
		if seen := g.at(">" + router + ":53"); len(seen) < 2 {
			t.Fatal("without the VPN their rule does nothing, so this test would prove nothing: ", seen)
		}
		g.take(g.dig("10.66.77.77", 1))
		g.at("")
		asks(router)
		if seen := slices.DeleteFunc(g.at(":53"), isOfTheNetwork); len(seen) > 0 { // an address can have ":53" in it as well
			t.Error("a question for a name goes out at the card: ", seen)
		}
		// Their own name server in a container of this computer answers as before.
		g.container.do(t, func() error {
			l, err := net.Listen("tcp4", ":53")
			if err == nil {
				go answerAll(l)
			}
			return err
		})
		if said := asks(inside4); said != "names" {
			t.Errorf("their name server in a container says %q", said)
		}
	})
}

// What ioGrid's program sends goes out at the card, as a service of the system and as one of a person.
func TestTheProgramOfIoGridGoesItsOwnWayOnLinux(t *testing.T) {
	inItsOwn(t, func(g *ground) {
		const account = 47111
		accounts := t.TempDir() + "/passwd"
		ok(t, os.WriteFile(accounts, []byte("root:x:0:0::/root:/bin/sh\niogrid:x:47111:47111::/:/bin/false\n"), 0o644))
		ok(t, errors.Join(unix.Mount("", "/", "", unix.MS_REC|unix.MS_PRIVATE, ""), unix.Mount(accounts, "/etc/passwd", "", unix.MS_BIND, "")))
		folder := groupsDir + "system.slice/iogridd.service"
		groupError := os.Mkdir(folder, 0o755)
		if groupError == nil {
			defer func() { _ = os.Remove(folder) }()
		}
		f := g.dig("10.66.77.77", 1)
		g.take(f)

		asks := func(how *syscall.SysProcAttr) ([]byte, error) {
			c := exec.Command("/proc/self/exe", "-test.run=^TestSomebodyAsks$", "-test.v")
			c.Env, c.SysProcAttr = append(os.Environ(), "ASKS=1"), how
			g.at("")
			return c.CombinedOutput()
		}
		goesOut := func(who string, how *syscall.SysProcAttr) {
			t.Helper()
			if said, err := asks(how); err != nil {
				t.Errorf("%s: %s", who, said)
			}
			if seen := g.at(">" + site); len(seen) == 0 || !strings.HasPrefix(seen[0], "tcp "+home4+">") {
				t.Errorf("%s: %s", who, seen)
			}
		}
		staysIn := func(who string, number uint32) {
			t.Helper()
			said, err := asks(&syscall.SysProcAttr{Credential: &syscall.Credential{Uid: number, Gid: number}})
			if seen := g.at(">" + site); err == nil || len(seen) > 0 {
				t.Errorf("%s goes past the tunnel: %s, %s", who, seen, said)
			}
		}
		staysIn("another account", 47112)
		its := &syscall.Credential{Uid: account, Gid: account}
		if groupError != nil {
			goesOut("its account", &syscall.SysProcAttr{Credential: its})
			t.Skip("no service here: ", groupError)
		}
		staysIn("who has its number and no more, as a container can", account)
		group, err := os.Open(folder)
		ok(t, err)
		goesOut("its service", &syscall.SysProcAttr{Credential: its, UseCgroupFD: true, CgroupFD: int(group.Fd())})
		goesOut("its service under another account", &syscall.SysProcAttr{UseCgroupFD: true, CgroupFD: int(group.Fd())})
		if !g.l.holds(f.r) {
			t.Error("it does not hold any more")
		}
		ok(t, os.Remove(folder))
		if g.l.holds(f.r) {
			t.Error("it does not notice that the service has another number now")
		}
	})
}

func TestSomebodyAsks(t *testing.T) {
	if os.Getenv("ASKS") == "" {
		t.Skip("another test starts it")
	}
	for network, to := range map[string]string{"tcp": site, "udp": dns} {
		c, err := call(network, to, nil)
		ok(t, err)
		_, _ = c.Write([]byte("hello"))
		_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
		if _, err = c.Read(make([]byte, 5)); err != nil {
			t.Fatal(to, ": ", err)
		}
	}
}

// asDocker lets the container out as Docker does it.
func asDocker(t *testing.T) {
	t.Helper()
	c, err := nftables.New()
	ok(t, err)
	others := c.AddTable(&nftables.Table{Name: "docker", Family: nftables.TableFamilyIPv4})
	post := c.AddChain(&nftables.Chain{Name: "post", Table: others, Type: nftables.ChainTypeNAT, Hooknum: nftables.ChainHookPostrouting, Priority: nftables.ChainPriorityNATSource})
	c.AddRule(&nftables.Rule{Table: others, Chain: post, Exprs: then(saddr(expr.CmpOpEq, netip.MustParseAddr(inside4).AsSlice()), rule{&expr.Masq{}})})
	ok(t, c.Flush())
}

func TestAContainerGoesIntoTheTunnelOnLinux(t *testing.T) {
	inItsOwn(t, func(g *ground) {
		asDocker(t)
		asks := func(network, to string) (err error) {
			g.container.do(t, func() error {
				var c net.Conn
				if c, err = net.DialTimeout(network, to, 2*time.Second); err == nil {
					_, _ = c.Write([]byte("names"))
					_ = c.Close()
				}
				return nil
			})
			return err
		}
		if err := asks("tcp", site); err != nil {
			t.Fatal("without the VPN the container does not go out, so this test would prove nothing: ", err)
		}
		f := g.dig("10.66.77.77", 1)
		g.take(f)
		g.at("")
		said := make(chan error)
		go func() { said <- asks("tcp", site) }()
		if !f.answers(t, "tcp 10.66.77.77>"+site) {
			t.Error("it is not in the tunnel")
		}
		if err := <-said; err != nil {
			t.Error("the answer does not come back: ", err)
		}
		_ = asks("udp", router+":53")
		if f.comes("udp 10.66.77.77>1.1.1.1:53", 0, time.Second) == nil {
			t.Error("its question for a name is not in the tunnel")
		}
		if past := slices.DeleteFunc(g.at(""), isOfTheNetwork); len(past) > 0 {
			t.Error("the internet has seen: ", past)
		}
	})
}

func TestTheNextTunnelTakesOverOnLinux(t *testing.T) {
	inItsOwn(t, func(g *ground) {
		one := g.dig("10.66.77.77", 1)
		g.take(one)
		done := make(chan int)
		stop := make(chan struct{})
		go func() { // somebody who sends all the time
			n := 0
			for {
				select {
				case <-stop:
					done <- n
					return
				default:
				}
				if c, err := call("udp", "203.0.113.5:4444", nil); err == nil {
					if _, err := c.Write([]byte("here")); err == nil {
						n++
					}
					_ = c.Close()
				}
			}
		}()
		over := one.connects(t)
		g.at("")
		two := g.dig("10.66.88.88", 2)
		g.take(two)
		ended(t, over)
		over = two.connects(t)
		ok(t, g.l.take(two.r))
		if err := ending(over); !errors.Is(err, os.ErrDeadlineExceeded) {
			t.Error("a connection of this tunnel ends: ", err)
		}
		if two.comes("udp 10.66.88.88>203.0.113.5:4444", 0, time.Second) == nil {
			t.Error("nothing goes into the next one")
		}
		_ = one.tun.Close()
		time.Sleep(200 * time.Millisecond)
		if !g.l.holds(two.r) {
			t.Error("the next one does not hold when the one before is gone")
		}
		close(stop)
		if n := <-done; n < 100 {
			t.Error("the sender has sent too little for a proof: ", n)
		}
		if past := slices.DeleteFunc(g.at(""), isOfTheNetwork); len(past) > 0 {
			t.Error("the internet has seen: ", past[0], len(past))
		}
	})
}

// The process ends without a word, and the next one starts.
func TestTheInternetComesBackWithoutUsOnLinux(t *testing.T) {
	inItsOwn(t, func(g *ground) {
		before := state(t)
		f := g.dig("10.66.77.77", 1)
		g.take(f)
		if g.reaches(site) {
			t.Fatal("it is not closed, so this test would prove nothing")
		}
		// What the system does with what hangs on a process that has gone.
		name, err := f.tun.Name()
		ok(t, err)
		ok(t, g.l.fire.conn.CloseLasting())
		_ = f.tun.Close()
		for range 200 { // this process still holds the card until its last read has ended
			if _, err := net.InterfaceByName(name); err != nil {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if !g.reaches(site) {
			t.Error("without the process there is no internet")
		}
		next, err := thisSystem("")
		ok(t, err)
		next.(*linux).names = g.l.names
		ok(t, next.release())
		if after := state(t); after != before {
			t.Errorf("something has stayed.\nbefore:\n%s\nafter:\n%s", before, after)
		}
		if !isThere(g.names.conf) {
			return
		}
		t.Error("our file with the name servers has stayed")
	})
}

func TestSomebodyChangesSomethingOnLinux(t *testing.T) {
	inItsOwn(t, func(g *ground) {
		f := g.dig("10.66.77.77", 1)
		g.take(f)
		theirs := netlink.NewRule()
		theirs.Priority, theirs.Table = 100, unix.RT_TABLE_MAIN
		card, err := netlink.LinkByName("eth0")
		ok(t, err)
		address, err := netlink.ParseAddr("192.168.77.3/24")
		ok(t, err)
		for what, do := range map[string]func() error{
			"a rule is gone": func() error {
				all, err := ourRules()
				return errors.Join(err, netlink.RuleDel(&all[0]))
			},
			"a route is gone": func() error {
				all, err := ourRoutes()
				return errors.Join(err, netlink.RouteDel(&all[0]))
			},
			"the card has another address": func() error { return netlink.AddrAdd(card, address) },
			"the file with the name servers": func() error {
				return os.WriteFile(g.names.conf, []byte("nameserver 192.168.77.1\n"), 0o644)
			},
		} {
			if !g.l.holds(f.r) {
				t.Fatal("nobody has changed anything, and it does not hold; before: ", what)
			}
			ok(t, do())
			if g.l.holds(f.r) {
				t.Error("it does not notice: ", what)
			}
			if err := g.l.take(f.r); err != nil {
				t.Fatal(what, ": ", err)
			}
		}
		// Nobody else can change our table.
		c, err := nftables.New()
		ok(t, err)
		c.DelTable(ourTable)
		if c.Flush() == nil {
			t.Error("another program can take our table away")
		}
		// Somebody whose rules come before ours leads the computer past the tunnel. We do not say that it is on.
		ok(t, netlink.RuleAdd(theirs))
		if g.l.holds(f.r) {
			t.Error("it does not notice another VPN")
		}
		if err := g.l.take(f.r); problem(err) != NoWayBeside {
			t.Error(err)
		}
	})
}

func TestAnotherVPNIsThereOnLinux(t *testing.T) {
	inItsOwn(t, func(g *ground) {
		other := &netlink.Wireguard{LinkAttrs: netlink.LinkAttrs{Name: "wg0"}}
		if err := netlink.LinkAdd(other); err != nil {
			t.Skip("this Linux has no WireGuard of its own: ", err)
		}
		ok(t, put("wg0", "10.9.0.2/32"))
		theirs := &netlink.Route{Dst: network(netip.MustParsePrefix("0.0.0.0/1")), LinkIndex: other.Attrs().Index}
		ok(t, netlink.RouteAdd(theirs))
		before := state(t)
		if _, err := g.l.tunnel(netip.MustParseAddr("10.66.77.77"), 1); problem(err) != NoWayBeside {
			t.Error(err)
		}
		ok(t, netlink.RouteDel(theirs))
		f := g.dig("10.66.77.77", 1)
		ok(t, netlink.RouteAdd(theirs))
		var err error
		f.r.card, err = g.l.card()
		ok(t, err)
		if err := g.l.take(f.r); problem(err) != NoWayBeside {
			t.Error(err)
		}
		_ = f.tun.Close()
		ok(t, g.l.release())
		if after := state(t); after != before {
			t.Errorf("something of theirs has changed.\nbefore:\n%s\nafter:\n%s", before, after)
		}
	})
}

func TestTheFirewallHearsEachRefusalOnLinux(t *testing.T) {
	inItsOwn(t, func(g *ground) {
		f := &g.l.fire
		ok(t, f.put(closed{account: -1}))
		// More answers than questions, as with Linux 5.14.
		ask := nl.Message{Header: nl.Header{Type: unix.NFNL_SUBSYS_NFTABLES<<8 | unix.NFT_MSG_GETGEN, Flags: nl.Request | nl.Acknowledge}, Data: make([]byte, 4)}
		for range 3 {
			_, err := f.line.SendMessages([]nl.Message{ask})
			ok(t, err)
		}
		for range 20 {
			ok(t, f.put(closed{account: -1}))
			ok(t, f.stands())
			if f.put(closed{account: -1, own: netip.MustParseAddr("10.66.77.77"), inside: []string{strings.Repeat("no such name", 20)}}) == nil {
				t.Fatal("the system refused, and nobody heard it")
			}
			ok(t, f.stands())
		}
	})
}

func TestTheChangesAreHeardOnLinux(t *testing.T) {
	inItsOwn(t, func(g *ground) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		heard := g.l.changes(ctx)
		time.Sleep(1500 * time.Millisecond)
		select {
		case <-heard:
		default:
		}
		ok(t, lead("203.0.113.0/24", router))
		select {
		case <-heard:
		case <-time.After(3 * time.Second):
			t.Error("nobody says that there is another route")
		}
	})
}
