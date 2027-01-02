package vpndirect

import (
	"container/heap"
	"encoding/binary"
	"math/rand/v2"
	"net"
	"net/netip"
	"sync"
	"syscall"
	"time"

	"golang.zx2c4.com/wireguard/conn"
)

// A world with routers of every kind, lines with a length, a speed and losses, all in the memory of this test. The
// programs in it are the real ones.

type packet struct {
	at   time.Time
	turn uint64
	do   func()
}

type packets []packet

func (p packets) Len() int { return len(p) }
func (p packets) Less(i, j int) bool {
	return p[i].at.Before(p[j].at) || p[i].at.Equal(p[j].at) && p[i].turn < p[j].turn
}
func (p packets) Swap(i, j int) { p[i], p[j] = p[j], p[i] }
func (p *packets) Push(x any)   { *p = append(*p, x.(packet)) }
func (p *packets) Pop() any {
	old := *p
	last := old[len(old)-1]
	*p = old[:len(old)-1]
	return last
}

type world struct {
	mu     sync.Mutex
	later  packets
	turn   uint64
	kick   chan struct{}
	ended  chan struct{}
	owners map[netip.Addr]func(from, to netip.AddrPort, data []byte)
	// way is asked for each packet in the internet whether it goes on.
	way  func(from, to netip.AddrPort, data []byte) bool
	last byte
}

func newWorld() *world {
	w := &world{kick: make(chan struct{}, 1), ended: make(chan struct{}), owners: map[netip.Addr]func(from, to netip.AddrPort, data []byte){}}
	go w.run()
	return w
}

func (w *world) run() {
	for {
		w.mu.Lock()
		wait := time.Hour
		var due []func()
		for len(w.later) > 0 {
			if left := time.Until(w.later[0].at); left > 0 {
				wait = left
				break
			}
			due = append(due, heap.Pop(&w.later).(packet).do)
		}
		w.mu.Unlock()
		for _, do := range due {
			do()
		}
		if len(due) > 0 {
			continue
		}
		select {
		case <-w.ended:
			return
		case <-w.kick:
		case <-time.After(wait):
		}
	}
}

func (w *world) at(t time.Time, do func()) {
	w.mu.Lock()
	w.turn++
	heap.Push(&w.later, packet{t, w.turn, do})
	first := w.later[0].turn == w.turn
	w.mu.Unlock()
	if first {
		select {
		case w.kick <- struct{}{}:
		default:
		}
	}
}

// outside is an address in the internet that nobody has yet.
func (w *world) outside() netip.Addr {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.last++
	return netip.AddrFrom4([4]byte{198, 51, 100, w.last})
}

// owns: what comes for the address goes to owner.
func (w *world) owns(at netip.Addr, owner func(from, to netip.AddrPort, data []byte)) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.owners[at] = owner
}

// onTheWay: somebody who sees each packet, and says whether it goes on.
func (w *world) onTheWay(way func(from, to netip.AddrPort, data []byte) bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.way = way
}

// internet brings a packet to whoever has the address.
func (w *world) internet(from, to netip.AddrPort, data []byte) {
	w.mu.Lock()
	owner, way := w.owners[to.Addr()], w.way
	w.mu.Unlock()
	if owner != nil && (way == nil || way(from, to, data)) {
		owner(from, to, data)
	}
}

// stun is a server that says from where it is asked (RFC 8489).
func (w *world) stun() netip.AddrPort {
	own := netip.AddrPortFrom(w.outside(), 3478)
	w.owns(own.Addr(), func(from, to netip.AddrPort, data []byte) {
		if len(data) < 20 || to != own || data[0] != 0 || data[1] != 1 {
			return
		}
		answer := append([]byte{1, 1, 0, 12}, data[4:20]...)
		answer = append(answer, 0, 0x20, 0, 8, 0, 1)
		answer = binary.BigEndian.AppendUint16(answer, from.Port()^0x2112)
		ip := from.Addr().As4()
		answer = binary.BigEndian.AppendUint32(answer, binary.BigEndian.Uint32(ip[:])^0x2112a442)
		w.internet(own, from, answer)
	})
	return own
}

// pipe is one direction of a line.
type pipe struct {
	delay time.Duration
	rate  float64 // bytes a second; 0: any
	loss  float64
	queue time.Duration // what waits longer than this is lost
	free  time.Time
	mu    sync.Mutex
}

func (p *pipe) push(w *world, size int, do func()) {
	p.mu.Lock()
	now := time.Now()
	if rand.Float64() < p.loss || p.free.Sub(now) > p.queue && p.rate > 0 {
		p.mu.Unlock()
		return
	}
	if p.free.Before(now) {
		p.free = now
	}
	if p.rate > 0 {
		p.free = p.free.Add(time.Duration(float64(size+28) / p.rate * float64(time.Second)))
	}
	at := p.free.Add(p.delay)
	p.mu.Unlock()
	w.at(at, do)
}

type (
	filter int
	// router is one that hides what is behind it.
	router struct {
		w     *world
		outer netip.Addr
		// onePort: the same port outside, whoever is spoken to. Otherwise a new one for each.
		onePort bool
		// lets says who may send in: everybody, those spoken to, or those with exactly the same port.
		lets filter
		mu   sync.Mutex
		out  map[[2]netip.AddrPort]*opened
		in   map[uint16]*opened
	}
	opened struct {
		inner netip.AddrPort
		port  uint16
		spoke map[netip.AddrPort]bool
	}
)

const (
	everybody filter = iota
	sameAddress
	samePort
)

func (w *world) router(outer netip.Addr, onePort bool, lets filter) *router {
	r := &router{w: w, outer: outer, onePort: onePort, lets: lets, out: map[[2]netip.AddrPort]*opened{}, in: map[uint16]*opened{}}
	return r
}

func (r *router) sends(from, to netip.AddrPort) netip.AddrPort {
	r.mu.Lock()
	defer r.mu.Unlock()
	key := [2]netip.AddrPort{from}
	if !r.onePort {
		key[1] = to
	}
	o := r.out[key]
	if o == nil {
		o = &opened{inner: from, spoke: map[netip.AddrPort]bool{}}
		for o.port = uint16(1024 + rand.IntN(64512)); r.in[o.port] != nil; o.port = uint16(1024 + rand.IntN(64512)) {
		}
		r.out[key], r.in[o.port] = o, o
	}
	o.spoke[to] = true
	if r.lets == sameAddress {
		o.spoke[netip.AddrPortFrom(to.Addr(), 0)] = true
	}
	return netip.AddrPortFrom(r.outer, o.port)
}

func (r *router) gets(from, to netip.AddrPort) (netip.AddrPort, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	o := r.in[to.Port()]
	if o == nil {
		return to, false
	}
	switch r.lets {
	case sameAddress:
		from = netip.AddrPortFrom(from.Addr(), 0)
	case everybody:
		return o.inner, true
	}
	return o.inner, o.spoke[from]
}

// network is one that a computer or a phone can be in.
type network struct {
	w       *world
	v4, v6  netip.Addr
	routers []*router // from the inside to the outside
	noUDP   bool
	up      *pipe
	down    *pipe
	near    map[netip.Addr]*network // who else is in the same house

	mu    sync.Mutex
	wall  map[[2]netip.AddrPort]bool // IPv6: only who was spoken to gets in
	taker func(from, to netip.AddrPort, data []byte)
	cut   bool
}

// network makes one behind the routers; v6 when it has IPv6 as well.
func (w *world) network(up, down *pipe, v6 bool, routers ...*router) *network {
	n := &network{w: w, routers: routers, up: up, down: down, near: map[netip.Addr]*network{}, wall: map[[2]netip.AddrPort]bool{}}
	n.v4 = netip.AddrFrom4([4]byte{192, 168, byte(rand.IntN(256)), byte(2 + rand.IntN(250))})
	if len(routers) == 0 {
		n.v4 = w.outside()
		w.owns(n.v4, n.arrives)
	} else {
		w.owns(routers[len(routers)-1].outer, n.arrives)
	}
	if v6 {
		// A network of its own: a home takes no stranger from the one it is in.
		ip := [16]byte{0x20, 1, 0xd, 0xb8}
		binary.BigEndian.PutUint32(ip[4:], rand.Uint32())
		binary.BigEndian.PutUint64(ip[8:], rand.Uint64())
		n.v6 = netip.AddrFrom16(ip)
		w.owns(n.v6, n.arrives)
	}
	return n
}

func (n *network) addresses() []netip.Addr {
	all := []netip.Addr{n.v4}
	if n.v6.IsValid() {
		all = append(all, n.v6)
	}
	return all
}

func (n *network) isCut() bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.cut || n.noUDP
}

func (n *network) setCut(cut bool) {
	n.mu.Lock()
	n.cut = cut
	n.mu.Unlock()
}

// leaves takes a packet from the port of the computer in it. The bytes are its own.
func (n *network) leaves(port uint16, to netip.AddrPort, data []byte) error {
	six := to.Addr().Is6()
	if six && !n.v6.IsValid() {
		return syscall.ENETUNREACH
	}
	from := netip.AddrPortFrom(n.v4, port)
	if six {
		from = netip.AddrPortFrom(n.v6, port)
	}
	if other := n.near[to.Addr()]; other != nil {
		n.w.at(time.Now().Add(time.Millisecond), func() { other.hands(from, to, data) })
		return nil
	}
	if to.Addr().IsPrivate() {
		return nil // nobody has it here
	}
	n.up.push(n.w, len(data), func() {
		if n.isCut() {
			return
		}
		if six {
			n.mu.Lock()
			n.wall[[2]netip.AddrPort{from, to}] = true
			n.mu.Unlock()
		} else {
			for _, r := range n.routers {
				from = r.sends(from, to)
			}
		}
		n.w.internet(from, to, data)
	})
	return nil
}

func (n *network) arrives(from, to netip.AddrPort, data []byte) {
	if n.isCut() {
		return
	}
	if to.Addr().Is6() {
		n.mu.Lock()
		open := n.wall[[2]netip.AddrPort{to, from}]
		n.mu.Unlock()
		if !open {
			return
		}
	}
	for i := len(n.routers) - 1; i >= 0 && to.Addr().Is4(); i-- {
		inner, open := n.routers[i].gets(from, to)
		if !open {
			return
		}
		to = inner
	}
	n.down.push(n.w, len(data), func() { n.hands(from, to, data) })
}

func (n *network) hands(from, to netip.AddrPort, data []byte) {
	n.mu.Lock()
	taker := n.taker
	n.mu.Unlock()
	if taker != nil {
		taker(from, to, data)
	}
}

func (n *network) take(taker func(from, to netip.AddrPort, data []byte)) {
	n.mu.Lock()
	n.taker = taker
	n.mu.Unlock()
}

// ---- The home's program: its sockets go to one of ours, with the address before each packet ----

type entrance struct {
	socket *net.UDPConn
	n      *network
}

func (n *network) entrance() (addresses []string, end func()) {
	var all []*entrance
	for range n.addresses() {
		s, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
		if err != nil {
			panic(err)
		}
		_ = s.SetReadBuffer(4 << 20)
		_ = s.SetWriteBuffer(4 << 20)
		e := &entrance{s, n}
		all = append(all, e)
		addresses = append(addresses, s.LocalAddr().String())
		go func() {
			b := make([]byte, 2048)
			for {
				size, from, err := s.ReadFromUDPAddrPort(b)
				if err != nil {
					return
				}
				if size < 18 {
					continue
				}
				to := netip.AddrPortFrom(netip.AddrFrom16([16]byte(b[:16])).Unmap(), binary.BigEndian.Uint16(b[16:]))
				_ = n.leaves(from.Port(), to, append([]byte(nil), b[18:size]...))
			}
		}()
	}
	n.take(func(from, to netip.AddrPort, data []byte) {
		e := all[0]
		if to.Addr().Is6() {
			e = all[1]
		}
		ip := from.Addr().As16()
		b := append(make([]byte, 0, 18+len(data)), ip[:]...)
		b = append(binary.BigEndian.AppendUint16(b, from.Port()), data...)
		_, _ = e.socket.WriteToUDPAddrPort(b, netip.AddrPortFrom(netip.AddrFrom4([4]byte{127, 0, 0, 1}), to.Port()))
	})
	return addresses, func() {
		for _, e := range all {
			_ = e.socket.Close()
		}
	}
}

// ---- The device: it moves from one network to another ----

type come struct {
	from netip.AddrPort
	data []byte
}

// phone is what the device's program has instead of the system's sockets.
type phone struct {
	mu    sync.Mutex
	n     *network
	ports map[uint16]*socket
	main  *socket
	also  []netip.Addr
}

func newPhone(n *network) *phone {
	p := &phone{ports: map[uint16]*socket{}}
	p.move(n)
	return p
}

func (p *phone) move(n *network) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.n != nil {
		p.n.take(nil)
	}
	p.n = n
	n.take(func(from, to netip.AddrPort, data []byte) {
		p.mu.Lock()
		s := p.ports[to.Port()]
		p.mu.Unlock()
		if s != nil {
			select {
			case s.come <- come{from, data}:
			default: // as in the system: its room is full
			}
		}
	})
}

func (p *phone) network() *network {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.n
}

func (p *phone) addresses() []netip.Addr {
	all := p.network().addresses()
	p.mu.Lock()
	defer p.mu.Unlock()
	return append(all, p.also...)
}

// alsoHas: another program has given these addresses to this computer.
func (p *phone) alsoHas(all ...netip.Addr) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.also = all
}

func (p *phone) leavesFrom(to netip.AddrPort) netip.Addr {
	if n := p.network(); to.Addr().Is4() {
		return n.v4
	} else {
		return n.v6
	}
}

func (p *phone) open(port uint16) *socket {
	p.mu.Lock()
	defer p.mu.Unlock()
	for port == 0 || p.ports[port] != nil {
		port = uint16(20000 + rand.IntN(40000))
	}
	s := &socket{p: p, port: port, come: make(chan come, 4096), closed: make(chan struct{})}
	p.ports[port] = s
	return s
}

type socket struct {
	p      *phone
	port   uint16
	come   chan come
	closed chan struct{}
	once   sync.Once
}

func (s *socket) Close() error {
	s.once.Do(func() {
		close(s.closed)
		s.p.mu.Lock()
		delete(s.p.ports, s.port)
		s.p.mu.Unlock()
	})
	return nil
}

func (s *socket) ReadFrom(b []byte) (int, net.Addr, error) {
	select {
	case c := <-s.come:
		return copy(b, c.data), net.UDPAddrFromAddrPort(c.from), nil
	case <-s.closed:
		return 0, nil, net.ErrClosed
	}
}

func (s *socket) WriteTo(b []byte, to net.Addr) (int, error) {
	select {
	case <-s.closed:
		return 0, net.ErrClosed
	default:
	}
	at := to.(*net.UDPAddr).AddrPort()
	return len(b), s.p.network().leaves(s.port, netip.AddrPortFrom(at.Addr().Unmap(), at.Port()), append([]byte(nil), b...))
}

func (s *socket) LocalAddr() net.Addr              { return &net.UDPAddr{Port: int(s.port)} }
func (s *socket) SetDeadline(time.Time) error      { return nil }
func (s *socket) SetReadDeadline(time.Time) error  { return nil }
func (s *socket) SetWriteDeadline(time.Time) error { return nil }

// The conn.Bind of wireguard-go.

type there struct{ netip.AddrPort }

func (there) ClearSrc()             {}
func (there) SrcToString() string   { return "" }
func (t there) DstToString() string { return t.String() }
func (t there) DstToBytes() []byte  { b, _ := t.MarshalBinary(); return b }
func (t there) DstIP() netip.Addr   { return t.Addr() }
func (there) SrcIP() netip.Addr     { return netip.Addr{} }

func (p *phone) ParseEndpoint(s string) (conn.Endpoint, error) {
	at, err := netip.ParseAddrPort(s)
	return there{at}, err
}

func (p *phone) SetMark(uint32) error { return nil }
func (p *phone) BatchSize() int       { return conn.IdealBatchSize }

func (p *phone) Open(port uint16) ([]conn.ReceiveFunc, uint16, error) {
	s := p.open(port)
	p.mu.Lock()
	p.main = s
	p.mu.Unlock()
	return []conn.ReceiveFunc{func(into [][]byte, sizes []int, eps []conn.Endpoint) (int, error) {
		var c come
		select {
		case c = <-s.come:
		case <-s.closed:
			return 0, net.ErrClosed
		}
		n := 0
		for {
			sizes[n], eps[n] = copy(into[n], c.data), there{c.from}
			if n++; n == len(into) {
				return n, nil
			}
			select {
			case c = <-s.come:
			default:
				return n, nil
			}
		}
	}}, s.port, nil
}

func (p *phone) mainSocket() *socket {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.main
}

func (p *phone) Close() error {
	if s := p.mainSocket(); s != nil {
		return s.Close()
	}
	return nil
}

func (p *phone) Send(all [][]byte, to conn.Endpoint) error {
	for _, b := range all {
		if err := p.network().leaves(p.mainSocket().port, to.(there).AddrPort, append([]byte(nil), b...)); err != nil {
			return err
		}
	}
	return nil
}
