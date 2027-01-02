package way

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"math/rand/v2"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
)

// The line to our server: docs/contracts/vpn-way-v1.md, sections 2 and 3.

const (
	protocol = "iogrid-vpn-1"
	// mostWaiting is how many bytes may wait for the line. Then the sender waits: more would only make all of it late.
	mostWaiting = 128 << 10
	mostMessage = 60 << 10
	mostRead    = 80 << 10
	// silent: our server asks every 15 s whether we are there.
	silent = 40 * time.Second
	// doubts: when packets have gone and nothing has come for so long, we ask, and the answer has to come within answers.
	// A line can hang without a word, and for somebody who hides there is no other way.
	doubts  = 3 * time.Second
	answers = 5 * time.Second
	// eachAddress is how long one address of our server is tried.
	eachAddress = 4 * time.Second
)

// said is what our server and we say to each other beside the packets.
type said struct {
	T     string   `json:"t"`
	V     int      `json:"v,omitempty"`
	STUN  []string `json:"stun,omitempty"`
	Homes []struct {
		ID   string `json:"id"`
		Line uint32 `json:"line"`
	} `json:"homes,omitempty"`
	Conn uint32 `json:"conn,omitempty"`
	Key  []byte `json:"key,omitempty"`
	PSK  []byte `json:"psk,omitempty"`
	Home string `json:"home,omitempty"`
	Hide bool   `json:"hide,omitempty"`
	Why  string `json:"why,omitempty"`
	// At is from where our server hears a computer that is somebody else's.
	At string `json:"at,omitempty"`
	// Reach and V6 are how others can come to this device.
	Reach string `json:"reach,omitempty"`
	V6    bool   `json:"v6,omitempty"`
}

// events are what the line tells; they come one after the other.
type events struct {
	up      func()
	down    func(err error)
	words   func(said)
	packets func(conn uint32, packet []byte)
}

type line struct {
	url        string
	credential func() string
	// renews: the credential is another one the next time.
	renews bool
	// hide tells our server that this device will never find a direct way.
	hide    bool
	client  *http.Client
	on      events
	restart chan struct{}
	isUp    atomic.Bool
	// heard is when something has come last, and sent when the last packets have gone.
	heard, sent atomic.Int64
	sends       chan struct{}
	// where is how others can come to this device, in the words for our server.
	where atomic.Pointer[said]

	mu sync.Mutex
	// home is which computer to be introduced to at once.
	home    string
	words   [][]byte
	queue   [][]byte
	waiting int
	ready   chan struct{}
	// room is closed when something may be added again.
	room chan struct{}
}

// ourClient is the usual one, but with little that waits. It tries these addresses before it asks for the name; whoever
// answers there has to show the certificate of the name all the same.
func ourClient(at []netip.Addr) *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	dialer := net.Dialer{Timeout: 10 * time.Second, Control: littleWaits}
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		_, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, err
		}
		for _, a := range at {
			limited, stop := context.WithTimeout(ctx, eachAddress)
			c, err := dialer.DialContext(limited, network, net.JoinHostPort(a.String(), port))
			stop()
			if err == nil {
				return c, nil
			}
		}
		return dialer.DialContext(ctx, network, address)
	}
	return &http.Client{Transport: transport}
}

func newLine(server string, credential func() string, home string, hide bool, client *http.Client, on events) *line {
	return &line{url: strings.TrimSuffix(server, "/") + "/v1/vpn/way", credential: credential, home: home, hide: hide, client: client, on: on,
		restart: make(chan struct{}, 1), sends: make(chan struct{}, 1), ready: make(chan struct{}, 1), room: make(chan struct{})}
}

// wishFor is which computer the next line asks for with its first words.
func (l *line) wishFor(home string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.home = home
}

func (l *line) wish() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.home
}

// errRemoved: our server does not know this device any more. Trying again makes no sense.
var errRemoved = errors.New("this device has been removed, or it never joined")

// errPass: our server does not take this pass. There may be a better one the next time.
var errPass = errors.New("our server does not take the pass")

// keep holds the line until ctx ends or the device is out.
func (l *line) keep(ctx context.Context) error {
	wait := 0
	for {
		began := time.Now()
		err := l.once(ctx)
		l.isUp.Store(false)
		l.clear()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		l.on.down(err)
		if errors.Is(err, errRemoved) {
			return err
		}
		if time.Since(began) > time.Minute {
			wait = 0
		}
		most := min(500*time.Millisecond<<wait, 30*time.Second)
		wait = min(wait+1, 6)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(most/2 + rand.N(most/2)): // so that not all come back in the same moment
		case <-l.restart:
			wait = 0
		}
	}
}

// again begins a new line at once: the network has changed, and the old one would hang.
func (l *line) again() {
	select {
	case l.restart <- struct{}{}:
	default:
	}
}

func (l *line) once(ctx context.Context) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	go func() {
		select {
		case <-l.restart:
			cancel(errors.New("the network has changed"))
			// It is meant for the pause after this line, too.
			l.again()
		case <-ctx.Done():
		}
	}()
	l.hear()
	limited, stop := context.WithTimeout(ctx, 15*time.Second)
	socket, answer, err := websocket.Dial(limited, l.url, &websocket.DialOptions{
		HTTPClient:   l.client,
		HTTPHeader:   http.Header{"Authorization": {"Bearer " + l.credential()}},
		Subprotocols: []string{protocol},
		OnPingReceived: func(context.Context, []byte) bool {
			l.hear()
			return true
		},
	})
	stop()
	if err != nil {
		if answer != nil && answer.StatusCode == http.StatusUnauthorized {
			if l.renews {
				return errPass
			}
			return errRemoved
		}
		return err
	}
	defer func() { _ = socket.CloseNow() }()
	if socket.Subprotocol() != protocol {
		return errors.New("our server speaks another protocol")
	}
	socket.SetReadLimit(mostRead)
	// The wish comes with the first words, so that it does not cost another way there and back.
	first := said{T: "device", V: 1, Hide: l.hide}
	where := l.where.Load()
	if where != nil {
		first.Reach, first.V6 = where.Reach, where.V6
	}
	for _, w := range []said{first, {T: "connect", Home: l.wish()}} {
		b, _ := json.Marshal(w)
		if err := socket.Write(ctx, websocket.MessageText, b); err != nil {
			return err
		}
	}
	l.isUp.Store(true)
	if is := l.where.Load(); is != where {
		l.say(*is)
	}
	l.on.up()
	go func() { cancel(l.write(ctx, socket)) }()
	go func() { cancel(l.watch(ctx, socket)) }()
	for {
		kind, message, err := socket.Read(ctx)
		if err != nil {
			return errors.Join(context.Cause(ctx), err)
		}
		l.hear()
		if kind == websocket.MessageText {
			var w said
			if json.Unmarshal(message, &w) == nil {
				l.on.words(w)
			}
			continue
		}
		if len(message) < 4 {
			continue
		}
		conn, rest := binary.BigEndian.Uint32(message), message[4:]
		for len(rest) >= 2 {
			size := int(binary.BigEndian.Uint16(rest))
			if len(rest) < 2+size {
				break
			}
			l.on.packets(conn, rest[2:2+size])
			rest = rest[2+size:]
		}
	}
}

func (l *line) hear() { l.heard.Store(time.Now().UnixNano()) }

// watch ends when nobody is at the other end any more. While nothing is sent it only waits for our server to ask, so
// that a phone can sleep.
func (l *line) watch(ctx context.Context, socket *websocket.Conn) error {
	silence := errors.New("our server is silent")
	for {
		quiet := time.Since(time.Unix(0, l.heard.Load()))
		left, sends := silent-quiet, l.sends
		unanswered := l.sent.Load() > l.heard.Load()
		if unanswered {
			left, sends = doubts-quiet, nil
		}
		if left > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(left):
			case <-sends:
			}
			continue
		}
		if !unanswered {
			return silence
		}
		asked := time.Now().UnixNano()
		limited, stop := context.WithTimeout(ctx, answers)
		err := socket.Ping(limited)
		stop()
		if err == nil {
			l.hear()
		} else if l.heard.Load() < asked {
			return silence
		}
	}
}

func (l *line) write(ctx context.Context, socket *websocket.Conn) error {
	for {
		l.mu.Lock()
		kind, message := websocket.MessageText, []byte(nil)
		switch {
		case len(l.words) > 0:
			message, l.words = l.words[0], l.words[1:]
		case len(l.queue) > 0:
			kind = websocket.MessageBinary
			message, l.queue = l.queue[0], l.queue[1:]
			l.waiting -= len(message)
			close(l.room)
			l.room = make(chan struct{})
		}
		l.mu.Unlock()
		if message == nil {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-l.ready:
			}
			continue
		}
		limited, stop := context.WithTimeout(ctx, silent)
		err := socket.Write(limited, kind, message)
		stop()
		if err != nil {
			return err
		}
	}
}

// clear forgets what was meant for a line that is gone.
func (l *line) clear() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.words, l.queue, l.waiting = nil, nil, 0
	close(l.room)
	l.room = make(chan struct{})
}

func (l *line) wake() {
	select {
	case l.ready <- struct{}{}:
	default:
	}
}

// reaches says how others can come to this device, now and at the beginning of each line.
func (l *line) reaches(reach string, v6 bool) {
	w := said{T: "reach", Reach: reach, V6: v6}
	l.where.Store(&w)
	l.say(w)
}

func (l *line) say(w said) {
	if !l.isUp.Load() {
		return
	}
	b, err := json.Marshal(w)
	if err != nil {
		return // nothing in it can fail
	}
	l.mu.Lock()
	l.words = append(l.words, b)
	l.mu.Unlock()
	l.wake()
}

// put hands over packets for the other end of an introduction. While too much waits it answers with a channel that is
// closed when there is room again.
func (l *line) put(conn uint32, packets [][]byte) (full <-chan struct{}) {
	l.sent.Store(time.Now().UnixNano())
	select {
	case l.sends <- struct{}{}:
	default:
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.waiting > mostWaiting {
		return l.room
	}
	var message []byte
	flush := func() {
		if len(message) > 0 {
			l.waiting += len(message)
			l.queue = append(l.queue, message)
			message = nil
		}
	}
	for i, p := range packets {
		if len(p) > 1<<16-1 {
			continue
		}
		if len(message)+2+len(p) > mostMessage {
			flush()
		}
		if message == nil {
			size := 4
			for _, p := range packets[i:] {
				size += 2 + len(p)
			}
			message = binary.BigEndian.AppendUint32(make([]byte, 0, min(size, mostMessage)), conn)
		}
		message = append(binary.BigEndian.AppendUint16(message, uint16(len(p))), p...)
	}
	flush()
	l.wake()
	return nil
}

func isKey(k []byte) bool { return len(k) == 32 }
