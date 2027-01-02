package way

import (
	"cmp"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	mathrand "math/rand/v2"
	"net"
	"net/netip"
	"strconv"
	"time"

	"github.com/coder/websocket"
	"github.com/google/uuid"
	"golang.zx2c4.com/wireguard/conn"
	"golang.zx2c4.com/wireguard/device"

	"github.com/iogrid/iogrid/vpn/inside"
)

// A visit is a guest of our own, who shows that people get out through a home: only then the time counts in which it is
// there for others (ADR 0033, decision 9). It always goes through this server, so no home learns another address of ours.

const (
	// How long things last, in looks of [Config.Recheck], which is a minute. A visit that got out counts for holds looks
	// at least and twice that at most, so nobody knows when the next one comes. One that did not is followed by another
	// after one look, then after two, and so on up to again.
	holds, again = 180, 10
	// stays is when somebody at a home has surely found a way out, and owed is the most that counts of the time before
	// the first visit.
	stays, owed = 5, 60

	visitTakes = 15 * time.Second
	mostVisits = 8 // at the same time, and one for each line of the internet
)

var homeAt, visitorAt = netip.MustParseAddr("198.18.111.1"), netip.MustParseAddr("198.18.111.2")

// Dial opens a connection that leaves from a home.
type Dial func(ctx context.Context, network, address string) (net.Conn, error)

// websites are some that everybody reaches from everywhere.
var websites = []string{"www.apple.com", "www.cloudflare.com", "www.google.com", "www.microsoft.com"}

// VisitWebsite gets out when one of two websites shows its certificate, which nobody at the home can make up.
func VisitWebsite(ctx context.Context, dial Dial) (err error) {
	for _, i := range mathrand.Perm(len(websites))[:2] {
		if err = shows(ctx, dial, websites[i]); err == nil {
			return nil
		}
	}
	return err
}

func shows(ctx context.Context, dial Dial, website string) error {
	ctx, cancel := context.WithTimeout(ctx, visitTakes/2)
	defer cancel()
	c, err := dial(ctx, "tcp", net.JoinHostPort(website, "443"))
	if err != nil {
		return err
	}
	defer func() { _ = c.Close() }()
	return tls.Client(c, &tls.Config{ServerName: website, MinVersion: tls.VersionTLS12}).HandshakeContext(ctx)
}

func (h *Hub) looks(n int) time.Duration { return time.Duration(n) * h.cfg.Recheck }

// visitIfDue goes to a home when it is time for it and a place is free. With the lock of the hub, as the next three.
func (h *Hub) visitIfDue(ctx context.Context, home *line) {
	if h.cfg.Visit == nil || h.homes[home.id] != home || home.barred ||
		time.Now().Before(home.visitAt) || h.guestsAt(home) >= home.takes {
		return
	}
	n := 0
	for _, l := range h.devices {
		if l.visitor {
			if n++; n == mostVisits || home.address != "" && l.address == home.address {
				return
			}
		}
	}
	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return // it never fails
	}
	ctx, end := context.WithCancelCause(ctx)
	us := &line{id: uuid.NewString(), through: home.id, visitor: true, hides: true, address: home.address, key: key.PublicKey().Bytes(),
		ready: make(chan struct{}, 1), close: end}
	h.devices[us.id] = us
	go func() {
		defer end(nil)
		err := h.visit(ctx, us, key.Bytes())
		h.mu.Lock()
		defer h.mu.Unlock()
		here := h.devices[us.id] == us && h.homes[home.id] == home
		h.guestOver(home, us.id)
		if !here {
			return // the home has closed or is gone, which says nothing
		}
		h.visits.WithLabelValues(strconv.FormatBool(err == nil)).Inc()
		if err != nil {
			h.cfg.Log.Debug("nobody gets out through a home", slog.String("error", err.Error()))
			home.isOpen, home.failed = false, home.failed+1
			home.visitAt = time.Now().Add(h.looks(min(home.failed, again)))
			return
		}
		home.opens()
		home.visitAt = time.Now().Add(h.looks(holds + mathrand.IntN(holds)))
	}()
}

// opens: somebody has got out through this home. The time before the first visit counts as well, for it may have waited
// for us; that after one that did not get out is lost.
func (l *line) opens() {
	if l.failed > 0 {
		l.since = time.Now()
	}
	l.isOpen, l.failed = true, 0
}

// isUsed: a home is full, so we cannot look, and one of those who are there has stayed.
func (h *Hub) isUsed(home *line) bool {
	if h.guestsAt(home) < home.takes {
		return false
	}
	for _, m := range h.meetings {
		if m.home == home && m.device.kind() != "visit" && m.device.kind() != "door" && time.Since(m.since) > h.looks(stays) {
			return true
		}
	}
	return false
}

// sharedNow is the time that a home has been there for others and that is not counted yet. Homes at one line of the
// internet share it, as do those of one account: a machine that says it is ten homes has the time of one. Nothing counts
// while nobody knows the lines: it would give everybody the time of one home, or one machine that of ten.
func (h *Hub) sharedNow(home *line) time.Duration {
	if h.homes[home.id] != home || home.takes == 0 || home.barred || home.address == "" {
		return 0
	}
	if !home.isOpen {
		if !h.isUsed(home) {
			return 0
		}
		home.opens()
	}
	atTheLine, ofTheAccount := 0, 0
	for _, l := range h.homes {
		// One that we have not got out through takes nothing away from the others.
		if l.takes == 0 || l.barred || l.failed > 0 {
			continue
		}
		if l.address == home.address {
			atTheLine++
		}
		if l.account == home.account {
			ofTheAccount++
		}
	}
	now := time.Now()
	d := min(now.Sub(home.since), h.looks(owed))
	home.since = now
	return d / time.Duration(max(atTheLine, ofTheAccount))
}

// visit goes to the home and out of it.
func (h *Hub) visit(ctx context.Context, us *line, key []byte) error {
	ctx, cancel := context.WithTimeout(ctx, visitTakes)
	defer cancel()
	h.introduce(us, "")
	var meet words
	for meet.T != "meet" {
		_, said := us.next()
		if said == nil || json.Unmarshal(said, &meet) != nil || meet.T == "no" {
			return errors.New("way: the home is not there")
		}
	}
	theirs, err := base64.StdEncoding.DecodeString(meet.Key)
	psk, err2 := base64.StdEncoding.DecodeString(meet.PSK)
	if err := cmp.Or(err, err2); err != nil {
		return err
	}
	within, err := inside.New(visitorAt, homeAt, 1280)
	if err != nil {
		return err
	}
	tunnel := device.NewDevice(oneByOne{within}, &throughUs{h: h, us: us, conn: meet.Conn},
		&device.Logger{Verbosef: device.DiscardLogf, Errorf: device.DiscardLogf})
	defer tunnel.Close()
	err = tunnel.IpcSet(fmt.Sprintf("private_key=%x\npublic_key=%x\npreshared_key=%x\nendpoint=home\nallowed_ip=0.0.0.0/0\n", key, theirs, psk))
	if err == nil {
		err = tunnel.Up()
	}
	if err != nil {
		return err
	}
	return h.cfg.Visit(ctx, within.DialContext)
}

// oneByOne keeps WireGuard from holding room for the many packets at once that a quick line has.
type oneByOne struct{ *inside.Net }

func (oneByOne) BatchSize() int { return 1 }

// throughUs is the network that the visitor's WireGuard sees: the introduction to one home.
type throughUs struct {
	h      *Hub
	us     *line
	conn   uint32
	closed chan struct{}
}

func (t *throughUs) Open(uint16) ([]conn.ReceiveFunc, uint16, error) {
	t.closed = make(chan struct{})
	return []conn.ReceiveFunc{t.receive(t.closed)}, 0, nil
}

func (t *throughUs) Close() error {
	if t.closed != nil {
		close(t.closed)
		t.closed = nil
	}
	return nil
}

func (t *throughUs) receive(closed <-chan struct{}) conn.ReceiveFunc {
	var rest []byte // of a message: each packet has its length in front
	return func(packets [][]byte, sizes []int, ends []conn.Endpoint) (int, error) {
		for {
			if len(rest) >= 2 {
				size := int(binary.BigEndian.Uint16(rest))
				if rest = rest[2:]; size <= len(rest) {
					sizes[0], ends[0] = copy(packets[0], rest[:size]), atHome{}
					rest = rest[size:]
					return 1, nil
				}
			}
			kind, message := t.us.next()
			if kind == websocket.MessageBinary {
				rest = message[4:]
				continue
			}
			rest = nil
			if message != nil {
				continue
			}
			select {
			case <-closed:
				return 0, net.ErrClosed
			case <-t.us.ready:
			}
		}
	}
}

func (t *throughUs) Send(packets [][]byte, _ conn.Endpoint) error {
	message := binary.BigEndian.AppendUint32(nil, t.conn)
	for _, p := range packets {
		message = append(binary.BigEndian.AppendUint16(message, uint16(len(p))), p...)
	}
	t.h.relay(t.us, message)
	return nil
}

func (t *throughUs) SetMark(uint32) error                        { return nil }
func (t *throughUs) BatchSize() int                              { return 1 }
func (t *throughUs) ParseEndpoint(string) (conn.Endpoint, error) { return atHome{}, nil }

// atHome is where all its packets go.
type atHome struct{}

func (atHome) ClearSrc()           {}
func (atHome) SrcToString() string { return "" }
func (atHome) DstToString() string { return "home" }
func (atHome) DstToBytes() []byte  { return []byte("home") }
func (atHome) DstIP() netip.Addr   { return homeAt }
func (atHome) SrcIP() netip.Addr   { return visitorAt }
