// Package way introduces a person's own devices to their own computers for the VPN through their home, a guest to the
// home of somebody else, and a customer's door to the computer that works for it (docs/contracts/vpn-way-v1.md and
// direct-v1.md, ADR 0024, 0033 and 0038).
//
// It carries none of their packets: they go straight from one end to the other, or not at all. What passes here are the
// short sealed words with which the two ends find each other. Nobody here can read them, so this service does not know the
// addresses in them. It knows from where a line comes, as long as that stands, and keeps and logs none of it: homes
// behind the same address share the time for which they are there for others, and a home sends many packets to somebody
// else's device only where that one's line comes from.
//
// Everything lives in the memory of one process, like the lines themselves: after a restart both ends come back, and
// a direct way between them does not notice.
package way

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"log/slog"
	"maps"
	"net/netip"
	"slices"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/prometheus/client_golang/prometheus"
	"golang.org/x/time/rate"

	"github.com/iogrid/iogrid/coordinator/shared/ownhome"
	"github.com/iogrid/iogrid/coordinator/shared/providerauth"
	sharedserver "github.com/iogrid/iogrid/coordinator/shared/server"
	"github.com/iogrid/iogrid/coordinator/shared/uplink"
)

const (
	protocol = "iogrid-vpn-1"
	// mostWord is the longest sealed word that we pass on, and mostSaid is how many bytes of them the two ends of an
	// introduction may say in a minute (docs/contracts/direct-v1.md, section 3).
	mostWord, mostSaid = 1024, 64 << 10
	// noDirectWay is our answer where the two networks cannot reach each other.
	noDirectWay = "no_direct_way"
	// mostWaiting is how many bytes of packets wait for one end. More would only make everything late.
	mostWaiting = 256 << 10
	// mostMessage is the most that one message has.
	mostMessage = 64<<10 + 4096
	// mostMeetings is how many introductions one device has at the same time.
	mostMeetings = 4

	pingEvery = 15 * time.Second
	silent    = 40 * time.Second
	recheck   = time.Minute
)

// Config is what a Hub needs. Only STUN, the rates, Log and Metrics may be left out.
type Config struct {
	Store Store
	// Home answers which computer shows this credential.
	Home func(ctx context.Context, credential string) (id string, err error)
	// Works answers the same for a computer that Home leaves out because it is there for other work than the VPN. It may
	// work for customers, and is no home. nil: it stays out.
	Works func(ctx context.Context, credential string) (id string, err error)
	// Doors reads the pass of a customer's door, [Passes]. ErrNoPass: it does not count. nil: there are no doors.
	Doors func(ctx context.Context, pass string) (Door, error)
	// OnlyDoors: the VPN through a home is off, so no device and no guest comes in.
	OnlyDoors bool
	// Computer says whose a computer is and where it stands. It is asked when a home comes and as long as it is here.
	Computer func(ctx context.Context, id string) (ownhome.Computer, error)
	// NotOfferedIn are countries: no device goes out through a computer there.
	NotOfferedIn []string
	// ServiceToken opens the routes for the other services of ours.
	ServiceToken string
	// STUN are the servers that tell both ends their address outside.
	STUN []string
	// RelayRate is how many bytes a second one line may send us; AllRate is that for all of them together.
	RelayRate, AllRate int
	Log                *slog.Logger
	Metrics            prometheus.Registerer

	// Guests keeps who may go out through somebody else's home (ADR 0033). nil: nobody may, whatever a home says.
	Guests Guests
	// Hosts are the accounts whose computers may be there for others; [Everybody] among them: all. None: nobody's.
	Hosts []string
	// Held says whether a computer gets nothing new, because its owner has paused it or we have stopped it. nil: none.
	Held func(ctx context.Context, id string) bool
	// Visit goes out through a home with the connections that dial opens, and fails when it does not get out
	// ([VisitWebsite]). nil: nobody looks, and no time is counted but that of a home that is full.
	Visit func(ctx context.Context, dial Dial) error
	// Uplink is what the internet connection of a computer counts as; false: nobody has said it. nil: that for all.
	Uplink func(id string) (uplink.Uplink, bool)

	// Recheck is how often it is asked again whether the credential of a computer still counts, whose it is, where it
	// is, and which devices an account has; 0: a minute.
	Recheck time.Duration
}

// Everybody stands in [Config].Hosts for all accounts.
const Everybody = "all"

// Hub holds the lines of all homes and devices.
type Hub struct {
	cfg Config
	all *rate.Limiter

	mu       sync.Mutex
	homes    map[string]*line // by the id of the computer
	devices  map[string]*line // by the id of the device, the guests by that of their session, the doors by their keys
	meetings map[uint32]*meeting
	last     uint32
	lines    uint32

	relayed *prometheus.CounterVec
	refused prometheus.Counter
	ways    *prometheus.CounterVec
	opens   *prometheus.CounterVec
	reaches *prometheus.CounterVec
	visits  *prometheus.CounterVec
	codes   *prometheus.CounterVec
	wrong   wrongCodes
	unknown sharedserver.UnknownCallers
}

// line is one end's connection.
type line struct {
	home    bool
	id      string
	account string
	key     []byte // the WireGuard key
	name    string
	// barred: it stands where we do not offer the VPN, or is there for other work only (limited). It is here, and nobody
	// goes out through it. Customers' doors come to it all the same.
	barred, limited bool
	// customers: the owner of this computer has said yes to customers.
	customers bool
	// door is what the pass says with which a customer's door has come; nil for everybody else.
	door *Door
	pass string
	// look is how this end looks from outside; isCounted: it is in the numbers.
	look      look
	isCounted bool
	// through is the computer that a guest goes out through. It is somebody else's, so a guest has no account here.
	through string
	// hides: this device keeps its address from the home.
	hides bool
	// visitor: this guest is one of ours, who looks whether people get out there.
	visitor bool

	// Of a home, with the lock of the hub: how many guests it says it takes, how often its owner has said no elsewhere,
	// how many it gets, whom it may have let in, for whom a place is kept, and whether the last ones have found no way
	// to it.
	wants, noes, takes int
	waits              string // why it takes none although its owner has said yes
	ours               string // why we bring it nobody, where its owner would not know that
	onlyGuests         bool   // not for its owner's own devices
	hasLists           bool   // its program keeps guests off the hosts on our lists
	guests             []string
	expected           map[string]time.Time
	isFar              bool
	country            string

	// address is where a line comes from, "" when our edge does not say it and for an own device. since: the time before is
	// counted; isOpen: somebody has got out through it; failed: how many of our visits since then have not; visitAt: when
	// the next one is due.
	address        string
	since, visitAt time.Time
	isOpen         bool
	failed         int

	// credential is what a home came with, to ask whether it still counts.
	credential string
	// first are its first words.
	first words
	// number is another one for each line, so that a device sees that a home has come anew and needs a new introduction.
	number uint32

	socket *websocket.Conn
	limit  *rate.Limiter
	asks   *rate.Limiter

	mu      sync.Mutex
	queue   [][]byte
	words   [][]byte
	waiting int
	ready   chan struct{}
	close   context.CancelCauseFunc
}

// meeting is one introduction.
type meeting struct {
	home, device *line
	direct       bool
	since        time.Time
	isCounted    bool // whether a direct way has opened is in the numbers
	// said are the bytes that the two have said to each other in the minute that began at minute.
	minute time.Time
	said   int
}

// New makes a hub.
func New(cfg Config) *Hub {
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	if len(cfg.STUN) == 0 {
		cfg.STUN = []string{"stun.cloudflare.com:3478", "stun.l.google.com:19302"}
	}
	if cfg.RelayRate == 0 {
		cfg.RelayRate = 25_000_000 / 8
	}
	if cfg.AllRate == 0 {
		cfg.AllRate = 400_000_000 / 8
	}
	if cfg.Recheck == 0 {
		cfg.Recheck = recheck
	}
	h := &Hub{
		cfg: cfg, all: rate.NewLimiter(rate.Limit(cfg.AllRate), max(cfg.AllRate/4, mostMessage)),
		homes: map[string]*line{}, devices: map[string]*line{}, meetings: map[uint32]*meeting{},
		// The ends take a higher number for a newer one, also after a restart of this service.
		last: uint32(time.Now().Unix()),
		relayed: prometheus.NewCounterVec(prometheus.CounterOpts{Name: "vpn_way_relayed_bytes_total",
			Help: "Encrypted bytes passed on, by the end that sent them and by whom they are for: the words with which an own device, a guest or a customer's door and a computer find each other, and all of a visit of ours."}, []string{"from", "for"}),
		refused: prometheus.NewCounter(prometheus.CounterOpts{Name: "vpn_way_refused_total",
			Help: "Packets that were not passed on: they go straight to the other end or not at all, and only sealed words of a good length go this way."}),
		ways: prometheus.NewCounterVec(prometheus.CounterOpts{Name: "vpn_way_changes_total",
			Help: "How often a home has said that its way to a device is now a direct one, or not."}, []string{"direct"}),
		opens: prometheus.NewCounterVec(prometheus.CounterOpts{Name: "vpn_way_open_total",
			Help: "Introductions, each once, by who came and by what came of it: a direct way, or within 20 seconds none."}, []string{"kind", "way"}),
		reaches: prometheus.NewCounterVec(prometheus.CounterOpts{Name: "vpn_way_reach_total",
			Help: "Lines by what the end says about its network: the same port outside for everybody (usual), another one for each (hard), or no UDP (none), and whether it has an IPv6 address."}, []string{"end", "reach", "v6"}),
		visits: prometheus.NewCounterVec(prometheus.CounterOpts{Name: "vpn_way_visits_total",
			Help: "Visits of ours to homes that are there for others, and whether they got out."}, []string{"out"}),
		codes: prometheus.NewCounterVec(prometheus.CounterOpts{Name: "vpn_way_codes_total",
			Help: "Codes that were made for a device, and what came of each try to join: used, wrong, refused after too many wrong ones, or full, when the account has as many devices as it may."}, []string{"is"}),
	}
	if cfg.Metrics != nil {
		cfg.Metrics.MustRegister(h.relayed, h.refused, h.ways, h.opens, h.reaches, h.visits, h.codes, prometheus.NewGaugeFunc(prometheus.GaugeOpts{
			Name: "vpn_way_homes", Help: "Homes that are here now."}, func() float64 { homes, _ := h.count(); return float64(homes) }),
			prometheus.NewGaugeFunc(prometheus.GaugeOpts{
				Name: "vpn_way_devices", Help: "Devices that are here now."}, func() float64 { _, devices := h.count(); return float64(devices) }),
			prometheus.NewGaugeFunc(prometheus.GaugeOpts{
				Name: "vpn_way_shared_homes", Help: "Homes that are a place of the VPN for others now."}, func() float64 { homes, _ := h.sharing(); return float64(homes) }),
			prometheus.NewGaugeFunc(prometheus.GaugeOpts{
				Name: "vpn_way_guests", Help: "Guests that go out through somebody else's home now."}, func() float64 { _, guests := h.sharing(); return float64(guests) }))
	}
	return h
}

func (h *Hub) count() (homes, devices int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, l := range h.devices {
		if l.kind() == "own" {
			devices++
		}
	}
	return len(h.homes), devices
}

func (h *Hub) sharing() (homes, guests int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, l := range h.homes {
		if l.takes > 0 && !l.barred {
			homes++
		}
	}
	for _, l := range h.devices {
		if l.through != "" && !l.visitor {
			guests++
		}
	}
	return homes, guests
}

// say sends words. They go before the packets that wait.
func (l *line) say(w words) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.words) > 1000 {
		return // nobody reads there; the line ends by itself
	}
	l.words = append(l.words, w.bytes())
	l.wake()
}

// packets hands on a message; when too much waits, it is lost, as on any line that is full.
func (l *line) packets(message []byte) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.waiting+len(message) > mostWaiting {
		return
	}
	l.waiting += len(message)
	l.queue = append(l.queue, message)
	l.wake()
}

func (l *line) wake() {
	select {
	case l.ready <- struct{}{}:
	default:
	}
}

func (l *line) next() (kind websocket.MessageType, message []byte) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.words) > 0 {
		message, l.words = l.words[0], l.words[1:]
		return websocket.MessageText, message
	}
	if len(l.queue) > 0 {
		message, l.queue = l.queue[0], l.queue[1:]
		l.waiting -= len(message)
		return websocket.MessageBinary, message
	}
	return 0, nil
}

// serve runs a line until it ends.
func (h *Hub) serve(ctx context.Context, l *line) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	l.close = cancel
	l.limit = rate.NewLimiter(rate.Limit(h.cfg.RelayRate), max(h.cfg.RelayRate/4, mostMessage))
	l.asks = rate.NewLimiter(1, 10)
	l.socket.SetReadLimit(mostMessage)

	defer h.leave(l)
	known, ok := h.enter(ctx, l)
	if !ok {
		return errors.New("way: it is not one of its account any more, or that cannot be asked now")
	}
	if l.home {
		h.settle(ctx, l)
	}
	go func() { cancel(l.write(ctx)) }()
	go func() { cancel(l.ping(ctx)) }()
	go func() { cancel(h.check(ctx, l, known)) }()

	for {
		kind, message, err := l.socket.Read(ctx)
		if err != nil {
			return errors.Join(context.Cause(ctx), err)
		}
		if kind == websocket.MessageBinary {
			// Whoever sends more than they may waits here, and their own program sees that the line is full. Nothing
			// is thrown away for that.
			if err := l.limit.WaitN(ctx, len(message)); err != nil {
				return err
			}
			if err := h.all.WaitN(ctx, len(message)); err != nil {
				return err
			}
			h.relay(l, message)
			continue
		}
		if err := h.hear(ctx, l, message); err != nil {
			return err
		}
	}
}

func (l *line) write(ctx context.Context) error {
	for {
		kind, message := l.next()
		if message == nil {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-l.ready:
				continue
			}
		}
		limited, cancel := context.WithTimeout(ctx, silent)
		err := l.socket.Write(limited, kind, message)
		cancel()
		if err != nil {
			return err
		}
	}
}

func (l *line) ping(ctx context.Context) error {
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(pingEvery):
		}
		limited, cancel := context.WithTimeout(ctx, silent-pingEvery)
		err := l.socket.Ping(limited)
		cancel()
		if err != nil {
			return err
		}
	}
}

// check looks as long as a line stands whether what let it in is still so. Whoever does not answer has not said no.
// `known` are the devices of its account that it has been told of.
func (h *Hub) check(ctx context.Context, l *line, known []string) error {
	if l.door != nil {
		// It comes again with its next pass. What goes straight stays, and the computer looks at the time there itself.
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Until(l.door.Expires)):
			return ErrNoPass
		}
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(h.cfg.Recheck):
		}
		if l.through != "" {
			h.checkGuest(ctx, l)
			continue
		}
		if l.home {
			_, limited, err := h.shows(providerauth.Newest(ctx), l.credential)
			if errors.Is(err, providerauth.ErrInvalid) || err == nil && limited != l.limited {
				h.shut(ctx, l)
				return errors.New("way: the computer was set up again, or may do other work than before")
			}
			if is, err := h.cfg.Computer(ctx, l.id); err == nil && (is.Owner != l.account || (l.limited || h.bars(l.account, is)) != l.barred) {
				h.shut(ctx, l)
				return errors.New("way: the computer is somebody else's, or in another country")
			}
			h.checkGuests(ctx, l)
		}
		if now, ok := h.devicesOf(ctx, l.account); ok {
			h.end(l.account, known, now)
			known = now
		}
	}
}

// shows says which computer shows this credential, and whether it is there for other work than the VPN only.
func (h *Hub) shows(ctx context.Context, credential string) (id string, limited bool, err error) {
	id, err = h.cfg.Home(ctx, credential)
	var other *providerauth.KindError
	if h.cfg.Works == nil || !errors.As(err, &other) {
		return id, false, err
	}
	id, err = h.cfg.Works(ctx, credential)
	return id, true, err
}

// bars says whether nobody may go out through a computer of this account where it stands.
func (h *Hub) bars(account string, is ownhome.Computer) bool {
	return is.MayUse(account, h.cfg.NotOfferedIn) != nil
}

// shut ends everything of a home at once, also what goes straight to it. When its line has ended it comes again, and
// is then what it is by now.
func (h *Hub) shut(ctx context.Context, l *line) {
	h.leave(l)
	l.say(words{T: "welcome", STUN: h.cfg.STUN, Devices: &[]string{}, Guests: &[]string{}})
	if h.cfg.Guests != nil {
		h.endGuests(ctx, l.id)
	}
	select { // until it has heard that
	case <-ctx.Done():
	case <-time.After(2 * time.Second):
	}
}

// devicesOf are the ids of the devices of an account.
func (h *Hub) devicesOf(ctx context.Context, account string) (ids []string, ok bool) {
	limited, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	devices, err := h.cfg.Store.Devices(limited, account)
	if err != nil {
		h.cfg.Log.Warn("the devices of an account cannot be read", slog.String("error", err.Error()))
		return nil, false
	}
	ids = make([]string, 0, len(devices))
	for _, d := range devices {
		ids = append(ids, d.ID)
	}
	return ids, true
}

// end ends everything of the devices that were there before and are not now.
func (h *Hub) end(account string, before, now []string) {
	for _, id := range before {
		if !slices.Contains(now, id) {
			h.removed(account, id)
		}
	}
}

// enter puts the line in its place; an older one of the same end leaves it. It returns the devices of its account.
func (h *Hub) enter(ctx context.Context, l *line) (devices []string, ok bool) {
	if l.through != "" || l.door != nil {
		h.place(l, nil)
		return nil, true
	}
	if l.home {
		if h.cfg.Guests != nil && !h.mayShare(l.account) {
			h.endGuests(ctx, l.id) // those from before
		}
		if l.guests, ok = h.guestsOf(ctx, l.id); !ok {
			return nil, false
		}
	}
	before, ok := h.devicesOf(ctx, l.account)
	if !ok || !l.home && !slices.Contains(before, l.id) {
		return nil, false
	}
	h.place(l, before)
	// Whoever was removed in between is out as well: the owner's word has found no line here then.
	now, ok := h.devicesOf(ctx, l.account)
	if !ok {
		return nil, false
	}
	h.end(l.account, before, now)
	return now, l.home || slices.Contains(now, l.id)
}

func (h *Hub) place(l *line, devices []string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	places := h.devices
	if l.home {
		places = h.homes
	}
	if old := places[l.id]; old != nil {
		h.forget(old)
		old.close(errors.New("way: the same end has come again"))
	}
	places[l.id] = l
	h.lines++
	l.number = h.lines
	h.seenAs(l, l.first)
	welcome := words{T: "welcome", STUN: h.cfg.STUN}
	if l.home {
		if l.barred {
			devices, l.guests = []string{}, []string{}
			if !l.limited {
				welcome.Why = "not_offered"
			}
		}
		shares := !l.barred && h.mayShare(l.account)
		if !shares {
			l.guests = []string{}
		}
		guests := slices.Clone(l.guests)
		welcome.Devices, welcome.Guests, welcome.Shares = &devices, &guests, shares
		l.say(welcome)
		h.tellHomes(l.account)
		h.tellDoors(l)
	} else {
		welcome.Homes = h.homesOf(l)
		l.say(welcome)
	}
}

func (h *Hub) leave(l *line) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.forget(l)
	if l.home && h.homes[l.id] == l {
		delete(h.homes, l.id)
		h.tellHomes(l.account)
		h.tellGuests(l)
		h.tellDoors(l)
	}
	if !l.home && h.devices[l.id] == l {
		delete(h.devices, l.id)
	}
}

// forget ends all introductions of a line. Nobody is told: a direct way goes on without us, and an end that comes back
// asks for a new introduction.
func (h *Hub) forget(l *line) {
	maps.DeleteFunc(h.meetings, func(_ uint32, m *meeting) bool { return m.home == l || m.device == l })
}

// homesOf are the homes that are here for a device or a guest.
func (h *Hub) homesOf(l *line) *[]homeHere {
	homes := []homeHere{}
	for _, home := range h.homes {
		if l.sees(home) {
			homes = append(homes, homeHere{ID: l.calls(home), Line: home.number})
		}
	}
	slices.SortFunc(homes, func(a, b homeHere) int { return compare(a.ID, b.ID) })
	return &homes
}

func (h *Hub) tellHomes(account string) {
	for _, l := range h.devices {
		if l.account == account && l.kind() == "own" {
			l.say(words{T: "homes", Homes: h.homesOf(l)})
		}
	}
}

// relay passes a message on to the other end of its introduction: the sealed words in it, and for a visit of ours all of it.
func (h *Hub) relay(l *line, message []byte) {
	if len(message) < 4 {
		return
	}
	h.mu.Lock()
	m := h.meetings[binary.BigEndian.Uint32(message)]
	if m != nil && !m.device.visitor && (m.home == l || m.device == l) {
		message = h.onlyWords(m, message)
	}
	h.mu.Unlock()
	switch {
	case m == nil || len(message) == 4:
	case m.home == l:
		m.device.packets(message)
		h.relayed.WithLabelValues("home", m.device.kind()).Add(float64(len(message)))
	case m.device == l:
		m.home.packets(message)
		h.relayed.WithLabelValues("device", m.device.kind()).Add(float64(len(message)))
	}
}

// onlyWords are the sealed words of a message, as far as the two ends may still say some in this minute. A packet of
// WireGuard never begins like one. With the lock of the hub.
func (h *Hub) onlyWords(m *meeting, message []byte) []byte {
	if now := time.Now(); now.Sub(m.minute) >= time.Minute {
		m.minute, m.said = now, 0
	}
	kept, rest := message[:4:4], message[4:]
	for len(rest) > 0 {
		size := 2
		if len(rest) >= 2 {
			size += int(binary.BigEndian.Uint16(rest))
		}
		isWhole := size <= len(rest)
		size = min(size, len(rest))
		one := rest[:size]
		rest = rest[size:]
		if isWhole && size <= 2+mostWord && m.said+size <= mostSaid && bytes.HasPrefix(one[2:], []byte("iog1")) {
			m.said += size
			kept = append(kept, one...)
			continue
		}
		h.refused.Inc()
	}
	return kept
}

// kind is what a device counts as in the numbers.
func (l *line) kind() string {
	switch {
	case l.door != nil:
		return "door"
	case l.through == "":
		return "own"
	case l.visitor:
		return "visit"
	}
	return "guest"
}

// finds says whether a direct way from a device to a home may open. Two ends of one person always try: they may stand in
// the same house, and how each looks from outside says nothing about that. Whoever hides from the home goes no direct way.
func (l *line) finds(home *line) bool {
	switch {
	case l.visitor:
		return true // it comes through us
	case l.hides:
		return false
	case l.kind() == "own" || l.door != nil && l.door.Own:
		return true
	}
	return l.look.meets(home.look)
}

// introduce makes the two ends known to each other: each one gets the other's key and a secret that both have only for
// this one introduction.
func (h *Hub) introduce(device *line, home string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.devices[device.id] != device {
		return
	}
	var to *line
	why, many := "home_away", false
	for _, l := range h.homes {
		// Whoever asks for somebody else's learns nothing about it.
		if home != "" && home != device.calls(l) {
			continue
		}
		if device.kind() == "own" {
			if l.account != device.account || l.onlyGuests {
				continue
			}
			if l.barred {
				if !l.limited {
					why = "not_offered"
				}
				continue
			}
		} else if !device.sees(l) {
			continue
		}
		to, many = l, to != nil
	}
	if to == nil || many {
		device.say(words{T: "no", Why: why})
		return
	}
	if !device.finds(to) {
		h.opens.WithLabelValues(device.kind(), noDirectWay).Inc()
		device.say(words{T: "no", Why: noDirectWay})
		return
	}
	var own []uint32
	for id, m := range h.meetings {
		if m.device == device {
			own = append(own, id)
		}
	}
	if len(own) >= mostMeetings {
		delete(h.meetings, slices.Min(own))
	}
	secret := make([]byte, 32)
	_, _ = rand.Read(secret) // it never fails
	h.last++
	id := h.last
	m := &meeting{home: to, device: device, since: time.Now(), isCounted: device.visitor}
	h.meetings[id] = m
	time.AfterFunc(tries, func() { h.stillNone(id, m) })
	guest := device.through != ""
	if guest && !device.visitor && !slices.Contains(to.guests, device.id) {
		to.guests = append(to.guests, device.id)
	}
	psk := base64.StdEncoding.EncodeToString(secret)
	to.say(words{T: "meet", Conn: id, Key: base64.StdEncoding.EncodeToString(device.key), PSK: psk, Device: device.id, Name: device.name, Guest: guest,
		Pass: device.pass, At: device.from()})
	atDevice := words{T: "meet", Conn: id, Key: base64.StdEncoding.EncodeToString(to.key), PSK: psk, Home: device.calls(to)}
	if guest || device.door != nil && !device.door.Own {
		atDevice.At = to.from()
	}
	device.say(atDevice)
}

// from is where a line comes from, for the other end when that is somebody else's: so neither can make the other one send
// many packets to a third one. In IPv6 it is a whole network, which says too little.
func (l *line) from() string {
	if _, err := netip.ParseAddr(l.address); err != nil {
		return ""
	}
	return l.address
}

// stillNone counts an introduction that has led to no direct way for so long.
func (h *Hub) stillNone(id uint32, m *meeting) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.meetings[id] == m && !m.isCounted {
		m.isCounted = true
		h.opens.WithLabelValues(m.device.kind(), noDirectWay).Inc()
	}
}

// removed ends everything of a device at once.
func (h *Hub) removed(account, id string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for conn, m := range h.meetings {
		if m.device.id == id && m.device.account == account {
			m.home.say(words{T: "gone", Conn: conn, Why: "removed"})
			delete(h.meetings, conn)
		}
	}
	// A home may still have a direct way from an introduction that this process does not know any more.
	for _, l := range h.homes {
		if l.account == account {
			l.say(words{T: "removed", Device: id})
		}
	}
	if l := h.devices[id]; l != nil && l.account == account {
		l.say(words{T: "gone", Why: "removed"})
		time.AfterFunc(2*time.Second, func() { l.close(ErrNoDevice) })
	}
}
