package direct

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pion/ice/v4"
	"github.com/pion/logging"
	"github.com/pion/transport/v5"
	"github.com/quic-go/quic-go"
)

// socket is the one UDP socket of an end. QUIC, the checks of ICE and the questions to STUN servers all use
// it, for a router opens a way for one port and not for a program.
//
// A connection keeps one made-up address for the home while its packets go now here and now there: what QUIC
// sends to that address goes to where the home is at present.
type socket struct {
	udp    net.PacketConn
	quic   *quic.Transport
	checks *ice.UniversalUDPMuxDefault
	homes  sync.Map // netip.AddrPort, made up → *atomic.Pointer[net.UDPAddr]
	stop   context.CancelFunc
}

// listen opens it. network is nil but in a test, where the network is made up.
func listen(open func() (net.PacketConn, error), network transport.Net, hidden bool) (*socket, error) {
	if open == nil {
		// One socket for IPv4 and IPv6, and any port: nobody comes to it who was not told. When nobody is, no network
		// reaches it.
		at := ":0"
		if hidden {
			at = "127.0.0.1:0"
		}
		open = func() (net.PacketConn, error) { return net.ListenPacket("udp", at) } //nolint:gosec,noctx // see above
	}
	udp, err := open()
	if err != nil {
		return nil, err
	}
	s := &socket{udp: udp}
	var under net.PacketConn = &elsewhere{PacketConn: udp, s: s}
	if c, ok := udp.(*net.UDPConn); ok {
		under = &elsewhereUDP{UDPConn: c, s: s} // keeps what the system does for many packets at once
	}
	s.quic = &quic.Transport{Conn: under, ConnectionIDLength: 8}
	ctx, stop := context.WithCancel(context.Background())
	s.stop = stop
	s.checks = ice.NewUniversalUDPMuxDefault(ice.UniversalUDPMuxParams{
		UDPConn: &notQUIC{PacketConn: udp, from: s.quic, ctx: ctx}, Net: network, Logger: quiet.NewLogger("ice"),
		// Who changes from Wi-Fi to mobile has another address at once.
		XORMappedAddrCacheTTL: time.Second,
	})
	return s, nil
}

func (s *socket) close() {
	s.stop()
	_ = s.checks.Close()
	_ = s.quic.Close()
	_ = s.udp.Close()
}

// quiet: what the library for ICE writes has addresses of homes in it.
var quiet = &logging.DefaultLoggerFactory{Writer: io.Discard, DefaultLogLevel: logging.LogLevelDisabled}

// madeUp gives each connection an address of its own out of 240.0.0.0/4, which is nobody's (RFC 1112).
func madeUp(n uint32) *net.UDPAddr {
	ip := binary.BigEndian.AppendUint32(nil, 0xf0000000|n&0x0fffffff)
	return &net.UDPAddr{IP: ip, Port: 1}
}

// home returns where packets for a made-up address go, to change it.
func (s *socket) home(address *net.UDPAddr) *atomic.Pointer[net.UDPAddr] {
	at, _ := s.homes.LoadOrStore(unmapped(address), new(atomic.Pointer[net.UDPAddr]))
	return at.(*atomic.Pointer[net.UDPAddr])
}

func (s *socket) forget(address *net.UDPAddr) { s.homes.Delete(unmapped(address)) }

func (s *socket) to(address net.Addr) *net.UDPAddr {
	if udp, ok := address.(*net.UDPAddr); ok {
		if at, ok := s.homes.Load(unmapped(udp)); ok {
			return at.(*atomic.Pointer[net.UDPAddr]).Load()
		}
	}
	return nil
}

func unmapped(a *net.UDPAddr) netip.AddrPort {
	at := a.AddrPort()
	return netip.AddrPortFrom(at.Addr().Unmap(), at.Port())
}

// elsewhere sends what is for a made-up address to where that home is.
type elsewhere struct {
	net.PacketConn
	s *socket
}

func (e *elsewhere) WriteTo(b []byte, address net.Addr) (int, error) {
	to := e.s.to(address)
	if to == nil {
		return len(b), nil
	}
	_, err := e.PacketConn.WriteTo(b, to)
	return len(b), lost(err)
}

// elsewhereUDP is the same for a socket of the system.
type elsewhereUDP struct {
	*net.UDPConn
	s *socket
}

func (e *elsewhereUDP) WriteTo(b []byte, address net.Addr) (int, error) {
	n, _, err := e.WriteMsgUDP(b, nil, unwrapUDP(address))
	return n, err
}

func (e *elsewhereUDP) WriteMsgUDP(b, oob []byte, address *net.UDPAddr) (int, int, error) {
	to := e.s.to(address)
	if to == nil {
		return len(b), len(oob), nil
	}
	_, _, err := e.UDPConn.WriteMsgUDP(b, oob, to)
	return len(b), len(oob), lost(err)
}

func unwrapUDP(a net.Addr) *net.UDPAddr {
	udp, _ := a.(*net.UDPAddr)
	return udp
}

// lost makes of an error of the network what it is, a packet that did not arrive: while a computer changes
// its network each send fails, and QUIC would give the connection up. Two errors QUIC has to hear of: that a
// packet is too long, by which it finds out how long they may be, and that the card cannot cut many into one.
func lost(err error) error {
	if err == nil || errors.Is(err, net.ErrClosed) || isForQUIC(err) {
		return err
	}
	return nil
}

// notQUIC is the socket as ICE sees it.
type notQUIC struct {
	net.PacketConn
	from *quic.Transport
	ctx  context.Context
}

func (c *notQUIC) ReadFrom(b []byte) (int, net.Addr, error) {
	n, from, err := c.from.ReadNonQUICPacket(c.ctx, b)
	if err != nil {
		return 0, nil, io.EOF // it is closed
	}
	return n, from, nil
}

func (c *notQUIC) Close() error { return nil } // whoever opened it closes it

// A deadline would hold up QUIC as well.
func (c *notQUIC) SetDeadline(time.Time) error      { return nil }
func (c *notQUIC) SetReadDeadline(time.Time) error  { return nil }
func (c *notQUIC) SetWriteDeadline(time.Time) error { return nil }

// leadsNowhere are the names of networks inside one computer, of containers and of virtual machines.
func leadsNowhere(name string) bool {
	for _, begin := range []string{"docker", "br-", "veth", "virbr", "vmnet", "vEthernet", "cni", "flannel", "cali", "podman"} {
		if strings.HasPrefix(name, begin) {
			return true
		}
	}
	return false
}
