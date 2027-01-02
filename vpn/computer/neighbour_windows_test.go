package computer

import (
	"encoding/binary"
	"fmt"
	"net"
	"net/netip"
	"os/exec"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
	"golang.zx2c4.com/wireguard/tun"
	"golang.zx2c4.com/wireguard/windows/tunnel/winipcfg"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/header"
)

// neighbour is somebody in the same network: the other end of a second card, and that is the test itself as well.
type neighbour struct {
	t    *testing.T
	tun  *tun.NativeTun
	card winipcfg.LUID
	sent uint64
}

const (
	neighbourhood = "iogrid-vpn-test"
	sharedWith    = "iogrid-vpn-test-2"
)

func moveIn(t *testing.T, where string) *neighbour {
	t.Helper()
	id, at := adapterID, "192.168.77.1/24"
	id.Data4[7]++
	if where == sharedWith {
		id.Data4[7]++
		at = "192.168.78.1/24"
	}
	d, err := tun.CreateTUNWithRequestedGUID(where, &id, mtu)
	if err != nil {
		t.Fatal(err)
	}
	n := &neighbour{t: t, tun: d.(*tun.NativeTun)}
	n.card = winipcfg.LUID(n.tun.LUID())
	t.Cleanup(func() {
		settle(n.card, n.sent)
		_ = n.tun.Close()
	})
	row, err := known(n.card)
	if err == nil {
		row.DadTransmits, row.UseAutomaticMetric, row.Metric = 0, false, 500
		err = row.Set()
	}
	if err == nil {
		err = n.card.AddIPAddress(netip.MustParsePrefix(at))
	}
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// puts takes packets with 16 bytes before them.
func (n *neighbour) puts(all ...[]byte) {
	n.t.Helper()
	for _, b := range all {
		n.sent++
		if _, err := n.tun.Write([][]byte{b}, 16); err != nil {
			n.t.Fatal(err)
		}
	}
}

// pieces are one answer over UDP in two packets, the second of which does not say for which program it is.
func pieces(from, to netip.AddrPort, text string) (all [][]byte) {
	b := make([]byte, 8, 8+len(text))
	binary.BigEndian.PutUint16(b[0:], from.Port())
	binary.BigEndian.PutUint16(b[2:], to.Port())
	binary.BigEndian.PutUint16(b[4:], uint16(8+len(text))) // without a checksum, as IPv4 allows
	b = append(b, text...)
	const first = 16
	for at, part := range map[int][]byte{0: b[:first], first: b[first:]} {
		p := make([]byte, 16+20+len(part))
		f := header.IPv4Fields{TotalLength: uint16(20 + len(part)), ID: to.Port(), FragmentOffset: uint16(at), TTL: 64, Protocol: uint8(header.UDPProtocolNumber),
			SrcAddr: tcpip.AddrFrom4(from.Addr().As4()), DstAddr: tcpip.AddrFrom4(to.Addr().As4())}
		if at == 0 {
			f.Flags = header.IPv4FlagMoreFragments
		}
		ip := header.IPv4(p[16:])
		ip.Encode(&f)
		ip.SetChecksum(^ip.CalculateChecksum())
		copy(p[36:], part)
		all = append(all, p)
	}
	return all
}

// forget takes one of the filters away.
func (f *far) forget(name string) {
	f.t.Helper()
	all, err := f.w.filters.session.Rules()
	if err != nil {
		f.t.Fatal(err)
	}
	isThere := false
	for _, r := range all {
		if r.Name == adapter+": "+name {
			isThere = true
			if err := f.w.filters.session.DeleteRule(r.ID); err != nil {
				f.t.Fatal(err)
			}
		}
	}
	if !isThere {
		f.t.Fatal("there is no such filter: ", name)
	}
}

// forged is what the neighbour gets into the connections in the tunnel, when he knows all their numbers.
func (f *far) forged(n *neighbour) (in []string) {
	f.t.Helper()
	site := netip.MustParseAddrPort("198.51.100.7:80")
	begin := func() (chan net.Conn, netip.AddrPort, uint32) {
		for len(f.came) > 0 { // the one before asks again
			<-f.came
		}
		got := make(chan net.Conn, 1)
		go func() {
			c, _ := net.DialTimeout("tcp4", site.String(), 2*time.Second)
			got <- c
		}()
		ask := f.comes(header.TCPFlagSyn, 4*time.Second)
		if ask == nil {
			f.t.Fatal("no connection begins")
		}
		tcp := header.TCP(ask.Payload())
		return got, netip.AddrPortFrom(f.r.own, tcp.SourcePort()), tcp.SequenceNumber() + 1
	}
	got, to, next := begin()
	n.puts(packet(site, to, header.TCPFlagSyn|header.TCPFlagAck, 7, next, 0))
	if c := <-got; c != nil {
		in = append(in, "an answer")
		_ = c.Close()
	}

	got, to, next = begin()
	f.send(site, to, header.TCPFlagSyn|header.TCPFlagAck, next)
	c := <-got
	if c == nil {
		f.t.Fatal("the true answer does not come in")
	}
	defer func() { _ = c.Close() }()
	hears := func(c net.Conn) bool {
		_ = c.SetReadDeadline(time.Now().Add(time.Second))
		got, _ := c.Read(make([]byte, 100))
		return got > 0
	}
	n.puts(packet(site, to, header.TCPFlagAck|header.TCPFlagPsh, 8, next, 10))
	if hears(c) {
		in = append(in, "data")
	}

	u, err := net.Dial("udp4", "1.1.1.1:53")
	if err != nil {
		f.t.Fatal(err)
	}
	defer func() { _ = u.Close() }()
	if _, err := u.Write([]byte("who is it?")); err != nil {
		f.t.Fatal(err)
	}
	ask := netip.MustParseAddrPort(u.LocalAddr().String())
	n.puts(pieces(netip.MustParseAddrPort("1.1.1.1:53"), ask, "this is somebody else")...)
	if hears(u) {
		in = append(in, "a name")
	}
	return in
}

const anotherCard = "our address at another card"

// speaks tries it with the filters and, to see that the test can tell, without the one that is against it.
func (f *far) speaks(n *neighbour) (with, without []string) {
	f.t.Helper()
	if err := f.w.take(f.r); err != nil {
		f.t.Fatal(err)
	}
	f.forget("the tunnel itself") // for the filters that is this test, and it may do everything
	with = f.forged(n)
	if err := speaksToItself(f.r.own); err != nil {
		f.t.Error("this computer does not reach itself at the address of the tunnel: ", err)
	}
	f.forget(anotherCard)
	return with, f.forged(n)
}

func speaksToItself(at netip.Addr) error {
	l, err := net.Listen("tcp4", netip.AddrPortFrom(at, 0).String())
	if err != nil {
		return err
	}
	defer func() { _ = l.Close() }()
	c, err := net.DialTimeout("tcp4", l.Addr().String(), 2*time.Second)
	if err == nil {
		_ = c.Close()
	}
	return err
}

func TestOnWindowsNobodyBesideSpeaksIntoTheTunnel(t *testing.T) {
	f := dig(t)
	if err := f.w.take(f.r); err != nil {
		t.Fatal(err)
	}
	n := moveIn(t, neighbourhood)
	ours, _, err := ourCard()
	if err != nil {
		t.Fatal(err)
	}
	for _, how := range []struct {
		name          string
		forward, weak bool
	}{
		{"as Windows is", false, false},
		{"it hands packets on for others", true, false},
		{"its cards answer for each other", false, true},
	} {
		for _, luid := range []winipcfg.LUID{ours, n.card} {
			row, err := luid.IPInterface(windows.AF_INET)
			if err != nil {
				t.Fatal(err)
			}
			row.ForwardingEnabled, row.WeakHostReceive, row.WeakHostSend = how.forward, how.weak, how.weak
			if err := row.Set(); err != nil {
				t.Fatal(err)
			}
		}
		with, without := f.speaks(n)
		t.Logf("%s: with the filter %q, without it %q", how.name, with, without)
		if with != nil {
			t.Errorf("%s: somebody in the same network gets %q into the tunnel", how.name, with)
		}
		if (how.forward || how.weak) && len(without) != 3 {
			t.Errorf("%s: the test does not see it when somebody gets in: %q", how.name, without)
		}
	}
}

// Internet sharing makes Windows hand packets on. By itself it lets nobody in, also without our filter (measured on Windows
// Server 2025): what a neighbour reaches without it is in the test above. It changes more than it takes back, so this is the
// last test on a computer.
func TestOnWindowsNorWithInternetSharing(t *testing.T) {
	f := dig(t)
	if err := f.w.take(f.r); err != nil {
		t.Fatal(err)
	}
	n := moveIn(t, neighbourhood)
	moveIn(t, sharedWith)
	for _, shared := range []struct{ of, with string }{
		{neighbourhood, sharedWith}, // what comes from the neighbour's network, for the one it is shared with
		{f.r.card.name, sharedWith},
		{adapter, sharedWith},
		{f.r.card.name, neighbourhood}, // he is a guest himself
		{adapter, neighbourhood},
	} {
		say, err := powershell(fmt.Sprintf(`$m = New-Object -ComObject HNetCfg.HNetShare
$all = @($m.EnumEveryConnection) | ForEach-Object { [pscustomobject]@{ name = $m.NetConnectionProps.Invoke($_).Name; share = $m.INetSharingConfigurationForINetConnection.Invoke($_) } }
$all | Where-Object { $_.share.SharingEnabled } | ForEach-Object { $_.share.DisableSharing() }
foreach ($w in @('%s', 0), @('%s', 1)) { ($all | Where-Object { $_.name -eq $w[0] }).share.EnableSharing($w[1]) }
($all | Where-Object { $_.share.SharingEnabled }).name.Count
Get-NetIPInterface -AddressFamily IPv4 | Where-Object { $_.Forwarding -eq 'Enabled' } | ForEach-Object { $_.InterfaceAlias }`, shared.of, shared.with))
		if err != nil || !strings.HasPrefix(say, "2") {
			t.Fatal("Internet sharing does not go on: ", say, err)
		}
		time.Sleep(3 * time.Second)
		with, without := f.speaks(n)
		t.Logf("%s shared with %s, forwarding at %q: with the filter %q, without it %q", shared.of, shared.with, strings.Split(say, "\r\n")[1:], with, without)
		if with != nil {
			t.Errorf("%s shared with %s: somebody in the same network gets %q into the tunnel", shared.of, shared.with, with)
		}
	}
}

func powershell(text string) (string, error) {
	said, err := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-Command", "$ErrorActionPreference = 'Stop'; "+text).CombinedOutput()
	return strings.TrimSpace(string(said)), err
}

// The local network is open where the person has told Windows that it is theirs, and they can say so at any time.
func TestOnWindowsAPublicNetworkIsClosed(t *testing.T) {
	f := dig(t)
	const beside = "169.254.169.254:80" // the computers that we rent have somebody there
	ask := func(c net.Conn) error {
		_ = c.SetDeadline(time.Now().Add(time.Second))
		if _, err := c.Write([]byte("GET / HTTP/1.1\r\nHost: beside\r\n\r\n")); err != nil {
			return err
		}
		_, err := c.Read(make([]byte, 4096))
		return err
	}
	isOpen := func() bool {
		c, err := net.DialTimeout("tcp4", beside, time.Second)
		if err == nil {
			_ = c.Close()
		}
		return err == nil
	}
	which := fmt.Sprintf("-InterfaceIndex %d", f.r.card.index)
	was, err := powershell("(Get-NetConnectionProfile " + which + ").NetworkCategory")
	if err != nil {
		t.Fatal(was, err)
	}
	call := func(name string) {
		if said, err := powershell("Set-NetConnectionProfile " + which + " -NetworkCategory " + name); err != nil {
			t.Error(said, err)
		}
	}
	t.Cleanup(func() { call(was) })
	call("Private")
	if err := f.w.take(f.r); err != nil {
		t.Fatal(err)
	}
	f.forget("the tunnel itself")
	kept, err := net.DialTimeout("tcp4", beside, 5*time.Second)
	if err != nil {
		t.Fatal("there is nobody in the local network, or the network is not open: ", err)
	}
	defer func() { _ = kept.Close() }()
	if err := ask(kept); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"Public", "Private", "Public"} {
		call(name)
		began := time.Now()
		for isOpen() != (name == "Private") && time.Since(began) < 10*time.Second {
			time.Sleep(50 * time.Millisecond)
		}
		took := time.Since(began)
		if t.Logf("%s: so after %v", name, took.Round(time.Millisecond)); took > 3*time.Second {
			t.Error("that is too late")
		}
		if name == "Public" && ask(kept) == nil {
			t.Error("a connection from before goes on")
		}
	}
}
