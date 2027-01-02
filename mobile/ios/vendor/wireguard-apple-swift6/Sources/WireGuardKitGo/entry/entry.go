// Package entry is a WireGuard device that can go through a second one: in at one computer, out at another. The entry
// knows the phone and sees only that it speaks to the exit; the exit knows the entry and not the phone. It is ours and
// not of wireguard-apple (docs/adr/0026 of iogrid).
//
// The settings are those of WireGuard, and after them one of three words with the settings of the entry:
//
//	entry=10.66.1.2   go through an entry, where the phone has this address; its settings follow
//	entry=            go straight on
//	entry_endpoint=   where the entry is to be found now; the rest stays
//
// Without any of them the way stays as it is. In the settings of each of the two computers may stand
//
//	disguise=<its public key>   what goes to it does not look like WireGuard
//	disguise=                   WireGuard as it is
package entry

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math/rand"
	"net"
	"net/netip"
	"os"
	"strings"
	"sync"
	"syscall"

	"golang.zx2c4.com/wireguard/conn"
	"golang.zx2c4.com/wireguard/device"
	"golang.zx2c4.com/wireguard/tun"
)

// Device is the one that has the traffic of the phone.
type Device struct {
	*device.Device
	log *device.Logger
	net *network
	out *wardrobe

	mu    sync.Mutex // one change of the way at a time
	entry *device.Device
	inTo  *wardrobe // the way out of the device of the entry
	door  *door
	gone  bool
}

// forget is the first step of every change of the way: no exit is named while the way changes.
const forget = "replace_peers=true\n"

func NewDevice(tun tun.Device, log *device.Logger) *Device {
	n := &network{direct: conn.NewStdNetBind()}
	out := &wardrobe{Bind: n}
	return &Device{Device: device.NewDevice(tun, beginsAlone(out), log), log: log, net: n, out: out}
}

// IpcSet takes the settings. Nothing of the phone ever goes to an exit past the entry that belongs to it: the exit of
// before is forgotten, then the way in changes, then the exit is named. When a step fails, nobody is named.
func (d *Device) IpcSet(settings string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.gone {
		return net.ErrClosed
	}
	own, word, address, entry := cut(settings)
	own, ours, said, err := disguised(own)
	if err != nil {
		return err
	}
	entry, theirs, alsoSaid, err := disguised(entry)
	if err != nil {
		return err
	}
	name := func() error {
		if said {
			d.out.wear(ours)
		}
		return d.Device.IpcSet(own)
	}
	switch {
	case word == "entry" && address != "":
		at, err := netip.ParseAddr(address)
		if err != nil || !at.Is4() {
			return fmt.Errorf("the address at the entry: %q", address)
		}
		if err := d.Device.IpcSet(forget); err != nil {
			return err
		}
		if err := d.open(at, entry, theirs); err != nil {
			return err
		}
		return name()
	case word == "entry" && d.door != nil:
		if err := d.Device.IpcSet(forget); err != nil {
			return err
		}
		d.shut()
		return name()
	case word == "entry_endpoint":
		if d.entry == nil {
			return errors.New("there is no entry")
		}
		if alsoSaid {
			d.inTo.wear(theirs)
		}
		if err := d.entry.IpcSet(entry); err != nil {
			return err
		}
	}
	return name()
}

// cut takes the settings apart where the word about the entry stands.
func cut(settings string) (own, word, value, entry string) {
	rest := settings
	for rest != "" {
		line, after, _ := strings.Cut(rest, "\n")
		if key, value, is := strings.Cut(line, "="); is && (key == "entry" || key == "entry_endpoint") {
			return settings[:len(settings)-len(rest)], key, value, after
		}
		rest = after
	}
	return settings, "", "", ""
}

func (d *Device) open(address netip.Addr, settings string, wears *disguise) error {
	if d.door != nil {
		d.inTo.wear(wears)
		// WireGuard first forgets the entry of before and takes the new one, then the address changes. What is on its way
		// in between is lost, and sent again.
		if err := d.entry.IpcSet(settings); err != nil {
			return err
		}
		d.door.moveTo(address)
		return nil
	}
	door := newDoor(address)
	inTo := &wardrobe{Bind: conn.NewStdNetBind(), wears: wears}
	entry := device.NewDevice(door, beginsAlone(inTo), &device.Logger{
		Verbosef: func(format string, args ...interface{}) { d.log.Verbosef("entry: "+format, args...) },
		Errorf:   func(format string, args ...interface{}) { d.log.Errorf("entry: "+format, args...) },
	})
	err := entry.IpcSet(settings)
	if err == nil {
		err = entry.Up()
	}
	if err != nil {
		entry.Close()
		return err
	}
	d.net.through(door)
	d.entry, d.inTo, d.door = entry, inTo, door
	return d.Device.BindUpdate()
}

func (d *Device) shut() {
	if d.door == nil {
		return
	}
	d.net.through(nil)
	if err := d.Device.BindUpdate(); err != nil {
		d.log.Errorf("Unable to go straight on: %v", err)
	}
	d.entry.Close()
	d.entry, d.door = nil, nil
}

// BindUpdate opens the sockets anew, after the phone has another network.
func (d *Device) BindUpdate() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.entry != nil {
		if err := d.entry.BindUpdate(); err != nil {
			return err
		}
	}
	return d.Device.BindUpdate()
}

func (d *Device) DisableSomeRoamingForBrokenMobileSemantics() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.entry != nil {
		d.entry.DisableSomeRoamingForBrokenMobileSemantics()
	}
	d.Device.DisableSomeRoamingForBrokenMobileSemantics()
}

func (d *Device) Close() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.gone = true
	d.Device.Close()
	if d.entry != nil {
		d.entry.Close()
		d.entry, d.door = nil, nil
	}
}

// network is what the device sends over: the phone's own network, or a door. While there is a door, no socket of the
// phone is open for the exit.
type network struct {
	direct conn.Bind

	mu     sync.RWMutex
	door   *door
	closed chan struct{} // of the door, as long as it is open
}

func (n *network) through(door *door) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.door = door
}

func (n *network) Open(port uint16) ([]conn.ReceiveFunc, uint16, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.closed != nil {
		return nil, 0, conn.ErrBindAlreadyOpen
	}
	if n.door == nil {
		return n.direct.Open(port)
	}
	door, closed := n.door, make(chan struct{})
	n.closed = closed
	// Port 0: the socket after this one takes a free port, and does not ask for this one, which is not the phone's.
	return []conn.ReceiveFunc{func(packets [][]byte, sizes []int, from []conn.Endpoint) (int, error) {
		return door.receive(packets, sizes, from, closed)
	}}, 0, nil
}

func (n *network) Close() error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.closed != nil {
		close(n.closed)
		n.closed = nil
	}
	return n.direct.Close()
}

func (n *network) Send(packets [][]byte, to conn.Endpoint) error {
	n.mu.RLock()
	door := n.door
	n.mu.RUnlock()
	if door == nil {
		if _, is := to.(behind); is {
			return conn.ErrWrongEndpointType
		}
		return n.direct.Send(packets, to)
	}
	var first error
	for _, b := range packets {
		if err := door.send(b, to); err != nil && first == nil {
			first = err
		}
	}
	return first
}

func (n *network) SetMark(mark uint32) error { return n.direct.SetMark(mark) }

// BatchSize is the same with a door and without, because a device asks once.
func (n *network) BatchSize() int { return n.direct.BatchSize() }

// behind is an end that was named or heard while there was a door. It is never spoken to past one, also not by what is
// still under way in the device when the door goes: an answer to a handshake, for example.
type behind struct{ *conn.StdNetEndpoint }

func (n *network) ParseEndpoint(s string) (conn.Endpoint, error) {
	n.mu.RLock()
	defer n.mu.RUnlock()
	end, err := n.direct.ParseEndpoint(s)
	if std, is := end.(*conn.StdNetEndpoint); is && err == nil && n.door != nil {
		return behind{std}, nil
	}
	return end, err
}

const (
	ipHeader  = 20
	udpHeader = 8
	headers   = ipHeader + udpHeader
	udp       = 17
	// What fits into the packets of an ordinary network with WireGuard around it.
	mtu = 1420
	// So many packets wait for the other device before the one that sends has to.
	waiting = 128
)

type packet struct {
	data []byte
	from netip.AddrPort
}

// door is the network card of the entry's device. What the phone's device sends comes out of it as UDP over IPv4, and
// the answers go back the same way.
type door struct {
	out, in chan packet
	closed  chan struct{}
	once    sync.Once
	events  chan tun.Event
	buffers sync.Pool

	mu      sync.RWMutex
	address netip.Addr
	port    uint16
	id      uint16
}

func newDoor(address netip.Addr) *door {
	d := &door{
		out: make(chan packet, waiting), in: make(chan packet, waiting), closed: make(chan struct{}), events: make(chan tun.Event),
		buffers: sync.Pool{New: func() interface{} { b := make([]byte, mtu); return &b }},
	}
	d.moveTo(address)
	return d
}

// moveTo gives the phone another address at another entry, and another port, so that nothing of before is taken for
// something new.
func (d *door) moveTo(address netip.Addr) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.address, d.port = address, uint16(49152+rand.Intn(65536-49152))
}

func (d *door) buffer(size int) []byte {
	if size > mtu {
		return make([]byte, size)
	}
	return (*d.buffers.Get().(*[]byte))[:size]
}

func (d *door) done(b []byte) {
	if cap(b) == mtu {
		b = b[:mtu]
		d.buffers.Put(&b)
	}
}

func (d *door) send(b []byte, end conn.Endpoint) error {
	to, err := netip.ParseAddrPort(end.DstToString())
	if err != nil {
		return err
	}
	if !to.Addr().Unmap().Is4() {
		return syscall.EAFNOSUPPORT // through an entry there is IPv4 alone
	}
	if len(b) > mtu-headers {
		return syscall.EMSGSIZE
	}
	d.mu.Lock()
	from, port := d.address.As4(), d.port
	d.id++
	id := d.id
	d.mu.Unlock()

	p := d.buffer(headers + len(b))
	dst := to.Addr().Unmap().As4()
	ip, u := p[:ipHeader], p[ipHeader:headers]
	ip[0], ip[1] = 4<<4|ipHeader/4, 0
	binary.BigEndian.PutUint16(ip[2:], uint16(len(p)))
	binary.BigEndian.PutUint16(ip[4:], id)
	ip[6], ip[7], ip[8], ip[9], ip[10], ip[11] = 0, 0, 64, udp, 0, 0
	copy(ip[12:], from[:])
	copy(ip[16:], dst[:])
	binary.BigEndian.PutUint16(ip[10:], ^sum(ip, 0))
	binary.BigEndian.PutUint16(u[0:], port)
	binary.BigEndian.PutUint16(u[2:], to.Port())
	binary.BigEndian.PutUint16(u[4:], uint16(udpHeader+len(b)))
	u[6], u[7] = 0, 0
	copy(p[headers:], b)
	check := ^sum(p[ipHeader:], uint32(sum(ip[12:], udp+uint32(udpHeader+len(b)))))
	if check == 0 {
		check = 0xffff // 0 says that there is none
	}
	binary.BigEndian.PutUint16(u[6:], check)

	select {
	case d.out <- packet{data: p}:
		return nil
	case <-d.closed:
		return net.ErrClosed
	}
}

// sum is the one of RFC 1071.
func sum(b []byte, start uint32) uint16 {
	s := start
	for ; len(b) > 1; b = b[2:] {
		s += uint32(b[0])<<8 | uint32(b[1])
	}
	if len(b) == 1 {
		s += uint32(b[0]) << 8
	}
	for s > 0xffff {
		s = s>>16 + s&0xffff
	}
	return uint16(s)
}

// waits waits for one packet and takes with it those that are there already, at most so many.
func (d *door) waits(way chan packet, closed chan struct{}, most int, takes func(i int, p packet)) (n int) {
	select {
	case p := <-way:
		for {
			takes(n, p)
			d.done(p.data)
			if n++; n == most {
				return n
			}
			select {
			case p = <-way:
			default:
				return n
			}
		}
	case <-closed:
	case <-d.closed:
	}
	return 0
}

func (d *door) receive(packets [][]byte, sizes []int, from []conn.Endpoint, closed chan struct{}) (int, error) {
	n := d.waits(d.in, closed, len(packets), func(i int, p packet) {
		sizes[i], from[i] = copy(packets[i], p.data), behind{&conn.StdNetEndpoint{AddrPort: p.from}}
	})
	if n == 0 {
		return 0, net.ErrClosed
	}
	return n, nil
}

// Read gives the device of the entry what the phone's device has sent.
func (d *door) Read(packets [][]byte, sizes []int, offset int) (int, error) {
	n := d.waits(d.out, nil, len(packets), func(i int, p packet) { sizes[i] = copy(packets[i][offset:], p.data) })
	if n == 0 {
		return 0, os.ErrClosed
	}
	return n, nil
}

// Write takes what has come out of the entry. Only UDP to this door goes on: nothing else was asked for.
func (d *door) Write(packets [][]byte, offset int) (int, error) {
	for i, p := range packets {
		payload, from, ok := d.opened(p[offset:])
		if !ok {
			continue
		}
		data := d.buffer(len(payload))
		copy(data, payload)
		select {
		case d.in <- packet{data: data, from: from}:
		case <-d.closed:
			return i, os.ErrClosed
		}
	}
	return len(packets), nil
}

func (d *door) opened(p []byte) (payload []byte, from netip.AddrPort, ok bool) {
	if len(p) < headers || p[0]>>4 != 4 || p[9] != udp || binary.BigEndian.Uint16(p[6:])&0x3fff != 0 {
		return nil, from, false // no IPv4 with UDP, or a piece of a packet
	}
	header, total := int(p[0]&15)*4, int(binary.BigEndian.Uint16(p[2:]))
	if header < ipHeader || total > len(p) || total < header+udpHeader {
		return nil, from, false
	}
	u := p[header:total]
	size := int(binary.BigEndian.Uint16(u[4:]))
	if size < udpHeader || size > len(u) {
		return nil, from, false
	}
	d.mu.RLock()
	address, port := d.address, d.port
	d.mu.RUnlock()
	if at4(p[16:]) != address || binary.BigEndian.Uint16(u[2:]) != port {
		return nil, from, false
	}
	from = netip.AddrPortFrom(at4(p[12:]), binary.BigEndian.Uint16(u))
	return u[udpHeader:size], from, true
}

func at4(b []byte) netip.Addr { return netip.AddrFrom4([4]byte{b[0], b[1], b[2], b[3]}) }

func (d *door) Close() error {
	d.once.Do(func() { close(d.closed); close(d.events) })
	return nil
}

func (d *door) File() *os.File           { return nil }
func (d *door) BatchSize() int           { return 1 } // the sockets may take more at once, then it gives more
func (d *door) MTU() (int, error)        { return mtu, nil }
func (d *door) Name() (string, error)    { return "entry", nil }
func (d *door) Events() <-chan tun.Event { return d.events }
