package line

import (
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
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/go-chi/chi/v5"
	"golang.org/x/net/http2"

	"github.com/iogrid/iogrid/coordinator/shared/freeport"
	"github.com/iogrid/iogrid/coordinator/shared/providerauth"
	sharedserver "github.com/iogrid/iogrid/coordinator/shared/server"
)

// The real computer is tested in cmd/program-gateway. This one is made up, and does what a real one never does.

const (
	home = "11111111-1111-4111-8111-111111111111"
	run  = "0123456789abcdef0123456789abcdef"
	// second is how long one is in these tests: a computer is gone after 0.6 s.
	second = 100 * time.Millisecond
	soon   = 20 * time.Second
)

// table does what Store does, without a database.
type table struct {
	mu     sync.Mutex
	number uint64
	key    string
	seen   time.Time
}

func (n *table) Take(_ context.Context, _, key string) (uint64, string, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if key != "" && key != n.key {
		return 0, "", ErrKey
	}
	n.number++
	n.key = strings.Repeat("k", keyLetters-6) + fmt.Sprintf("%06d", n.number)
	n.seen = time.Now()
	return n.number, n.key, nil
}

func (n *table) Sign(_ context.Context, _ string, number uint64) (bool, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	return number == n.number, nil
}

func (n *table) Seen(context.Context, []string) (map[string]time.Time, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	return map[string]time.Time{home: n.seen}, nil
}

// identity is the key pair of the one computer.
var identity, _ = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)

func publicKey(_ context.Context, id string) ([]byte, error) {
	switch id {
	case home, away:
		return x509.MarshalPKIXPublicKey(&identity.PublicKey)
	case strings.Repeat("0", 8) + home[8:]:
		return nil, errors.New("nobody can say")
	}
	return nil, providerauth.ErrInvalid
}

// computers are those of publicKey. Which of them an administrator has stopped can change while a line stands, and
// nobody may be there to say it.
type computers struct {
	mu      sync.Mutex
	stopped string
	silent  bool
	limited bool  // the computer `home` may do no programs
	newest  error // what whoever wants the key of this moment gets, while a cache has the old one
}

func (c *computers) Key(ctx context.Context, id string) ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.silent {
		return nil, errors.New("nobody can say")
	}
	if c.newest != nil && providerauth.WantsNewest(ctx) {
		return nil, c.newest
	}
	key, err := publicKey(ctx, id)
	if c.limited && id == home {
		return nil, &providerauth.KindError{Key: key}
	}
	return key, err
}

func (c *computers) Held(id string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.stopped == id
}

func (c *computers) set(stopped string, silent bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.stopped, c.silent = stopped, silent
}

func (c *computers) says(newest error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.newest = newest
}

// A computer gets a limit without programs while its line stands: the line ends, and it gets no other one. Nobody else
// loses his, and nobody at all while nobody can say it.
func TestALineEndsWithTheRightToIt(t *testing.T) {
	t.Parallel()
	of := &computers{}
	p := newPodWith(t, tables{home: {}, away: {}}, of)
	c := newComputer(t, p, "", says("yes"))
	newComputerOf(t, p, away, "", says("yes"))
	of.set("", true)
	time.Sleep(p.of(askEvery + askEvery/2))
	if got, err := p.do(t, run, ask(http.MethodGet, "/", nil)); got != "yes" {
		t.Errorf("nobody can say it: %q, %v", got, err)
	}
	of.set("", false)
	of.mu.Lock()
	of.limited = true
	of.mu.Unlock()
	c.overWith(t)
	if got, err := p.do(t, run, ask(http.MethodGet, "/", nil)); !errors.Is(err, ErrGone) {
		t.Errorf("a request after that: %q, %v", got, err)
	}
	if ws, answer, err := dial(t, p, home); err == nil || answer == nil || answer.StatusCode != http.StatusForbidden {
		t.Errorf("another line: %v, %v", answer, err)
		if ws != nil {
			_ = ws.CloseNow()
		}
	}
	time.Sleep(p.of(askEvery + askEvery/2))
	if !p.Alive(away) {
		t.Error("the line of another computer is over too")
	}
}

// pod is one of ours, until it is told to stop.
type pod struct {
	*Server
	url  string
	stop func()
}

func newPod(t *testing.T, n Numbers) *pod {
	t.Helper()
	return newPodWith(t, n, &computers{})
}

func newPodWith(t *testing.T, n Numbers, c *computers) *pod {
	t.Helper()
	s, err := NewServer(slog.New(slog.DiscardHandler), c, n)
	if err != nil {
		t.Fatal(err)
	}
	s.second = second
	addr := freeport.Addr(t)
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- sharedserver.Run(ctx, sharedserver.Options{
			ListenAddr: addr, LongLivedStreams: true, StayFor: s.of(MoveWithin), Logger: slog.New(slog.DiscardHandler),
			Mount: func(r chi.Router) { r.Handle(Path, s) },
		})
	}()
	t.Cleanup(func() { stop(); <-done })
	p := &pod{s, "http://" + addr, stop}
	eventually(t, "the pod", func() bool {
		resp, err := http.Get(p.url + "/healthz")
		if err == nil {
			_ = resp.Body.Close()
		}
		return err == nil
	})
	return p
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(soon); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("waited %v for %s", soon, what)
		}
	}
}

func dial(t *testing.T, p *pod, id string) (*websocket.Conn, *http.Response, error) {
	t.Helper()
	token, err := providerauth.Token(id, identity)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), soon)
	defer cancel()
	return websocket.Dial(ctx, p.url+Path, &websocket.DialOptions{
		Subprotocols: []string{Protocol}, HTTPHeader: http.Header{"Authorization": {"Bearer " + token}},
	})
}

// computer is the other end of a line. It is a net.Conn for the server of HTTP/2.
type computer struct {
	pipe // only for what a net.Conn must have
	ws   *websocket.Conn
	rest []byte
	key  string

	quiet   chan struct{} // closed: it gives no signs of life
	moved   chan struct{} // told to move
	ended   chan struct{} // the socket is closed; then:
	why     string        // of the bye
	stopped sync.Once
}

func (c *computer) Read(p []byte) (int, error) {
	for len(c.rest) == 0 {
		kind, raw, err := c.ws.Read(context.Background())
		if err != nil {
			c.stopped.Do(func() { close(c.ended) })
			return 0, err
		}
		if kind == websocket.MessageBinary {
			c.rest = raw
			continue
		}
		switch m, err := Read(raw); {
		case err != nil:
			return 0, err
		case m.Kind == Move:
			close(c.moved)
		case m.Kind == Bye:
			c.why = m.Why
		}
	}
	n := copy(p, c.rest)
	c.rest = c.rest[n:]
	return n, nil
}

func (c *computer) Write(p []byte) (int, error) {
	return len(p), c.ws.Write(context.Background(), websocket.MessageBinary, p)
}

func (c *computer) Close() error { return c.ws.CloseNow() }

func (c *computer) say(t *testing.T, m Message) {
	t.Helper()
	raw, _ := json.Marshal(m)
	if err := c.ws.Write(t.Context(), websocket.MessageText, raw); err != nil {
		t.Fatal(err)
	}
}

// overWith waits for the end of the line and returns why.
func (c *computer) overWith(t *testing.T) string {
	t.Helper()
	select {
	case <-c.ended:
		return c.why
	case <-time.After(soon):
		t.Fatal("the line does not end")
		return ""
	}
}

// newComputer opens a line to a pod. Its programs are the handler, with the path as it is on the line. It helps
// with signing in if there is a place.
func newComputer(t *testing.T, p *pod, key string, programs http.HandlerFunc, place ...Place) *computer {
	t.Helper()
	return newComputerOf(t, p, home, key, programs, place...)
}

func newComputerOf(t *testing.T, p *pod, id, key string, programs http.HandlerFunc, place ...Place) *computer {
	t.Helper()
	hello := Message{Key: key}
	if len(place) > 0 {
		hello.Help = place[0]
	}
	return newComputerWith(t, p, id, hello, programs)
}

// newComputerForOthers has an owner who lets other people in too.
func newComputerForOthers(t *testing.T, p *pod, key string, programs http.HandlerFunc, place Place) *computer {
	t.Helper()
	return newComputerWith(t, p, home, Message{Key: key, Help: place, HelpOthers: true}, programs)
}

func newComputerWith(t *testing.T, p *pod, id string, hello Message, programs http.HandlerFunc) *computer {
	t.Helper()
	ws, _, err := dial(t, p, id)
	if err != nil {
		t.Fatal(err)
	}
	ws.SetReadLimit(MaxBinary)
	c := &computer{ws: ws, quiet: make(chan struct{}), moved: make(chan struct{}), ended: make(chan struct{})}
	t.Cleanup(func() { _ = ws.CloseNow() })
	hello.Kind, hello.Version = Hello, "0.2.0"
	c.say(t, hello)
	_, raw, err := ws.Read(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	m, err := Read(raw)
	if err != nil || m.Kind != Welcome {
		t.Fatalf("instead of a welcome: %s, %v", raw, err)
	}
	c.key = m.Key
	go func() {
		alive, _ := json.Marshal(Message{Kind: Alive})
		for every := time.NewTicker(p.of(SignEvery)); ; <-every.C {
			select {
			case <-c.quiet:
				return
			default:
			}
			if ws.Write(context.Background(), websocket.MessageText, alive) != nil {
				return
			}
		}
	}()
	//nolint:staticcheck // one connection, and no listener
	go (&http2.Server{MaxConcurrentStreams: mostOnLine + ownAtOnce + helpAtOnce, MaxUploadBufferPerConnection: 64 << 20, MaxUploadBufferPerStream: perAnswer}).
		ServeConn(c, &http2.ServeConnOpts{Handler: programs})
	eventually(t, "the line", func() bool {
		l := p.lineOf(id)
		return l != nil && l.number >= m.Number
	})
	return c
}

func (p *pod) line() *held { return p.lineOf(home) }

func (p *pod) lineOf(id string) *held {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.lines[id]
}

func ask(method, target string, body io.Reader) *http.Request {
	r, err := http.NewRequest(method, "http://x"+target, body)
	if err != nil {
		panic(err)
	}
	return r
}

// do sends a request and reads the whole answer.
func (p *pod) do(t *testing.T, id string, r *http.Request) (string, error) {
	t.Helper()
	resp, err := p.Do(t.Context(), home, id, r)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(resp.Body)
	return string(b), err
}

func echo(w http.ResponseWriter, r *http.Request) { _, _ = io.Copy(w, r.Body) }

func TestWhoGetsNoLine(t *testing.T) {
	t.Parallel()
	p := newPod(t, &table{})
	for want, id := range map[int]string{
		http.StatusUnauthorized:       "2" + home[1:],
		http.StatusServiceUnavailable: strings.Repeat("0", 8) + home[8:],
	} {
		if _, resp, err := dial(t, p, id); err == nil || resp == nil || resp.StatusCode != want {
			t.Errorf("%s: %+v, %v, want %d", id, resp, err, want)
		}
	}
	resp, err := http.Get(p.url + Path)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("without the subprotocol: %s", resp.Status)
	}

	for name, c := range map[string]struct {
		kind  websocket.MessageType
		first string
		why   string
	}{
		"no hello":             {websocket.MessageText, `{"t":"alive"}`, ByeWords},
		"a word of nobody":     {websocket.MessageText, `{"t":"order"}`, ByeWords},
		"bytes":                {websocket.MessageBinary, `{"t":"hello","version":"1"}`, ByeWords},
		"a key that is spent":  {websocket.MessageText, `{"t":"hello","version":"1","key":"` + strings.Repeat("x", keyLetters) + `"}`, ByeKey},
		"nothing for too long": {why: ""},
	} {
		t.Run(name, func(t *testing.T) {
			ws, _, err := dial(t, p, home)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = ws.CloseNow() }()
			if c.first != "" {
				if err := ws.Write(t.Context(), c.kind, []byte(c.first)); err != nil {
					t.Fatal(err)
				}
			}
			ctx, cancel := context.WithTimeout(t.Context(), soon)
			defer cancel()
			_, raw, err := ws.Read(ctx)
			if ctx.Err() != nil {
				t.Fatal("it is not closed")
			}
			if m, _ := Read(raw); m.Why != c.why || (err == nil) != (c.why != "") {
				t.Errorf("%s, %v", raw, err)
			}
			if p.Alive(home) {
				t.Error("it has a line")
			}
		})
	}
}

func TestARequestGoesThroughAsItIs(t *testing.T) {
	t.Parallel()
	p := newPod(t, &table{})
	c := newComputer(t, p, "", func(w http.ResponseWriter, r *http.Request) {
		switch path := strings.TrimPrefix(r.RequestURI, "/v1/runs/"+run+"/http"); path {
		case "/no-run":
			w.Header().Set(sayHeader, "no-run")
			w.WriteHeader(http.StatusNotFound)
		case "/program":
			w.Header().Set(sayHeader, "program")
			w.WriteHeader(http.StatusBadGateway)
		case "/reset":
			panic(http.ErrAbortHandler)
		case "/half":
			w.Header().Set("Content-Length", "10")
			_, _ = io.WriteString(w, "half")
			_ = http.NewResponseController(w).Flush()
			panic(http.ErrAbortHandler)
		default:
			b, _ := io.ReadAll(r.Body)
			w.WriteHeader(http.StatusTeapot)
			_, _ = fmt.Fprintf(w, "%s %s %s %d %v %s", r.Method, path, r.Host, r.ContentLength, r.Header, b)
		}
	})
	r := ask("PATCH", "/a%2Fb//c?d=%20&e=ä \"<x>`#&f[]=|{}", strings.NewReader("hello"))
	r.URL.RawQuery, r.URL.Fragment = "d=%20&e=ä \"<x>`#&f[]=|{}", ""
	r.Header = http.Header{"X-Mine": {"1", "2"}, "Connection": {"x-hop"}, "X-Hop": {"3"}, "Te": {"trailers"}, "Upgrade": {"websocket"}, "Expect": {"100-continue"}}
	want := `PATCH /a%2Fb//c?d=%20&e=%C3%A4%20%22%3Cx%3E%60%23&f[]=|{} localhost 5 map[Content-Length:[5] X-Mine:[1 2]] hello`
	if got, err := p.do(t, run, r); err != nil || got != want {
		t.Errorf("%s\nwant\n%s\n%v", got, want, err)
	}
	for path, want := range map[string]error{"/no-run": ErrNoRun, "/program": ErrProgram, "/reset": ErrProgram, "/half": io.ErrUnexpectedEOF} {
		if got, err := p.do(t, run, ask("GET", path, nil)); err == nil || !errors.Is(err, want) && path != "/half" {
			t.Errorf("%s: %q, %v, want %v", path, got, err, want)
		}
	}
	// Whose own body breaks off hears that, and no word against the program.
	mine := errors.New("mine")
	body := io.MultiReader(strings.NewReader("x"), errReader{mine})
	if _, err := p.do(t, run, ask("POST", "/", body)); !errors.Is(err, mine) {
		t.Errorf("a body that breaks off: %v", err)
	}
	if _, err := p.do(t, run, ask("GET", "/", nil)); err != nil || c.ws.Ping(t.Context()) != nil {
		t.Errorf("after all of that the line is broken: %v", err)
	}
	l := p.line()
	eventually(t, "every place to be free", func() bool {
		l.mu.Lock()
		defer l.mu.Unlock()
		return l.all == 0 && len(l.runs) == 0
	})
}

type errReader struct{ err error }

func (r errReader) Read([]byte) (int, error) { return 0, r.err }

func TestOnlySoManyAtOnce(t *testing.T) {
	t.Parallel()
	p := newPod(t, &table{})
	newComputer(t, p, "", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "x")
		_ = http.NewResponseController(w).Flush()
		<-r.Context().Done()
	})
	var open []*http.Response
	for i := range mostOnLine {
		id := fmt.Sprintf("%032x", i/AtOnce)
		resp, err := p.Do(t.Context(), home, id, ask("GET", "/", nil))
		if err != nil {
			t.Fatalf("request %d: %v", i, err)
		}
		open = append(open, resp)
		if i == AtOnce-1 {
			if _, err := p.Do(t.Context(), home, id, ask("GET", "/", nil)); !errors.Is(err, ErrBusy) {
				t.Errorf("one more for this run: %v", err)
			}
		}
	}
	if _, err := p.Do(t.Context(), home, run, ask("GET", "/", nil)); !errors.Is(err, ErrBusy) {
		t.Errorf("one more for this computer: %v", err)
	}
	_ = open[0].Body.Close()
	resp, err := p.Do(t.Context(), home, run, ask("GET", "/", nil))
	if err != nil {
		t.Fatalf("after one is done: %v", err)
	}
	for _, resp := range append(open, resp) {
		_ = resp.Body.Close()
	}
}

// The phone of the owner has every place that it can get, and then the customers do.
func TestTheOwnDevicesTakeNoPlaceOfACustomer(t *testing.T) {
	t.Parallel()
	for _, first := range []string{"the phone", "the customers"} {
		t.Run(first+" first", func(t *testing.T) {
			t.Parallel()
			p := newPod(t, &table{})
			newComputer(t, p, "", func(w http.ResponseWriter, r *http.Request) {
				_ = http.NewResponseController(w).Flush()
				<-r.Context().Done()
			})
			fill := func(who string, most int, id func(i int) string) (last *http.Response) {
				for i := range most {
					resp, err := p.Do(t.Context(), home, id(i), ask("GET", "/", nil))
					if err != nil {
						t.Fatalf("%s, request %d: %v", who, i, err)
					}
					last = resp
				}
				if _, err := p.Do(t.Context(), home, id(most), ask("GET", "/", nil)); !errors.Is(err, ErrBusy) {
					t.Errorf("%s, one more: %v", who, err)
				}
				return last
			}
			phone := func() *http.Response { return fill("the phone", ownAtOnce, func(int) string { return OwnDevices }) }
			customers := func() *http.Response {
				return fill("the customers", mostOnLine, func(i int) string { return fmt.Sprintf("%032x", i/AtOnce) })
			}
			if first == "the phone" {
				phone()
				customers()
			} else {
				_ = customers().Body.Close()
				phone()
				if _, err := p.Do(t.Context(), home, run, ask("GET", "/", nil)); err != nil {
					t.Errorf("a place of a customer that is free again: %v", err)
				}
			}
		})
	}
}

// 8 MB answers that nobody reads, and requests that no program reads, are nobody else's matter.
func TestASlowOneHoldsUpNobody(t *testing.T) {
	t.Parallel()
	p := newPod(t, &table{})
	large := bytes.Repeat([]byte("x"), 8<<20)
	let := make(chan struct{})
	newComputer(t, p, "", func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/large"):
			_, _ = w.Write(large)
		case strings.HasSuffix(r.URL.Path, "/deaf"):
			w.WriteHeader(http.StatusOK)
			_ = http.NewResponseController(w).Flush()
			<-let
			echo(w, r)
		default:
			echo(w, r)
		}
	})
	var slow []*http.Response
	for i := range 2 * AtOnce {
		id, r := run, ask("GET", "/large", nil)
		if i >= AtOnce {
			id, r = strings.Repeat("a", 32), ask("POST", "/deaf", bytes.NewReader(large))
		}
		resp, err := p.Do(t.Context(), home, id, r)
		if err != nil {
			t.Fatal(err)
		}
		slow = append(slow, resp)
	}
	begin := time.Now()
	for range 200 {
		if got, err := p.do(t, strings.Repeat("b", 32), ask("POST", "/", strings.NewReader("quick"))); err != nil || got != "quick" {
			t.Fatalf("%q, %v", got, err)
		}
	}
	if took := time.Since(begin); took > 10*time.Second {
		t.Errorf("200 quick requests took %v", took)
	}
	close(let)
	var all sync.WaitGroup
	for _, resp := range slow {
		all.Go(func() {
			if n, err := io.Copy(io.Discard, resp.Body); err != nil || n != int64(len(large)) {
				t.Errorf("a slow one got %d bytes, %v", n, err)
			}
		})
	}
	all.Wait()
}

func TestAComputerThatIsGone(t *testing.T) {
	t.Parallel()
	for name, leave := range map[string]func(c *computer){
		"cut":    func(c *computer) { _ = c.ws.CloseNow() },
		"silent": func(c *computer) { close(c.quiet) },
	} {
		t.Run(name, func(t *testing.T) {
			p := newPod(t, &table{})
			arrived := make(chan struct{}, 1)
			c := newComputer(t, p, "", func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "/half") {
					_, _ = io.WriteString(w, "half")
					_ = http.NewResponseController(w).Flush()
				} else {
					arrived <- struct{}{}
				}
				<-r.Context().Done()
			})
			half, err := p.Do(t.Context(), home, run, ask("GET", "/half", nil))
			if err != nil {
				t.Fatal(err)
			}
			failed := make(chan error, 1)
			go func() {
				// The customer has not sent all of it, and does not go on.
				body, _ := io.Pipe()
				_, err := p.Do(context.Background(), home, run, ask("POST", "/", body))
				failed <- err
			}()
			<-arrived
			begin := time.Now()
			leave(c)
			select {
			case err := <-failed:
				if !errors.Is(err, ErrGone) {
					t.Errorf("the one without an answer: %v", err)
				}
			case <-time.After(soon):
				t.Fatal("the one without an answer waits")
			}
			if b, err := io.ReadAll(half.Body); err == nil {
				t.Errorf("half of an answer looks whole: %q", b)
			}
			// A silent one is gone after 6 s of the contract.
			if took := time.Since(begin); name == "silent" && (took < p.of(3*time.Second) || took > p.of(60*time.Second)) {
				t.Errorf("gone after %v", took)
			}
			// It was there a moment ago, so only a pod that is new waits for it.
			p.began = time.Now().Add(-time.Hour)
			begin = time.Now()
			if _, err := p.do(t, run, ask("GET", "/", nil)); !errors.Is(err, ErrGone) || time.Since(begin) > p.of(5*time.Second) {
				t.Errorf("afterwards: %v after %v", err, time.Since(begin))
			}
			if p.Alive(home) {
				t.Error("it is there")
			}
		})
	}
}

func TestTheNewestLineCounts(t *testing.T) {
	t.Parallel()
	n := &table{}
	p := newPod(t, n)
	first := newComputer(t, p, "", says("first"))
	// A program that has just started, or another one with the same credential.
	second := newComputer(t, p, "", says("second"))
	if why := first.overWith(t); why != ByeReplaced {
		t.Errorf("the first line ended with %q", why)
	}
	if got, err := p.do(t, run, ask("GET", "/", nil)); got != "second" {
		t.Errorf("%q, %v", got, err)
	}
	// The key of the first is worth nothing any more, and the second one stays.
	if _, _, err := n.Take(t.Context(), home, first.key); !errors.Is(err, ErrKey) {
		t.Errorf("an old key: %v", err)
	}
	// An older number that comes late does not take the place of a newer one.
	late := &held{s: p.Server, id: home, number: 1, gone: make(chan struct{})}
	if p.put(late) {
		t.Error("an old number has taken the line")
	}
	if got, err := p.do(t, run, ask("GET", "/", nil)); got != "second" {
		t.Errorf("%q, %v", got, err)
	}
	second.say(t, Message{Kind: Hello, Version: "again"})
	if why := second.overWith(t); why != ByeWords {
		t.Errorf("a word that has no place there ends it with %q", why)
	}
}

// A running program opens a second line beside the first when its owner switches the help with signing in: no request
// of a customer ends with that. When it comes back without such a change, its first line is dead, and they end at once.
func TestAProgramThatComesBack(t *testing.T) {
	for name, c := range map[string]struct {
		before, after Place
		stays         bool
	}{
		"help is switched on":             {"", itsPlace, true},
		"help is switched off":            {itsPlace, "", true},
		"help is switched off and on":     {itsPlace, "ffeeddccbbaa99887766554433221100", true},
		"the network was gone":            {"", "", false},
		"the network was gone, with help": {itsPlace, itsPlace, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := newPod(t, &table{})
			let := make(chan struct{})
			first := newComputer(t, p, "", func(w http.ResponseWriter, r *http.Request) {
				select {
				case <-let:
					_, _ = io.WriteString(w, "first")
				case <-r.Context().Done():
				}
			}, c.before)
			long := p.longOne(t)
			begin := time.Now()
			newComputer(t, p, first.key, says("second"), c.after)
			if c.stays {
				eventually(t, "the old line to take nothing new", func() bool { return !p.Helps(string(c.before)) })
				if got, err := p.do(t, run, ask("GET", "/", nil)); got != "second" {
					t.Errorf("a new request: %q, %v", got, err)
				}
				select {
				case <-first.ended:
					t.Error("the old line has ended before its last request")
				default:
				}
				close(let)
			}
			want := "first<nil>"
			if !c.stays {
				want = fmt.Sprint(ErrGone)
			}
			if got := <-long; got != want {
				t.Errorf("the one that was open: %s, want %s", got, want)
			}
			if took := time.Since(begin); took > p.of(MoveWithin)/2 {
				t.Errorf("it took %v", took)
			}
			if why := first.overWith(t); why != ByeReplaced {
				t.Errorf("the old line ended with %q", why)
			}
			if got := p.Helps(string(c.after)); got != (c.after != "") {
				t.Errorf("it helps: %v", got)
			}
		})
	}
}

// longOne sends a request that stays open, and returns when it is on the line.
func (p *pod) longOne(t *testing.T) (ended chan string) {
	t.Helper()
	ended = make(chan string, 1)
	go func() {
		got, err := p.do(t, run, ask("GET", "/", nil))
		ended <- fmt.Sprint(got, err)
	}()
	eventually(t, "the long request", func() bool {
		l := p.line()
		l.mu.Lock()
		defer l.mu.Unlock()
		return l.all == 1
	})
	return ended
}

// deaf is a database that gives numbers, and then does not answer any more.
type deaf struct{ *table }

func (deaf) Sign(context.Context, string, uint64) (bool, error) { return false, errors.New("away") }

// An old line does not stay for a request that never ends, also when no database says that there is a newer one.
// The computer was set up again, and the program from before still has its line.
func TestALineEndsWithItsKey(t *testing.T) {
	t.Parallel()
	of := &computers{}
	p := newPodWith(t, &table{}, of)
	c := newComputer(t, p, "", echo)
	of.says(errors.New("nobody can say"))
	time.Sleep(p.of(askEvery + askEvery/2))
	if !p.Alive(home) {
		t.Fatal("it ends although nobody has said that its key counts no more")
	}
	of.says(providerauth.ErrInvalid)
	if why := c.overWith(t); why != "" || p.Alive(home) {
		t.Errorf("%q, %v", why, p.Alive(home))
	}
}

func TestAnOldLineHasItsTime(t *testing.T) {
	t.Parallel()
	p := newPod(t, deaf{&table{}})
	first := newComputer(t, p, "", func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	long := p.longOne(t)
	begin := time.Now()
	newComputer(t, p, first.key, says("second"), itsPlace)
	if why := first.overWith(t); why != ByeReplaced {
		t.Errorf("the old line ended with %q", why)
	}
	if took := time.Since(begin); took < p.of(MoveWithin)-time.Second || took > 3*p.of(MoveWithin) {
		t.Errorf("it ended after %v", took)
	}
	if got := <-long; got != fmt.Sprint(ErrGone) {
		t.Errorf("its request: %s", got)
	}
}

// One pod stops, the next one is there: docs/contracts/line-v1.md, section 6.
func TestANewVersionOfOurs(t *testing.T) {
	t.Parallel()
	n := &table{}
	old := newPod(t, n)
	let := make(chan struct{})
	programs := func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/long") {
			<-let
		}
		_, _ = io.WriteString(w, "done")
	}
	first := newComputer(t, old, "", programs)
	long := make(chan string, 1)
	go func() {
		got, err := old.do(t, run, ask("GET", "/long", nil))
		long <- fmt.Sprint(got, err)
	}()
	eventually(t, "the long request", func() bool {
		l := old.line()
		l.mu.Lock()
		defer l.mu.Unlock()
		return l.all == 1
	})

	fresh := newPod(t, n)
	old.stop()
	<-first.moved
	if _, resp, err := dial(t, old, home); err == nil || resp == nil || resp.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("the old pod takes a line: %+v, %v", resp, err)
	}
	// What the edge still sends to the old pod is answered, and what reaches the new one before the computer waits.
	if got, err := old.do(t, run, ask("GET", "/", nil)); got != "done" {
		t.Errorf("a late one at the old pod: %q, %v", got, err)
	}
	early := make(chan string, 1)
	go func() {
		got, err := fresh.do(t, run, ask("GET", "/", nil))
		early <- fmt.Sprint(got, err)
	}()
	if _, err := fresh.Do(t.Context(), "somebody else", run, ask("GET", "/", nil)); !errors.Is(err, ErrGone) {
		t.Errorf("a computer that nobody knows: %v", err)
	}
	select {
	case got := <-early:
		t.Errorf("without a computer: %s", got)
	case <-time.After(fresh.of(time.Second)):
	}
	second := newComputer(t, fresh, first.key, programs)
	if got := <-early; got != "done<nil>" {
		t.Errorf("the one that has waited: %s", got)
	}
	// The old line is written down once more, hears of the new one, and ends with its last request.
	eventually(t, "the old line to take nothing new", func() bool { return !old.Alive(home) })
	select {
	case <-first.ended:
		t.Error("the old line has ended before its last request")
	default:
	}
	close(let)
	if got := <-long; got != "done<nil>" {
		t.Errorf("the one that was open: %s", got)
	}
	if why := first.overWith(t); why != ByeReplaced {
		t.Errorf("the old line ended with %q", why)
	}
	if got, err := fresh.do(t, run, ask("GET", "/", nil)); got != "done" {
		t.Errorf("%q, %v", got, err)
	}

	// Without another pod that takes it, a line serves to the end and is closed without a bye.
	fresh.stop()
	<-second.moved
	if why := second.overWith(t); why != "" {
		t.Errorf("the last line ended with %q", why)
	}
}

func TestAwaitIsOnlyForANewPod(t *testing.T) {
	t.Parallel()
	n := &table{seen: time.Now()}
	p := newPod(t, n)
	begin := time.Now()
	if p.Await(t.Context(), home) || time.Since(begin) < p.of(awaitAtMost) {
		t.Errorf("a computer that does not come: after %v", time.Since(begin))
	}
	n.seen = time.Now().Add(-2 * seenWithin)
	begin = time.Now()
	if p.Await(t.Context(), home, home) || time.Since(begin) > p.of(awaitAtMost)/2 {
		t.Errorf("a computer that was not there: after %v", time.Since(begin))
	}
}

var _ net.Conn = (*computer)(nil)

func TestCleanQuery(t *testing.T) {
	for _, q := range []string{"", "a=b&c", "%zz=[x]|{y}^\\'(~)*;:@/?+$,!"} {
		if got := cleanQuery(q); got != q {
			t.Errorf("%q became %q", q, got)
		}
		if _, err := url.ParseRequestURI("/?" + cleanQuery(q+" \x00\xff")); err != nil {
			t.Error(err)
		}
	}
}
