package direct_test

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pion/logging"
	"github.com/pion/stun/v4"
	"github.com/pion/transport/v5"
	"github.com/pion/transport/v5/vnet"

	"github.com/iogrid/iogrid/coordinator/direct"
	"github.com/iogrid/iogrid/coordinator/direct/meet"
)

// The home in these tests is the real one, daemon/crates/direct, in its example made_up_home. Its path comes
// from this variable; without it only the tests that need no home run.
const homeProgram = "IOGRID_MADE_UP_HOME"

// router is what stands between a computer and the internet, by the words of RFC 4787: to whom a port on its
// outside belongs, and who may come in through it.
type router string

const (
	open       router = "no router"
	fullCone   router = "lets anybody in"
	address    router = "by address"
	port       router = "by address and port"
	symmetric  router = "a port for each other end"
	noUDP      router = "no UDP at all"
	symmetricP router = "a port for each other end, and opens one when asked"
)

func (r router) nat() vnet.NATType {
	t := vnet.NATType{MappingLifeTime: 30 * time.Second}
	switch r {
	case fullCone:
	case address:
		t.FilteringBehavior = vnet.EndpointAddrDependent
	case port, noUDP:
		t.FilteringBehavior = vnet.EndpointAddrPortDependent
	case symmetric, symmetricP:
		t.MappingBehavior, t.FilteringBehavior = vnet.EndpointAddrPortDependent, vnet.EndpointAddrPortDependent
	}
	return t
}

// setting is what a world is like. Times are one way.
type setting struct {
	tool, home router
	together   bool // both in one home
	toUs       time.Duration
	between    time.Duration
	loss       float64
	counted    meet.Counter
	real       bool   // the network of this computer, not one that is made up
	rate       string // the congestion control of the home: cubic, bbr, or its own
	homes      int
	hidden     bool   // the home tells nobody its address
	mobile     router // of a second network, to which the customer's computer can move
	uplink     int    // Mbit/s that the home can send, 0 is no limit; its router keeps up to 200 ms waiting
}

// world has a customer's end, homes, our service, and the internet between them.
type world struct {
	t         testing.TB
	s         setting
	net       *moving
	mobile    *vnet.Net
	service   *httptest.Server
	meet      *meet.Service
	runs      []meet.Run
	lines     map[string]string // by provider, the address of its line
	programs  map[string]string // and of its program
	homes     []*exec.Cmd
	routers   *vnet.Router
	broken    atomic.Bool   // the internet between the two ends
	loses     atomic.Uint32 // of 1,000 packets between them, so many more than the setting has
	detour    atomic.Int64  // how much longer each packet of a home takes
	gone      atomic.Bool   // our service
	refused   atomic.Bool   // the customer may not come here any more
	off       sync.Map      // runs that are not ready now
	conns     cutter        // of the customer's end
	homeConns cutter        // of the homes
	line      atomic.Pointer[http.Transport]
	opens     atomic.Int64
	ways      chan string
	doors     atomic.Int64 // requests that came to the door
	udp       atomic.Int64 // packets on the internet that is made up
	ended     chan error   // why the last customer's end has ended
}

var quiet = &logging.DefaultLoggerFactory{Writer: io.Discard, DefaultLogLevel: logging.LogLevelDisabled}

func must[T any](t testing.TB) func(T, error) T {
	return func(v T, err error) T {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
}

func newWorld(t testing.TB, s setting) *world {
	program := os.Getenv(homeProgram)
	if program == "" {
		t.Skip("NOT RUN: " + homeProgram + " does not name the program made_up_home")
	}
	w := &world{t: t, s: s, lines: map[string]string{}, programs: map[string]string{}, ways: make(chan string, 100)}
	if s.homes == 0 {
		w.s.homes = 1
	}
	var toolNet *vnet.Net
	if !s.real {
		w.routers = must[*vnet.Router](t)(vnet.NewRouter(&vnet.RouterConfig{
			CIDR: "198.51.100.0/24", MinDelay: s.between, QueueSize: 1 << 16, LoggerFactory: quiet,
		}))
		w.routers.AddChunkFilter(func(c vnet.Chunk) bool {
			w.udp.Add(1)
			from, _, _ := net.SplitHostPort(c.SourceAddr().String())
			to, _, _ := net.SplitHostPort(c.DestinationAddr().String())
			if from == stunIP || to == stunIP {
				return true
			}
			loss := s.loss + float64(w.loses.Load())/1000
			return !w.broken.Load() && (loss == 0 || rand.Float64() >= loss) //nolint:gosec // no secret
		})
		toolNet = w.behind(s.tool, "192.168.1", 1)
		w.stun()
		w.net = &moving{Net: toolNet}
		if s.mobile != "" {
			w.mobile = w.behind(s.mobile, "172.16.5", 9)
		}
	}
	for n := range w.s.homes {
		w.home(program, n, toolNet)
	}
	if w.routers != nil {
		if err := w.routers.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = w.routers.Stop() })
	}
	w.serve()
	return w
}

// The addresses of the STUN server, and of the customer's router as our service sees it.
const stunIP, customerIP = "198.51.100.200", "198.51.100.1"

// behind puts a computer behind a router of its own, or on the open internet.
func (w *world) behind(r router, inside string, n int) *vnet.Net {
	outside := fmt.Sprintf("198.51.100.%d", n)
	if r == open {
		one := must[*vnet.Net](w.t)(vnet.NewNet(&vnet.NetConfig{StaticIPs: []string{outside}}))
		if err := w.routers.AddNet(one); err != nil {
			w.t.Fatal(err)
		}
		return one
	}
	nat := r.nat()
	lan := must[*vnet.Router](w.t)(vnet.NewRouter(&vnet.RouterConfig{
		CIDR: inside + ".0/24", StaticIPs: []string{outside}, NATType: &nat, QueueSize: 1 << 16, LoggerFactory: quiet,
	}))
	if err := w.routers.AddRouter(lan); err != nil {
		w.t.Fatal(err)
	}
	if r == noUDP {
		lan.AddChunkFilter(func(vnet.Chunk) bool { return false })
	}
	one := must[*vnet.Net](w.t)(vnet.NewNet(&vnet.NetConfig{StaticIPs: []string{inside + ".10"}}))
	if err := lan.AddNet(one); err != nil {
		w.t.Fatal(err)
	}
	lans.Store(one, lan)
	return one
}

// lans remembers in which home a computer is.
var lans sync.Map

// stun answers who asks how the internet sees him.
func (w *world) stun() {
	host := must[*vnet.Net](w.t)(vnet.NewNet(&vnet.NetConfig{StaticIPs: []string{stunIP}}))
	if err := w.routers.AddNet(host); err != nil {
		w.t.Fatal(err)
	}
	conn := must[net.PacketConn](w.t)(host.ListenPacket("udp4", stunIP+":3478"))
	go func() {
		buf := make([]byte, 1500)
		for {
			n, from, err := conn.ReadFrom(buf)
			if err != nil {
				return
			}
			question := &stun.Message{Raw: append([]byte(nil), buf[:n]...)}
			if question.Decode() != nil {
				continue
			}
			udp := from.(*net.UDPAddr)
			answer, err := stun.Build(question, stun.BindingSuccess, &stun.XORMappedAddress{IP: udp.IP, Port: udp.Port})
			if err == nil {
				_, _ = conn.WriteTo(answer.Raw, from)
			}
		}
	}()
}

// home starts the program of a home and puts it into this internet.
func (w *world) home(program string, n int, tool *vnet.Net) {
	env := append(os.Environ(), "KUBECONFIG=", "RATE="+w.s.rate)
	if w.s.hidden {
		env = append(env, "HIDDEN=yes")
	}
	if !w.s.real {
		inside, outside := fmt.Sprintf("10.0.%d", n), 100+n
		var computer *vnet.Net
		at := inside + ".10:5000"
		if w.s.together {
			lan, _ := lans.Load(tool)
			computer = must[*vnet.Net](w.t)(vnet.NewNet(&vnet.NetConfig{StaticIPs: []string{"192.168.1.20"}}))
			if err := lan.(*vnet.Router).AddNet(computer); err != nil {
				w.t.Fatal(err)
			}
			at = "192.168.1.20:5000"
		} else if computer = w.behind(w.s.home, inside, outside); w.s.home == open {
			at = fmt.Sprintf("198.51.100.%d:5000", outside)
		}
		opened := ""
		if w.s.home == symmetricP {
			opened = fmt.Sprintf("198.51.100.%d:6000", 150+n)
			env = append(env, "OPENED="+opened)
		}
		env = append(env, "INTERNET="+w.bridge(computer, at, opened), "ADDRESS="+at)
	}
	cmd := exec.Command(program) //nolint:gosec // the path comes from whoever runs the tests
	cmd.Env, cmd.Stderr = env, os.Stderr
	stdin := must[io.WriteCloser](w.t)(cmd.StdinPipe())
	stdout := must[io.ReadCloser](w.t)(cmd.StdoutPipe())
	if err := cmd.Start(); err != nil {
		w.t.Fatal(err)
	}
	w.t.Cleanup(func() { _ = stdin.Close(); _ = cmd.Process.Kill(); _ = cmd.Wait() })
	line, err := bufio.NewReader(stdout).ReadString('\n')
	at := strings.Fields(line)
	if err != nil || len(at) != 2 {
		w.t.Fatalf("the home does not start: %q %v", line, err)
	}
	provider := fmt.Sprintf("provider-%d", n)
	w.lines[provider], w.programs[provider] = at[0], at[1]
	w.homes = append(w.homes, cmd)
	from := customerIP
	if !w.s.real && !w.s.together {
		from = fmt.Sprintf("198.51.100.%d", 100+n)
	}
	w.runs = append(w.runs, meet.Run{ID: fmt.Sprintf("%032x", n+1), ProviderID: provider, From: netip.MustParseAddr(from)})
}

// bridge connects the program of a home to its place in the made-up network: each packet over one real socket,
// with the address of the other end in front.
func (w *world) bridge(computer *vnet.Net, at, opened string) string {
	real := must[net.PacketConn](w.t)(net.ListenPacket("udp4", "127.0.0.1:0"))
	made := must[net.PacketConn](w.t)(computer.ListenPacket("udp4", at))
	var program atomic.Pointer[net.UDPAddr]
	bring := func(from net.PacketConn, came func(netip.AddrPort)) {
		buf := make([]byte, 2048)
		for {
			n, addr, err := from.ReadFrom(buf[6:])
			if err != nil {
				return
			}
			ap := addr.(*net.UDPAddr).AddrPort()
			came(ap)
			ip := ap.Addr().Unmap().As4()
			copy(buf, ip[:])
			binary.BigEndian.PutUint16(buf[4:], ap.Port())
			if to := program.Load(); to != nil {
				_, _ = real.WriteTo(buf[:6+n], to)
			}
		}
	}
	go bring(made, func(netip.AddrPort) {})
	// Who comes through the port that the router has opened gets his answers from there.
	var through sync.Map
	var gate net.PacketConn
	if opened != "" {
		ip, _, _ := net.SplitHostPort(opened)
		host := must[*vnet.Net](w.t)(vnet.NewNet(&vnet.NetConfig{StaticIPs: []string{ip}}))
		if err := w.routers.AddNet(host); err != nil {
			w.t.Fatal(err)
		}
		gate = must[net.PacketConn](w.t)(host.ListenPacket("udp4", opened))
		go bring(gate, func(from netip.AddrPort) { through.Store(netip.AddrPortFrom(from.Addr().Unmap(), from.Port()), true) })
	}
	send := func(out net.PacketConn, b []byte, to net.Addr) {
		if later := time.Duration(w.detour.Load()); later > 0 {
			time.AfterFunc(later, func() { _, _ = out.WriteTo(b, to) })
			return
		}
		_, _ = out.WriteTo(b, to)
	}
	if w.s.uplink > 0 {
		send = w.narrow(send)
	}
	go func() {
		buf := make([]byte, 2048)
		for {
			n, from, err := real.ReadFrom(buf)
			if err != nil {
				return
			}
			program.Store(from.(*net.UDPAddr))
			if n < 6 {
				continue
			}
			to := netip.AddrPortFrom(netip.AddrFrom4([4]byte(buf[:4])), binary.BigEndian.Uint16(buf[4:]))
			out := made
			if _, ok := through.Load(to); ok {
				out = gate
			}
			send(out, append([]byte(nil), buf[6:n]...), net.UDPAddrFromAddrPort(to))
		}
	}()
	w.t.Cleanup(func() { _ = real.Close(); _ = made.Close() })
	return real.LocalAddr().String()
}

// narrow sends no faster than the line of the home can. What waits for longer than 200 ms is dropped.
func (w *world) narrow(send func(net.PacketConn, []byte, net.Addr)) func(net.PacketConn, []byte, net.Addr) {
	type waiting struct {
		at    time.Time
		out   net.PacketConn
		bytes []byte
		to    net.Addr
	}
	line := make(chan waiting, 1<<14)
	go func() {
		for p := range line {
			time.Sleep(time.Until(p.at))
			send(p.out, p.bytes, p.to)
		}
	}()
	var free time.Time
	return func(out net.PacketConn, b []byte, to net.Addr) {
		now := time.Now()
		if free.Before(now) {
			free = now
		}
		if free.Sub(now) > 200*time.Millisecond {
			return
		}
		free = free.Add(time.Duration((len(b)+28)*8*1000/w.s.uplink) * time.Nanosecond)
		line <- waiting{free, out, b, to}
	}
}

// serve is our service: it introduces, and has the door.
func (w *world) serve() {
	w.newLines()
	service := &meet.Service{
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Open: func(ctx context.Context, run meet.Run, up io.Reader) (io.ReadCloser, error) {
			w.opens.Add(1)
			r, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+w.lines[run.ProviderID]+"/v1/runs/"+run.ID+"/direct", up)
			if err != nil {
				return nil, err
			}
			answer, err := w.line.Load().RoundTrip(r)
			if err != nil {
				return nil, err
			}
			if answer.StatusCode == http.StatusNotFound {
				_ = answer.Body.Close()
				return nil, meet.ErrNotThere
			}
			if answer.StatusCode != http.StatusOK {
				_ = answer.Body.Close()
				return nil, errors.New(answer.Status)
			}
			return answer.Body, nil
		},
		From: func(*http.Request) netip.Addr { return netip.MustParseAddr(customerIP) },
		Used: func(way, kind string) { w.ways <- strings.TrimSpace(way + " " + kind) },
	}
	if !w.s.real {
		service.Stun = []string{stunIP + ":3478"}
	}
	w.meet = service
	ready := func(context.Context) ([]meet.Run, error) {
		if w.refused.Load() {
			return nil, meet.ErrRefused
		}
		var on []meet.Run
		for _, run := range w.runs {
			if _, off := w.off.Load(run.ID); !off {
				on = append(on, run)
			}
		}
		return on, nil
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/direct", func(rw http.ResponseWriter, r *http.Request) {
		service.Serve(rw, r, func(_ context.Context, model string) (meet.To, error) {
			if model == "unknown" {
				return meet.To{}, meet.ErrRefused
			}
			return meet.To{Runs: ready, Counter: w.s.counted, Who: "workspace"}, nil
		})
	})
	mux.Handle("/http/", &httputil.ReverseProxy{FlushInterval: -1, Transport: w, Rewrite: func(p *httputil.ProxyRequest) {
		w.doors.Add(1)
		run := w.runs[0]
		p.SetURL(&url.URL{Scheme: "http", Host: w.lines[run.ProviderID], Path: "/v1/runs/" + run.ID})
	}})
	w.service = httptest.NewServer(mux)
	w.t.Cleanup(w.service.Close)
	w.t.Cleanup(w.service.CloseClientConnections)
}

// newLines are the connections that the homes open to our service.
func (w *world) newLines() {
	line := &http.Transport{DialContext: w.slow(&w.homeConns, w.s.toUs), Protocols: new(http.Protocols)}
	line.Protocols.SetUnencryptedHTTP2(true)
	w.line.Store(line)
}

// RoundTrip is a request on a line.
func (w *world) RoundTrip(r *http.Request) (*http.Response, error) { return w.line.Load().RoundTrip(r) }

// client is how the customer's end reaches our service.
func (w *world) client() *http.Client {
	dial := w.slow(&w.conns, w.s.toUs)
	return &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
		if w.gone.Load() {
			return nil, errors.New("our service is gone")
		}
		return dial(ctx, network, address)
	}}}
}

// connect starts a customer's end.
func (w *world) connect(change func(*direct.Config)) *direct.End {
	c := direct.Config{URL: w.service.URL + "/direct", Version: "test", HTTP: w.client()}
	if w.net != nil {
		c.Net = w.net
		c.Listen = func() (net.PacketConn, error) { return w.net.listen() }
	}
	if change != nil {
		change(&c)
	}
	end := must[*direct.End](w.t)(direct.New(c))
	ctx, stop := context.WithCancel(context.Background())
	w.ended = make(chan error, 1)
	go func(ended chan<- error) { ended <- end.Run(ctx); close(ended) }(w.ended)
	w.t.Cleanup(func(ended <-chan error) func() {
		return func() {
			stop()
			for range ended { //nolint:revive // until it is closed
			}
		}
	}(w.ended))
	return end
}

func (w *world) door() *url.URL {
	return must[*url.URL](w.t)(url.Parse(w.service.URL + "/http"))
}

// waitFor waits until the nearest home is reached this way, and says how long it took.
func (w *world) waitFor(end *direct.End, way string, within time.Duration) (time.Duration, *direct.Now) {
	w.t.Helper()
	began := time.Now()
	for time.Since(began) < within {
		if homes := end.Nearest(); len(homes) > 0 {
			if now := homes[0].Now(); now != nil && now.Way == way {
				return time.Since(began), now
			}
		}
		time.Sleep(2 * time.Millisecond)
	}
	return within, nil
}

// slow dials with a time that bytes take, each way.
func (w *world) slow(all *cutter, one time.Duration) func(context.Context, string, string) (net.Conn, error) {
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		conn, err := new(net.Dialer).DialContext(ctx, network, address)
		if err != nil {
			return nil, err
		}
		time.Sleep(2 * one) // as the handshake of TCP does
		return all.add(newSlow(conn, one)), nil
	}
}

// slowConn is a TCP connection over a distance: each byte takes this long, and any number is on its way.
type slowConn struct {
	net.Conn
	one     time.Duration
	in, out chan piece
	rest    []byte
	silent  atomic.Bool
	over    chan struct{}
	once    sync.Once
}

type piece struct {
	at    time.Time
	bytes []byte
	err   error
}

func newSlow(conn net.Conn, one time.Duration) *slowConn {
	s := &slowConn{Conn: conn, one: one, in: make(chan piece, 1<<10), out: make(chan piece, 1<<10), over: make(chan struct{})}
	go func() {
		for {
			b := make([]byte, 64<<10)
			n, err := conn.Read(b)
			select {
			case s.in <- piece{time.Now().Add(one), b[:n], err}:
			case <-s.over:
				return
			}
			if err != nil {
				return
			}
		}
	}()
	go func() {
		defer func() { _ = conn.Close() }()
		for {
			select {
			case p := <-s.out:
				time.Sleep(time.Until(p.at))
				if _, err := conn.Write(p.bytes); err != nil {
					return
				}
			case <-s.over:
				time.Sleep(one)
				return
			}
		}
	}()
	return s
}

func (s *slowConn) Read(b []byte) (int, error) {
	for len(s.rest) == 0 {
		select {
		case p := <-s.in:
			time.Sleep(time.Until(p.at))
			if s.silent.Load() {
				<-s.over
				return 0, net.ErrClosed
			}
			if s.rest = p.bytes; p.err != nil {
				s.in <- piece{err: p.err}
				if len(p.bytes) == 0 {
					return 0, p.err
				}
			}
		case <-s.over:
			return 0, net.ErrClosed
		}
	}
	n := copy(b, s.rest)
	s.rest = s.rest[n:]
	return n, nil
}

func (s *slowConn) Write(b []byte) (int, error) {
	if s.silent.Load() {
		return len(b), nil
	}
	select {
	case s.out <- piece{at: time.Now().Add(s.one), bytes: append([]byte(nil), b...)}:
		return len(b), nil
	case <-s.over:
		return 0, net.ErrClosed
	}
}

func (s *slowConn) Close() error {
	s.once.Do(func() { close(s.over) })
	return nil
}

// cutter can make connections silent, as those of a computer that has left its network.
type cutter struct {
	mu  sync.Mutex
	all []*slowConn
}

func (c *cutter) add(s *slowConn) net.Conn {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.all = append(c.all, s)
	return s
}

func (c *cutter) each(do func(*slowConn)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, s := range c.all {
		do(s)
	}
	c.all = nil
}

// moving is a computer that can go from one network to another. Its socket stays, as a real one does that is
// bound to no address.
type moving struct {
	transport.Net
	mu   sync.Mutex
	conn *movingConn
}

func (m *moving) now() transport.Net {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.Net
}

func (m *moving) Interfaces() ([]*transport.Interface, error) { return m.now().Interfaces() }

func (m *moving) ResolveUDPAddr(network, address string) (*net.UDPAddr, error) {
	return m.now().ResolveUDPAddr(network, address)
}

func (m *moving) listen() (net.PacketConn, error) {
	conn, err := m.now().ListenPacket("udp4", "0.0.0.0:4000")
	if err != nil {
		return nil, err
	}
	m.conn = &movingConn{came: make(chan packet, 1<<14), over: make(chan struct{}), wake: make(chan struct{}, 1)}
	m.conn.take(conn)
	return m.conn, nil
}

func (m *moving) move(to transport.Net) error {
	conn, err := to.ListenPacket("udp4", "0.0.0.0:4000")
	if err != nil {
		return err
	}
	m.conn.take(conn)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.Net = to
	return nil
}

type packet struct {
	bytes []byte
	from  net.Addr
}

type movingConn struct {
	now  atomic.Pointer[net.PacketConn]
	came chan packet
	wake chan struct{}
	over chan struct{}
	once sync.Once
}

func (c *movingConn) take(conn net.PacketConn) {
	c.now.Store(&conn)
	go func() {
		for {
			b := make([]byte, 2048)
			n, from, err := conn.ReadFrom(b)
			if err != nil {
				return
			}
			if *c.now.Load() != conn {
				continue // it is not in that network any more
			}
			select {
			case c.came <- packet{b[:n], from}:
			default:
			}
		}
	}()
}

func (c *movingConn) ReadFrom(b []byte) (int, net.Addr, error) {
	select {
	case p := <-c.came:
		return copy(b, p.bytes), p.from, nil
	case <-c.wake:
		return 0, nil, os.ErrDeadlineExceeded
	case <-c.over:
		return 0, nil, net.ErrClosed
	}
}

func (c *movingConn) WriteTo(b []byte, to net.Addr) (int, error) {
	return (*c.now.Load()).WriteTo(append([]byte(nil), b...), to)
}

func (c *movingConn) Close() error                     { c.once.Do(func() { close(c.over) }); return nil }
func (c *movingConn) LocalAddr() net.Addr              { return (*c.now.Load()).LocalAddr() }
func (c *movingConn) SetDeadline(time.Time) error      { return nil }
func (c *movingConn) SetWriteDeadline(time.Time) error { return nil }
func (c *movingConn) SetReadDeadline(t time.Time) error {
	if !t.IsZero() {
		select {
		case c.wake <- struct{}{}:
		default:
		}
	}
	return nil
}
