package visitor

import (
	"net"
	"sync/atomic"

	"github.com/pion/transport/v5"
)

// cable is what leads from his browser into the network. Pulled out, it lets nothing through in either direction, and nobody hears of that.
type cable struct {
	transport.Net
	out *atomic.Bool
}

func (c cable) ListenPacket(network, address string) (net.PacketConn, error) {
	at, err := net.ResolveUDPAddr(network, address)
	if err != nil {
		return nil, err
	}
	return c.ListenUDP(network, at)
}

func (c cable) ListenUDP(network string, at *net.UDPAddr) (transport.UDPConn, error) {
	conn, err := c.Net.ListenUDP(network, at)
	if err != nil {
		return nil, err
	}
	return plug{conn, c.out}, nil
}

type plug struct {
	transport.UDPConn
	out *atomic.Bool
}

func (p plug) WriteTo(b []byte, to net.Addr) (int, error) {
	if p.out.Load() {
		return len(b), nil
	}
	return p.UDPConn.WriteTo(b, to)
}

func (p plug) ReadFrom(b []byte) (int, net.Addr, error) {
	for {
		n, from, err := p.UDPConn.ReadFrom(b)
		if err != nil || !p.out.Load() {
			return n, from, err
		}
	}
}
