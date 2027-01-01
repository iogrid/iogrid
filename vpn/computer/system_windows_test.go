package computer

import (
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tailscale/wf"
	"golang.org/x/sys/windows"
	"golang.zx2c4.com/wireguard/tun"
	"golang.zx2c4.com/wireguard/windows/tunnel/winipcfg"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/header"
)

// A pipe has no folder.
func socketIn(folder string) string {
	return `\\.\pipe\iogrid-vpn-test` + strings.NewReplacer(`\`, "-", ":", "-").Replace(folder)
}

// Those with this name change the network of the computer and need an administrator: test/on-windows.ps1 runs them on one
// that is thrown away.
func onWindows(t *testing.T) {
	t.Helper()
	if os.Getenv("ON_A_WINDOWS_TO_THROW_AWAY") == "" {
		t.Skip("only on a Windows that is thrown away")
	}
}

// far is a tunnel whose other end is the test itself.
type far struct {
	t    *testing.T
	w    *win
	r    routes
	tun  tun.Device
	came chan []byte
}

func dig(t *testing.T) *far {
	t.Helper()
	onWindows(t)
	f := &far{t: t, w: &win{}, came: make(chan []byte, 1000)}
	c, err := f.w.card()
	if err != nil {
		t.Fatal(err)
	}
	f.r = routes{own: netip.MustParseAddr("10.66.77.77"), card: c, turn: 1}
	if f.tun, err = f.w.tunnel(f.r.own, 1); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := f.w.release(); err != nil {
			t.Error(err)
		}
		_ = f.tun.Close()
		if err := f.w.Close(); err != nil {
			t.Error(err)
		}
		if left := addressesOf(t); left != nil {
			t.Error("the card is left: ", left)
		}
	})
	f.r.tunnel, _ = f.tun.Name()
	go func() {
		for {
			b, sizes := make([]byte, 2048), []int{0}
			if _, err := f.tun.Read([][]byte{b}, sizes, 16); err != nil {
				return
			}
			select {
			case f.came <- b[16 : 16+sizes[0]]:
			default:
			}
		}
	}()
	return f
}

// addressesOf are those of our card; nil when there is none.
func addressesOf(t *testing.T) []netip.Addr {
	t.Helper()
	all, err := winipcfg.GetAdaptersAddresses(windows.AF_UNSPEC, winipcfg.GAAFlagDefault)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range all {
		if a.FriendlyName() != adapter {
			continue
		}
		found := []netip.Addr{}
		for u := a.FirstUnicastAddress; u != nil; u = u.Next {
			if ip, ok := netip.AddrFromSlice(u.Address.IP()); ok && ip.Unmap().Is4() {
				found = append(found, ip.Unmap())
			}
		}
		return found
	}
	return nil
}

func (f *far) send(from, to netip.AddrPort, flags header.TCPFlags, ack uint32) {
	f.t.Helper()
	f.segment(from, to, flags, 7, ack, 0)
}

func (f *far) segment(from, to netip.AddrPort, flags header.TCPFlags, seq, ack uint32, text int) {
	f.t.Helper()
	if _, err := f.tun.Write([][]byte{packet(from, to, flags, seq, ack, text)}, 16); err != nil {
		f.t.Fatal(err)
	}
}

// packet has this many bytes of a text, and 16 before it for the card.
func packet(from, to netip.AddrPort, flags header.TCPFlags, seq, ack uint32, text int) []byte {
	b := make([]byte, 16+40+text)
	src, dst := tcpip.AddrFrom4(from.Addr().As4()), tcpip.AddrFrom4(to.Addr().As4())
	ip, tcp := header.IPv4(b[16:]), header.TCP(b[36:])
	ip.Encode(&header.IPv4Fields{TotalLength: uint16(40 + text), TTL: 64, Protocol: uint8(header.TCPProtocolNumber), SrcAddr: src, DstAddr: dst})
	ip.SetChecksum(^ip.CalculateChecksum())
	tcp.Encode(&header.TCPFields{SrcPort: from.Port(), DstPort: to.Port(), SeqNum: seq, AckNum: ack, DataOffset: 20, Flags: flags, WindowSize: 65535})
	tcp.SetChecksum(^tcp.CalculateChecksum(header.PseudoHeaderChecksum(header.TCPProtocolNumber, src, dst, uint16(20+text)))) // the text is all zero
	return b
}

// comes waits for a packet of this computer that begins a connection, or takes one.
func (f *far) comes(flags header.TCPFlags, within time.Duration) header.IPv4 {
	for end := time.After(within); ; {
		select {
		case <-end:
			return nil
		case b := <-f.came:
			ip := header.IPv4(b)
			if b[0]>>4 == 4 && ip.Protocol() == uint8(header.TCPProtocolNumber) && header.TCP(ip.Payload()).Flags()&(header.TCPFlagSyn|header.TCPFlagAck) == flags {
				return ip
			}
		}
	}
}

func TestOnWindowsNobodyComesIn(t *testing.T) {
	f := dig(t)
	// The firewall of Windows itself would let nobody in to an unknown program, and then this test would prove nothing.
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	const rule = "iogrid-vpn-test"
	if said, err := exec.Command("netsh", "advfirewall", "firewall", "add", "rule", "name="+rule, "dir=in", "action=allow", "program="+self).CombinedOutput(); err != nil {
		t.Fatal(string(said), err)
	}
	defer func() {
		_ = exec.Command("netsh", "advfirewall", "firewall", "delete", "rule", "name="+rule).Run()
	}()
	l, err := net.Listen("tcp4", ":0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	at := netip.AddrPortFrom(f.r.own, uint16(l.Addr().(*net.TCPAddr).Port))
	if err := f.w.take(f.r); err != nil {
		t.Fatal(err)
	}
	// Once as a private address of the network, and once as any site.
	port := uint16(40000)
	isLetIn := func(from string) bool {
		port++ // a new connection each time
		f.send(netip.AddrPortFrom(netip.MustParseAddr(from), port), at, header.TCPFlagSyn, 0)
		return f.comes(header.TCPFlagSyn|header.TCPFlagAck, time.Second) != nil
	}
	strangers := []string{"10.66.0.1", "198.51.100.9"}
	for _, from := range strangers {
		if isLetIn(from) {
			t.Error("the other end comes in as ", from)
		}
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
	if ask := f.comes(header.TCPFlagSyn, 4*time.Second); ask != nil {
		tcp := header.TCP(ask.Payload())
		f.send(site, netip.AddrPortFrom(f.r.own, tcp.SourcePort()), header.TCPFlagSyn|header.TCPFlagAck, tcp.SequenceNumber()+1)
	}
	if err := <-done; err != nil {
		t.Error("an answer does not come in: ", err)
	}

	// Without the filters they do come in. Otherwise this test would prove nothing.
	if err := f.w.filters.end(); err != nil {
		t.Fatal(err)
	}
	f.w.filters = nil
	for _, from := range strangers {
		if !isLetIn(from) {
			t.Error("the test does not see it when somebody comes in as ", from)
		}
	}
}

// Only the tunnel itself reaches the internet at the card, and it does so while everything else goes into the tunnel.
func TestOnWindowsTheTunnelStaysAtTheCard(t *testing.T) {
	f := dig(t)
	const site = "1.1.1.1:443"
	reach := func(network, to string, how control) error {
		c, err := (&net.Dialer{Timeout: 3 * time.Second, Control: how}).Dial(network, to)
		if err == nil {
			_ = c.Close()
		}
		return err
	}
	if err := reach("tcp4", site, nil); err != nil {
		t.Fatal("there is no internet, so this test would prove nothing: ", err)
	}
	if err := f.w.take(f.r); err != nil {
		t.Fatal(err)
	}
	if err := reach("tcp4", site, f.w.tie(f.r.card)); err != nil {
		t.Error("the tunnel does not come out: ", err)
	}
	if reach("tcp4", site, nil) == nil {
		t.Error("what is not tied does not go into the tunnel")
	}
	if err := reach("tcp6", "[2606:4700:4700::1111]:443", nil); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Error("IPv6 is not closed at once: ", err)
	}
	after, err := f.w.card()
	if err != nil || after != f.r.card {
		t.Errorf("it was %v and is now %v (%v)", f.r.card, after, err)
	}
	if err := f.w.release(); err != nil {
		t.Error(err)
	}
	if err := reach("tcp4", site, nil); err != nil {
		t.Error("the internet does not come back: ", err)
	}
}

// looks are for a printer, a television, or whoever is there: a program sends them out and names no card. Not among them is an
// address of 169.254 without a route: Windows takes it to the card when it has only one, and to none as soon as it has two,
// whatever the second one is. Measured.
var looks = []string{"224.0.0.251:5353", "239.255.255.250:1900", "255.255.255.255:9", "[ff02::fb]:5353", "[ff05::c]:1900"}

// look gives the address at whose card it goes out, or why it goes out at none.
func look(to string) string {
	c, err := net.Dial("udp", to)
	if err != nil {
		return err.Error()
	}
	defer func() { _ = c.Close() }()
	return netip.MustParseAddrPort(c.LocalAddr().String()).Addr().String()
}

// Each end of the card is a moment in which the driver can stop Windows. So "off" leaves it, and it changes nothing.
func TestOnWindowsTheCardStaysAndChangesNothing(t *testing.T) {
	onWindows(t)
	before := map[string]string{}
	for _, to := range looks {
		before[to] = look(to)
	}
	f := dig(t)
	first := f.w.wire
	ours, _, err := ourCard()
	if err != nil {
		t.Fatal(err)
	}
	for turn := range 3 {
		if err := f.w.take(f.r); err != nil {
			t.Fatal(err)
		}
		if err := f.w.release(); err != nil {
			t.Error(err)
		}
		if turn == 2 {
			time.Sleep(10 * time.Second) // Windows may have a thought of its own
		}
		if f.w.wire != first || addressesOf(t) == nil {
			t.Fatal("the card has gone")
		}
		if left := addressesOf(t); !slices.Equal(left, []netip.Addr{nobody}) {
			t.Error("its addresses are ", left)
		}
		for _, to := range looks {
			if at := look(to); at != before[to] {
				t.Errorf("%s goes out at %s, and at %s before", to, at, before[to])
			}
		}
		names, err := ours.DNS()
		if err != nil || slices.ContainsFunc(names, netip.Addr.Is4) {
			t.Error("it has name servers: ", names, err)
		}
		table, err := winipcfg.GetIPForwardTable2(windows.AF_INET)
		if err != nil {
			t.Fatal(err)
		}
		for i := range table {
			if to := table[i].DestinationPrefix.Prefix(); table[i].InterfaceLUID == ours && !to.Addr().IsMulticast() && to.String() != "255.255.255.255/32" && to.Addr() != nobody {
				t.Error("it has a route: ", to)
			}
		}
		if c, err := f.w.card(); err != nil || c != f.r.card {
			t.Error("another card leads to the internet: ", err)
		}
	}
	// Windows, or somebody, has given it an address of its own.
	if err := ours.AddIPAddress(netip.MustParsePrefix("169.254.7.7/16")); err != nil {
		t.Fatal(err)
	}
	if err := f.w.take(f.r); err != nil {
		t.Fatal(err)
	}
	if all := addressesOf(t); !slices.Equal(all, []netip.Addr{f.r.own}) {
		t.Error("its addresses are ", all)
	}
}

// The card does not go while Windows still has packets of it: see settle.
func TestOnWindowsTheCardWaitsForItsPackets(t *testing.T) {
	f := dig(t)
	if err := f.w.take(f.r); err != nil {
		t.Fatal(err)
	}
	ours, _, err := ourCard()
	if err != nil {
		t.Fatal(err)
	}
	kept := func() int64 {
		row, err := ours.Interface()
		if err != nil {
			t.Fatal(err)
		}
		return int64(f.w.wire.in.Load() - row.InUcastPkts - row.InErrors - row.InDiscards)
	}
	settles := func() {
		t.Helper()
		began := time.Now()
		if !settle(ours, f.w.wire.in.Load()) {
			t.Error("not back: ", kept())
		}
		took := time.Since(began)
		if t.Log("all back after ", took); took > time.Second/2 {
			t.Error("that is too long: nothing goes out meanwhile")
		}
	}
	from, to := netip.MustParseAddrPort("192.0.2.1:443"), netip.AddrPortFrom(f.r.own, 50_000)
	for range 2000 {
		f.send(from, to, header.TCPFlagAck, 1)
	}
	t.Log("under way: ", kept())
	settles()

	// A program does not read what has come.
	if err := address(ours, f.r.own); err != nil {
		t.Fatal(err)
	}
	dialed := make(chan net.Conn, 1)
	go func() {
		c, _ := net.DialTimeout("tcp4", from.String(), 20*time.Second)
		dialed <- c
	}()
	first := f.comes(header.TCPFlagSyn, 20*time.Second)
	if first == nil {
		t.Fatal("no connection begins")
	}
	syn := header.TCP(first.Payload())
	to = netip.AddrPortFrom(f.r.own, syn.SourcePort())
	f.segment(from, to, header.TCPFlagSyn|header.TCPFlagAck, 7, syn.SequenceNumber()+1, 0)
	c := <-dialed
	if c == nil {
		t.Fatal("no connection")
	}
	defer func() { _ = c.Close() }()
	for i := range uint32(20) {
		f.segment(from, to, header.TCPFlagAck, 8+1000*i, syn.SequenceNumber()+1, 1000)
	}
	time.Sleep(200 * time.Millisecond)
	if kept() == 0 {
		t.Error("the control: nothing is kept of what is not read")
	}
	t.Log("not read, and kept: ", kept())
	settles()
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.Copy(io.Discard, c); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Error("the program does not hear that its connection has gone: ", err)
	}

	if settle(ours, f.w.wire.in.Load()+1) {
		t.Error("one that never comes back is not missed")
	}
}

func TestOnWindowsSomebodyChangesSomething(t *testing.T) {
	f := dig(t)
	if err := f.w.take(f.r); err != nil {
		t.Fatal(err)
	}
	ours, _, err := ourCard()
	if err != nil {
		t.Fatal(err)
	}
	another, err := wf.New(&wf.Options{Name: "another program"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = another.Close() }()
	for what, change := range map[string]func() error{
		"a filter is gone":       func() error { return f.w.filters.session.DeleteRule(f.w.filters.rules[0]) },
		"somebody takes it away": func() error { return another.DeleteRule(f.w.filters.rules[0]) }, // an administrator can do that
		"all filters are gone":   func() error { return f.w.filters.end() },
		"other name servers":     func() error { return ours.SetDNS(windows.AF_INET, []netip.Addr{netip.MustParseAddr("192.0.2.1")}, nil) },
		"no address":             func() error { return ours.FlushIPAddresses(windows.AF_INET) },
		"a route is gone":        func() error { return ours.DeleteRoute(netip.MustParsePrefix("128.0.0.0/1"), netip.IPv4Unspecified()) },
		"ioGrid's program comes": func() error { f.w.filters.of.iogrid.file = "another"; return nil },
	} {
		if !f.w.holds(f.r) {
			t.Fatal("nobody has changed anything, and it does not hold; next would be: ", what)
		}
		if err := change(); err != nil {
			t.Fatal(what, err)
		}
		if f.w.holds(f.r) {
			t.Error("it does not notice: ", what)
		}
		if err := f.w.take(f.r); err != nil {
			t.Fatal(what, err)
		}
	}
	if !f.w.holds(f.r) {
		t.Error("it is not as before")
	}
}

// The next exit may give the same address or another, and the card goes over to it.
func TestOnWindowsTheNextTunnel(t *testing.T) {
	f := dig(t)
	if err := f.w.take(f.r); err != nil {
		t.Fatal(err)
	}
	for turn, own := range map[int]string{2: "10.66.77.77", 3: "10.66.88.88"} {
		next := routes{own: netip.MustParseAddr(own), card: f.r.card, turn: turn}
		began := time.Now()
		p, err := f.w.tunnel(next.own, turn)
		if err != nil {
			t.Fatal(err)
		}
		if !f.w.holds(f.r) {
			t.Error("the next one disturbs the one that stands")
		}
		if err := f.w.take(next); err != nil {
			t.Fatal(err)
		}
		t.Logf("%d stands after %v", turn, time.Since(began).Round(time.Millisecond))
		if got := addressesOf(t); !f.w.holds(next) || f.w.holds(f.r) || !slices.Equal(got, []netip.Addr{next.own}) {
			t.Error("the next one does not have the card: ", got)
		}
		if err := f.w.take(f.r); err != nil { // and back
			t.Fatal(err)
		}
		_ = p.Close()
		if !f.w.holds(f.r) {
			t.Error("the first one does not get the card back")
		}
	}
}

// What the filters and the engine take for granted about Windows.
func TestOnWindowsWhatIsTaken(t *testing.T) {
	onWindows(t)
	w := &win{}
	c, err := w.card()
	t.Logf("the card has a name: %v, a router: %v, an error: %v", c.name != "", c.router.IsValid(), err)
	if err != nil || c.name == "" || c.index == 0 || !c.router.IsValid() {
		t.Error("the card is not found")
	}
	if len(w.nameServers(c)) == 0 {
		t.Error("the network has given no name server")
	}
	id, _, _, err := windows.LookupSID("", `NT SERVICE\Dnscache`)
	if err != nil || id.String() != resolver {
		t.Error("the service that asks for names is another: ", id, err)
	}
	began := w.boot()
	if time.Sleep(50 * time.Millisecond); began == "" || w.boot() != began {
		t.Errorf("the start of Windows: %q, then %q", began, w.boot())
	}
	if z := zone(); z != "Etc/UTC" && !strings.Contains(z, "/") {
		t.Errorf("the time zone: %q", z)
	}
	if me := itself(); me.file == "" || !strings.HasPrefix(me.account, "S-1-5-") {
		t.Error("this program: ", me)
	}
}

func TestOnWindowsAnotherUnderTheSameName(t *testing.T) {
	onWindows(t)
	l, err := listen(t.Context(), nil, Socket)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	if second, err := listen(t.Context(), nil, Socket); err == nil {
		_ = second.Close()
		t.Error("a second service gets the same pipe")
	}
}

func TestWhoIsAtTheOtherEnd(t *testing.T) {
	socket := socketIn(t.TempDir())
	l, err := listen(t.Context(), nil, socket)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	came := make(chan net.Conn, 1)
	go func() {
		if c, err := l.Accept(); err == nil {
			came <- c
		}
	}()
	asks, err := dial(t.Context(), socket)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = asks.Close() }()
	c := <-came
	defer func() { _ = c.Close() }()
	// Also before it has said anything.
	if got := new(win).account(c); got != itself().account {
		t.Errorf("it is %q, and this is %s", got, itself().account)
	}
	// This thread is itself again.
	var t2 windows.Token
	if err := windows.OpenThreadToken(windows.CurrentThread(), windows.TOKEN_QUERY, true, &t2); !errors.Is(err, windows.ERROR_NO_TOKEN) {
		t.Error("the service goes on as somebody else: ", err)
	}
}

func TestSomebodyKnocksAndGoes(t *testing.T) {
	socket := socketIn(t.TempDir())
	l, err := listen(t.Context(), nil, socket)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	ended := make(chan error, 1)
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				ended <- err
				return
			}
			_ = c.Close()
		}
	}()
	for range 300 {
		c, err := dial(t.Context(), socket)
		if err != nil {
			t.Fatal(err)
		}
		_ = c.Close()
	}
	_ = l.Close()
	if err := <-ended; !errors.Is(err, net.ErrClosed) {
		t.Error("the pipe has ended by itself: ", err)
	}
}

// A pipe that is there and has no place for one more is not "the VPN is not installed".
func TestNoPlaceAtThePipe(t *testing.T) {
	c := Client{socketIn(t.TempDir())}
	name, err := windows.UTF16PtrFromString(c.Socket)
	if err != nil {
		t.Fatal(err)
	}
	only, err := windows.CreateNamedPipe(name, windows.PIPE_ACCESS_DUPLEX, windows.PIPE_TYPE_BYTE, 1, 256, 256, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = windows.CloseHandle(only) }()
	first, err := dial(t.Context(), c.Socket)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = first.Close() }()
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	if _, err := c.Status(ctx); !errors.Is(err, ErrNoAnswer) {
		t.Error(err)
	}
}

func TestPrivateIsForTheSystemAlone(t *testing.T) {
	folder := filepath.Join(t.TempDir(), "a", "b")
	if err := private(folder); err != nil {
		t.Fatal(err)
	}
	for range 2 { // also when it is there already
		if err := private(folder); err != nil {
			t.Fatal(err)
		}
	}
	d, err := windows.GetNamedSecurityInfo(folder, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	if got := d.String(); got != "D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)" {
		t.Error("its rights are ", got)
	}
}

func TestAwayTakesAProgramThatRuns(t *testing.T) {
	folder := t.TempDir()
	plain := filepath.Join(folder, "plain")
	if err := os.WriteFile(plain, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for range 2 { // also when it is gone already
		if err := away(plain); err != nil {
			t.Error(err)
		}
	}
	if _, err := os.Stat(plain); !errors.Is(err, os.ErrNotExist) {
		t.Error("it is still there: ", err)
	}
}

func TestAnIogriddWithoutAVersionIsOld(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for file, want := range map[string]bool{
		self: true, // go test gives it no version
		filepath.Join(knownFolder(windows.FOLDERID_System), "kernel32.dll"): false,
		filepath.Join(t.TempDir(), "iogridd.exe"):                           false,
	} {
		if got := isOld(file); got != want {
			t.Errorf("%s: %v, want %v", file, got, want)
		}
	}
}

func TestAccountOf(t *testing.T) {
	for name, want := range map[string]string{
		"":                            "S-1-5-18",
		"LocalSystem":                 "S-1-5-18",
		`NT AUTHORITY\LocalService`:   "S-1-5-19",
		`NT AUTHORITY\Local Service`:  "S-1-5-19",
		`nt authority\networkservice`: "S-1-5-20",
		`.\nobody has this name`:      "",
	} {
		if got := accountOf(name); got != want {
			t.Errorf("%q is %q", name, got)
		}
	}
}

// The first one that fits counts, so their order is what the filters say.
func TestTheOrderOfTheFilters(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	l := layout{card: 7, number: 3, own: netip.MustParseAddr("10.66.0.9"), self: program{self, "S-1-5-18"}, iogrid: program{self, "S-1-5-19"}}
	rules, err := rulesOf(l)
	if err != nil {
		t.Fatal(err)
	}
	first := func(layer wf.LayerID, name string) int {
		i := slices.IndexFunc(rules, func(r *wf.Rule) bool { return r.Layer == layer && r.Name == adapter+": "+name })
		if i < 0 {
			t.Fatal("there is none: ", name)
		}
		return i
	}
	out := wf.LayerALEAuthConnectV4
	for _, order := range [][2]string{
		{"ioGrid's program stays at the card", "into the tunnel"},
		{"the local network is not in the tunnel", "into the tunnel"},
		{"into the tunnel", "nothing out of the tunnel"},
		{"nothing out of the tunnel", "the tunnel itself"},
		{"nothing out of the tunnel", "ioGrid's program"},
		{"the tunnel itself", "names"},
		{"names", "the local network"},
		{"names over https", "the local network"},
		{"the local network", "the internet"},
	} {
		if first(out, order[0]) > first(out, order[1]) {
			t.Errorf("%q comes after %q", order[0], order[1])
		}
	}
	for _, layer := range []wf.LayerID{wf.LayerALEAuthConnectV4, wf.LayerALEAuthConnectV6, wf.LayerALEAuthRecvAcceptV4, wf.LayerALEAuthRecvAcceptV6} {
		first(layer, "nothing out of the tunnel")
		if last := rules[first(layer, "the internet")]; last.Action != wf.ActionBlock {
			t.Error("the last one is open at ", layer)
		}
	}
	if p := rules[first(wf.LayerInboundIPPacketV4, "our address at another card")]; p.Action != wf.ActionBlock ||
		!slices.ContainsFunc(p.Conditions, func(m *wf.Match) bool { return m.Field == wf.FieldInterfaceIndex && m.Value == uint32(3) }) {
		t.Error("it does not ask where a packet comes in")
	}
	// A network that nobody has called their own is as closed as the internet.
	for _, r := range rules {
		if r.Name == adapter+": the local network" && !slices.ContainsFunc(r.Conditions, func(m *wf.Match) bool { return m.Field == wf.FieldCurrentProfileID }) {
			t.Error("the local network is open wherever this computer is")
		}
	}
	// Without the other program there is no rule for one.
	l.iogrid = program{}
	rules, err = rulesOf(l)
	if err != nil {
		t.Fatal(err)
	}
	if slices.ContainsFunc(rules, func(r *wf.Rule) bool { return strings.Contains(r.Name, "ioGrid's program") }) {
		t.Error("somebody who is not there may pass")
	}
	l.self = program{}
	if _, err := rulesOf(l); err == nil {
		t.Error("filters that would hold the tunnel itself up")
	}
}
