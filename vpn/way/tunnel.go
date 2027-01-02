// Package way is a person's end of the VPN through their own computer at home: a WireGuard tunnel that goes straight to
// it and never through our server, which only introduces the two (ADR 0024, ADR 0038, docs/contracts/vpn-way-v1.md). The
// home's end is daemon/crates/home-vpn.
//
// The tunnel itself is wireguard-go's, unchanged. This package is the network under it (its conn.Bind): to WireGuard
// the home is one place that never moves, and here it is decided by which way each packet goes there.
package way

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.zx2c4.com/wireguard/conn"
	"golang.zx2c4.com/wireguard/device"
	"golang.zx2c4.com/wireguard/tun"

	"github.com/iogrid/iogrid/vpn/begin"
)

const (
	// long is the largest packet of WireGuard with one of ours in it: a question of this length shows that all come
	// through.
	long = MTU + 32
	// watchEvery is how often a computer looks whether it is in another network. A phone is told by its system.
	watchEvery = 2 * time.Second
	// waits is how long a packet waits for a way, for example while the phone changes its network.
	waits = 2 * time.Second
	// patience is how long we look for a direct way before we say that there is none, and askAgain when our server is asked
	// once more after it has said so.
	patience = 5 * time.Second
	askAgain = time.Minute
	// newPass is how long we wait when the computer does not take our pass, before we come with another one.
	newPass = 10 * time.Second
	// fans is how many sockets help behind a router that gives each other end a new port; the home then tries 1200
	// ports, and one of them meets one of these 99 times in 100.
	fans      = 256
	fanAfter  = 700 * time.Millisecond
	fanHolds  = 12 * time.Second
	fanAgain  = time.Minute
	stunHolds = 70 * time.Second
)

// Inside the tunnel.
const MTU = 1280

var (
	Home   = netip.MustParseAddr("198.18.111.1")
	Device = netip.MustParseAddr("198.18.111.2")
)

// Config is what a Tunnel needs.
type Config struct {
	// Server is ours, with https:// before it, and Credential what it gave to this device when it joined.
	Server     string
	Credential string
	// Pass is asked for at each new line to our server and takes the place of Credential: a program that comes as a customer
	// has one for minutes only (docs/contracts/direct-v1.md, section 2).
	Pass func() string
	// Computer, when it is set, is the key that the computer at the other end must have.
	Computer [32]byte
	// At are addresses of our server. They are tried before its name: a phone whose names go through this tunnel cannot
	// ask for one while nobody is at its other end.
	At []netip.Addr
	// Key is this device's WireGuard key. It never leaves it.
	Key [32]byte
	// HomeID is the computer to go through; empty: the only one there is.
	HomeID string
	// Any: one of the others will do as well when that one is not there, or when there are several and none is named. It
	// is chosen at the beginning: a tunnel that stands stays at its computer, because websites see the address of that.
	Any bool
	// Knows says whether this home has always had this key. The first time it is remembered.
	Knows func(home string, key []byte) bool
	// Hide keeps every address of this device from the home: it opens no socket and asks no STUN server. There is no way
	// for it before another computer passes its packets on.
	Hide bool
	// Watch: look for another network by oneself. Without it somebody calls Moved.
	Watch bool
	Log   *slog.Logger
	// Changed is called when the state has changed. It must not wait.
	Changed func(Status)

	// The network, for the tests; nil means the real one.
	Sockets   conn.Bind
	More      func() (net.PacketConn, error)
	Addresses func() []netip.Addr
	// LeavesFrom is the address of this device from which packets leave for there.
	LeavesFrom func(to netip.AddrPort) netip.Addr
	HTTP       *http.Client
	LookUp     func(ctx context.Context, host string) ([]netip.Addr, error)
}

// Status is how it is now.
type Status struct {
	// Server: the line to our server stands.
	Server bool   `json:"server"`
	Home   string `json:"home,omitempty"`
	// Connected: the home has greeted this device. Direct: the packets go straight to it.
	Connected bool `json:"connected"`
	Direct    bool `json:"direct"`
	// Way is how the packets go: direct, passed-on (by a third computer, which can read nothing) or empty: not at all.
	Way string `json:"way,omitempty"`
	// Reach is how others can come to this device: usual, hard or none; empty while it is not measured.
	Reach string `json:"reach,omitempty"`
	// RTT is the time to the home and back on the direct way.
	RTT time.Duration `json:"rtt,omitempty"`
	// Problem is one of: removed (this device has to join again), home_away, home_off, other_key (the home is not the
	// one of the first time), refused (the home knows another key of this device), not_offered (the home stands in a
	// country where we may not offer it), which_home (there are several, and none is chosen), pass (our server or the
	// computer does not take the pass), no_direct_way (there is no line between the two networks; it is looked for on).
	Problem string `json:"problem,omitempty"`
}

// intro is one introduction by our server.
type intro struct {
	conn  uint32
	home  string
	keys  *keys
	paths *paths
	// greeting is WireGuard's newest one under this introduction. It waits here for a way, and is sent again at greetAt as
	// long as it is not answered: 0: never. greets is how often it has gone.
	greeting []byte
	greetAt  time.Duration
	greets   int
	answered bool
	// over ends when there is a newer introduction, or none.
	over context.Context
	end  context.CancelFunc
	// asked is the number of our last question, and came are those of the home that have come.
	asked uint32
	came  once
}

// ask seals the next question, with it since when this device is in its network.
func (in *intro) ask(q question, since uint32, size int) []byte {
	in.asked++
	return in.keys.seal(words{kind: kindAsk, question: q, since: since, number: in.asked}, size)
}

// routes is what Send needs, ready at each moment without a lock.
type routes struct {
	direct conn.Endpoint
	fan    net.PacketConn
	fanTo  net.Addr
	// changed is closed when there is a newer one.
	changed chan struct{}
}

type stunState struct {
	servers []netip.AddrPort
	asked   map[stunID]int
	tries   int
	nextAt  time.Duration // 0: not now
	seen    map[int]stunSeen
	// reach is what has been found out.
	reach string
}

type stunSeen struct {
	at   netip.AddrPort
	when time.Duration
}

// Tunnel is a running one.
type Tunnel struct {
	cfg    Config
	began  time.Time
	ctx    context.Context
	cancel context.CancelFunc
	inner  conn.Bind
	bind   *bind
	dev    *device.Device
	line   *line
	kick   chan struct{}
	came   chan []byte
	route  atomic.Pointer[routes]
	port   atomic.Uint32
	// busyAt is when packets were last reported to the rules; that happens ten times a second at most.
	busyAt atomic.Int64
	// strangers: with the credential of this line the computer at the other end is somebody else's.
	strangers atomic.Bool
	// replied: an answer to a greeting has come. ready is closed when the first session stands.
	replied   chan struct{}
	ready     chan struct{}
	readyOnce sync.Once

	mu       sync.Mutex
	cur      *intro            // the one that packets go by
	next     *intro            // a newer one, while the direct way of cur is better than none
	homes    map[string]uint32 // by id, the number of its line
	metLine  uint32            // the one of our home when we were introduced
	taken    string            // the computer that Any has come to
	looks    int               // how often we were told whom to ask for our address
	stun     stunState
	inside   []netip.Addr
	observed []netip.AddrPort
	number   uint32
	// since is when this device came into its network, in seconds since 1970, so that it is higher after a new start as
	// well; homeSince is that of the home.
	since     uint32
	homeSince uint32
	wasHere   string
	fan       []net.PacketConn
	fanAt     time.Duration
	fanEnds   time.Duration
	ends      map[netip.AddrPort]conn.Endpoint
	// lostAt is since when there is no way although we are introduced, and connectAt when our server is asked once more;
	// 0: not at all.
	lostAt, connectAt time.Duration
	// budget is for a computer that is somebody else's, over all introductions to it.
	budget *budget
	// usedTo is where the packets go directly, and usedFrom the address of this device from which they leave.
	usedTo   netip.AddrPort
	usedFrom netip.Addr
	status   Status
}

// Start opens the tunnel for what comes out of t. It returns at once; the way follows.
func Start(cfg Config, t tun.Device) (*Tunnel, error) {
	if cfg.Log == nil {
		cfg.Log = slog.New(slog.DiscardHandler)
	}
	if cfg.Sockets == nil {
		cfg.Sockets = conn.NewDefaultBind()
	}
	if cfg.More == nil {
		cfg.More = func() (net.PacketConn, error) { return net.ListenPacket("udp4", ":0") }
	}
	if cfg.Hide {
		cfg.Sockets, cfg.More = noSockets{cfg.Sockets.BatchSize()}, func() (net.PacketConn, error) { return nil, net.ErrClosed }
	}
	if cfg.HTTP == nil {
		cfg.HTTP = ourClient(cfg.At)
	}
	if cfg.Addresses == nil {
		cfg.Addresses = ownAddresses
	}
	if cfg.LeavesFrom == nil {
		cfg.LeavesFrom = leavesFrom
	}
	if cfg.LookUp == nil {
		cfg.LookUp = func(ctx context.Context, host string) ([]netip.Addr, error) {
			return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		}
	}
	w := &Tunnel{cfg: cfg, began: time.Now().Add(-time.Second), inner: cfg.Sockets, kick: make(chan struct{}, 1), came: make(chan []byte, 512),
		replied: make(chan struct{}, 1), ready: make(chan struct{}),
		homes: map[string]uint32{}, ends: map[netip.AddrPort]conn.Endpoint{}, budget: newBudget()}
	w.ctx, w.cancel = context.WithCancel(context.Background())
	w.route.Store(&routes{changed: make(chan struct{})})
	w.inside, w.since = cfg.Addresses(), uint32(time.Now().Unix())
	w.bind = &bind{t: w}
	credential := cfg.Pass
	if credential == nil {
		credential = func() string { return cfg.Credential }
	}
	shows := func() string {
		is := credential()
		w.strangers.Store(isStrangers(is, cfg.Pass != nil))
		return is
	}
	w.line = newLine(cfg.Server, shows, cfg.HomeID, cfg.Hide, cfg.HTTP, events{up: func() { w.tell(func(s *Status) { s.Server = true }) }, down: w.down, words: w.hear, packets: w.fromServer})
	quiet := func(string, ...any) {}
	w.line.renews = cfg.Pass != nil
	w.dev = device.NewDevice(onlyAnswers(t), begin.Alone(w.bind), &device.Logger{Verbosef: quiet, Errorf: func(f string, a ...any) { cfg.Log.Debug("wireguard: " + fmt.Sprintf(f, a...)) }})
	if err := w.dev.IpcSet("private_key=" + hex.EncodeToString(cfg.Key[:]) + "\n"); err != nil {
		w.dev.Close()
		return nil, err
	}
	if err := w.dev.Up(); err != nil {
		w.dev.Close()
		return nil, err
	}
	go func() {
		if err := w.line.keep(w.ctx); errors.Is(err, errRemoved) {
			w.tell(func(s *Status) { s.Problem = "removed" })
		}
	}()
	go w.run()
	if cfg.Watch {
		go w.watch()
	}
	return w, nil
}

// Close ends it. The home is told, so that it does not keep the connections.
func (t *Tunnel) Close() {
	t.mu.Lock()
	if t.cur != nil {
		t.toHome(t.cur, words{kind: kindBye}, 0)
	}
	t.closeFan()
	t.mu.Unlock()
	time.Sleep(20 * time.Millisecond) // the last words through our server
	t.cancel()
	t.dev.Close()
}

// Status is how it is now.
func (t *Tunnel) Status() Status {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.status
}

// Ready is closed when packets can go for the first time. Before that they would be lost.
func (t *Tunnel) Ready() <-chan struct{} { return t.ready }

// Counts are the bytes that WireGuard has received and sent.
func (t *Tunnel) Counts() (received, sent int64) {
	return t.wireGuard("rx_bytes"), t.wireGuard("tx_bytes")
}

func (t *Tunnel) wireGuard(what string) (n int64) {
	text, _ := t.dev.IpcGet()
	for line := range strings.SplitSeq(text, "\n") {
		if value, ok := strings.CutPrefix(line, what+"="); ok {
			n, _ = strconv.ParseInt(value, 10, 64)
		}
	}
	return n
}

// Greeted is when the last greeting was finished; before the first one it is 1970.
func (t *Tunnel) Greeted() time.Time {
	return time.Unix(t.wireGuard("last_handshake_time_sec"), t.wireGuard("last_handshake_time_nsec"))
}

// Moved: this device is in another network now. Everything that is known of the home is asked from there at once, and
// what was on the way waits.
func (t *Tunnel) Moved() {
	t.cfg.Log.Debug("another network")
	t.line.again()
	t.bind.again()
	t.mu.Lock()
	now := t.now()
	t.since = max(t.since+1, uint32(time.Now().Unix()))
	t.inside = t.cfg.Addresses()
	t.observed, t.stun.seen, t.stun.reach = nil, nil, ""
	t.closeFan()
	t.fanAt = 0
	for _, in := range t.intros() {
		in.paths.weHaveMoved(now)
	}
	t.lostAt = 0
	t.tellLocked(func(s *Status) {
		if s.Problem == noWay {
			s.Problem = ""
		}
	})
	t.askSTUN(now)
	t.settle(now)
	t.mu.Unlock()
	t.wake()
}

func (t *Tunnel) watch() {
	for {
		select {
		case <-t.ctx.Done():
			return
		case <-time.After(watchEvery):
		}
		t.look()
	}
}

func (t *Tunnel) look() {
	is := t.cfg.Addresses()
	t.mu.Lock()
	if slices.Equal(is, t.inside) {
		t.mu.Unlock()
		return
	}
	// One more address, of another program's network for example, changes nothing for packets that leave as before.
	asBefore := t.usedTo.IsValid() && t.usedFrom.IsValid() && t.cfg.LeavesFrom(t.usedTo) == t.usedFrom
	if asBefore {
		now := t.now()
		t.inside = is
		for _, in := range t.intros() {
			in.paths.lookAgain(now)
		}
		t.lookWhere()
		t.wake()
	}
	t.mu.Unlock()
	if !asBefore {
		t.Moved()
	}
}

func (t *Tunnel) now() time.Duration { return time.Since(t.began) }

func (t *Tunnel) wake() {
	select {
	case t.kick <- struct{}{}:
	default:
	}
}

func (t *Tunnel) intros() []*intro {
	all := make([]*intro, 0, 2)
	for _, in := range []*intro{t.cur, t.next} {
		if in != nil {
			all = append(all, in)
		}
	}
	return all
}

// tell changes the status and passes it on. Without the lock.
func (t *Tunnel) tell(change func(*Status)) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.tellLocked(change)
}

func (t *Tunnel) tellLocked(change func(*Status)) {
	was := t.status
	change(&t.status)
	if was != t.status && t.cfg.Changed != nil {
		t.cfg.Changed(t.status)
	}
}

// ---- Our server ----

func (t *Tunnel) down(err error) {
	t.cfg.Log.Debug("the line to our server has ended", slog.Any("error", err))
	t.tell(func(s *Status) {
		s.Server = false
		if errors.Is(err, errPass) && !s.Connected {
			s.Problem = "pass"
		}
	})
}

func (t *Tunnel) hear(w said) {
	switch w.T {
	case "welcome", "homes":
		t.mu.Lock()
		t.homes = map[string]uint32{}
		for _, h := range w.Homes {
			t.homes[h.ID] = h.Line
		}
		if w.T == "welcome" {
			if !t.cfg.Hide {
				t.lookUp(w.STUN)
			}
			// The wish to be introduced has gone out already, with the first words.
			t.metLine = t.homes[t.named(t.line.wish())]
		}
		home := t.homeID()
		is, here := t.homes[home]
		if here && is != t.metLine {
			t.metLine = is
			t.line.say(said{T: "connect", Home: home})
		}
		if here && t.cfg.Any {
			t.taken = home
			t.line.wishFor(home)
		}
		if !here {
			t.metLine = 0
			t.tellLocked(func(s *Status) {
				if t.cur == nil {
					s.Problem = "home_away"
					if len(t.homes) > 1 {
						s.Problem = "which_home"
					}
				}
			})
		}
		t.mu.Unlock()
	case "meet":
		t.meet(w)
	case "no":
		t.mu.Lock()
		switch w.Why {
		case noWay:
			t.connectAt = t.now() + askAgain
			t.wake()
		case "pass":
			t.connectAt = t.now() + newPass
			t.wake()
		}
		if w.Why != noWay || t.route.Load().isNone() {
			t.tellLocked(func(s *Status) { s.Problem = w.Why })
		}
		t.mu.Unlock()
	case "gone":
		if w.Why == "removed" {
			t.mu.Lock()
			t.leave()
			t.settle(t.now())
			t.tellLocked(func(s *Status) { s.Connected, s.Problem = false, "removed" })
			t.mu.Unlock()
		}
	}
}

// named is the computer of this name, or without one the only one that is there.
func (t *Tunnel) named(id string) string {
	if id != "" || len(t.homes) != 1 {
		return id
	}
	for id = range t.homes {
	}
	return id
}

// homeID is the computer to go through.
func (t *Tunnel) homeID() string {
	if !t.cfg.Any {
		return t.named(t.cfg.HomeID)
	}
	if t.cur != nil {
		return t.cur.home
	}
	for _, id := range []string{t.taken, t.cfg.HomeID} {
		if _, here := t.homes[id]; here {
			return id
		}
	}
	if len(t.homes) == 0 {
		return ""
	}
	return slices.Min(slices.Collect(maps.Keys(t.homes)))
}

func (t *Tunnel) meet(w said) {
	if !isKey(w.Key) || !isKey(w.PSK) {
		return
	}
	if t.cfg.Computer != [32]byte{} && t.cfg.Computer != [32]byte(w.Key) || t.cfg.Knows != nil && !t.cfg.Knows(w.Home, w.Key) {
		// Our server introduces a home; which key it has, this device remembers by itself.
		t.cfg.Log.Warn("the home has another key than before")
		t.tell(func(s *Status) { s.Problem = "other_key" })
		return
	}
	k, err := newKeys(false, t.cfg.Key[:], w.Key, w.PSK)
	if err != nil {
		t.cfg.Log.Warn("an introduction that cannot be used", slog.Any("error", err))
		return
	}
	theirs := device.NoisePublicKey(w.Key)
	peer := t.dev.LookupPeer(theirs)
	order := "public_key=" + hex.EncodeToString(w.Key) + "\npreshared_key=" + hex.EncodeToString(w.PSK) + "\n"
	if peer == nil {
		order = "replace_peers=true\n" + order + "endpoint=home\nallowed_ip=0.0.0.0/0\nallowed_ip=::/0\n"
	}
	if err := t.dev.IpcSet(order); err != nil {
		t.cfg.Log.Warn("WireGuard does not take the introduction", slog.Any("error", err))
		return
	}
	if peer = t.dev.LookupPeer(theirs); peer == nil {
		return
	}

	t.mu.Lock()
	now := t.now()
	in := &intro{conn: w.Conn, home: w.Home, keys: k, paths: newPaths(now)}
	if t.strangers.Load() {
		speaksFrom, _ := netip.ParseAddr(w.At)
		in.paths = strangerPaths(now, speaksFrom, t.budget)
	}
	in.over, in.end = context.WithCancel(t.ctx)
	if was := t.newest(); was != nil {
		was.end()
	}
	if t.cur != nil && t.cur.paths.used != nil {
		// Where the packets go now is the first place to ask, by the same socket: behind some routers it cannot be found a
		// second time.
		in.paths.known(now, t.cur.paths.used.place).sure = true
	}
	t.next, t.connectAt = in, 0
	t.settle(now)
	t.sayWhere(in)
	if t.stun.tries == 0 && t.stun.nextAt == 0 && len(t.stun.seen) == 0 {
		t.askSTUN(now)
	}
	t.tellLocked(func(s *Status) { s.Home = w.Home })
	t.mu.Unlock()
	t.wake()
	go t.greet(in, peer)
}

// greet begins WireGuard's greeting under the new introduction. It takes none within 5 s after the last one, so it may
// need some tries; the old session goes on for so long. The greeting leaves as soon as there is a way.
func (t *Tunnel) greet(in *intro, peer *device.Peer) {
	was := t.Greeted()
	pause := 100 * time.Millisecond
	for {
		t.mu.Lock()
		isMade := in.greeting != nil
		t.mu.Unlock()
		if isMade {
			pause = patience // WireGuard makes the next ones by itself
		} else if err := peer.SendHandshakeInitiation(false); err != nil {
			t.cfg.Log.Debug("no greeting", slog.Any("error", err))
		}
		looks := 1
		select {
		case <-in.over.Done():
			return
		case <-t.replied:
			looks = 50 // it is read by another part of WireGuard in this moment
		case <-time.After(pause):
		}
		for range looks {
			if !t.Greeted().After(was) {
				time.Sleep(time.Millisecond)
				continue
			}
			t.mu.Lock()
			in.answered, in.greetAt = true, 0
			t.tellLocked(func(s *Status) { s.Connected, s.Problem = true, "" })
			t.mu.Unlock()
			t.readyOnce.Do(func() { close(t.ready) })
			return
		}
	}
}

// greetings are the moments at which a greeting goes: one that is lost would cost the 5 s of WireGuard.
var greetings = []time.Duration{300 * time.Millisecond, 700 * time.Millisecond}

// sendGreeting: only by the way of the newest introduction. The home would take it for one of the introduction before.
func (t *Tunnel) sendGreeting(now time.Duration) {
	in := t.cur
	if in == nil || t.next != nil || in.paths.used == nil || in.greetAt == 0 || now < in.greetAt {
		return
	}
	_ = t.send(in.paths.used.place, in.greeting)
	if in.greetAt = 0; !in.answered && in.greets < len(greetings) {
		in.greetAt = now + greetings[in.greets]
	}
	in.greets++
}

// leave forgets the introductions.
func (t *Tunnel) leave() {
	for _, in := range t.intros() {
		in.end()
	}
	t.cur, t.next = nil, nil
}

// fromServer takes what the home says through our server: sealed words. A packet of WireGuard never comes that way.
func (t *Tunnel) fromServer(id uint32, packet []byte) {
	if isSealed(packet) {
		t.sealed(place{}, id, packet)
	}
}

// saw looks at the first byte of what comes from the home.
func (t *Tunnel) saw(kind byte) {
	if kind == device.MessageResponseType {
		select {
		case t.replied <- struct{}{}:
		default:
		}
	}
}

// pass hands a packet of WireGuard to it that has not come by the main socket.
func (t *Tunnel) pass(packet []byte) {
	t.saw(packet[0])
	select {
	case t.came <- slices.Clone(packet):
	case <-t.ctx.Done():
	}
}

// ---- The other end says something ----

// sealed takes a message of the home: from a place, or, without one, through our server for the introduction id.
func (t *Tunnel) sealed(from place, id uint32, message []byte) {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.now()
	byServer := !from.at.IsValid()
	for _, in := range t.intros() {
		if byServer && in.conn != id {
			continue
		}
		w, ok := in.keys.open(message)
		if !ok {
			continue
		}
		if in.paths.stranger && !byServer && !isElsewhere(from.at.Addr(), t.inside) {
			return // whoever can send from such an address wants an answer to go there
		}
		if w.kind == kindAsk && !in.came.isNew(w.number) {
			return // somebody has kept it and sends it again
		}
		if w.kind == kindAsk || w.kind == kindHere {
			// Of a stranger only the answer to a question of ours shows where he is.
			t.homeIsThereSince(now, in, w.since, from, len(message) >= long && !in.paths.stranger)
		}
		t.heard(now, in, from, w, len(message))
		t.settle(now)
		t.wake()
		return
	}
}

// homeIsThereSince: with a newer number the home is in another network than before, or it has started anew.
func (t *Tunnel) homeIsThereSince(now time.Duration, in *intro, since uint32, from place, wide bool) {
	was := t.homeSince
	if since <= was {
		return
	}
	t.homeSince = since
	if was == 0 {
		return
	}
	for _, one := range t.intros() {
		one.paths.theyHaveMoved(now)
	}
	if wide && from.at.IsValid() {
		in.paths.take(now, from)
	}
}

func (t *Tunnel) heard(now time.Duration, in *intro, from place, w words, size int) {
	byServer := !from.at.IsValid()
	switch w.kind {
	case kindAsk:
		answer := words{kind: kindYes, question: w.question, seen: from.at}
		if byServer {
			t.line.put(in.conn, [][]byte{in.keys.seal(answer, 0)})
			return
		}
		in.paths.wasAsked(now, from, size)
		_ = t.send(from, in.keys.seal(answer, 0))
	case kindYes:
		if byServer {
			return
		}
		in.paths.wasAnswered(now, from, w.question)
		if w.seen.IsValid() && !slices.Contains(t.observed, w.seen) && from.socket == 0 && !in.paths.stranger {
			t.observed = append([]netip.AddrPort{w.seen}, t.observed[:min(len(t.observed), 3)]...)
			t.lookWhere()
		}
	case kindHere:
		if t.cfg.Hide {
			return // nobody goes there
		}
		if in.paths.stranger {
			w.addresses = slices.DeleteFunc(w.addresses, func(a netip.AddrPort) bool { return !isElsewhere(a.Addr(), t.inside) })
			w.addresses = w.addresses[:min(len(w.addresses), mostNamed)]
		}
		in.paths.theyAreAt(now, w.number, w.hard, w.many, w.addresses)
		if w.hard {
			return
		}
		t.planFan(now)
	case kindBye:
		in.end()
		if in == t.cur {
			t.cur = nil
		}
		if in == t.next {
			t.next = nil
		}
		if t.cur == nil && t.next == nil {
			t.tellLocked(func(s *Status) { s.Connected, s.Problem = false, "home_off" })
			if t.cfg.Pass != nil { // its time is over, and the computer stays here
				t.connectAt = now + time.Second
				t.wake()
			}
		}
	}
}

// datagram takes everything from the direct sockets that is not WireGuard's.
func (t *Tunnel) datagram(from place, message []byte) {
	if isSealed(message) {
		t.sealed(from, 0, message)
		return
	}
	id, seen, ok := readSTUN(message)
	if !ok || from.socket != 0 {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if server, asked := t.stun.asked[id]; asked {
		delete(t.stun.asked, id)
		if t.stun.seen == nil {
			t.stun.seen = map[int]stunSeen{}
		}
		now := t.now()
		t.stun.seen[server] = stunSeen{seen, now}
		t.measured(false)
		t.lookWhere()
		t.planFan(now)
		t.wake()
	}
}

func isWireGuard(b []byte) bool {
	return len(b) >= 16 && b[0] >= 1 && b[0] <= 4 && b[1]|b[2]|b[3] == 0
}

// ---- Addresses ----

// lookUp finds the STUN servers. A phone may have nobody to ask for a name before the tunnel stands, so it is tried
// again until there is one.
func (t *Tunnel) lookUp(names []string) {
	names = names[:min(len(names), 4)]
	t.looks++
	mine := t.looks
	go func() {
		for pause := time.Second; ; pause = min(2*pause, 30*time.Second) {
			all := t.addressesOf(names)
			t.mu.Lock()
			if mine != t.looks {
				t.mu.Unlock()
				return
			}
			if len(all) > 0 || len(names) == 0 {
				if !slices.Equal(all, t.stun.servers) {
					t.stun = stunState{servers: all}
				}
				t.askSTUN(t.now())
				t.mu.Unlock()
				t.wake()
				return
			}
			t.mu.Unlock()
			select {
			case <-t.ctx.Done():
				return
			case <-time.After(pause):
			}
		}
	}()
}

func (t *Tunnel) addressesOf(names []string) (all []netip.AddrPort) {
	for _, name := range names {
		host, port, err := net.SplitHostPort(name)
		if err != nil {
			continue
		}
		number, err := net.LookupPort("udp", port)
		if err != nil {
			continue
		}
		limited, stop := context.WithTimeout(t.ctx, 10*time.Second)
		found, _ := t.cfg.LookUp(limited, host)
		stop()
		// One address of each kind is enough.
		for _, v4 := range []bool{true, false} {
			if i := slices.IndexFunc(found, func(a netip.Addr) bool { return a.Unmap().Is4() == v4 }); i >= 0 {
				all = append(all, netip.AddrPortFrom(found[i].Unmap(), uint16(number)))
			}
		}
	}
	return all
}

// askSTUN begins to ask under which address we are seen. The answers are only needed to be found, so nobody is asked
// while a direct way is open.
func (t *Tunnel) askSTUN(now time.Duration) {
	t.stun.asked, t.stun.tries, t.stun.nextAt = map[stunID]int{}, 0, now
}

func (t *Tunnel) workSTUN(now time.Duration) {
	if t.stun.nextAt == 0 || now < t.stun.nextAt || len(t.stun.servers) == 0 {
		return
	}
	if t.stun.tries == stunTries {
		t.stun.tries, t.stun.nextAt = 0, 0
		t.measured(true)
		return
	}
	for i, server := range t.stun.servers {
		if seen, ok := t.stun.seen[i]; ok && t.stun.tries > 0 && now-seen.when < 2*time.Second {
			continue
		}
		id, q := stunQuestion()
		t.stun.asked[id] = i
		_ = t.send(place{at: server}, q)
	}
	t.stun.tries++
	t.stun.nextAt = now + stunPauses[t.stun.tries-1]
}

// measured tells our server and the status how others can come to this device, as soon as that is known. over: nobody of
// those who were asked will answer any more.
func (t *Tunnel) measured(over bool) {
	var seen []netip.AddrPort
	asked := 0
	for i, server := range t.stun.servers {
		if !server.Addr().Is4() {
			continue
		}
		asked++
		if one, ok := t.stun.seen[i]; ok {
			seen = append(seen, one.at)
		}
	}
	if asked == 0 {
		return
	}
	reach := reachOf(seen, over || len(seen) == asked)
	if reach == "" || reach == t.stun.reach {
		return
	}
	t.stun.reach = reach
	if t.connectAt > 0 {
		t.connectAt = t.now() // perhaps there is one now
	}
	t.line.reaches(reach, hasV6(t.cfg.LeavesFrom))
	t.tellLocked(func(s *Status) { s.Reach = reach })
}

// addresses are all under which somebody may reach this device. hard: its router gives each other end a new port. A
// stranger hears only what every website sees: not how it looks inside, and not that this computer has one more address.
func (t *Tunnel) addresses() (hard bool, all []netip.AddrPort) {
	add := func(a netip.AddrPort) {
		if a.IsValid() && !slices.Contains(all, a) && len(all) < mostAddresses {
			all = append(all, a)
		}
	}
	in := t.newest()
	stranger := in != nil && in.paths.stranger
	inside := t.inside
	if stranger {
		inside = []netip.Addr{sixFrom(t.cfg.LeavesFrom)}
	}
	for _, ip := range inside {
		add(netip.AddrPortFrom(ip, uint16(t.port.Load())))
	}
	now := t.now()
	var outer netip.AddrPort
	for i := range t.stun.servers {
		seen, ok := t.stun.seen[i]
		if !ok || now-seen.when > stunHolds {
			continue
		}
		add(seen.at)
		if seen.at.Addr().Is4() {
			hard = hard || outer.IsValid() && outer != seen.at
			outer = seen.at
		}
	}
	for _, a := range t.observed {
		add(a)
	}
	if stranger {
		all = slices.DeleteFunc(all, func(a netip.AddrPort) bool { return !isOutside(a.Addr()) })
	}
	return hard, all
}

// lookWhere tells the home when something about our addresses has changed.
func (t *Tunnel) lookWhere() {
	hard, all := t.addresses()
	is := fmt.Sprint(hard, all)
	if is == t.wasHere {
		return
	}
	for _, in := range t.intros() {
		t.sayWhere(in)
	}
}

func (t *Tunnel) sayWhere(in *intro) {
	if t.cfg.Hide {
		return
	}
	hard, all := t.addresses()
	t.wasHere = fmt.Sprint(hard, all)
	t.number++
	t.toHome(in, words{kind: kindHere, since: t.since, number: t.number, hard: hard, many: len(t.fan) > 0 && in.paths.used == nil, addresses: all}, 0)
}

// toHome sends words by all ways there are.
func (t *Tunnel) toHome(in *intro, w words, size int) {
	message := in.keys.seal(w, size)
	t.line.put(in.conn, [][]byte{message})
	if in.paths.used != nil {
		_ = t.send(in.paths.used.place, message)
	}
}

func (t *Tunnel) endpoint(at netip.AddrPort) conn.Endpoint {
	if ep := t.ends[at]; ep != nil {
		return ep
	}
	ep, err := t.inner.ParseEndpoint(at.String())
	if err != nil {
		return nil
	}
	if len(t.ends) > 200 {
		clear(t.ends)
	}
	t.ends[at] = ep
	return ep
}

func (t *Tunnel) send(to place, message []byte) error {
	if to.socket > 0 {
		if to.socket > len(t.fan) || t.fan[to.socket-1] == nil {
			return net.ErrClosed
		}
		_, err := t.fan[to.socket-1].WriteTo(message, net.UDPAddrFromAddrPort(to.at))
		return err
	}
	ep := t.endpoint(to.at)
	if ep == nil {
		return net.ErrClosed
	}
	return t.inner.Send([][]byte{message}, ep)
}

// ---- Behind a router that gives each other end a new port ----

// planFan: only our own router is of that kind, and there is no direct way yet.
func (t *Tunnel) planFan(now time.Duration) {
	in := t.newest()
	hard, _ := t.addresses()
	if in == nil || !hard || in.paths.theirHard || in.paths.used != nil || len(t.fan) > 0 || t.fanAt != 0 {
		return
	}
	t.fanAt = now + fanAfter // the ordinary tries first
}

func (t *Tunnel) workFan(now time.Duration) {
	in := t.newest()
	if len(t.fan) > 0 {
		if in == nil || now > t.fanEnds || in.paths.used != nil {
			t.closeFan()
			if t.fanAt = now + fanAgain; in != nil && in.paths.used != nil {
				t.fanAt = now + fanAfter // when it is lost
			}
		}
		return
	}
	if t.fanAt == 0 || now < t.fanAt || in == nil || in.paths.used != nil || !in.paths.inUse(now) {
		return
	}
	hard, _ := t.addresses()
	to := in.paths.outside()
	if !hard || in.paths.theirHard || len(to) == 0 {
		t.fanAt = 0
		return
	}
	if in.paths.stranger && !t.budget.turns.take(now) {
		t.fanAt = t.budget.nextTurn()
		return
	}
	t.fanEnds = now + fanHolds
	for range fans {
		socket, err := t.cfg.More()
		if err != nil {
			break
		}
		t.fan = append(t.fan, socket)
		number := len(t.fan)
		go t.listen(number, socket)
		// It only opens our router for the home. What meets it is asked in earnest.
		for _, a := range to {
			_, _ = socket.WriteTo(in.ask(newQuestion(), t.since, 0), net.UDPAddrFromAddrPort(a))
		}
	}
	t.cfg.Log.Debug("our router has a new port for everybody: many sockets try together", slog.Int("sockets", len(t.fan)))
	// The home hears of it and guesses.
	t.sayWhere(in)
}

// closeFan closes them all but the one in use.
func (t *Tunnel) closeFan() {
	keep := 0
	for _, in := range t.intros() {
		if in.paths.used != nil {
			keep = in.paths.used.place.socket
		}
	}
	for i, s := range t.fan {
		if s != nil && i+1 != keep {
			_ = s.Close()
			t.fan[i] = nil
		}
	}
	if keep == 0 {
		t.fan = nil
	}
	for _, in := range t.intros() {
		in.paths.closed(keep)
	}
}

func (t *Tunnel) listen(number int, socket net.PacketConn) {
	b := make([]byte, 2048)
	for {
		n, from, err := socket.ReadFrom(b)
		if err != nil {
			if errors.Is(err, net.ErrClosed) || t.ctx.Err() != nil {
				return
			}
			continue // for example "nobody listens there"
		}
		if isWireGuard(b[:n]) {
			t.traffic(n)
			t.pass(b[:n])
			continue
		}
		at := from.(*net.UDPAddr).AddrPort()
		t.datagram(place{number, netip.AddrPortFrom(at.Addr().Unmap(), at.Port())}, b[:n])
	}
}

// shared are the addresses that a carrier gives inside of its own network.
var shared = netip.MustParsePrefix("100.64.0.0/10")

func isOutside(a netip.Addr) bool {
	return a.IsGlobalUnicast() && !a.IsPrivate() && !shared.Contains(a)
}

// ---- What is due ----

func (t *Tunnel) newest() *intro {
	if t.next != nil {
		return t.next
	}
	return t.cur
}

func (t *Tunnel) run() {
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-t.ctx.Done():
			t.mu.Lock()
			t.leave()
			t.closeFan()
			t.mu.Unlock()
			return
		case <-timer.C:
		case <-t.kick:
		}
		t.mu.Lock()
		now := t.now()
		at := t.work(now)
		t.mu.Unlock()
		timer.Reset(at - now)
	}
}

func (t *Tunnel) work(now time.Duration) (wakes time.Duration) {
	t.workSTUN(now)
	t.workFan(now)
	wakes = now + 30*time.Second
	for _, in := range t.intros() {
		for _, do := range in.paths.tick(now) {
			if !do.ask {
				if len(t.stun.servers) > 0 && t.stun.nextAt == 0 {
					t.askSTUN(now)
				}
				t.sayWhere(in)
				continue
			}
			if do.guess {
				// No place of these is worth remembering.
				if ep, err := t.inner.ParseEndpoint(do.to.at.String()); err == nil {
					_ = t.inner.Send([][]byte{in.ask(do.question, t.since, 0)}, ep)
				}
				continue
			}
			size := 0
			if do.long {
				size = long
			}
			if err := t.send(do.to, in.ask(do.question, t.since, size)); err != nil {
				in.paths.failed(now, do.to)
			}
		}
		wakes = min(wakes, in.paths.wakes(now))
	}
	t.settle(now)
	if t.cur != nil && t.cur.greetAt > 0 && t.cur.paths.used != nil && t.next == nil {
		wakes = min(wakes, t.cur.greetAt)
	}
	if t.connectAt > 0 && now >= t.connectAt {
		t.connectAt = now + askAgain
		if t.cfg.Pass != nil {
			t.line.again() // each line has the newest pass
		} else {
			t.line.say(said{T: "connect", Home: t.homeID()})
		}
	}
	if t.connectAt > 0 {
		wakes = min(wakes, t.connectAt)
	}
	if at := t.givesUpAt(now); at > now {
		wakes = min(wakes, at)
	} else if at > 0 {
		t.tellLocked(func(s *Status) { s.Problem = noWay })
	}
	if t.stun.nextAt > 0 && len(t.stun.servers) > 0 {
		wakes = min(wakes, t.stun.nextAt)
	}
	if len(t.fan) > 0 {
		wakes = min(wakes, t.fanEnds)
	} else if in := t.newest(); t.fanAt > now && in != nil && in.paths.used == nil {
		wakes = min(wakes, t.fanAt)
	}
	return max(wakes, now+time.Millisecond)
}

const noWay = "no_direct_way"

// givesUpAt is when it is said that there is no direct way; 0: there is one, or nobody wants it, or our server is away, so
// that the two could not find each other.
func (t *Tunnel) givesUpAt(now time.Duration) time.Duration {
	in := t.newest()
	if in == nil || t.lostAt == 0 || !t.status.Server || !slices.Contains([]string{"", "home_away", "home_off"}, t.status.Problem) || in.answered && !in.paths.inUse(now) {
		return 0
	}
	return max(t.lostAt, in.paths.busySince) + patience
}

// settle makes the route of what the rules say now.
func (t *Tunnel) settle(now time.Duration) {
	if t.next != nil && (t.cur == nil || t.cur.paths.used == nil || t.next.paths.used != nil) {
		t.cur, t.next = t.next, nil
	}
	was := t.route.Load()
	is := routes{}
	if t.cur != nil && t.cur.paths.used != nil {
		if at := t.cur.paths.used.place; at.socket > 0 && at.socket <= len(t.fan) {
			is.fan, is.fanTo = t.fan[at.socket-1], net.UDPAddrFromAddrPort(at.at)
		} else {
			is.direct = t.endpoint(at.at)
		}
	}
	direct := !is.isNone()
	if direct || t.cur == nil {
		t.lostAt = 0
	} else if t.lostAt == 0 {
		t.lostAt = now
	}
	to := netip.AddrPort{}
	if direct {
		to = t.cur.paths.used.place.at
	}
	if to != t.usedTo {
		t.usedTo, t.usedFrom = to, netip.Addr{}
		if direct {
			t.usedFrom = t.cfg.LeavesFrom(to)
		}
	}
	if is.direct != was.direct || is.fan != was.fan {
		is.changed = make(chan struct{})
		t.route.Store(&is)
		close(was.changed)
	}
	t.tellLocked(func(s *Status) {
		s.Direct, s.Way, s.RTT = direct, "", 0
		if direct {
			s.Way = "direct"
			s.RTT = t.cur.paths.used.rtt.Round(100 * time.Microsecond)
			if s.Problem == noWay {
				s.Problem = ""
			}
		}
	})
	t.sendGreeting(now)
}

func (r *routes) isNone() bool { return r.direct == nil && r.fan == nil }

// traffic: a packet with something in it goes or has come.
func (t *Tunnel) traffic(size int) {
	if size <= device.MessageKeepaliveSize {
		return
	}
	now := t.now()
	was := t.busyAt.Load()
	if now-time.Duration(was) < 100*time.Millisecond || !t.busyAt.CompareAndSwap(was, int64(now)) {
		return
	}
	t.mu.Lock()
	begins := false
	for _, in := range t.intros() {
		begins = in.paths.busy(now) || begins
	}
	t.mu.Unlock()
	if begins {
		t.wake()
	}
}

// leavesFrom asks the system. Nothing is sent.
func leavesFrom(to netip.AddrPort) netip.Addr {
	c, err := net.DialUDP("udp", nil, net.UDPAddrFromAddrPort(to))
	if err != nil {
		return netip.Addr{}
	}
	defer func() { _ = c.Close() }()
	return c.LocalAddr().(*net.UDPAddr).AddrPort().Addr().Unmap()
}

// isInside: networks inside one computer, of containers and of virtual machines, and other tunnels. Nobody outside
// reaches it there. The home's end has the same list.
func isInside(name string) bool {
	return slices.ContainsFunc([]string{"docker", "br-", "veth", "virbr", "vmnet", "vboxnet", "vEthernet", "cni", "flannel", "cali", "podman", "lxdbr", "bridge", "utun"},
		func(begin string) bool { return strings.HasPrefix(name, begin) })
}

func ownAddresses() []netip.Addr {
	var all []netip.Addr
	interfaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	for _, i := range interfaces {
		if i.Flags&net.FlagUp == 0 || i.Flags&net.FlagLoopback != 0 || isInside(i.Name) {
			continue
		}
		found, _ := i.Addrs()
		for _, f := range found {
			n, ok := f.(*net.IPNet)
			if !ok {
				continue
			}
			a, ok := netip.AddrFromSlice(n.IP)
			if a = a.Unmap(); ok && a.IsGlobalUnicast() && a != Device && len(all) < 16 {
				all = append(all, a)
			}
		}
	}
	slices.SortFunc(all, netip.Addr.Compare)
	return slices.Compact(all)
}
