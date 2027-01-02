package way

import (
	"errors"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"golang.zx2c4.com/wireguard/conn"
	"golang.zx2c4.com/wireguard/device"
)

// bind is the network that WireGuard sees: one place, the home.
type bind struct {
	t      *Tunnel
	closed chan struct{}
	// now are the sockets of the network that this device is in. WireGuard does not notice when others take their
	// place, so nothing in it has to wait for that.
	now atomic.Pointer[sockets]
	mu  sync.Mutex
}

type sockets struct {
	receive []conn.ReceiveFunc
	// next is closed when there are newer ones.
	next chan struct{}
}

// noSockets is the network of a device that hides: nothing can leave by it, whatever the rest of this program asks for.
type noSockets struct{ batch int }

func (noSockets) Open(uint16) ([]conn.ReceiveFunc, uint16, error) { return nil, 0, nil }
func (noSockets) Close() error                                    { return nil }
func (noSockets) SetMark(uint32) error                            { return nil }
func (noSockets) Send([][]byte, conn.Endpoint) error              { return net.ErrClosed }
func (noSockets) ParseEndpoint(string) (conn.Endpoint, error)     { return nil, net.ErrClosed }
func (n noSockets) BatchSize() int                                { return n.batch }

// families is how many receive functions the sockets have at most: IPv4 and IPv6.
const families = 2

// homeEnd is that place. It has no address, because WireGuard has no use for one here.
type homeEnd struct{}

func (homeEnd) ClearSrc()           {}
func (homeEnd) SrcToString() string { return "" }
func (homeEnd) DstToString() string { return "home" }
func (homeEnd) DstToBytes() []byte  { return []byte("home") }
func (homeEnd) DstIP() netip.Addr   { return Home }
func (homeEnd) SrcIP() netip.Addr   { return Device }

func (b *bind) ParseEndpoint(string) (conn.Endpoint, error) { return homeEnd{}, nil }
func (b *bind) SetMark(mark uint32) error                   { return b.t.inner.SetMark(mark) }
func (b *bind) BatchSize() int                              { return b.t.inner.BatchSize() }

func (b *bind) Open(port uint16) ([]conn.ReceiveFunc, uint16, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.closed = make(chan struct{})
	b.now.Store(&sockets{next: make(chan struct{})})
	b.open(port)
	all := []conn.ReceiveFunc{b.others(b.closed)}
	for i := range families {
		all = append(all, b.direct(i, b.closed))
	}
	return all, uint16(b.t.port.Load()), nil
}

func (b *bind) open(port uint16) {
	receive, actual, err := b.t.inner.Open(port)
	if err != nil && port != 0 {
		receive, actual, err = b.t.inner.Open(0) // somebody else has it now
	}
	if err != nil {
		// The way through our server is still there.
		b.t.cfg.Log.Warn("no socket for the direct way", "error", err)
		receive = nil
	}
	b.t.port.Store(uint32(actual))
	was := b.now.Swap(&sockets{receive: receive[:min(len(receive), families)], next: make(chan struct{})})
	close(was.next)
}

// again opens new sockets, with the same port if that goes. After a change of the network the old ones may be dead.
func (b *bind) again() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed == nil {
		return
	}
	_ = b.t.inner.Close()
	b.open(uint16(b.t.port.Load()))
}

func (b *bind) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed != nil {
		close(b.closed)
		b.closed = nil
	}
	return b.t.inner.Close()
}

// direct receives from one of the main sockets, and keeps back what is not WireGuard's.
func (b *bind) direct(which int, closed <-chan struct{}) conn.ReceiveFunc {
	return func(packets [][]byte, sizes []int, eps []conn.Endpoint) (int, error) {
		for {
			s := b.now.Load()
			err := net.ErrClosed
			if which < len(s.receive) {
				var n int
				if n, err = s.receive[which](packets, sizes, eps); err == nil {
					b.sort(packets[:n], sizes, eps)
					return n, nil
				}
			}
			// WireGuard would give up after some errors; here it goes on, with the next sockets or with these.
			var soon <-chan time.Time
			if !errors.Is(err, net.ErrClosed) {
				soon = time.After(50 * time.Millisecond)
			}
			select {
			case <-closed:
				return 0, net.ErrClosed
			case <-s.next:
			case <-soon:
			}
		}
	}
}

func (b *bind) sort(packets [][]byte, sizes []int, eps []conn.Endpoint) {
	most := 0
	for i := range packets {
		p := packets[i][:sizes[i]]
		if isWireGuard(p) {
			eps[i] = homeEnd{}
			most = max(most, len(p))
			b.t.saw(p[0])
			continue
		}
		if len(p) > 0 {
			if at, err := netip.ParseAddrPort(eps[i].DstToString()); err == nil {
				b.t.datagram(place{at: netip.AddrPortFrom(at.Addr().Unmap(), at.Port())}, p)
			}
		}
		sizes[i] = 0
	}
	b.t.traffic(most)
}

// others receives what came through our server or by a socket that helps.
func (b *bind) others(closed <-chan struct{}) conn.ReceiveFunc {
	return func(packets [][]byte, sizes []int, eps []conn.Endpoint) (int, error) {
		n, most := 0, 0
		take := func(p []byte) {
			sizes[n], eps[n] = copy(packets[n], p), homeEnd{}
			most = max(most, len(p))
			n++
		}
		select {
		case p := <-b.t.came:
			take(p)
		case <-closed:
			return 0, net.ErrClosed
		}
		for n < len(packets) {
			select {
			case p := <-b.t.came:
				take(p)
				continue
			default:
			}
			break
		}
		b.t.traffic(most)
		return n, nil
	}
}

func (b *bind) Send(packets [][]byte, _ conn.Endpoint) error {
	t := b.t
	most := 0
	for _, p := range packets {
		most = max(most, len(p))
	}
	t.traffic(most)
	if len(packets) == 1 && packets[0][0] == device.MessageInitiationType {
		b.greet(packets)
		return nil
	}
	for until := time.Now().Add(waits); ; {
		r := t.route.Load()
		now := t.now()
		sent := false
		var err error
		switch {
		case r.fan != nil:
			for _, p := range packets {
				_, err = r.fan.WriteTo(p, r.fanTo)
			}
			sent = err == nil
		case r.direct != nil:
			err = t.inner.Send(packets, r.direct)
			var retried conn.ErrUDPGSODisabled
			if errors.As(err, &retried) {
				err = retried.RetryErr
			}
			sent = err == nil
		}
		if err != nil && isNoWay(err) {
			b.failed(r)
			go t.look()
			continue
		}
		var room <-chan struct{}
		if r.conn != 0 && t.line.isUp.Load() && (!sent || now > r.doubtAt) {
			room = t.line.put(r.conn, packets)
			sent = sent || room == nil
		}
		if sent {
			return nil
		}
		// No way at the moment. What comes out of the tunnel waits, and nothing is lost for it.
		left := time.Until(until)
		if left <= 0 {
			return nil
		}
		select {
		case <-r.changed:
		case <-room:
		case <-time.After(min(left, 20*time.Millisecond)):
		case <-t.ctx.Done():
			return net.ErrClosed
		}
	}
}

// failed: the system says that it cannot send there.
func (b *bind) failed(r *routes) {
	t := b.t
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.now()
	if t.route.Load() == r && t.cur != nil && t.cur.paths.used != nil {
		t.cur.paths.failed(now, t.cur.paths.used.place)
		t.settle(now)
		t.wake()
	}
}

// greet sends a greeting by all ways that the newest introduction has.
func (b *bind) greet(packets [][]byte) {
	t := b.t
	r := t.route.Load()
	if r.newest == nil {
		return
	}
	if t.line.isUp.Load() && t.line.put(r.newest.conn, packets) == nil {
		r.newest.greeted.Store(true)
	}
	if r.older {
		return // the home would take it for one of the introduction before
	}
	switch {
	case r.fan != nil:
		_, _ = r.fan.WriteTo(packets[0], r.fanTo)
		r.newest.greeted.Store(true)
	case r.direct != nil:
		_ = t.inner.Send(packets, r.direct)
		r.newest.greeted.Store(true)
	}
}

func isNoWay(err error) bool {
	for _, no := range []error{syscall.ENETUNREACH, syscall.EHOSTUNREACH, syscall.EADDRNOTAVAIL, syscall.ENETDOWN, syscall.EPERM, syscall.EACCES} {
		if errors.Is(err, no) {
			return true
		}
	}
	return false
}
