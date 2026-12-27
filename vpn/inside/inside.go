// Package inside is the inside of the tunnel for a program that may not add a network device to its computer: a small
// network stack of its own, with which it opens connections that leave from the home. It is gVisor's, as in
// wireguard-go's own netstack, but it hands over many packets at once and has windows for quick and long lines.
package inside

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"os"
	"strings"
	"sync"
	"time"

	"golang.zx2c4.com/wireguard/tun"
	"gvisor.dev/gvisor/pkg/buffer"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/header"
	"gvisor.dev/gvisor/pkg/tcpip/link/channel"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv4"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
	"gvisor.dev/gvisor/pkg/tcpip/transport/tcp"
	"gvisor.dev/gvisor/pkg/tcpip/transport/udp"
)

const (
	batch = 128
	// waiting is how many packets may wait to go out; more than the window of a connection.
	waiting = 8192
	// window is the most that one connection has on the way: 8 MB are 1 Gbit/s over 64 ms.
	window = 8 << 20
	nic    = 1
)

// Net is a network stack at one end of the tunnel, and the tun.Device that WireGuard needs at the other.
type Net struct {
	stack  *stack.Stack
	link   *channel.Endpoint
	mtu    int
	own    netip.Addr
	names  *net.Resolver
	events chan tun.Event
	ctx    context.Context
	cancel context.CancelFunc
	once   sync.Once
}

// New makes one with the address own; the home answers questions for names at the address names.
func New(own, names netip.Addr, mtu int) (*Net, error) {
	n := &Net{
		stack: stack.New(stack.Options{
			NetworkProtocols:   []stack.NetworkProtocolFactory{ipv4.NewProtocol},
			TransportProtocols: []stack.TransportProtocolFactory{tcp.NewProtocol, udp.NewProtocol},
		}),
		link:   channel.New(waiting, uint32(mtu), ""),
		mtu:    mtu,
		own:    own,
		events: make(chan tun.Event, 1),
	}
	n.ctx, n.cancel = context.WithCancel(context.Background())
	sack := tcpip.TCPSACKEnabled(true)
	receive := tcpip.TCPReceiveBufferSizeRangeOption{Min: tcp.MinBufferSize, Default: 1 << 20, Max: window}
	send := tcpip.TCPSendBufferSizeRangeOption{Min: tcp.MinBufferSize, Default: 1 << 20, Max: window}
	grow := tcpip.TCPModerateReceiveBufferOption(true)
	// Not its CUBIC: an upload is slower with it where packets are lost (measured with e2e/vpn-direct).
	control := tcpip.CongestionControlOption("reno")
	// What is lost is found as RFC 6675 says, not by gVisor's usual way (RACK): with that one, after a gap that ended in a
	// timeout, only two packets go out for each further timeout, and each of those takes twice as long (gap_test.go).
	recovery := tcpip.TCPRecovery(0)
	for _, option := range []tcpip.SettableTransportProtocolOption{&sack, &receive, &send, &grow, &control, &recovery} {
		if err := n.stack.SetTransportProtocolOption(tcp.ProtocolNumber, option); err != nil {
			return nil, fmt.Errorf("inside: %T: %s", option, err)
		}
	}
	if err := n.stack.CreateNIC(nic, n.link); err != nil {
		return nil, fmt.Errorf("inside: %s", err)
	}
	address := tcpip.ProtocolAddress{Protocol: ipv4.ProtocolNumber, AddressWithPrefix: tcpip.AddrFrom4(own.As4()).WithPrefix()}
	if err := n.stack.AddProtocolAddress(nic, address, stack.AddressProperties{}); err != nil {
		return nil, fmt.Errorf("inside: %s", err)
	}
	n.stack.AddRoute(tcpip.Route{Destination: header.IPv4EmptySubnet, NIC: nic})
	n.names = &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return n.dial(ctx, network, netip.AddrPortFrom(names, 53))
	}}
	n.events <- tun.EventUp
	return n, nil
}

// DialContext opens a connection from the home; the home also looks up the name.
func (n *Net) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	host, portName, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	port, err := net.DefaultResolver.LookupPort(ctx, network, portName)
	if err != nil {
		return nil, err
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		return n.dial(ctx, network, netip.AddrPortFrom(ip.Unmap(), uint16(port)))
	}
	// With the point at the end nothing of this computer's own network is tried as an ending.
	all, err := n.names.LookupNetIP(ctx, "ip4", strings.TrimSuffix(host, ".")+".")
	if err != nil {
		return nil, err
	}
	for i, ip := range all[:min(len(all), 3)] {
		limited, cancel := context.WithTimeout(ctx, 10*time.Second)
		var c net.Conn
		c, err = n.dial(limited, network, netip.AddrPortFrom(ip.Unmap(), uint16(port)))
		cancel()
		if err == nil || ctx.Err() != nil || i == len(all)-1 {
			return c, err
		}
	}
	return nil, err
}

func (n *Net) dial(ctx context.Context, network string, to netip.AddrPort) (net.Conn, error) {
	if !to.Addr().Is4() {
		return nil, &net.OpError{Op: "dial", Net: network, Err: fmt.Errorf("%s: only IPv4 goes through the home", to.Addr())}
	}
	at := tcpip.FullAddress{NIC: nic, Addr: tcpip.AddrFrom4(to.Addr().As4()), Port: to.Port()}
	switch network {
	case "tcp", "tcp4":
		c, err := gonet.DialContextTCP(ctx, n.stack, at, ipv4.ProtocolNumber)
		if err != nil {
			return nil, err
		}
		return c, nil
	case "udp", "udp4":
		c, err := gonet.DialUDP(n.stack, nil, &at, ipv4.ProtocolNumber)
		if err != nil {
			return nil, err
		}
		return c, nil
	}
	return nil, net.UnknownNetworkError(network)
}

// Listen takes connections from the other end, on this end's own address.
func (n *Net) Listen(port uint16) (net.Listener, error) {
	return gonet.ListenTCP(n.stack, tcpip.FullAddress{NIC: nic, Addr: tcpip.AddrFrom4(n.own.As4()), Port: port}, ipv4.ProtocolNumber)
}

// ---- tun.Device ----

func (n *Net) File() *os.File           { return nil }
func (n *Net) Name() (string, error)    { return "inside", nil }
func (n *Net) MTU() (int, error)        { return n.mtu, nil }
func (n *Net) Events() <-chan tun.Event { return n.events }
func (n *Net) BatchSize() int           { return batch }

func (n *Net) Read(into [][]byte, sizes []int, offset int) (int, error) {
	packet := n.link.ReadContext(n.ctx)
	count := 0
	for packet != nil {
		to := into[count][offset:]
		size := 0
		for _, part := range packet.AsSlices() {
			size += copy(to[size:], part)
		}
		sizes[count] = size
		packet.DecRef()
		count++
		if count == len(into) {
			break
		}
		packet = n.link.Read()
	}
	if count == 0 {
		return 0, os.ErrClosed
	}
	return count, nil
}

func (n *Net) Write(packets [][]byte, offset int) (int, error) {
	for _, p := range packets {
		p = p[offset:]
		if len(p) == 0 || p[0]>>4 != 4 {
			continue
		}
		b := stack.NewPacketBuffer(stack.PacketBufferOptions{Payload: buffer.MakeWithData(p)})
		n.link.InjectInbound(ipv4.ProtocolNumber, b)
		b.DecRef()
	}
	return len(packets), nil
}

// Close ends all connections.
func (n *Net) Close() error {
	n.once.Do(func() {
		n.cancel()
		n.stack.Close()
		n.link.Close()
		close(n.events)
	})
	return nil
}
