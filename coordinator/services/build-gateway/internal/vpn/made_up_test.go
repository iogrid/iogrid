package vpn

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"log/slog"
	"maps"
	"math/big"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/line"
	"github.com/iogrid/iogrid/coordinator/shared/ownhome"
)

// What the tests stand on: a line that is made up, a table in memory, a certificate, and a home. All the
// sockets are real.

const home = "6e5d8a56-0c53-4c6b-9a52-3a1f0e6a7b11"

const owner = "0f9a1c2e-7d1b-4b7e-8f55-1f0f6f3b2a10"

// madeUpLine has the shape of docs/contracts/line-v1.md without its WebSocket: the computer connects to us,
// and on that connection we ask, over HTTP/2.
type madeUpLine struct {
	on net.Listener

	mu   sync.Mutex
	conn net.Conn
	via  *http.Transport
}

func newMadeUpLine(t *testing.T) *madeUpLine {
	t.Helper()
	l := &madeUpLine{on: listen(t)}
	go func() {
		for {
			conn, err := l.on.Accept()
			if err != nil {
				return
			}
			l.take(conn)
		}
	}()
	return l
}

func (l *madeUpLine) take(conn net.Conn) {
	h2c := new(http.Protocols)
	h2c.SetUnencryptedHTTP2(true)
	var once sync.Once
	over, end := context.WithCancel(context.Background())
	gone := func(net.Conn) {
		end()
		l.mu.Lock()
		defer l.mu.Unlock()
		if l.conn == conn {
			l.conn, l.via = nil, nil
		}
	}
	via := &http.Transport{
		Protocols: h2c,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			first := false
			once.Do(func() { first = true })
			if first {
				return &closing{Conn: conn, closed: gone}, nil
			}
			// Requests that come at the same time as the first one want a connection each. They get this one
			// as soon as it stands.
			select {
			case <-ctx.Done():
			case <-over.Done():
			}
			return nil, errors.New("the line is used already")
		},
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.conn, l.via = conn, via
}

// closing says when the connection is over.
type closing struct {
	net.Conn
	closed func(net.Conn)
}

func (c *closing) Close() error {
	c.closed(c)
	return c.Conn.Close()
}

func (c *closing) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if err != nil {
		c.closed(c)
	}
	return n, err
}

func (l *madeUpLine) Alive(id string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return id == home && l.via != nil
}

func (l *madeUpLine) Await(_ context.Context, ids ...string) bool {
	return slices.ContainsFunc(ids, l.Alive)
}

func (*madeUpLine) Helps(string) bool { return false }

func (*madeUpLine) ForOthers() []string { return nil }

func (*madeUpLine) Help(context.Context, string, string, []byte) (*http.Response, error) {
	panic("nobody asks for help with signing in")
}

func (l *madeUpLine) Do(ctx context.Context, id, run string, r *http.Request) (*http.Response, error) {
	l.mu.Lock()
	via := l.via
	l.mu.Unlock()
	if id != home || via == nil {
		return nil, line.ErrGone
	}
	r = r.Clone(ctx)
	r.URL.Scheme, r.URL.Host = "http", "computer"
	r.URL.Path = line.RunPath(run, r.URL.Path)
	resp, err := via.RoundTrip(r)
	if err != nil {
		return nil, errors.Join(line.ErrGone, err)
	}
	return resp, nil
}

func listen(t *testing.T) net.Listener {
	t.Helper()
	l, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	return l
}

// computer is what stands at home in the tests that need no real one: it connects to the line and answers as
// the contract says, from `answers`, or with a connection to `website`.
type computer struct {
	website string
	answers map[string]word // by the target
	yes     bool

	mu    sync.Mutex
	asked []string
}

type word struct {
	Why    string `json:"why"`
	Status int    `json:"status"`
}

func (c *computer) connect(t *testing.T, l *madeUpLine) {
	t.Helper()
	conn, err := new(net.Dialer).DialContext(t.Context(), "tcp", l.on.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	h2c := new(http.Protocols)
	h2c.SetUnencryptedHTTP2(true)
	srv := &http.Server{Handler: c, Protocols: h2c, HTTP2: &http.HTTP2Config{MaxConcurrentStreams: 128}, ReadHeaderTimeout: time.Minute}
	one := &oneConn{conn: conn, over: make(chan struct{})}
	go func() { _ = srv.Serve(one) }()
	t.Cleanup(func() { _ = srv.Close(); _ = conn.Close() })
	eventually(t, "the line stands", func() bool { return l.Alive(home) })
}

// oneConn is a listener that has one connection.
type oneConn struct {
	conn net.Conn
	once sync.Once
	shut sync.Once
	over chan struct{}
}

func (o *oneConn) Accept() (conn net.Conn, err error) {
	o.once.Do(func() { conn = o.conn })
	if conn == nil {
		<-o.over
		return nil, net.ErrClosed
	}
	return conn, nil
}
func (o *oneConn) Close() error   { o.shut.Do(func() { close(o.over) }); return nil }
func (o *oneConn) Addr() net.Addr { return o.conn.LocalAddr() }

func (c *computer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	c.mu.Lock()
	yes := c.yes
	to := r.Header.Get(toHeader)
	if to != "" {
		c.asked = append(c.asked, to)
	}
	c.mu.Unlock()
	if !yes || r.Method != http.MethodPost || r.URL.Path != line.RunPath(run, openPath) {
		w.Header().Set(noRun, "no-run")
		w.WriteHeader(http.StatusNotFound)
		return
	}
	says, ok := c.answers[to]
	if to == "" {
		says, ok = word{"refused", http.StatusForbidden}, true
	}
	if ok {
		if says.Status == 0 { // it never answers
			<-r.Context().Done()
			return
		}
		w.Header().Set(whyName, says.Why)
		w.WriteHeader(says.Status)
		return
	}
	conn, err := new(net.Dialer).DialContext(r.Context(), "tcp", c.website)
	if err != nil {
		w.Header().Set(whyName, "no_answer")
		w.WriteHeader(http.StatusGatewayTimeout)
		return
	}
	defer func() { _ = conn.Close() }()
	w.WriteHeader(http.StatusOK)
	_ = http.NewResponseController(w).Flush()
	go func() {
		_, _ = io.Copy(conn, r.Body)
		_ = conn.(*net.TCPConn).CloseWrite() //nolint:errcheck // it is one
	}()
	buf := make([]byte, 32<<10)
	for {
		n, err := conn.Read(buf)
		_, _ = w.Write(buf[:n])
		_ = http.NewResponseController(w).Flush()
		if err != nil {
			return
		}
	}
}

func (c *computer) hasAsked() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.asked)
}

// inMemory is a table for the tests that have no PostgreSQL.
type inMemory struct {
	mu    sync.Mutex
	has   map[string]*Device // by the pass
	ended map[string]*Device // by the amount
	fails error
}

func (m *inMemory) Make(_ context.Context, owner, computer, computerName, name string) (Device, string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.has) >= maxDevices {
		return Device{}, "", ErrTooMany
	}
	d := Device{ID: uuid.NewString(), Owner: owner, Computer: computer, ComputerName: computerName, Name: name, MadeAt: time.Now(), Amount: uuid.NewString()}
	for amount, was := range m.ended {
		if was.Owner == owner && was.Today >= d.Today {
			d.Amount, d.Today = amount, was.Today
		}
	}
	delete(m.ended, d.Amount)
	raw := make([]byte, passLetters)
	_, _ = rand.Read(raw)
	for i := range raw {
		raw[i] = 'a' + raw[i]%26
	}
	if m.has == nil {
		m.has = map[string]*Device{}
	}
	m.has[string(raw)] = &d
	return d, string(raw), m.fails
}

func (m *inMemory) Of(_ context.Context, owner string) ([]Device, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var all []Device
	for _, d := range m.has {
		if d.Owner == owner {
			all = append(all, *d)
		}
	}
	return all, m.fails
}

func (m *inMemory) End(_ context.Context, owner, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for pass, d := range m.has {
		if d.ID == id && d.Owner == owner {
			delete(m.has, pass)
			if m.ended == nil {
				m.ended = map[string]*Device{}
			}
			m.ended[d.Amount] = d
			return m.fails
		}
	}
	return ErrNone
}

func (m *inMemory) EndAll(_ context.Context, owner string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	its := func(_ string, d *Device) bool { return d.Owner == owner }
	maps.DeleteFunc(m.has, its)
	maps.DeleteFunc(m.ended, its)
	return m.fails
}

func (m *inMemory) Find(_ context.Context, pass string) (Device, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	d := m.has[pass]
	if d == nil {
		return Device{}, ErrNone
	}
	return *d, m.fails
}

func (m *inMemory) Tidy(context.Context) error { return nil }

func (m *inMemory) Count(_ context.Context, id, amount string, bytes int64) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fails != nil {
		return 0, m.fails
	}
	for _, d := range m.has {
		if d.Amount == amount {
			d.Today += bytes
			if d.ID == id {
				return d.Today, nil
			}
		}
	}
	if d := m.ended[amount]; d != nil {
		d.Today += bytes
	}
	return 0, ErrNone
}

func (m *inMemory) today(id string) int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, d := range m.has {
		if d.ID == id {
			return d.Today
		}
	}
	return 0
}

// world is a door with everything around it.
type world struct {
	*Door
	table *inMemory
	line  *madeUpLine
	its   *computer
	log   *syncBuffer
	addr  string
	roots *x509.CertPool
	files [2]string // certificate and key
}

func newWorld(t *testing.T) *world {
	t.Helper()
	w := &world{table: &inMemory{}, line: newMadeUpLine(t), log: &syncBuffer{}}
	w.its = &computer{yes: true, website: website(t)}
	w.Door = &Door{
		Lines: w.line, Passes: w.table, Ours: []string{"iogrid.example"}, NotOfferedIn: ownhome.NotOffered, GBADay: 10,
		Logger: slog.New(slog.NewTextHandler(w.log, &slog.HandlerOptions{Level: slog.LevelDebug})),
	}
	w.stands(owner, "DE", nil)
	w.open(t)
	return w
}

// stands says whose the computer is from now on, and where.
func (w *world) stands(owner, country string, err error) {
	w.Computer = func(context.Context, string) (ownhome.Computer, error) {
		return ownhome.Computer{Owner: owner, Country: country}, err
	}
}

// forget lets what the door knows be old, and does what Keep does then.
func (w *world) forget() {
	for _, dev := range w.all() {
		dev.mu.Lock()
		dev.good = time.Time{}
		dev.mu.Unlock()
	}
	w.count(context.Background())
}

// open lets devices in.
func (w *world) open(t *testing.T) {
	t.Helper()
	cert, key, roots := newCertificate(t, "localhost")
	on := listen(t)
	ctx, stop := context.WithCancel(t.Context())
	over := make(chan error, 1)
	go func() { over <- w.Listen(ctx, on, cert, key) }()
	t.Cleanup(func() {
		stop()
		if err := <-over; err != nil {
			t.Error(err)
		}
	})
	w.addr, w.roots, w.files = on.Addr().String(), roots, [2]string{cert, key}
}

func (w *world) device(t *testing.T) (Device, string) {
	t.Helper()
	d, pass, err := w.Passes.Make(t.Context(), owner, home, "Study", "iPhone")
	if err != nil {
		t.Fatal(err)
	}
	return d, pass
}

// phone speaks HTTP/2 to the door as a device does.
type phone struct {
	via  *http.Transport
	addr string
	pass string
}

func (w *world) phone(pass string) *phone {
	h2 := new(http.Protocols)
	h2.SetHTTP2(true)
	return &phone{addr: w.addr, pass: pass, via: &http.Transport{
		Protocols: h2, TLSClientConfig: &tls.Config{RootCAs: w.roots, ServerName: "localhost", MinVersion: tls.VersionTLS12},
	}}
}

// tunnel is a connection through the home.
type tunnel struct {
	io.Reader
	*io.PipeWriter
	resp *http.Response
}

func (p *phone) connect(ctx context.Context, to string) (*tunnel, error) {
	read, write := io.Pipe()
	req, err := http.NewRequestWithContext(ctx, http.MethodConnect, "https://"+p.addr, read)
	if err != nil {
		return nil, err
	}
	req.Host = to
	if p.pass != "" {
		req.Header.Set(passHeader, p.pass)
	}
	resp, err := p.via.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	return &tunnel{Reader: bufio.NewReader(resp.Body), PipeWriter: write, resp: resp}, nil
}

func (p *phone) mustConnect(t *testing.T, to string) *tunnel {
	t.Helper()
	conn, err := p.connect(t.Context(), to)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.resp.Body.Close(); _ = conn.Close() })
	return conn
}

// refusal asks for a target and returns the status and the reason.
func (p *phone) refusal(t *testing.T, to string) (int, string) {
	t.Helper()
	conn := p.mustConnect(t, to)
	return conn.resp.StatusCode, conn.resp.Header.Get("Proxy-Status")
}

// website says what it hears, line by line, until it hears the last word.
func website(t *testing.T) string {
	t.Helper()
	on := listen(t)
	go func() {
		for {
			conn, err := on.Accept()
			if err != nil {
				return
			}
			go func() {
				defer func() { _ = conn.Close() }()
				_, _ = io.Copy(conn, conn)
			}()
		}
	}()
	return on.Addr().String()
}

// says sends a line and hears it back.
func (c *tunnel) says(t *testing.T, what string) {
	t.Helper()
	if _, err := io.WriteString(c, what+"\n"); err != nil {
		t.Fatal(err)
	}
	got, err := c.Reader.(*bufio.Reader).ReadString('\n') //nolint:errcheck // it is one
	if err != nil || got != what+"\n" {
		t.Fatalf("sent %q, heard %q, %v", what, got, err)
	}
}

// breaksOff waits until the connection is over, and it must not look like the website's last word.
func (c *tunnel) breaksOff(t *testing.T) {
	t.Helper()
	over := make(chan error, 1)
	go func() {
		_, err := io.Copy(io.Discard, c.Reader)
		over <- err
	}()
	select {
	case err := <-over:
		if err == nil {
			t.Error("the connection ended as if the website had finished")
		}
	case <-time.After(5 * time.Second):
		t.Error("the connection is still open")
	}
}

func newCertificate(t *testing.T, name string) (cert, key string, roots *x509.CertPool) {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	serial, _ := rand.Int(rand.Reader, big.NewInt(1<<62))
	about := &x509.Certificate{
		SerialNumber: serial, Subject: pkix.Name{CommonName: name}, DNSNames: []string{name},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, about, about, k.Public(), k)
	if err != nil {
		t.Fatal(err)
	}
	pkcs8, err := x509.MarshalPKCS8PrivateKey(k)
	if err != nil {
		t.Fatal(err)
	}
	folder := t.TempDir()
	cert, key = filepath.Join(folder, "tls.crt"), filepath.Join(folder, "tls.key")
	pemCert := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	err = errors.Join(
		os.WriteFile(cert, pemCert, 0o600),
		os.WriteFile(key, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8}), 0o600))
	if err != nil {
		t.Fatal(err)
	}
	roots = x509.NewCertPool()
	roots.AppendCertsFromPEM(pemCert)
	return cert, key, roots
}

func eventually(t *testing.T, what string, is func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if is() {
			return
		}
	}
	t.Fatalf("never: %s", what)
}

type syncBuffer struct {
	mu  sync.Mutex
	all []byte
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.all = append(b.all, p...)
	return len(p), nil
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return string(b.all)
}

// vectors are the words that both ends have.
type vectors struct {
	Run     string `json:"run"`
	Path    string `json:"path"`
	To      string `json:"to"`
	Why     string `json:"why"`
	Pass    string `json:"pass"`
	Answers []word `json:"answers"`
	Ports   []int  `json:"refused_ports"`
	Targets []struct {
		To   string `json:"to"`
		Host string `json:"host"`
		Port int    `json:"port"`
	} `json:"targets"`
	Wrong   []string `json:"wrong_targets"`
	Private []string `json:"private"`
}

func readVectors(t *testing.T) (v vectors) {
	t.Helper()
	raw, err := os.ReadFile("../../../../../docs/contracts/vpn-v1/vectors.json")
	if err == nil {
		err = json.Unmarshal(raw, &v)
	}
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// realComputer starts the daemon's own code (daemon/crates/line/examples/own_devices_line.rs) in place of
// the one that is made up here, if OWN_DEVICES_LINE says where it is. The folder is where the owner's yes is.
func realComputer(t *testing.T, l *madeUpLine, website string) (folder string, says *syncBuffer) {
	t.Helper()
	program := os.Getenv("OWN_DEVICES_LINE")
	if program == "" {
		t.Skip("OWN_DEVICES_LINE is not set")
	}
	folder, says = t.TempDir(), &syncBuffer{}
	cmd := exec.CommandContext(t.Context(), program, l.on.Addr().String(), folder, website) //nolint:gosec // a test's own setting
	cmd.Env = append(os.Environ(), "RUST_LOG=trace")
	cmd.Stdout, cmd.Stderr = says, says
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	return folder, says
}
