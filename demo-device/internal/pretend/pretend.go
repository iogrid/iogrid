// Package pretend is the line of a visitor, for tests and for measuring: as narrow, as long and as bad as one wants it. The machines that
// run our checks let nobody shape a real one. Both ways to him go through the same line, as they do at home: what comes over UDP
// (Net), and the connection to the relay (Edge).
package pretend

import (
	"encoding/binary"
	"math"
	"math/rand/v2"
	"net"
	"sync"
	"time"

	"github.com/pion/transport/v5"
	"github.com/pion/transport/v5/packetio"
	"github.com/pion/transport/v5/stdnet"
)

// Form is one direction of a line.
type Form struct {
	Kbps  int           // 0: as wide as the machine
	Delay time.Duration // of each packet, one way
	Queue time.Duration // how long a packet may wait in the router at the narrow place; what would wait longer is lost. 0: 200 ms
	Loss  float64       // the part that is lost anywhere, 0 to 1
}

// pipe is one direction.
type pipe struct {
	mu   sync.Mutex
	form Form
	free time.Time // when the narrow place has sent all that waits
}

func (p *pipe) set(f Form) {
	if f.Queue == 0 {
		f.Queue = 200 * time.Millisecond
	}
	p.mu.Lock()
	p.form = f
	p.mu.Unlock()
}

func (f Form) takes(size int) time.Duration {
	if f.Kbps == 0 {
		return 0
	}
	return time.Duration(float64(size) * 8 / float64(f.Kbps) * float64(time.Millisecond))
}

// packet says when one arrives, or that it is lost.
func (p *pipe) packet(size int, now time.Time) (at time.Time, ok bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.free.Before(now) {
		p.free = now
	}
	if p.free.Sub(now) > p.form.Queue {
		return at, false
	}
	p.free = p.free.Add(p.form.takes(size))
	return p.free.Add(p.form.Delay), rand.Float64() >= p.form.Loss
}

const segment = 1448 // bytes of TCP in one packet

// talk is one connection of TCP in one direction. It waits for its turn and loses nothing: what is lost comes again one round trip
// later, and all behind it waits for that. With losses it is also slower than the line: 1.22 segments a round trip, divided by the root
// of the loss (Mathis and others, 1997). It is a model: the way in which one kind of TCP starts and brakes is not in it.
type talk struct{ next time.Time }

// takes says when a segment arrives, or after which time it can go.
func (t *talk) takes(p *pipe, size int, now time.Time, round time.Duration) (at time.Time, wait time.Duration) {
	if wait := t.next.Sub(now); wait > 0 {
		return at, wait
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.free.Before(now) {
		p.free = now
	}
	if wait := p.free.Sub(now) - p.form.Queue; wait > 0 {
		return at, wait
	}
	p.free = p.free.Add(p.form.takes(size))
	at = p.free.Add(p.form.Delay)
	if p.form.Loss > 0 {
		most := 1.22 * segment / round.Seconds() / math.Sqrt(p.form.Loss) // bytes a second
		if t.next.Before(now.Add(-round)) {
			t.next = now.Add(-round) // what it may send at once after a pause
		}
		t.next = t.next.Add(time.Duration(float64(size) / most * float64(time.Second)))
		if rand.Float64() < p.form.Loss {
			at = at.Add(round)
		}
	}
	return at, 0
}

// Line is both directions, as he sees them.
type Line struct {
	down, up pipe

	mu     sync.Mutex
	closed bool // for UDP
	was    int  // goes up with each Change
}

// New makes a line.
func New(down, up Form) *Line {
	l := &Line{}
	l.Set(down, up)
	return l
}

// Set gives the line another form. What is on it stays.
func (l *Line) Set(down, up Form) {
	l.down.set(down)
	l.up.set(up)
}

// NoUDP is a network that lets only TCP through.
func (l *Line) NoUDP(yes bool) {
	l.mu.Lock()
	l.closed = yes
	l.mu.Unlock()
}

// Change is the walk from one network into another: nothing goes through any more over all that there is, and nobody hears of that. What
// begins from here on works.
func (l *Line) Change() {
	l.mu.Lock()
	l.was++
	l.mu.Unlock()
}

func (l *Line) now() (network int, udp bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.was, !l.closed
}

func (l *Line) round() time.Duration {
	l.down.mu.Lock()
	d := l.down.form.Delay
	l.down.mu.Unlock()
	l.up.mu.Lock()
	defer l.up.mu.Unlock()
	return max(d+l.up.form.Delay, time.Millisecond)
}

// row does things at their time, one after the other.
type row struct{ all chan thing }

type thing struct {
	at time.Time
	do func()
}

func newRow() row {
	r := row{make(chan thing, 1<<14)}
	go func() {
		for t := range r.all {
			time.Sleep(time.Until(t.at))
			t.do()
		}
	}()
	return r
}

// Net is the network of the machine: what it sends goes down the line, and what it gets came up.
type Net struct {
	*stdnet.Net
	Line *Line
}

// Net makes the network of a machine at the far end of the line.
func (l *Line) Net() (*Net, error) {
	real, err := stdnet.NewNet()
	return &Net{real, l}, err
}

// ListenPacket makes a socket at that end.
func (n *Net) ListenPacket(network, address string) (net.PacketConn, error) {
	at, err := net.ResolveUDPAddr(network, address)
	if err != nil {
		return nil, err
	}
	return n.ListenUDP(network, at)
}

// ListenUDP does too.
func (n *Net) ListenUDP(network string, at *net.UDPAddr) (transport.UDPConn, error) {
	real, err := n.Net.ListenUDP(network, at)
	if err != nil {
		return nil, err
	}
	c := &conn{UDPConn: real, line: n.Line, in: packetio.NewBuffer(), down: newRow(), up: newRow(), seen: map[string]int{}}
	go c.reads()
	return c, nil
}

type conn struct {
	transport.UDPConn
	line     *Line
	in       *packetio.Buffer
	down, up row

	mu     sync.Mutex
	shut   bool
	places []net.Addr
	seen   map[string]int // the network from which an address was first seen
}

// works says whether what goes to or comes from there gets through now.
func (c *conn) works(there net.Addr) (place int, ok bool) {
	now, udp := c.line.now()
	c.mu.Lock()
	defer c.mu.Unlock()
	name := there.String()
	first, known := c.seen[name]
	if !known {
		first = now
		c.seen[name] = now
		c.places = append(c.places, there)
	}
	for i, p := range c.places {
		if p.String() == name {
			place = i
		}
	}
	return place, udp && first == now && !c.shut
}

func (c *conn) put(r row, p *pipe, size int, do func()) {
	if at, ok := p.packet(size+28, time.Now()); ok { // with the heads of IP and UDP
		c.mu.Lock()
		defer c.mu.Unlock()
		if !c.shut {
			r.all <- thing{at, do}
		}
	}
}

func (c *conn) WriteTo(b []byte, to net.Addr) (int, error) {
	if _, ok := c.works(to); ok {
		data := append([]byte(nil), b...)
		c.put(c.down, &c.line.down, len(b), func() { _, _ = c.UDPConn.WriteTo(data, to) })
	}
	return len(b), nil
}

func (c *conn) reads() {
	buf := make([]byte, 1<<16)
	for {
		n, from, err := c.UDPConn.ReadFrom(buf)
		if err != nil {
			_ = c.in.Close()
			return
		}
		place, ok := c.works(from)
		if !ok {
			continue
		}
		data := append(binary.BigEndian.AppendUint16(nil, uint16(place)), buf[:n]...)
		c.put(c.up, &c.line.up, n, func() { _, _ = c.in.Write(data, nil) })
	}
}

func (c *conn) ReadFrom(b []byte) (int, net.Addr, error) {
	buf := make([]byte, len(b)+2)
	n, _, err := c.in.Read(buf, nil)
	if err != nil {
		return 0, nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return copy(b, buf[2:n]), c.places[binary.BigEndian.Uint16(buf)], nil
}

func (c *conn) SetReadDeadline(t time.Time) error { return c.in.SetReadDeadline(t) }

func (c *conn) SetDeadline(t time.Time) error { return c.in.SetReadDeadline(t) }

func (c *conn) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.shut {
		return net.ErrClosed
	}
	c.shut = true
	close(c.down.all)
	close(c.up.all)
	return c.UDPConn.Close()
}
