package computer

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"strconv"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"golang.zx2c4.com/wireguard/conn"
	"golang.zx2c4.com/wireguard/device"
)

// control prepares a socket before its first packet. Here it ties it to the card that leads to the internet.
type control func(network, address string, c syscall.RawConn) error

// outside is the way out of WireGuard: sockets that stay on the computer's own card, also while everything else goes into
// the tunnel. Without that the tunnel would swallow itself.
//
// As long as it wears a disguise, everything goes out in it. What comes is understood with and without it: WireGuard
// looks who it is from.
type outside struct {
	wears atomic.Pointer[disguise]
	// began is when WireGuard has last asked the other end for a new connection.
	began atomic.Pointer[time.Time]
	// sent is what WireGuard wanted to send, in bytes, also where the system has refused it: no answer comes to that either.
	sent atomic.Uint64

	mu     sync.Mutex
	tie    control
	v4, v6 *net.UDPConn
}

// on says at which card the next sockets go out.
func (o *outside) on(tie control) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.tie = tie
}

func (o *outside) wear(d *disguise, isOn bool) {
	if !isOn {
		d = nil
	}
	o.wears.Store(d)
}

// room is what may wait in the system for WireGuard, in bytes. Its own sockets ask for as much.
const room = 7 << 20

var (
	_       conn.Bind = (*outside)(nil)
	packets           = sync.Pool{New: func() any { b := make([]byte, 0, 2048); return &b }}
)

func (o *outside) SetMark(uint32) error { return nil }
func (o *outside) BatchSize() int       { return 1 }

func (o *outside) Open(port uint16) ([]conn.ReceiveFunc, uint16, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.v4 != nil || o.v6 != nil {
		return nil, 0, conn.ErrBindAlreadyOpen
	}
	listen := net.ListenConfig{Control: o.tie}
	open := func(network string) (*net.UDPConn, error) {
		packets, err := listen.ListenPacket(context.Background(), network, ":"+strconv.Itoa(int(port)))
		if err != nil {
			return nil, err
		}
		c := packets.(*net.UDPConn)
		_, _ = c.SetReadBuffer(room), c.SetWriteBuffer(room) // as much as the system gives
		return c, nil
	}
	var receive []conn.ReceiveFunc
	v4, err := open("udp4")
	if err == nil {
		port = uint16(v4.LocalAddr().(*net.UDPAddr).Port)
		receive = append(receive, o.receive(v4))
	}
	v6, err6 := open("udp6")
	if err6 == nil {
		receive = append(receive, o.receive(v6))
	}
	// A computer without one of the two kinds of addresses is no error.
	if len(receive) == 0 {
		return nil, 0, errors.Join(err, err6)
	}
	o.v4, o.v6 = v4, v6
	return receive, port, nil
}

func (o *outside) receive(c *net.UDPConn) conn.ReceiveFunc {
	return func(into [][]byte, sizes []int, from []conn.Endpoint) (int, error) {
		n, at, err := c.ReadFromUDPAddrPort(into[0])
		if errors.Is(err, net.ErrClosed) {
			return 0, err
		}
		if err != nil {
			// It passes with the fault of the network. At an error WireGuard would stop listening for good.
			time.Sleep(100 * time.Millisecond)
			return 0, nil
		}
		if p := into[0][:n]; !isPlain(p) {
			if d := o.wears.Load(); d != nil {
				n = d.open(p) // WireGuard throws an empty packet away
			}
		}
		if into[0][0] == asks && isPlain(into[0][:n]) && o.hasAsked() {
			n = 0
		}
		sizes[0], from[0] = n, end(netip.AddrPortFrom(at.Addr().Unmap(), at.Port()))
		return 1, nil
	}
}

// hasAsked: what the other end asks at the same moment counts for nothing. WireGuard for Go mixes the two up
// (ConsumeMessageResponse does not look again whether the connection is still the one it has asked for), says that it is
// connected, and throws every answer away until it begins anew, 15 seconds later. It happens when a network lets through at
// once what it has held back. The other end asks again after as long as this, and is heard then: an exit that nobody
// answers gives up the connection that it has.
func (o *outside) hasAsked() bool {
	began := o.began.Load()
	return began != nil && time.Since(*began) < device.RekeyTimeout
}

func (o *outside) Send(messages [][]byte, to conn.Endpoint) error {
	at, ok := to.(end)
	if !ok {
		return conn.ErrWrongEndpointType
	}
	for _, message := range messages {
		o.sent.Add(uint64(len(message)))
		if message[0] == asks {
			now := time.Now()
			o.began.Store(&now)
		}
	}
	o.mu.Lock()
	c := o.v4
	if at.DstIP().Is6() {
		c = o.v6
	}
	o.mu.Unlock()
	if c == nil {
		return syscall.EAFNOSUPPORT
	}
	d := o.wears.Load()
	for _, message := range messages {
		if d == nil || len(message) < shortest {
			if _, err := c.WriteToUDPAddrPort(message, netip.AddrPort(at)); err != nil {
				return err
			}
			continue
		}
		p := packets.Get().(*[]byte)
		*p = d.close(*p, message)
		_, err := c.WriteToUDPAddrPort(*p, netip.AddrPort(at))
		packets.Put(p)
		if err != nil {
			return err
		}
	}
	return nil
}

func (o *outside) Close() error {
	o.mu.Lock()
	defer o.mu.Unlock()
	var all error
	for _, c := range []*net.UDPConn{o.v4, o.v6} {
		if c != nil {
			all = errors.Join(all, c.Close())
		}
	}
	o.v4, o.v6 = nil, nil
	return all
}

func (o *outside) ParseEndpoint(text string) (conn.Endpoint, error) {
	at, err := netip.ParseAddrPort(text)
	return end(at), err
}

// end is an address at the other end.
type end netip.AddrPort

func (e end) ClearSrc()           {}
func (e end) SrcToString() string { return "" }
func (e end) SrcIP() netip.Addr   { return netip.Addr{} }
func (e end) DstToString() string { return netip.AddrPort(e).String() }
func (e end) DstIP() netip.Addr   { return netip.AddrPort(e).Addr() }
func (e end) DstToBytes() []byte {
	b, _ := netip.AddrPort(e).MarshalBinary()
	return b
}
