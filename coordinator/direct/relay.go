package direct

import (
	"net"
	"os"
	"sync"
	"sync/atomic"
	"time"
)

// Link is what an end has of our service: it says words to the other end, and carries packets while no direct
// way is open. Both return at once.
type Link interface {
	Say(Message)
	Carry(slot byte, packet []byte)
}

// relayed is the way over our service, as a socket for QUIC. It outlives the link under it: while there is
// none, packets are lost, as anywhere else on the internet.
type relayed struct {
	address *net.UDPAddr
	link    atomic.Pointer[linked]
	came    chan []byte
	over    chan struct{}
	once    sync.Once
	// quicTransport.Close wakes a reader with a deadline in the past.
	wake chan struct{}
}

type linked struct {
	Link
	slot byte
}

func newRelayed(address *net.UDPAddr) *relayed {
	return &relayed{address: address, came: make(chan []byte, packetsWaiting), over: make(chan struct{}), wake: make(chan struct{}, 1)}
}

// deliver takes a packet that our service has brought. Nobody may change it afterwards.
func (r *relayed) deliver(packet []byte) {
	select {
	case r.came <- packet:
	default: // as a router does
	}
}

func (r *relayed) ReadFrom(b []byte) (int, net.Addr, error) {
	select {
	case packet := <-r.came:
		return copy(b, packet), r.address, nil
	case <-r.wake:
		return 0, nil, os.ErrDeadlineExceeded
	case <-r.over:
		return 0, nil, net.ErrClosed
	}
}

func (r *relayed) WriteTo(b []byte, _ net.Addr) (int, error) {
	if l := r.link.Load(); l != nil {
		l.Carry(l.slot, b)
	}
	return len(b), nil
}

func (r *relayed) Close() error {
	r.once.Do(func() { close(r.over) })
	return nil
}

func (r *relayed) LocalAddr() net.Addr         { return r.address }
func (r *relayed) SetDeadline(time.Time) error { return nil }
func (r *relayed) SetReadDeadline(at time.Time) error {
	if !at.IsZero() {
		select {
		case r.wake <- struct{}{}:
		default:
		}
	}
	return nil
}
func (r *relayed) SetWriteDeadline(time.Time) error { return nil }
