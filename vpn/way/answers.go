package way

import (
	"encoding/binary"
	"sync"
	"time"

	"golang.zx2c4.com/wireguard/tun"
)

const (
	// remembers is for how long at least a datagram that went out may be answered, and it is at most twice as long. The
	// home's program keeps the other end open for three minutes.
	remembers = 3 * time.Minute
	// mostAsked is how many of them are kept for that time; with more it is shorter.
	mostAsked = 8192
)

// answersOnly stands between WireGuard and this device, and lets in only what answers it. The home's own program sends
// nothing else, but a home is somebody's computer and its program can be another one: without this it could open
// connections to this device, and bring others from the home's network to it, as in a stranger's Wi-Fi.
//
// It does not follow each connection of TCP, because those may be silent for hours: one that begins stays out, and
// without its beginning there is none.
type answersOnly struct {
	tun.Device

	mu sync.Mutex
	// asked are the datagrams since turned, and before those of the time before that.
	asked, before map[asking]struct{}
	turned        time.Time
	now           func() time.Time
}

// asking is a datagram of this device by its port and the one it went to. ping: the port is the number of the ping.
type asking struct {
	ping     bool
	own, far uint16
	to       [4]byte
}

func onlyAnswers(d tun.Device) *answersOnly {
	return &answersOnly{Device: d, asked: map[asking]struct{}{}, before: map[asking]struct{}{}, turned: time.Now(), now: time.Now}
}

// Read takes what goes out.
func (a *answersOnly) Read(packets [][]byte, sizes []int, offset int) (int, error) {
	n, err := a.Device.Read(packets, sizes, offset)
	for i := range n {
		if q, ok := isAsking(packets[i][offset : offset+sizes[i]]); ok {
			a.goesOut(q)
		}
	}
	return n, err
}

// Write gives the device what came in.
func (a *answersOnly) Write(packets [][]byte, offset int) (int, error) {
	in := packets[:0]
	for _, p := range packets {
		if a.mayComeIn(p[offset:]) {
			in = append(in, p)
		}
	}
	if len(in) == 0 {
		return len(packets), nil
	}
	if _, err := a.Device.Write(in, offset); err != nil {
		return 0, err
	}
	return len(packets), nil
}

const (
	icmp, tcp, udp = 1, 6, 17
	// ip is the length of a header without options. The home sends none with them.
	ip = 20
)

// isIPv4 reads the head of a whole packet: what is in it, and which piece of a datagram it is.
func isIPv4(p []byte) (protocol byte, piece uint16, body []byte, ok bool) {
	if len(p) < ip || p[0] != 0x45 {
		return 0, 0, nil, false
	}
	return p[9], binary.BigEndian.Uint16(p[6:]) & 0x3fff, p[ip:], true
}

// isAsking reads a packet of this device that may be answered by a datagram.
func isAsking(p []byte) (asking, bool) {
	protocol, piece, body, ok := isIPv4(p)
	if !ok || len(body) < 8 || piece&0x1fff != 0 || [4]byte(p[12:16]) != Device.As4() {
		return asking{}, false
	}
	to := [4]byte(p[16:20])
	switch {
	case protocol == udp:
		return asking{own: binary.BigEndian.Uint16(body), far: binary.BigEndian.Uint16(body[2:]), to: to}, true
	case protocol == icmp && body[0] == 8:
		return asking{ping: true, own: binary.BigEndian.Uint16(body[4:]), to: to}, true
	}
	return asking{}, false
}

func (a *answersOnly) mayComeIn(p []byte) bool {
	protocol, piece, body, ok := isIPv4(p)
	if !ok || [4]byte(p[16:20]) != Device.As4() {
		return false
	}
	from := [4]byte(p[12:16])
	switch protocol {
	case tcp:
		const syn, rst, ack = 2, 4, 16
		if piece != 0 || len(body) < 20 {
			return false // cut in pieces it could hide how it begins
		}
		flags := body[13]
		if flags&(rst|syn) == rst|syn {
			return false // nobody sends both, and some computers answer it from an open port only
		}
		return flags&(rst|ack) != 0
	case udp:
		if piece&0x1fff != 0 {
			return true // nothing without the first piece, which has the ports
		}
		return len(body) >= 8 && a.wasAsked(asking{own: binary.BigEndian.Uint16(body[2:]), far: binary.BigEndian.Uint16(body), to: from})
	case icmp:
		if piece != 0 || len(body) < 8 {
			return false
		}
		switch body[0] {
		case 0: // the answer to a ping
			return a.wasAsked(asking{ping: true, own: binary.BigEndian.Uint16(body[4:]), to: from})
		case 3: // nobody lets a datagram there, and its head stands behind
			q, ok := isAsking(body[8:])
			return ok && a.wasAsked(q)
		}
	}
	return false
}

func (a *answersOnly) goesOut(q asking) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.turn()
	if _, ok := a.asked[q]; ok {
		return
	}
	if len(a.asked) >= mostAsked {
		a.before, a.asked, a.turned = a.asked, map[asking]struct{}{}, a.now()
	}
	a.asked[q] = struct{}{}
}

func (a *answersOnly) wasAsked(q asking) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.turn()
	_, ok := a.asked[q]
	if !ok {
		_, ok = a.before[q]
	}
	return ok
}

// turn forgets what is old. With the lock.
func (a *answersOnly) turn() {
	since := a.now().Sub(a.turned)
	if since < remembers {
		return
	}
	a.before, a.asked, a.turned = a.asked, map[asking]struct{}{}, a.now()
	if since >= 2*remembers {
		a.before = map[asking]struct{}{}
	}
}
