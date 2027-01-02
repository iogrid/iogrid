package computer

import (
	"bufio"
	"context"
	"crypto/ecdh"
	"crypto/mlkem"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"golang.zx2c4.com/wireguard/device"
	"golang.zx2c4.com/wireguard/tun"

	"github.com/iogrid/iogrid/vpn/inside"
)

// pretend is a computer without a system: its tunnels are networks inside this test.
type pretend struct {
	mu       sync.Mutex
	noCard   bool
	index    int
	router   netip.Addr
	did      []string
	now      routes
	tunnels  map[string]*named
	refuses  bool
	clings   bool // what was taken cannot be put back
	stranger bool
	sitting  string
	thinks   chan struct{} // until then the system does not know about those with a name of their own (knock)
	run      string
	moved    chan struct{}
	before   func() *way  // the one that is replaced
	open     []string     // tunnels that could still bring something in when their rules went
	let      func()       // called at the moment when everything is open again
	rules    []string     // the tunnels that the firewall knows of
	most     int          // of them at once, when nothing went into one
	isShut   bool         // nothing leaves it, and no tunnel is there
	tell     func(string) // what was done, for a test that is another process
}

// does needs mu.
func (p *pretend) does(what string) {
	p.did = append(p.did, what)
	if p.tell != nil {
		p.tell(what)
	}
}

// named is a network inside the test with a name of its own.
type named struct {
	*inside.Net
	name     string
	isClosed atomic.Bool
}

func (n *named) Name() (string, error) { return n.name, nil }

func (n *named) Close() error {
	n.isClosed.Store(true)
	return n.Net.Close()
}

func (p *pretend) card() (card, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.noCard {
		return card{}, errNoCard
	}
	return card{name: fmt.Sprint("en", p.index), index: p.index, router: p.router}, nil
}

func (p *pretend) tie(c card) control {
	return func(string, string, syscall.RawConn) error { return nil }
}

func (p *pretend) tunnel(own netip.Addr, turn int) (tun.Device, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	n, err := inside.New(own, own, mtu)
	if err != nil {
		return nil, err
	}
	t := &named{Net: n, name: fmt.Sprint("utun", len(p.tunnels))}
	p.tunnels[t.name] = t
	if p.rules = append(p.rules, t.name); p.now == (routes{}) {
		p.most = max(p.most, len(p.rules))
	}
	return t, nil
}

func (p *pretend) take(r routes) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if old := p.before(); old != nil && old.name != r.tunnel {
		old.out.mu.Lock()
		if old.out.v4 != nil || old.out.v6 != nil {
			p.open = append(p.open, old.name)
		}
		old.out.mu.Unlock()
	}
	if p.refuses {
		return NoWayBeside
	}
	p.does(fmt.Sprintf("take %s %s %d", r.tunnel, r.card.name, r.turn))
	p.now, p.rules, p.isShut = r, []string{r.tunnel}, false
	return nil
}

func (p *pretend) holds(r routes) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.now == r
}

func (p *pretend) release() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	for name, tunnel := range p.tunnels {
		if !tunnel.isClosed.Load() {
			p.open = append(p.open, name)
		}
	}
	if p.clings {
		return errors.New("it does not go")
	}
	p.rules = nil
	if p.now != (routes{}) || p.isShut || len(p.did) == 0 {
		p.does("release")
		p.now, p.isShut = routes{}, false
		if p.let != nil {
			p.let()
		}
	}
	return nil
}

func (p *pretend) shut() (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.refuses {
		return "", NoWayBeside
	}
	p.does("shut")
	p.now, p.isShut = routes{}, true
	return "nobody", nil
}

func (p *pretend) stay(rules string) error {
	if p.refuses {
		return errors.Join(NoWayBeside, p.release())
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.does("stay " + rules)
	p.isShut = true
	return nil
}

func (p *pretend) changes(context.Context) <-chan struct{} { return p.moved }
func (p *pretend) account(c net.Conn) string {
	name, _, _ := strings.Cut(filepath.Base(fmt.Sprint(c.RemoteAddr())), " ")
	return name
}

func (p *pretend) mayAsk(c net.Conn) bool {
	p.mu.Lock()
	stranger, thinks := p.stranger, p.thinks
	p.mu.Unlock()
	if strings.HasPrefix(p.account(c), "account") {
		<-thinks
		return false
	}
	return !stranger
}
func (p *pretend) sits() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.sitting
}
func (p *pretend) boot() string           { return p.run }
func (p *pretend) zone() (string, string) { return "", "" }

// done is what has been done to the system so far.
func (p *pretend) done() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.did)
}

// reads is what a program of this computer gets when it asks the internet.
func (p *pretend) reads(ctx context.Context) string {
	p.mu.Lock()
	t, isShut := p.tunnels[p.now.tunnel], p.isShut
	p.mu.Unlock()
	if isShut {
		return "nothing"
	}
	if t == nil {
		return "the open internet"
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	c, err := t.DialContext(ctx, "tcp", "10.66.0.1:80")
	if err != nil {
		return "nothing"
	}
	defer func() { _ = c.Close() }()
	_ = c.SetDeadline(time.Now().Add(2 * time.Second))
	b, _ := io.ReadAll(c)
	return string(b)
}

// home is a computer of the network, with everything behind it.
type home struct {
	wg   *device.Device
	key  *ecdh.PrivateKey
	port uint16
}

func newHome(t *testing.T, name string, disguised bool) *home {
	n, err := inside.New(netip.MustParseAddr("10.66.0.1"), netip.MustParseAddr("10.66.0.1"), mtu)
	if err != nil {
		t.Fatal(err)
	}
	l, err := n.Listen(80)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			_, _ = io.WriteString(c, name)
			_ = c.Close()
		}
	}()
	h := &home{}
	if h.key, err = ecdh.X25519().GenerateKey(rand.Reader); err != nil {
		t.Fatal(err)
	}
	out := &outside{}
	out.wear(disguiseFor(h.key.PublicKey().Bytes()), disguised)
	h.wg = device.NewDevice(n, out, device.NewLogger(device.LogLevelSilent, ""))
	t.Cleanup(h.wg.Close)
	if err := errors.Join(h.wg.IpcSet("private_key="+hex.EncodeToString(h.key.Bytes())+"\n"), h.wg.Up()); err != nil {
		t.Fatal(err)
	}
	text, _ := h.wg.IpcGet()
	for line := range strings.Lines(text) {
		_, _ = fmt.Sscanf(line, "listen_port=%d", &h.port)
	}
	return h
}

// ours is our server, with the homes that it knows.
type ours struct {
	mu      sync.Mutex
	homes   map[string]*home
	status  int    // of every answer, if it is not 0
	says    string // and its body
	count   int
	askers  map[string]bool
	people  map[string]*person // by the key (account_test.go)
	heard   []string           // the numbers and keys of all that somebody has asked
	months  map[string]*paid   // by the secret
	ends    string             // the day until which they are paid, if it is not 2999
	spent   bool               // the free amount is used up
	closed  bool               // no new free share is open from this network
	hotel   bool               // whatever somebody asks, the network answers with its own page
	deaf    bool               // and only the page for which it is asked. Everything else gets no answer
	asApple bool               // it answers in the place of Apple's page alone, and everything else gets through
	inTurn  bool               // and that only every second time
	dead    bool               // nobody answers anything
	tries   int                // for a way, while nobody answers
}

func (o *ours) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	o.mu.Lock()
	if o.inTurn && r.URL.Path == "/hotspot-detect.html" {
		o.asApple = !o.asApple
	}
	if o.dead || o.deaf && r.URL.Path != "/hotspot-detect.html" {
		if r.URL.Path == "/v1/vpn/sessions/mobile" {
			o.tries++
		}
		o.mu.Unlock()
		_, _ = io.Copy(io.Discard, r.Body) // or it does not notice that the other side has gone
		<-r.Context().Done()
		return
	}
	defer o.mu.Unlock()
	key := r.Header.Get("X-API-Key")
	if key != "" {
		o.heard = append(o.heard, key)
	}
	switch {
	case o.hotel, o.asApple && r.URL.Path == "/hotspot-detect.html":
		http.Redirect(w, r, "https://sign-in.example/", http.StatusFound)
	case r.URL.Path == "/hotspot-detect.html" && o.status == 0:
		_, _ = io.WriteString(w, "<HTML><HEAD><TITLE>Success</TITLE></HEAD><BODY>Success</BODY></HTML>")
	case o.status != 0:
		w.WriteHeader(o.status)
		_, _ = io.WriteString(w, o.says)
	case r.URL.Path == "/v1/vpn/regions":
		_, _ = io.WriteString(w, `{"regions":[{"region":"xx-closed","healthy_providers":0}`)
		for id := range o.homes {
			_, _ = fmt.Fprintf(w, `,{"region":%q,"healthy_providers":1}`, id)
		}
		_, _ = io.WriteString(w, `]}`)
	case o.people != nil && strings.HasPrefix(key, "iog_"):
		o.account(w, r, key)
	case strings.HasPrefix(r.URL.Path, "/v1/vpn/months"):
		o.month(w, r)
	case strings.HasSuffix(r.URL.Path, "/plan") && o.months != nil:
		o.plan(w, r.Header.Get("X-API-Key"), nil)
	case strings.HasSuffix(r.URL.Path, "/plan"):
		_, _ = io.WriteString(w, `{"used_bytes":5,"free_bytes":2147483648,"paid_until":"2999-02-01T00:00:00Z"}`)
	case r.URL.Path == "/v1/vpn/sessions/mobile":
		o.session(w, r)
	}
}

func (o *ours) session(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Number   string `json:"api_key"`
		Customer string `json:"customer_id"`
		Region   string `json:"region"`
		Key      []byte `json:"client_public_key"`
		Second   []byte `json:"mlkem768_key"`
	}
	h := (*home)(nil)
	if json.NewDecoder(r.Body).Decode(&in) == nil && in.Customer == (who{Number: in.Number}).customer() {
		h = o.homes[in.Region]
	}
	o.heard = append(o.heard, in.Number)
	its := map[string]any{"session_id": "s"}
	if o.people != nil && !o.hasPaid(in.Number) {
		p := o.people[in.Number]
		switch {
		case p == nil || p.customer != in.Customer:
			w.WriteHeader(401)
			_, _ = io.WriteString(w, `{"code":"unauthenticated"}`)
			return
		case p.refuses != 0:
			w.WriteHeader(p.refuses)
			_ = json.NewEncoder(w).Encode(map[string]any{"code": p.code, "balance": purse{p.left, "1000000000"}})
			return
		}
		h, its["session_id"], its["balance"] = o.homes[in.Region], connection1, purse{p.left, "1000000000"}
	}
	if o.spent && !o.hasPaid(in.Number) {
		w.WriteHeader(429)
		return
	}
	if o.closed && !o.hasPaid(in.Number) {
		w.WriteHeader(403)
		_, _ = io.WriteString(w, `{"code":"network_stopped"}`)
		return
	}
	if h == nil {
		w.WriteHeader(503)
		_, _ = io.WriteString(w, `{"code":"no_provider"}`)
		return
	}
	o.askers[in.Number] = true
	// A new session ends the one before.
	for _, other := range o.homes {
		_ = other.wg.IpcSet("replace_peers=true\n")
	}
	o.count++
	own := fmt.Sprintf("10.66.1.%d/32", o.count)
	question, err := mlkem.NewEncapsulationKey768(in.Second)
	if err != nil {
		w.WriteHeader(400)
		return
	}
	secret, answer := question.Encapsulate()
	theirs := h.key.PublicKey().Bytes()
	second := sha256.Sum256(slices.Concat([]byte("ioGrid VPN, second key\n"), secret, theirs, in.Key))
	_ = h.wg.IpcSet(fmt.Sprintf("public_key=%x\npreshared_key=%x\nallowed_ip=%s\n", in.Key, second, own))
	w.WriteHeader(201)
	maps.Copy(its, map[string]any{"peer_public_key": theirs, "peer_endpoint": fmt.Sprint("127.0.0.1:", h.port),
		"customer_inner_cidr": own, "region": in.Region, "mlkem768_answer": answer})
	_ = json.NewEncoder(w).Encode(its)
}

// world is one computer, our server, and two homes: one of them answers in disguise alone.
type world struct {
	*pretend
	*ours
	web    *httptest.Server
	folder string
	new    *updates // that the service gets when it starts
	engine *Engine
	client Client
	end    func() // the service ends as the system ends it
	// command is the place in the command of a container, if this is one.
	command *string
	// asks for an account, and keepsMonth where one is paid on the number: not on a Mac.
	asks, keepsMonth bool
}

func newWorld(t *testing.T) *world {
	w := offWorld(t)
	w.start(t)
	return w
}

// offWorld is one whose service has never run.
func offWorld(t *testing.T) *world {
	w := &world{pretend: &pretend{tunnels: map[string]*named{}, index: 1, run: "one", moved: make(chan struct{}, 1)}, folder: t.TempDir(),
		ours: &ours{askers: map[string]bool{}, homes: map[string]*home{"de-frankfurt": newHome(t, "frankfurt", false), "ch-zurich": newHome(t, "zurich", true)}}}
	w.web = httptest.NewServer(w.ours)
	t.Cleanup(w.web.Close)
	return w
}

func (w *world) start(t *testing.T) {
	f, err := os.OpenFile(filepath.Join(w.folder, "log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	// Whatever a test does, the log does not say where somebody was.
	t.Cleanup(func() {
		said, err := os.ReadFile(f.Name())
		if text := strings.ToLower(string(said)); err != nil || strings.Contains(text, "frankfurt") || strings.Contains(text, "zurich") || strings.Contains(text, "127.0.0.1") {
			t.Error("the log: ", text, err)
		}
		t.Logf("the log:\n%s", said)
		_ = f.Close()
	})
	l, err := NewLog(f)
	if err != nil {
		t.Fatal(err)
	}
	if w.command != nil {
		w.engine, err = contained(w.pretend, w.web.URL, w.folder, "1.2.3", *w.command, l)
	} else {
		w.engine, err = newEngine(w.pretend, w.new, w.web.URL, w.folder, "1.2.3", l)
	}
	if err != nil {
		t.Fatal(err)
	}
	if w.asks {
		w.engine.askForAccount(w.keepsMonth)
	}
	w.engine.gate.page = w.web.URL + "/hotspot-detect.html"
	w.engine.ours.isOut = func(netip.Addr) bool { return true }
	w.before = func() *way { return w.engine.way }
	ctx, cancel := context.WithCancel(t.Context())
	var both sync.WaitGroup
	w.client = Client{socketIn(w.folder)}
	both.Go(func() { w.engine.Run(ctx) })
	both.Go(func() {
		if err := w.engine.Serve(ctx, w.client.Socket); err != nil {
			t.Error(err)
		}
	})
	w.end = sync.OnceFunc(func() { cancel(); both.Wait() })
	// The other end is somebody else. While a tunnel is open, the rules that let in nothing but answers are there.
	t.Cleanup(func() {
		w.end()
		if len(w.open) > 0 {
			t.Error("without its rules, and still open:", w.open)
		}
	})
	for range 100 {
		if _, err := w.client.Status(ctx); err == nil {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the service does not answer")
}

// until waits for a state at a place.
func (w *world) until(t *testing.T, state State, place string, within time.Duration) Status {
	t.Helper()
	var s Status
	var err error
	for begun := time.Now(); time.Since(begun) < within; time.Sleep(20 * time.Millisecond) {
		if s, err = w.client.Status(t.Context()); err != nil {
			t.Fatal(err)
		}
		if s.State == state && s.Place == place {
			return s
		}
	}
	t.Fatalf("not %s at %s within %s: %+v; %v", state, place, within, s, w.done())
	return s
}

func (w *world) on(t *testing.T, place string) {
	t.Helper()
	if _, err := w.client.On(t.Context(), place); err != nil {
		t.Fatal(err)
	}
}

func (w *world) expect(t *testing.T, reads string, did ...string) {
	t.Helper()
	w.soon(t, reads)
	if got := w.done(); !slices.Equal(got, did) {
		t.Errorf("done to the system: %q, not %q", got, did)
	}
}

// soon: the status says "off" a moment before everything is open again.
func (w *world) soon(t *testing.T, reads string) {
	t.Helper()
	got := ""
	for begun := time.Now(); time.Since(begun) < 5*time.Second; time.Sleep(20 * time.Millisecond) {
		if got = w.reads(t.Context()); got == reads {
			return
		}
	}
	t.Errorf("a program reads %q, not %q", got, reads)
}

func TestOnMoveOff(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.expect(t, "the open internet", "release") // what an earlier run may have left
	w.on(t, "")                                 // the nearest hub
	s := w.until(t, On, "de-frankfurt", 20*time.Second)
	w.expect(t, "frankfurt", "release", "take utun0 en1 1")
	if s.Since == "" || s.Reason != "" || s.Version != "1.2.3" {
		t.Errorf("%+v", s)
	}
	// This one understands the disguise alone, and the disguise comes at the second try.
	w.on(t, "ch-zurich")
	if moved := w.until(t, On, "ch-zurich", 20*time.Second); moved.Since != s.Since {
		t.Error("it was protected all the time, and says something else")
	}
	w.expect(t, "zurich", "release", "take utun0 en1 1", "take utun1 en1 2")
	// Nobody is there: it stays where it is.
	w.on(t, "fr-paris")
	if s := w.until(t, On, "ch-zurich", 20*time.Second); s.Reason != NobodyThere {
		t.Errorf("%+v", s)
	}
	w.expect(t, "zurich", "release", "take utun0 en1 1", "take utun1 en1 2")
	// Another network.
	w.pretend.mu.Lock()
	w.index = 7
	w.pretend.mu.Unlock()
	w.moved <- struct{}{}
	for begun := time.Now(); len(w.done()) < 4 && time.Since(begun) < 5*time.Second; time.Sleep(20 * time.Millisecond) {
	}
	w.expect(t, "zurich", "release", "take utun0 en1 1", "take utun1 en1 2", "take utun1 en7 2")
	if _, err := w.client.Off(t.Context()); err != nil {
		t.Fatal(err)
	}
	s = w.until(t, Off, "ch-zurich", 5*time.Second)
	w.expect(t, "the open internet", "release", "take utun0 en1 1", "take utun1 en1 2", "take utun1 en7 2", "release")
	if s.Since != "" || s.Reason != "" || s.Used != 5 || s.Free != 2<<30 || s.PaidUntil != "2999-02-01T00:00:00Z" {
		t.Errorf("%+v", s)
	}
	if len(w.askers) != 1 {
		t.Error("it is not one computer for our server:", len(w.askers))
	}
}

// A first try that fails has changed nothing.
func TestAFailureChangesNothing(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.on(t, "fr-paris")
	if s := w.until(t, Failed, "fr-paris", 5*time.Second); s.Reason != NobodyThere {
		t.Errorf("%+v", s)
	}
	for status, want := range map[int]Problem{429: ShareUsed, 500: ServiceDown} {
		w.ours.mu.Lock()
		w.status = status
		w.ours.mu.Unlock()
		w.on(t, "de-frankfurt")
		if s := w.until(t, Failed, "de-frankfurt", 5*time.Second); s.Reason != want {
			t.Errorf("%d: %+v", status, s)
		}
	}
	w.pretend.mu.Lock()
	w.noCard = true
	w.pretend.mu.Unlock()
	w.on(t, "de-frankfurt")
	if s := w.until(t, Failed, "de-frankfurt", 5*time.Second); s.Reason != Offline {
		t.Errorf("%+v", s)
	}
	w.expect(t, "the open internet", "release")
	// The system does not take it: everything is put back.
	w.pretend.mu.Lock()
	w.noCard, w.refuses = false, true
	w.pretend.mu.Unlock()
	w.ours.mu.Lock()
	w.status = 0
	w.ours.mu.Unlock()
	w.on(t, "de-frankfurt")
	if s := w.until(t, Failed, "de-frankfurt", 20*time.Second); s.Reason != NoWayBeside {
		t.Errorf("%+v", s)
	}
	w.expect(t, "the open internet", "release")
}

// A computer that goes silent is left for another one of the same place, and until then nothing passes beside the tunnel.
func TestAComputerGoesSilent(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.on(t, "de-frankfurt")
	w.until(t, On, "de-frankfurt", 20*time.Second)
	next := newHome(t, "the next one", false)
	w.ours.mu.Lock()
	old := w.homes["de-frankfurt"]
	w.homes["de-frankfurt"] = next
	w.ours.mu.Unlock()
	old.wg.Close()
	for begun := time.Now(); ; {
		got := w.reads(t.Context())
		if got == "the next one" {
			break
		}
		if got != "nothing" || time.Since(begun) > time.Minute {
			t.Fatalf("a program reads %q after %s", got, time.Since(begun))
		}
	}
	w.until(t, On, "de-frankfurt", time.Second)
}

// The tunnel's card goes away by itself: it does not say "on" while programs are on the open internet.
func TestTheTunnelIsGone(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.on(t, "de-frankfurt")
	w.until(t, On, "de-frankfurt", 20*time.Second)
	w.ours.mu.Lock() // our server is slow to answer
	w.pretend.mu.Lock()
	mine := w.tunnels[w.now.tunnel]
	w.pretend.mu.Unlock()
	_ = mine.Close()
	w.until(t, Connecting, "de-frankfurt", time.Second)
	if got := w.reads(t.Context()); got != "nothing" {
		t.Errorf("a program reads %q", got)
	}
	w.ours.mu.Unlock()
	w.until(t, On, "de-frankfurt", 20*time.Second)
}

func TestTheServiceStartsAgain(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.on(t, "de-frankfurt")
	w.until(t, On, "de-frankfurt", 20*time.Second)
	again := func(change func(*memory)) {
		t.Helper()
		w.end()
		if got := w.reads(t.Context()); got != "the open internet" {
			t.Errorf("it has ended, and a program reads %q", got)
		}
		m, err := remember(memoryOf(w.folder))
		if err != nil {
			t.Fatal(err)
		}
		change(m)
		if err := m.save(); err != nil {
			t.Fatal(err)
		}
		w.start(t)
	}
	// After an update, and after it has died: it goes on by itself.
	again(func(m *memory) {
		if !m.On || !m.Resumed.IsZero() {
			t.Errorf("%+v", m.On)
		}
	})
	w.until(t, On, "de-frankfurt", 20*time.Second)
	// It has died a second time shortly after.
	again(func(m *memory) { m.Resumed = time.Now().Add(-time.Minute) })
	if s := w.until(t, Failed, "de-frankfurt", time.Second); s.Reason != Interrupted {
		t.Errorf("%+v", s)
	}
	w.on(t, "")
	w.until(t, On, "de-frankfurt", 20*time.Second)
	// The computer has been restarted.
	again(func(*memory) { w.run = "two" })
	if s := w.until(t, Off, "de-frankfurt", time.Second); s.Reason != "" {
		t.Errorf("%+v", s)
	}
}

func TestAnotherPersonSitsDown(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	sits := func(who string) {
		w.pretend.mu.Lock()
		w.sitting = who
		w.pretend.mu.Unlock()
		w.moved <- struct{}{}
	}
	sits("501")
	w.on(t, "de-frankfurt")
	w.until(t, On, "de-frankfurt", 10*time.Second)
	// The same person signs out and in again.
	sits("")
	sits("501")
	time.Sleep(200 * time.Millisecond)
	w.until(t, On, "de-frankfurt", time.Second)
	// Another one has not asked for it.
	sits("")
	sits("502")
	if s := w.until(t, Failed, "de-frankfurt", 10*time.Second); s.Reason != OtherPerson || s.Since != "" {
		t.Errorf("%+v", s)
	}
	w.soon(t, "the open internet")
	// They can have it as well, and then it is theirs.
	w.on(t, "")
	w.until(t, On, "de-frankfurt", 10*time.Second)
	sits("501")
	w.until(t, Failed, "de-frankfurt", 10*time.Second)
}

// Whoever looks never reads that it is on when everything is open again.
func TestItSaysSoBeforeItOpens(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	said := make(chan Status, 10)
	opens := func(want State, why Problem) {
		t.Helper()
		select {
		case s := <-said:
			if s.State != want || s.Reason != why || s.Since != "" {
				t.Errorf("everything is open, and it says %+v", s)
			}
		case <-time.After(20 * time.Second):
			t.Fatal("it does not open")
		}
	}
	w.pretend.mu.Lock()
	w.sitting = "501"
	w.let = func() {
		w.engine.mu.Lock()
		defer w.engine.mu.Unlock()
		said <- w.engine.status
	}
	w.pretend.mu.Unlock()
	w.on(t, "de-frankfurt")
	w.until(t, On, "de-frankfurt", 20*time.Second)
	w.pretend.mu.Lock()
	w.sitting = "502"
	w.pretend.mu.Unlock()
	w.moved <- struct{}{}
	opens(Failed, OtherPerson)
	// They switch it on and off.
	w.on(t, "de-frankfurt")
	w.until(t, On, "de-frankfurt", 20*time.Second)
	if _, err := w.client.Off(t.Context()); err != nil {
		t.Fatal(err)
	}
	opens(Off, "")
	// The card of the tunnel goes, and no other computer is there. Nobody has switched it off: it goes on trying.
	w.on(t, "de-frankfurt")
	w.until(t, On, "de-frankfurt", 20*time.Second)
	w.ours.mu.Lock()
	there := w.homes["de-frankfurt"]
	delete(w.homes, "de-frankfurt")
	w.ours.mu.Unlock()
	w.pretend.mu.Lock()
	mine := w.tunnels[w.now.tunnel]
	w.pretend.mu.Unlock()
	_ = mine.Close()
	opens(Connecting, NobodyThere)
	w.ours.mu.Lock()
	w.homes["de-frankfurt"] = there
	w.ours.mu.Unlock()
	w.until(t, On, "de-frankfurt", 20*time.Second)
	w.end()
	opens(Connecting, "")
}

// Somebody switches it off, and the system does not give the network back: it does not say that all is well.
func TestTheNetworkIsNotPutBack(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	clings := func(is bool) {
		w.pretend.mu.Lock()
		defer w.pretend.mu.Unlock()
		w.clings = is
	}
	w.on(t, "de-frankfurt")
	w.until(t, On, "de-frankfurt", 20*time.Second)
	clings(true)
	if _, err := w.client.Off(t.Context()); err != nil {
		t.Fatal(err)
	}
	if s := w.until(t, Failed, "de-frankfurt", 5*time.Second); s.Reason != Broken {
		t.Errorf("%+v", s)
	}
	clings(false)
	if s := w.until(t, Off, "de-frankfurt", 10*time.Second); s.Reason != "" {
		t.Errorf("%+v", s)
	}
	w.soon(t, "the open internet")
}

// guarded is a system that gives the file of the socket to whoever sits at the screen.
type guarded struct {
	*pretend
	opened atomic.Int32
}

func (g *guarded) opens(string) error {
	g.opened.Add(1)
	return nil
}

// An account that may not ask cannot even knock. So it does not keep the service busy, and it still hears why.
func TestTheSocketBelongsToWhoeverSits(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("here everybody may knock, and the service looks who it is")
	}
	t.Parallel()
	w := newWorld(t)
	w.end()
	door := &guarded{pretend: w.pretend}
	w.engine.sys = door
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() { _ = w.engine.Serve(ctx, w.client.Socket) }()
	for end := time.Now().Add(5 * time.Second); door.opened.Load() < 2; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("it does not look whether somebody else has sat down")
		}
	}
	is, err := os.Stat(w.client.Socket)
	if err != nil || is.Mode().Perm() != 0o600 {
		t.Error("others may knock: ", is, err)
	}
	if err := os.Chmod(w.client.Socket, 0); err != nil { // as if it were somebody else's
		t.Fatal(err)
	}
	if _, err := w.client.Status(ctx); !errors.Is(err, NotAllowed) {
		t.Error("whoever is kept out hears: ", err)
	}
}

// knock is a connection of somebody else.
func (w *world) knock(t *testing.T, account, n int) net.Conn {
	t.Helper()
	c, err := net.DialUnix("unix", &net.UnixAddr{Name: filepath.Join(w.folder, fmt.Sprintf("account%d %d", account, n)), Net: "unix"},
		&net.UnixAddr{Name: w.client.Socket, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	return c
}

// However many knock, and however long the system needs to say who they are: who may ask gets an answer.
func TestManyKnock(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("here every knock has the same account; test/on-windows.ps1 has another one knock")
	}
	t.Parallel()
	w := newWorld(t)
	thinks := make(chan struct{})
	knows := sync.OnceFunc(func() { close(thinks) })
	defer knows()
	w.pretend.mu.Lock()
	w.pretend.thinks = thinks
	w.pretend.mu.Unlock()
	waits := w.knock(t, 1, 0)
	for account := range 40 {
		for n := 1; n <= mostUnknown; n++ {
			w.knock(t, account, n)
		}
	}
	if said, err := io.ReadAll(w.knock(t, 1, mostUnknown+1)); err != nil || len(said) > 0 {
		t.Errorf("one account has more places than its own: %q, %v", said, err)
	}
	// Those of the same account that stay and say nothing more keep nobody out either. One after the other: an account
	// that comes more than mostUnknown times at once has used up its places for that moment.
	for range mostAtOnce + 4 {
		silent, err := net.Dial("unix", w.client.Socket)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = silent.Close() }()
		_ = silent.SetDeadline(time.Now().Add(5 * time.Second))
		_, _ = io.WriteString(silent, `{"do":"status"}`+"\n")
		if _, err := bufio.NewReader(silent).ReadString('\n'); err != nil {
			t.Fatal("who may ask gets no answer:", err)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if _, err := w.client.Off(ctx); err != nil {
		t.Error("nobody can switch it off:", err)
	}
	knows()
	if said, err := io.ReadAll(waits); err != nil || !strings.Contains(string(said), string(NotAllowed)) {
		t.Errorf("somebody else hears %q, %v", said, err)
	}
}

// Who waits for an answer does not lose it to one who comes later.
func TestWhoGivesWay(t *testing.T) {
	t.Parallel()
	g := guests{unknown: map[string]int{}, known: map[string][]guest{}}
	comes := func(waits bool) (net.Conn, bool) {
		c, other := net.Pipe()
		t.Cleanup(func() { _, _ = c.Close(), other.Close() })
		return c, g.heard("501", c, waits)
	}
	var second net.Conn
	for n := range mostAtOnce {
		c, hasPlace := comes(true)
		if !hasPlace {
			t.Fatal("no place for number", n)
		}
		if n == 1 {
			second = c
		}
	}
	if _, hasPlace := comes(false); hasPlace {
		t.Error("one that waits has lost its place")
	}
	if c, _ := net.Pipe(); !g.heard("0", c, false) {
		t.Error("another account has no place")
	}
	g.heard("501", second, false)
	if _, hasPlace := comes(false); !hasPlace {
		t.Error("one that has its answer keeps its place for ever")
	}
	if _, err := second.Read(make([]byte, 1)); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Error("it has not ended: ", err)
	}
}

// A service that is there and says nothing is another thing than none.
func TestNobodyAnswers(t *testing.T) {
	t.Parallel()
	c := Client{socketIn(t.TempDir())}
	if _, err := c.Status(t.Context()); !errors.Is(err, ErrNoService) {
		t.Error("none is there:", err)
	}
	l, err := listen(t.Context(), nil, c.Socket)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	go func() {
		for {
			s, err := l.Accept()
			if err != nil {
				return
			}
			_ = s.Close()
		}
	}()
	if _, err := c.Status(t.Context()); !errors.Is(err, ErrNoAnswer) {
		t.Error("it says nothing:", err)
	}
}

func TestTheSocket(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	says := func(lines string) (answers []string) {
		c, err := dial(t.Context(), w.client.Socket)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = c.Close() }()
		_ = c.SetDeadline(time.Now().Add(5 * time.Second))
		_, _ = io.WriteString(c, lines)
		if half, ok := c.(interface{ CloseWrite() error }); ok {
			_ = half.CloseWrite()
		} else { // a pipe of Windows has no half
			_ = c.SetDeadline(time.Now().Add(300 * time.Millisecond))
		}
		for l := bufio.NewScanner(c); l.Scan(); {
			answers = append(answers, l.Text())
		}
		return answers
	}
	const no = `{"error":"not_understood"}`
	for _, line := range []string{"status", `{}`, `{"do":"reboot"}`, `{"do":"on","place":"../etc"}`, `{"do":"on","place":"de-frankfurt; ls"}`, `{"do":"on","server":"https://example.com"}`,
		`{"do":"off","place":"de-frankfurt"}`, `{"do":"status"} {"do":"off"}`, `[]`, `{"do":1}`, "", "\x00"} {
		if got := says(line + "\n"); !slices.Equal(got, []string{no}) {
			t.Errorf("%q: %q", line, got)
		}
	}
	// A line without an end is not read for ever.
	if got := says(strings.Repeat("x", 100_000)); len(got) > 1 || len(got) == 1 && got[0] != no {
		t.Errorf("%q", got)
	}
	got := says(`{"do":"places"}` + "\n" + `{"do":"status"}` + "\n")
	if len(got) != 2 || got[0] != `{"places":[{"id":"ch-zurich","computers":1},{"id":"de-frankfurt","computers":1}]}` {
		t.Errorf("%q", got)
	}
	// Every field that the contract names is there, also an empty one.
	t.Run("the contract", func(t *testing.T) {
		text, err := os.ReadFile("../../docs/contracts/vpn-computer-v1.md")
		if err != nil {
			t.Fatal(err)
		}
		_, example, _ := strings.Cut(string(text), "```json\n")
		example, _, _ = strings.Cut(example, "\n")
		var want, is map[string]any
		if json.Unmarshal([]byte(example), &want) != nil || json.Unmarshal([]byte(got[1]), &is) != nil || len(want) != len(is) {
			t.Errorf("%v, not %v", is, want)
		}
		for name := range want {
			if _, ok := is[name]; !ok {
				t.Error("missing:", name)
			}
		}
		for code, said := range words {
			if row := fmt.Sprintf("| `%s` | %s", string(code), strings.Replace(said, "This Mac", "This computer", 1)); code != NotAllowed && code != NotUnderstood && !strings.Contains(string(text), row) {
				t.Error("the contract does not have", row)
			}
		}
	})
	// Those who say nothing keep nobody out.
	for range mostAtOnce + 4 {
		silent, err := dial(t.Context(), w.client.Socket)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = silent.Close() }()
	}
	_, err := w.client.Off(t.Context())
	for range 50 { // as long as the service still looks who the last eight of them are, it takes no more
		if !errors.Is(err, ErrNoAnswer) {
			break
		}
		time.Sleep(20 * time.Millisecond)
		_, err = w.client.Off(t.Context())
	}
	if err != nil {
		t.Error("so many say nothing that nobody can switch it off:", err)
	}
	// A program holds more connections than there is room for, and says nothing more. The VPN can be switched all the same, and
	// whoever spoke last is still there.
	var all []net.Conn
	for range 2 * mostAtOnce {
		c, err := dial(t.Context(), w.client.Socket)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = c.Close() }()
		_ = c.SetDeadline(time.Now().Add(5 * time.Second))
		_, _ = io.WriteString(c, `{"do":"status"}`+"\n")
		if _, err := bufio.NewReader(c).ReadString('\n'); err != nil {
			t.Fatal("no answer: ", err)
		}
		all = append(all, c)
	}
	if _, err := w.client.Off(t.Context()); err != nil {
		t.Error("silent connections keep it from going off: ", err)
	}
	if _, err := io.ReadAll(all[0]); err != nil {
		t.Error("the first one has not given way: ", err)
	}
	last := all[len(all)-1]
	_, _ = io.WriteString(last, `{"do":"status"}`+"\n")
	if got, err := bufio.NewReader(last).ReadString('\n'); err != nil {
		t.Errorf("the last one is not there any more: %q %v", got, err)
	}
	// Somebody else sits down at the screen: the program of the one before may not go on.
	before, err := dial(t.Context(), w.client.Socket)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = before.Close() }()
	_ = before.SetDeadline(time.Now().Add(5 * time.Second))
	answers := bufio.NewReader(before)
	for _, allowed := range []bool{true, false} {
		w.pretend.mu.Lock()
		w.stranger = !allowed
		w.pretend.mu.Unlock()
		_, _ = io.WriteString(before, `{"do":"status"}`+"\n")
		if got, _ := answers.ReadString('\n'); strings.Contains(got, "not_allowed") == allowed {
			t.Errorf("allowed %t: %q", allowed, got)
		}
	}
	w.end()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() {
		for ctx.Err() == nil { // on Windows the name is free when the last connection of the one before has closed
			if err := w.engine.Serve(ctx, w.client.Socket); err != nil {
				w.engine.log.Print("not yet: ", err)
				time.Sleep(10 * time.Millisecond)
			}
		}
	}()
	_, err = w.client.Status(ctx)
	for end := time.Now().Add(5 * time.Second); errors.Is(err, ErrNoService) && time.Now().Before(end); _, err = w.client.Status(ctx) {
		time.Sleep(10 * time.Millisecond)
	}
	if !errors.Is(err, NotAllowed) {
		t.Error("somebody else may ask:", err)
	}
	if _, err := w.client.On(ctx, "de-frankfurt"); !errors.Is(err, NotAllowed) {
		t.Error("somebody else may switch it on:", err)
	}
}
