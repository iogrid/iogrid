//go:build integration

package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/line"
	"github.com/iogrid/iogrid/coordinator/shared/freeport"
	"github.com/iogrid/iogrid/coordinator/shared/providerauth"
)

// Both ends of a line together: the real program-gateway, built with the race detector, and the daemon's own
// line, from daemon/crates/line, with a made-up program behind it. It answers "METHOD path", an end of line and
// the body, when it has the whole body.

const (
	mine      = "a-key-of-the-customer-0001"
	his       = "a-key-of-somebody-else-01"
	token     = "a-token-between-services"
	program   = "0123456789abcdef0123456789abcdef"
	itsRun    = "fedcba9876543210fedcba9876543210"
	computer  = "11111111-1111-4111-8111-111111111111"
	another   = "44444444-4444-4444-8444-444444444444"
	forBuilds = "55555555-5555-4555-8555-555555555555" // paired for builds for the iPhone alone
	eight     = 8 << 20
	soon      = 30 * time.Second
	mySpace   = "22222222-2222-4222-8222-222222222222"
	hisSpace  = "33333333-3333-4333-8333-333333333333"
	secretBit = "nothing-of-this-in-a-log"
)

// cable is the way to a pod: an edge that learns late where the pod is, or a line that somebody cuts.
type cable struct {
	listener net.Listener
	to       atomic.Pointer[string]
	closed   atomic.Bool // nobody gets through

	mu    sync.Mutex
	hush  chan struct{} // closed: what is connected now hears nothing any more
	conns map[net.Conn]struct{}
}

func newCable(t *testing.T, to string) *cable {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	c := &cable{listener: l, hush: make(chan struct{}), conns: map[net.Conn]struct{}{}}
	c.to.Store(&to)
	t.Cleanup(func() { _ = l.Close(); c.cut() })
	go func() {
		for {
			near, err := l.Accept()
			if err != nil {
				return
			}
			go c.join(near)
		}
	}()
	return c
}

func (c *cable) url() string { return "http://" + c.listener.Addr().String() }

func (c *cable) join(near net.Conn) {
	defer func() { _ = near.Close() }()
	if c.closed.Load() {
		return
	}
	far, err := net.Dial("tcp", *c.to.Load())
	if err != nil {
		return
	}
	defer func() { _ = far.Close() }()
	c.mu.Lock()
	hush := c.hush
	c.conns[near], c.conns[far] = struct{}{}, struct{}{}
	c.mu.Unlock()
	var both sync.WaitGroup
	pass := func(to, from net.Conn) {
		buf := make([]byte, 64<<10)
		for {
			n, err := from.Read(buf)
			select {
			case <-hush: // it stays open, as when a house has no power
				time.Sleep(2 * soon)
			default:
			}
			if _, wrong := to.Write(buf[:n]); err != nil || wrong != nil {
				_ = to.(*net.TCPConn).CloseWrite()
				return
			}
		}
	}
	both.Go(func() { pass(far, near) })
	both.Go(func() { pass(near, far) })
	both.Wait()
	c.mu.Lock()
	delete(c.conns, near)
	delete(c.conns, far)
	c.mu.Unlock()
}

func (c *cable) cut() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for conn := range c.conns {
		_ = conn.Close()
	}
}

func (c *cable) silence() {
	c.mu.Lock()
	defer c.mu.Unlock()
	close(c.hush)
	c.hush = make(chan struct{})
}

// started is a program of ours that runs, with all it has said.
type started struct {
	cmd   *exec.Cmd
	input io.Closer
	lines chan string // what it prints, line by line
	log   *lockedBuffer
	ended chan error
}

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func start(t *testing.T, env []string, name string, args ...string) *started {
	t.Helper()
	s := &started{cmd: exec.Command(name, args...), lines: make(chan string, 1000), log: &lockedBuffer{}, ended: make(chan error, 1)}
	s.cmd.Env = append([]string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME")}, env...)
	s.cmd.Stderr = s.log
	out, err := s.cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if s.input, err = s.cmd.StdinPipe(); err != nil {
		t.Fatal(err)
	}
	if err := s.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() {
		for lines := bufio.NewScanner(io.TeeReader(out, s.log)); lines.Scan(); {
			select {
			case s.lines <- lines.Text():
			default: // of the pod nobody reads them here
			}
		}
		s.ended <- s.cmd.Wait()
	}()
	t.Cleanup(func() {
		_ = s.cmd.Process.Kill()
		if t.Failed() {
			said := s.log.String()
			t.Logf("%s has said:\n%s", filepath.Base(name), said[max(0, len(said)-6000):])
		}
	})
	return s
}

func (s *started) says(t *testing.T, want string) {
	t.Helper()
	select {
	case got := <-s.lines:
		if got != want {
			t.Fatalf("the computer says %q, want %q", got, want)
		}
	case <-time.After(soon):
		t.Fatalf("the computer does not say %q", want)
	}
}

func (s *started) hasEnded(t *testing.T) {
	t.Helper()
	select {
	case err := <-s.ended:
		if err != nil {
			t.Errorf("it ended with %v", err)
		}
	case <-time.After(2 * soon):
		t.Error("it does not end")
	}
}

// house is what the test has built: the way of the computer to us, and the way of the customer.
type house struct {
	*testing.T
	gateway       string
	env           []string
	way, customer *cable
	credential    string // of computer
	anothers      string // of another
	builders      string // of forBuilds
	example       string
	db            *pgxpool.Pool
}

func (h *house) pod() (*started, string) {
	h.Helper()
	addr := freeport.Addr(h)
	p := start(h.T, append([]string{"LISTEN_ADDR=" + addr}, h.env...), h.gateway)
	for deadline := time.Now().Add(soon); ; time.Sleep(20 * time.Millisecond) {
		if resp, err := http.Get("http://" + addr + "/readyz"); err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return p, addr
			}
		}
		if time.Now().After(deadline) {
			h.Fatal("the pod does not start")
		}
	}
}

func (h *house) computer() *started {
	h.Helper()
	c := start(h.T, []string{"LINE_AUTHORIZATION=Bearer " + h.credential, "RUST_LOG=iogrid_line=debug"}, h.example, h.way.url(), itsRun)
	c.says(h.T, "up")
	return c
}

var customers = &http.Client{Transport: &http.Transport{DisableKeepAlives: true}, Timeout: 2 * time.Minute}

func (h *house) send(key, id, path string, body io.Reader) (*http.Response, error) {
	r, err := http.NewRequest("POST", h.customer.url()+"/v1/programs/"+id+"/http"+path, body)
	if err != nil {
		return nil, err
	}
	r.Header.Set("Authorization", "Bearer "+key)
	return customers.Do(r)
}

// ask returns the status, what the door says for itself, and the answer.
func (h *house) ask(key, id, path string, body io.Reader) (int, string, string, error) {
	resp, err := h.send(key, id, path, body)
	if err != nil {
		return 0, "", "", err
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header.Get("Iogrid-Error"), string(b), err
}

func (h *house) want(what, key, id string, status int, code string) {
	h.Helper()
	if got, says, body, err := h.ask(key, id, "/"+secretBit, strings.NewReader("x")); got != status || says != code || err != nil {
		h.Errorf("%s: %d %q %s, %v, want %d %q", what, got, says, body, err, status, code)
	}
}

func (h *house) works() {
	h.Helper()
	h.want("a plain request", mine, program, http.StatusOK, "")
}

// open is a request whose body is not all in: the program waits for the rest.
type open struct {
	rest   *io.PipeWriter
	answer chan string
}

func (h *house) open() open {
	h.Helper()
	body, rest := io.Pipe()
	o := open{rest, make(chan string, 1)}
	go func() {
		status, code, got, err := h.ask(mine, program, "/open", body)
		o.answer <- fmt.Sprint(status, " ", code, " ", got[:min(len(got), 40)], " ", err)
	}()
	if _, err := io.WriteString(rest, "half"); err != nil {
		h.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond) // so that it is on its way to the program
	return o
}

func (h *house) hears(what string, o open, within time.Duration, want string) {
	h.Helper()
	select {
	case got := <-o.answer:
		if !strings.HasPrefix(got, want) {
			h.Errorf("%s: %q, want %q", what, got, want)
		}
	case <-time.After(within):
		h.Errorf("%s: nothing after %v", what, within)
	}
}

func build(t *testing.T) *house {
	t.Helper()
	dsn := os.Getenv("BUILD_GATEWAY_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("BUILD_GATEWAY_TEST_DATABASE_URL is not set")
	}
	h := &house{T: t, gateway: filepath.Join(t.TempDir(), "program-gateway")}
	if out, err := exec.Command("go", "build", "-race", "-o", h.gateway, ".").CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	pair, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	public, err := x509.MarshalPKIXPublicKey(&pair.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	if h.credential, err = providerauth.Token(computer, pair); err != nil {
		t.Fatal(err)
	}
	if h.anothers, err = providerauth.Token(another, pair); err != nil {
		t.Fatal(err)
	}
	if h.builders, err = providerauth.Token(forBuilds, pair); err != nil {
		t.Fatal(err)
	}
	providers := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		known := slices.ContainsFunc([]string{computer, another, forBuilds}, func(id string) bool { return r.URL.Path == "/internal/v1/providers/"+id+"/public-key" })
		if !known || r.Header.Get("Authorization") != "Bearer "+token {
			http.NotFound(w, r)
			return
		}
		p := providerauth.PublicKey{Limits: true, PublicKey: public}
		if strings.Contains(r.URL.Path, forBuilds) {
			p.OnlyKinds = providerauth.Limit{providerauth.KindIOSBuild}
		}
		_ = json.NewEncoder(w).Encode(p)
	}))
	t.Cleanup(providers.Close)
	h.env = []string{
		"DATABASE_URL=" + dsn, "PROVIDERS_SVC_URL=" + providers.URL, "IOGRID_SERVICE_TOKEN=" + token, "PROGRAM_GATEWAY_LINE=on",
		"BILLING_SVC_URL=http://127.0.0.1:1", // the keys here are of the settings, and need nobody
		"BUILD_GATEWAY_STATIC_API_KEYS=" + mine + "=" + mySpace + ":u;" + his + "=" + hisSpace + ":u", "GORACE=halt_on_error=1",
	}
	if h.db, err = pgxpool.New(t.Context(), dsn); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.db.Close)
	return h
}

// daemon builds the computer's end of the line.
func (h *house) daemon() {
	h.Helper()
	cargo := exec.Command("cargo", "build", "--locked", "-p", "iogrid-line", "--example", "made-up-computer", "--message-format=json")
	cargo.Dir = "../../../../../daemon"
	var wrong bytes.Buffer
	cargo.Stderr = &wrong
	out, err := cargo.Output()
	if err != nil {
		h.Fatalf("the daemon's end of the line: %v\n%s", err, &wrong)
	}
	for line := range bytes.Lines(out) {
		var made struct{ Executable string }
		if json.Unmarshal(line, &made) == nil && made.Executable != "" {
			h.example = made.Executable
		}
	}
}

// order puts a program of mine on the computer, and it is the only one there: of any other that a test before this one
// has left behind, program-gateway asks the computer whether it answers. The first pod has made the tables.
func (h *house) order() {
	h.Helper()
	h.exec(`DELETE FROM programs WHERE id = $1 OR id IN (SELECT program_id FROM program_runs WHERE provider_id = $2)`, program, computer)
	h.exec(`DELETE FROM program_lines WHERE provider_id = $1`, computer)
	h.exec(`INSERT INTO programs (id, workspace_id, user_id, key_name, spec, port, state) VALUES ($1, $2, 'u', 'k', '{}', 8080, 'ready')`, program, mySpace)
	h.exec(`INSERT INTO program_runs (id, program_id, copy, provider_id, state) VALUES ($1, $2, 1, $3, 'ready')`, itsRun, program, computer)
}

func (h *house) exec(sql string, args ...any) {
	h.Helper()
	if _, err := h.db.Exec(context.Background(), sql, args...); err != nil {
		h.Fatal(err)
	}
}

// Without a line a computer gets no request for a program, for speech or for help with signing in.
func TestAMacForBuildsGetsNoLine(t *testing.T) {
	h := build(t)
	_, addr := h.pod()
	for credential, want := range map[string]int{h.credential: http.StatusSwitchingProtocols, h.builders: http.StatusUnauthorized} {
		ctx, cancel := context.WithTimeout(t.Context(), soon)
		ws, resp, err := websocket.Dial(ctx, "http://"+addr+line.Path, &websocket.DialOptions{
			Subprotocols: []string{line.Protocol}, HTTPHeader: http.Header{"Authorization": {"Bearer " + credential}},
		})
		cancel()
		if resp == nil || resp.StatusCode != want {
			t.Errorf("%+v, %v, want %d", resp, err, want)
		}
		if err == nil {
			_ = ws.CloseNow()
		}
	}
}

func TestBothEndsOfALine(t *testing.T) {
	h := build(t)
	h.daemon()
	pod, addr := h.pod()
	h.way, h.customer = newCable(t, addr), newCable(t, addr)
	h.order()
	home := h.computer()
	whole := h // what the steps leave behind belongs to it

	// Nobody has sent a request yet: program-gateway asks by itself whether the program answers.
	for deadline := time.Now().Add(soon); ; time.Sleep(200 * time.Millisecond) {
		var answers bool
		if err := h.db.QueryRow(t.Context(), `SELECT answers_from IS NOT NULL FROM program_runs WHERE id = $1`, itsRun).Scan(&answers); err != nil {
			t.Fatal(err)
		}
		if answers {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("nobody sees that the program answers")
		}
	}

	step := func(name string, f func(h *house)) {
		t.Run(name, func(t *testing.T) {
			here := *h
			here.T = t
			f(&here)
			if !t.Failed() {
				here.works()
			}
		})
	}

	step("1000 requests", func(h *house) {
		begin := time.Now()
		numbers := make(chan int)
		var all sync.WaitGroup
		for range 16 {
			all.Go(func() {
				for i := range numbers {
					body := strings.Repeat(fmt.Sprintf("%d,", i), i%50*200) // up to 50 KB
					status, code, got, err := h.ask(mine, program, fmt.Sprintf("/a%%2Fb?n=%d", i), strings.NewReader(body))
					if want := fmt.Sprintf("POST /a%%2Fb?n=%d\n%s", i, body); status != http.StatusOK || err != nil || got != want {
						h.Errorf("request %d: %d %q, %d bytes of %d, %v", i, status, code, len(got), len(want), err)
					}
				}
			})
		}
		for i := range 1000 {
			numbers <- i
		}
		close(numbers)
		all.Wait()
		h.Logf("1000 requests, 16 at once: %v", time.Since(begin))
	})

	large := make([]byte, eight-100) // the made-up program puts a line before it
	_, _ = rand.Read(large)
	step("8 MB each way", func(h *house) {
		status, code, got, err := h.ask(mine, program, "/", bytes.NewReader(large))
		if _, body, _ := strings.Cut(got, "\n"); status != http.StatusOK || err != nil || body != string(large) {
			h.Errorf("%d %q, %d bytes, %v", status, code, len(got), err)
		}
		if status, code, _, err := h.ask(mine, program, "/", bytes.NewReader(make([]byte, eight+1))); status != http.StatusRequestEntityTooLarge || code != "too_large" {
			h.Errorf("one byte more: %d %q, %v", status, code, err)
		}
	})

	step("slow readers hold up nobody", func(h *house) {
		var slow []*http.Response
		for range 14 {
			resp, err := h.send(mine, program, "/", bytes.NewReader(large))
			if err != nil {
				h.Fatal(err)
			}
			slow = append(slow, resp)
		}
		begin, longest := time.Now(), time.Duration(0)
		for range 200 {
			one := time.Now()
			h.works()
			longest = max(longest, time.Since(one))
		}
		h.Logf("200 requests beside 14 answers of 8 MB that nobody reads: %v, the longest %v", time.Since(begin), longest)
		if longest > 5*time.Second {
			h.Error("they are held up")
		}
		var all sync.WaitGroup
		for _, resp := range slow {
			all.Go(func() {
				defer func() { _ = resp.Body.Close() }()
				if n, err := io.Copy(io.Discard, resp.Body); err != nil || n < int64(len(large)) {
					h.Errorf("a slow one: %d bytes, %v", n, err)
				}
			})
		}
		all.Wait()
	})

	step("only his own key", func(h *house) {
		h.want("a wrong key", mine+"x", program, http.StatusUnauthorized, "invalid_api_key")
		h.want("somebody else's key", his, program, http.StatusNotFound, "not_found")
		h.want("no such program", mine, itsRun, http.StatusNotFound, "not_found")
	})

	step("cut again and again, and no answer is a wrong one", func(h *house) {
		stop := make(chan struct{})
		var good, gone atomic.Int64
		var all sync.WaitGroup
		for worker := range 8 {
			all.Go(func() {
				for i := 0; ; i++ {
					select {
					case <-stop:
						return
					default:
					}
					body := fmt.Sprintf("%d of %d", i, worker)
					status, code, got, err := h.ask(mine, program, "/", strings.NewReader(body))
					switch {
					case err == nil && status == http.StatusOK && got == "POST /\n"+body:
						good.Add(1)
					case err != nil && !errors.Is(err, context.DeadlineExceeded), code == "computer_gone":
						gone.Add(1)
						time.Sleep(20 * time.Millisecond)
					default:
						h.Errorf("%d %q %q, %v", status, code, got, err)
					}
				}
			})
		}
		for range 3 {
			// A computer whose line did not stand that long waits longer.
			time.Sleep(10500 * time.Millisecond)
			begin := time.Now()
			h.way.cut()
			home.says(h.T, "down")
			home.says(h.T, "up")
			if took := time.Since(begin); took > 3*time.Second {
				h.Errorf("the computer comes again after %v", took)
			}
		}
		close(stop)
		all.Wait()
		h.Logf("%d good answers, %d that said the computer is gone", good.Load(), gone.Load())
		if good.Load() == 0 {
			h.Error("no good one")
		}
	})

	step("the line is cut in the middle", func(h *house) {
		o := h.open()
		h.way.closed.Store(true)
		begin := time.Now()
		h.way.cut()
		h.hears("the open one", o, 3*time.Second, "503 computer_gone")
		h.Logf("the open request heard of it after %v", time.Since(begin))
		home.says(h.T, "down")
		begin = time.Now()
		h.want("the next one", mine, program, http.StatusServiceUnavailable, "computer_gone")
		if took := time.Since(begin); took > time.Second {
			h.Errorf("the next one waited %v", took)
		}
		h.way.closed.Store(false)
		home.says(h.T, "up")
	})

	step("the computer falls silent", func(h *house) {
		o := h.open()
		begin := time.Now()
		h.way.silence()
		h.hears("the open one", o, 12*time.Second, "503 computer_gone")
		took := time.Since(begin)
		h.Logf("a silent computer was gone after %v", took)
		if took < 4*time.Second {
			h.Error("that is too early")
		}
		home.says(h.T, "down")
		home.says(h.T, "up")
	})

	step("a key that is spent", func(h *house) {
		var number int
		if err := h.db.QueryRow(h.Context(), `UPDATE program_lines SET key_hash = '\x00' WHERE provider_id = $1 RETURNING number`, computer).Scan(&number); err != nil {
			h.Fatal(err)
		}
		h.way.cut()
		home.says(h.T, "down")
		home.says(h.T, "up") // without a key, as after a start
		var now int
		if err := h.db.QueryRow(h.Context(), `SELECT number FROM program_lines WHERE provider_id = $1`, computer).Scan(&now); err != nil || now != number+1 {
			h.Errorf("line %d after line %d, %v", now, number, err)
		}
	})

	step("a new version of ours during a request", func(h *house) {
		o := h.open()
		next, to := whole.pod()
		stop := make(chan struct{})
		var count atomic.Int64
		var all sync.WaitGroup
		for range 4 {
			all.Go(func() {
				for {
					select {
					case <-stop:
						return
					default:
					}
					if status, code, got, err := h.ask(mine, program, "/", strings.NewReader("x")); status != http.StatusOK || err != nil {
						h.Errorf("during the change: %d %q %q, %v", status, code, got, err)
						return
					}
					count.Add(1)
				}
			})
		}
		if err := pod.cmd.Process.Signal(syscall.SIGTERM); err != nil {
			h.Fatal(err)
		}
		time.Sleep(1500 * time.Millisecond) // so late does the edge know
		h.way.to.Store(&to)
		h.customer.to.Store(&to)
		time.Sleep(5 * time.Second)
		close(stop)
		all.Wait()
		h.Logf("%d requests during the change, all of them answered", count.Load())
		if _, err := io.WriteString(o.rest, " and half"); err != nil {
			h.Error(err)
		}
		_ = o.rest.Close()
		h.hears("the open one", o, 5*time.Second, "200  POST /open\nhalf and half")
		pod.hasEnded(h.T)
		pod = next
	})
	for len(home.lines) > 0 {
		t.Logf("during the change the computer said %q", <-home.lines)
	}

	// A second program with the same credential: the first one gives way and does not fight.
	second := h.computer()
	home.says(t, "down")
	home.says(t, "over")
	_ = home.input.Close()
	home.hasEnded(t)
	h.works()
	_ = second.input.Close()
	second.hasEnded(t)
	h.want("after the program has ended", mine, program, http.StatusServiceUnavailable, "computer_gone")

	// The owner of the workspace deletes the account. Its key is a setting here, and there still. This pod runs
	// without build-gateway, and has made the table itself.
	h.exec(`INSERT INTO build_gateway_closed_workspaces (workspace_id, closed_at) VALUES ($1, now())`, mySpace)
	t.Cleanup(func() { h.exec(`DELETE FROM build_gateway_closed_workspaces WHERE workspace_id = $1`, mySpace) })
	h.want("a key of a closed workspace", mine, program, http.StatusUnauthorized, "invalid_api_key")
	h.want("the key of an open one", his, program, http.StatusNotFound, "not_found")

	_ = pod.cmd.Process.Signal(syscall.SIGTERM)
	pod.hasEnded(t)
	for _, not := range []string{secretBit, mine, his, token, h.credential, "DATA RACE"} {
		if strings.Contains(pod.log.String(), not) || strings.Contains(second.log.String(), not) {
			t.Errorf("%q is in a log", not)
		}
	}
}
