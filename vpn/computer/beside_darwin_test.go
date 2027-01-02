package computer

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os/exec"
	"os/user"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/checksum"
	"gvisor.dev/gvisor/pkg/tcpip/header"
)

// beside is somebody else in the network of this computer, as in the Wi-Fi of a café: a second network card, and at the
// other end of its cable the test itself.
type beside struct {
	t    *testing.T
	card net.Interface
	own  netip.Addr // of this computer there
	them netip.Addr
	fd   int
	came chan []byte
}

func sitDownBeside(t *testing.T) *beside {
	t.Helper()
	const card, cable, end = "bridge77", "feth77", "feth78"
	b := &beside{t: t, own: netip.MustParseAddr("192.168.177.1"), them: netip.MustParseAddr("192.168.177.2"), came: make(chan []byte, 1000)}
	t.Cleanup(func() {
		for _, name := range []string{card, cable, end} {
			_ = run("", "/sbin/ifconfig", name, "destroy")
		}
	})
	for _, line := range []string{
		cable + " create", end + " create", cable + " peer " + end, cable + " up", end + " up",
		card + " create", card + " addm " + cable, card + " inet " + b.own.String() + "/24 up",
	} {
		if err := run("", "/sbin/ifconfig", strings.Fields(line)...); err != nil {
			t.Fatal(err)
		}
	}
	i, err := net.InterfaceByName(card)
	if err != nil {
		t.Fatal(err)
	}
	b.card = *i
	for n := 0; n < 256; n++ {
		if b.fd, err = unix.Open("/dev/bpf"+strconv.Itoa(n), unix.O_RDWR|unix.O_CLOEXEC, 0); !errors.Is(err, unix.EBUSY) {
			break
		}
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = unix.Close(b.fd) })
	err = errors.Join(syscall.SetBpfInterface(b.fd, end), syscall.SetBpfHeadercmpl(b.fd, 1), syscall.SetBpfImmediate(b.fd, 1),
		syscall.SetBpfTimeout(b.fd, &syscall.Timeval{Usec: 200_000}))
	room, e := syscall.BpfBuflen(b.fd)
	if err = errors.Join(err, e); err != nil {
		t.Fatal(err)
	}
	go func() {
		for all := make([]byte, room); ; {
			n, err := unix.Read(b.fd, all)
			if err != nil && !errors.Is(err, unix.EINTR) {
				return
			}
			for at := 0; at+18 <= n; { // struct bpf_hdr: its time, the length here, the length there, its own length
				size, head := int(binary.LittleEndian.Uint32(all[at+8:])), int(binary.LittleEndian.Uint16(all[at+16:]))
				if at+head+size > n {
					break
				}
				b.came <- bytes.Clone(all[at+head : at+head+size])
				at += (head + size + 3) &^ 3
			}
		}
	}()
	return b
}

const ipv4, arp = 0x0800, 0x0806 // what a frame carries

// me is an address of a card that nobody has.
var me = net.HardwareAddr{0x02, 0, 0, 0, 0, 0x78}

func (b *beside) send(to net.HardwareAddr, kind uint16, what []byte) {
	b.t.Helper()
	frame := append(append(append([]byte{}, to...), me...), byte(kind>>8), byte(kind))
	if _, err := unix.Write(b.fd, append(frame, what...)); err != nil {
		b.t.Fatal(err)
	}
}

func (b *beside) sendIP(packet []byte) { b.send(b.card.HardwareAddr, ipv4, packet) }

// finds asks the whole network who has this address, and hears whether this computer says "I".
func (b *beside) finds(who netip.Addr) bool {
	ask := []byte{0, 1, 8, 0, 6, 4, 0, 1}
	ask = append(append(ask, me...), b.them.AsSlice()...)
	ask = append(append(ask, 0, 0, 0, 0, 0, 0), who.AsSlice()...)
	b.send(net.HardwareAddr{255, 255, 255, 255, 255, 255}, arp, ask)
	for end := time.After(time.Second); ; {
		select {
		case <-end:
			return false
		case f := <-b.came:
			if len(f) >= 42 && binary.BigEndian.Uint16(f[12:]) == arp && f[21] == 2 && bytes.Equal(f[28:32], who.AsSlice()) {
				return true
			}
		}
	}
}

// datagram is a packet of UDP.
func datagram(from, to netip.AddrPort, what []byte) []byte {
	b := make([]byte, 28+len(what))
	src, dst := tcpip.AddrFrom4(from.Addr().As4()), tcpip.AddrFrom4(to.Addr().As4())
	size := uint16(8 + len(what))
	ip, udp := header.IPv4(b), header.UDP(b[20:])
	ip.Encode(&header.IPv4Fields{TotalLength: uint16(len(b)), TTL: 64, Protocol: uint8(header.UDPProtocolNumber), SrcAddr: src, DstAddr: dst})
	ip.SetChecksum(^ip.CalculateChecksum())
	udp.Encode(&header.UDPFields{SrcPort: from.Port(), DstPort: to.Port(), Length: size})
	copy(b[28:], what)
	udp.SetChecksum(^checksum.Checksum(b[20:], header.PseudoHeaderChecksum(header.UDPProtocolNumber, src, dst, size)))
	return b
}

// pieces is a packet as a network brings it that is too narrow for it.
func pieces(packet []byte, size int) (all [][]byte) {
	ip := header.IPv4(packet)
	what, number := ip.Payload(), uint16(time.Now().UnixMicro()>>6)|1
	for at := 0; at < len(what); at += size {
		end := min(at+size, len(what))
		one := header.IPv4(append(make([]byte, 20), what[at:end]...))
		f := header.IPv4Fields{TotalLength: uint16(len(one)), ID: number, TTL: 64, Protocol: ip.Protocol(),
			SrcAddr: ip.SourceAddress(), DstAddr: ip.DestinationAddress(), FragmentOffset: uint16(at)}
		if end < len(what) {
			f.Flags = header.IPv4FlagMoreFragments
		}
		one.Encode(&f)
		one.SetChecksum(^one.CalculateChecksum())
		all = append(all, one)
	}
	return all
}

// forwarding makes this computer a router, as the sharing of its internet does, and the machines that build on it.
func forwarding(t *testing.T, is string) {
	t.Helper()
	before, err := output("", "/usr/sbin/sysctl", "-n", "net.inet.ip.forwarding")
	if err = errors.Join(err, run("", "/usr/sbin/sysctl", "-w", "net.inet.ip.forwarding="+is)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = run("", "/usr/sbin/sysctl", "-w", "net.inet.ip.forwarding="+strings.TrimSpace(before)) })
}

// Whoever shares the network with this computer neither finds its address in the tunnel nor gets a word into what goes on there.
func TestOnAMacSomebodyInTheSameNetwork(t *testing.T) {
	for what, is := range map[string]string{"a computer": "0", "a router": "1"} {
		t.Run(what, func(t *testing.T) {
			f, b := dig(t), sitDownBeside(t)
			forwarding(t, is)
			if err := f.m.take(f.r); err != nil {
				t.Fatal(err)
			}
			if !b.finds(b.own) {
				t.Fatal("it does not even find the address of the card, so this test would prove nothing")
			}
			if b.finds(f.r.own) {
				t.Error("it finds the address in the tunnel")
			}

			l, err := net.ListenPacket("udp4", ":0")
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = l.Close() }()
			port := uint16(l.LocalAddr().(*net.UDPAddr).Port)
			hears := func(to netip.Addr) bool {
				b.sendIP(datagram(netip.MustParseAddrPort("198.51.100.7:4433"), netip.AddrPortFrom(to, port), []byte("hello")))
				_ = l.SetReadDeadline(time.Now().Add(time.Second))
				_, _, err := l.ReadFrom(make([]byte, 64))
				return err == nil
			}
			if !hears(b.own) {
				t.Fatal("nothing comes to the address of the card, so this test would prove nothing")
			}
			if hears(f.r.own) {
				t.Error("a packet for the address in the tunnel comes to a program")
			}

			// A connection in the tunnel, and its answer from the wrong side.
			site := netip.MustParseAddrPort("198.51.100.7:80")
			done := make(chan error, 1)
			go func() {
				c, err := net.DialTimeout("tcp4", site.String(), 4*time.Second)
				if err == nil {
					_ = c.Close()
				}
				done <- err
			}()
			ask := f.comes(site.Addr(), header.TCPFlagSyn, 3*time.Second)
			if ask == nil {
				t.Fatal("the connection does not begin")
			}
			tcp := header.TCP(ask.Payload())
			to := netip.AddrPortFrom(f.r.own, tcp.SourcePort())
			b.sendIP(segment(site, to, header.TCPFlagSyn|header.TCPFlagAck, tcp.SequenceNumber()+1))
			select {
			case err := <-done:
				t.Error("the answer from the network counts as that of the website: ", err)
			case <-time.After(time.Second):
				f.send(site, to, header.TCPFlagSyn|header.TCPFlagAck, tcp.SequenceNumber()+1)
				if err := <-done; err != nil {
					t.Error("the one through the tunnel does not: ", err)
				}
			}

			// What macOS does by itself, without our rules.
			if err := run("", "/sbin/pfctl", "-a", anchor, "-F", "rules"); err != nil {
				t.Fatal(err)
			}
			t.Logf("macOS alone lets it come to a program: %v", hears(f.r.own))
		})
	}
}

// A false answer to a question for a name, from the network and not from the tunnel.
func TestOnAMacAFalseNameServer(t *testing.T) {
	f, b := dig(t), sitDownBeside(t)
	if err := f.m.take(f.r); err != nil {
		t.Fatal(err)
	}
	const lie = "203.0.113.66"
	for _, one := range []struct {
		what      string
		to        netip.Addr
		in, isFor bool
		from      uint16
		size      int
	}{
		{"for the address in the tunnel", f.r.own, true, false, 53, 1400},
		{"for the address of the card", b.own, true, false, 53, 1400},
		{"in pieces for the address in the tunnel", f.r.own, true, false, 53, 24},
		{"in pieces for the address of the card", b.own, true, false, 53, 24},
		{"from another port", b.own, true, false, 5353, 1400},
		{"through the tunnel", f.r.own, false, true, 53, 1400},
	} {
		name := "a" + strconv.FormatInt(time.Now().UnixNano(), 36) + ".example.org"
		said := make(chan string, 1)
		go func() {
			all, _ := output("", "/usr/bin/dscacheutil", "-q", "host", "-a", "name", name)
			said <- all
		}()
		ask, server, port := f.asks(name)
		if ask == nil {
			t.Fatal("nobody asks for the name: ", <-said)
		}
		packet := datagram(netip.AddrPortFrom(server.Addr(), one.from), netip.AddrPortFrom(one.to, port), answerTo(ask, lie))
		for _, piece := range pieces(packet, one.size) {
			if one.in {
				b.sendIP(piece)
			} else {
				f.sendIP(piece)
			}
		}
		isTaken := false
		select {
		case all := <-said:
			isTaken = strings.Contains(all, lie)
		case <-time.After(2 * time.Second):
		}
		if isTaken != one.isFor {
			t.Errorf("an answer %s: is it taken? %v", one.what, isTaken)
		}
	}
}

// Who asks past the tunnel hears the answer there: this service, and the program of ioGrid. Nobody else does.
func TestOnAMacAnAnswerPastTheTunnel(t *testing.T) {
	f, b := dig(t), sitDownBeside(t)
	if err := f.m.take(f.r); err != nil {
		t.Fatal(err)
	}
	hears := func(as func(int) error, id int) bool {
		if err := as(id); err != nil {
			t.Fatal(err)
		}
		l, err := net.ListenPacket("udp4", ":0")
		if err = errors.Join(err, as(0)); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = l.Close() }()
		to := netip.AddrPortFrom(b.own, uint16(l.LocalAddr().(*net.UDPAddr).Port))
		b.sendIP(datagram(netip.MustParseAddrPort("198.51.100.53:53"), to, []byte("hello")))
		_ = l.SetReadDeadline(time.Now().Add(time.Second))
		_, _, err = l.ReadFrom(make([]byte, 64))
		return err == nil
	}
	if hears(unix.Setegid, 0) {
		t.Error("any program hears it")
	}
	if !hears(unix.Setegid, group) {
		t.Error("the service does not hear it")
	}
	u, err := user.Lookup(provider)
	if err != nil {
		t.Skip("the program of ioGrid is not on this Mac: ", err)
	}
	if id, _ := strconv.Atoi(u.Uid); !hears(unix.Seteuid, id) {
		t.Error("the program of ioGrid does not hear it")
	}
}

// What a virtual machine sends in pieces, or a device that shares the internet of this computer, does not go past the tunnel
// as if it came from ioGrid's program.
func TestOnAMacPiecesOfAGuest(t *testing.T) {
	if _, err := user.Lookup(provider); err != nil {
		t.Skip("the program of ioGrid is not on this Mac: ", err)
	}
	f, b := dig(t), sitDownBeside(t)
	forwarding(t, "1")
	if err := f.m.take(f.r); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	look := exec.CommandContext(ctx, "/usr/sbin/tcpdump", "-n", "-l", "-i", f.r.card.name, "host", "198.51.100.7")
	var seen bytes.Buffer
	look.Stdout = &seen
	if err := look.Start(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Second)
	packet := datagram(netip.AddrPortFrom(b.them, 5000), netip.MustParseAddrPort("198.51.100.7:4433"), make([]byte, 1000))
	for _, piece := range pieces(packet, 504) {
		b.sendIP(piece)
	}
	_ = look.Wait()
	if seen.Len() > 0 {
		t.Errorf("it goes out at the card: %s", &seen)
	}
}

// A program of the person sends more than fits into the tunnel at once and gets as much, as in a game or a call. What nobody
// has asked for stays outside, whole or in pieces.
func TestOnAMacALargePacket(t *testing.T) {
	f := dig(t)
	if err := f.m.take(f.r); err != nil {
		t.Fatal(err)
	}
	site := netip.MustParseAddrPort("198.51.100.7:4433")
	c, err := net.DialUDP("udp4", nil, net.UDPAddrFromAddrPort(site))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	if _, err := c.Write(make([]byte, 3000)); err != nil {
		t.Fatal(err)
	}
	got := 0
	for end := time.After(3 * time.Second); got < 3008; {
		select {
		case <-end:
			t.Fatalf("%d of 3008 bytes go into the tunnel", got)
		case p := <-f.came:
			if ip := header.IPv4(p); p[0]>>4 == 4 && ip.DestinationAddress().As4() == site.Addr().As4() {
				got += len(ip.Payload())
			}
		}
	}
	open, err := net.ListenPacket("udp4", "0.0.0.0:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = open.Close() }()
	port := netip.AddrPortFrom(f.r.own, uint16(open.LocalAddr().(*net.UDPAddr).Port))
	send := func(to netip.AddrPort, length, size int, isBackward bool) {
		all := pieces(datagram(site, to, make([]byte, length)), size)
		if isBackward {
			slices.Reverse(all)
		}
		for _, piece := range all {
			f.sendIP(piece)
		}
	}
	comes := func(length int) error {
		_ = c.SetReadDeadline(time.Now().Add(time.Second))
		if n, err := c.Read(make([]byte, 10000)); err != nil || n != length {
			return fmt.Errorf("%d bytes, %v", n, err)
		}
		return nil
	}
	asked := c.LocalAddr().(*net.UDPAddr).AddrPort()
	// macOS gets the memory for the pieces when the first large packet comes, and that for the joined packets at the second
	// (xnu, pf_normalize_ip and pf_reassemble: PR_NOWAIT). Both are lost. Whoever sends such packets sends again.
	lost := 0
	for send(asked, 1200, 504, false); comes(1200) != nil; send(asked, 1200, 504, false) {
		if lost++; lost > 2 {
			t.Fatal("no answer in pieces comes")
		}
	}
	t.Logf("%d are lost before the first one comes", lost)
	for _, one := range []struct {
		name       string
		length     int
		size       int
		isBackward bool
	}{{"whole", 1200, 1400, false}, {"in pieces", 1200, 504, false}, {"larger than any packet", 9000, 1256, false}, {"from the last piece to the first", 3000, 1256, true}} {
		send(asked, one.length, one.size, one.isBackward)
		send(port, one.length, one.size, one.isBackward)
		if err := comes(one.length); err != nil {
			t.Errorf("an answer %s: %v", one.name, err)
		}
		_ = open.SetReadDeadline(time.Now().Add(time.Second))
		if n, _, err := open.ReadFrom(make([]byte, 10000)); err == nil {
			t.Errorf("nobody has asked for it, and %d bytes come in %s", n, one.name)
		}
	}
}

func (f *far) sendIP(packet []byte) {
	if _, err := f.tun.Write([][]byte{append(make([]byte, 16), packet...)}, 16); err != nil {
		f.t.Error(err)
	}
}

// asks waits for the question for the address of this name, and says where it comes from and goes to. All other questions
// get the answer that there is nothing: whoever hears nothing at all soon stops asking.
func (f *far) asks(name string) (question []byte, server netip.AddrPort, port uint16) {
	for end := time.After(20 * time.Second); ; {
		select {
		case <-end:
			return nil, server, 0
		case b := <-f.came:
			ip := header.IPv4(b)
			if b[0]>>4 != 4 || ip.Protocol() != uint8(header.UDPProtocolNumber) || header.UDP(ip.Payload()).DestinationPort() != 53 {
				continue
			}
			udp := header.UDP(ip.Payload())
			q := udp.Payload()
			end := bytes.IndexByte(q[min(len(q), 12):], 0) + 12 + 5
			if len(q) < end {
				continue
			}
			label, _, _ := strings.Cut(name, ".")
			server = netip.AddrPortFrom(netip.AddrFrom4(ip.DestinationAddress().As4()), 53)
			isIt := bytes.Contains(bytes.ToLower(q), []byte(label))
			if isIt && q[end-3] == 1 { // it may ask for several things, and the address is kind 1
				return q[:end], server, udp.SourcePort()
			}
			no := bytes.Clone(q[:end])
			copy(no[2:], []byte{0x81, 0x83, 0, 1, 0, 0, 0, 0, 0, 0})
			if isIt {
				no[3] = 0x80 // the name is there, this kind is not
			}
			f.sendIP(datagram(server, netip.AddrPortFrom(netip.AddrFrom4(ip.SourceAddress().As4()), udp.SourcePort()), no))
		}
	}
}

func answerTo(question []byte, address string) []byte {
	a := append([]byte{}, question...)
	copy(a[2:], []byte{0x81, 0x80, 0, 1, 0, 1, 0, 0, 0, 0})
	a = append(a, 0xc0, 12, 0, 1, 0, 1, 0, 0, 0, 60, 0, 4)
	return append(a, netip.MustParseAddr(address).AsSlice()...)
}
