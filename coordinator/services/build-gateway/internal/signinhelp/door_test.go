package signinhelp

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/line"
	sharedserver "github.com/iogrid/iogrid/coordinator/shared/server"
)

// Both ends with a real line between them are tested in cmd/program-gateway.

const (
	place   = "00112233445566778899aabbccddeeff"
	address = "203.0.113.7"
	soon    = 20 * time.Second
)

// mac is a made-up one at the end of a line.
type mac struct {
	line.Lines
	mu    sync.Mutex
	asked []string
	says  func(ctx context.Context) (*http.Response, error)
}

func (m *mac) Helps(p string) bool { return p == place }

func (m *mac) Help(ctx context.Context, place, what string, question []byte) (*http.Response, error) {
	m.mu.Lock()
	m.asked = append(m.asked, place+" "+what+" "+string(question))
	m.mu.Unlock()
	return m.says(ctx)
}

func says(status int, kind, body string) func(context.Context) (*http.Response, error) {
	return func(context.Context) (*http.Response, error) {
		h := http.Header{"Content-Type": {kind}, "X-Mac": {"its-own"}, "Set-Cookie": {"a=b"}}
		return &http.Response{StatusCode: status, Header: h, Body: io.NopCloser(strings.NewReader(body))}, nil
	}
}

func no(err error) func(context.Context) (*http.Response, error) {
	return func(context.Context) (*http.Response, error) { return nil, err }
}

type world struct {
	*mac
	door *Door
	url  string
	log  bytes.Buffer
}

func newWorld(t *testing.T, says func(context.Context) (*http.Response, error)) *world {
	t.Helper()
	w := &world{mac: &mac{says: says}}
	w.door = New(slog.New(slog.NewJSONHandler(&w.log, nil)), w.mac, nil, Passes{}, nil)
	srv := httptest.NewServer(behindTheServer(w.door.Mount))
	t.Cleanup(srv.Close)
	w.url = srv.URL + "/v1/sign-in-help/"
	return w
}

// behindTheServer has the limits that program-gateway puts before its doors.
func behindTheServer(mount func(chi.Router)) http.Handler {
	r := chi.NewRouter()
	r.Use(sharedserver.BodyWithin(20*time.Second), sharedserver.BodySize(LargerBodies))
	mount(r)
	return r
}

func (w *world) ask(t *testing.T, what, question string) (int, string, http.Header) {
	t.Helper()
	r, err := http.NewRequestWithContext(t.Context(), http.MethodPost, w.url+place+"/"+what, strings.NewReader(question))
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Set("X-Forwarded-For", address)
	resp, err := (&http.Client{Timeout: soon}).Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, string(b), resp.Header
}

func said(code string) string {
	return `{"error": {"code": "` + code + `", "message": "A sentence."}, "more": 1}`
}

func TestOnlyWhatTheContractHasComesThrough(t *testing.T) {
	const octets = "application/octet-stream"
	sealed := "IOGRIDH1\x00\xff\r\n" + strings.Repeat("\x01", maxAnswer-12)
	broken := func(context.Context) (*http.Response, error) {
		r, _ := says(200, octets, "")(t.Context())
		r.Body = io.NopCloser(io.MultiReader(strings.NewReader("half"), errReader{}))
		return r, nil
	}
	for name, c := range map[string]struct {
		what   string
		mac    func(context.Context) (*http.Response, error)
		status int
		code   string // of a refusal
		body   string // "": a refusal of ours
	}{
		"an answer":                {"ask", says(200, octets, sealed), 200, "", sealed},
		"a yes":                    {"join", says(200, words+"; charset=utf-8", `{"v":1, "sig":"x"}`), 200, "", `{"v":1, "sig":"x"}`},
		"not let in":               {"ask", says(403, words, said("not_let_in")), 403, "not_let_in", said("not_let_in")},
		"the clock":                {"ask", says(409, words, said("clock")), 409, "clock", said("clock")},
		"off":                      {"join", says(423, words, said("off")), 423, "off", said("off")},
		"its macOS":                {"ask", says(426, words, said("macos")), 426, "macos", said("macos")},
		"enough for the Mac":       {"ask", says(429, words, said("enough")), 429, "enough", said("enough")},
		"it cannot read it":        {"ask", says(400, words, said("bad_question")), 400, "bad_question", said("bad_question")},
		"it could not":             {"ask", says(502, words, said("mac_failed")), 502, "mac_failed", said("mac_failed")},
		"no Mac":                   {"ask", no(line.ErrGone), 503, "mac_gone", ""},
		"enough for the line":      {"ask", no(line.ErrBusy), 429, "enough", ""},
		"it breaks off":            {"ask", no(line.ErrProgram), 502, "mac_failed", ""},
		"it takes too long":        {"ask", no(context.DeadlineExceeded), 502, "mac_failed", ""},
		"half an answer":           {"ask", broken, 502, "mac_failed", ""},
		"one byte more":            {"ask", says(200, octets, sealed+"x"), 502, "mac_failed", ""},
		"words for an answer":      {"ask", says(200, words, "{}"), 502, "mac_failed", ""},
		"an answer for a yes":      {"join", says(200, octets, "x"), 502, "mac_failed", ""},
		"a page":                   {"ask", says(200, "text/html", "<script>"), 502, "mac_failed", ""},
		"another status":           {"ask", says(201, octets, sealed), 502, "mac_failed", ""},
		"a way to somewhere":       {"ask", says(302, words, said("off")), 502, "mac_failed", ""},
		"our own refusal":          {"ask", says(503, words, said("mac_gone")), 502, "mac_failed", ""},
		"a code of another status": {"ask", says(403, words, said("off")), 502, "mac_failed", ""},
		"a code of nobody":         {"ask", says(403, words, said("why")), 502, "mac_failed", ""},
		"a refusal without a code": {"ask", says(403, words, "{}"), 502, "mac_failed", ""},
		"a refusal that is none":   {"ask", says(403, "text/plain", said("not_let_in")), 502, "mac_failed", ""},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t, c.mac)
			status, body, h := w.ask(t, c.what, `{"v": 1}`)
			if status != c.status || c.body != "" && body != c.body {
				t.Errorf("%d %.100q, want %d %.100q", status, body, c.status, c.body)
			}
			if c.body == "" && !strings.HasPrefix(body, `{"error":{"code":"`+c.code+`","message":"`) {
				t.Errorf("%s, want %s", body, c.code)
			}
			want := words
			if c.status == 200 {
				want = kinds[c.what]
			}
			if h.Get("Content-Type") != want || h.Get("Cache-Control") != "no-store" || h.Get("X-Mac")+h.Get("Set-Cookie") != "" {
				t.Errorf("%v", h)
			}
			if len(w.asked) != 1 || w.asked[0] != place+" "+c.what+` {"v": 1}` {
				t.Errorf("the Mac was asked %q", w.asked)
			}
			ended := c.code
			if ended == "" {
				ended = "answered"
			}
			if got := w.log.String(); strings.Count(got, "\n") != 1 || !strings.Contains(got, `"ended":"`+ended+`"}`) {
				t.Errorf("the log: %s", got)
			}
		})
	}
}

type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, errors.New("cut") }

func TestAQuestionThatIsNone(t *testing.T) {
	w := newWorld(t, says(200, words, "{}"))
	if status, _, _ := w.ask(t, "join", strings.Repeat("x", maxQuestion)); status != 200 {
		t.Errorf("1 KB: %d", status)
	}
	if status, body, _ := w.ask(t, "join", strings.Repeat("x", maxQuestion+1)); status != 413 || !strings.Contains(body, `"bad_question"`) {
		t.Errorf("one byte more: %d %s", status, body)
	}
	for _, path := range []string{place, place + "/", place + "/list", place + "/ask/", "ask"} {
		resp, err := http.Post(w.url+path, words, strings.NewReader("{}"))
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != 404 {
			t.Errorf("%s: %d", path, resp.StatusCode)
		}
	}
	resp, err := http.Get(w.url + place + "/ask")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != 405 {
		t.Errorf("GET: %d", resp.StatusCode)
	}
	if len(w.asked) != 1 {
		t.Errorf("the Mac was asked %d times", len(w.asked))
	}
}

// pipes are connections in memory, so that the clock of synctest is that of the server.
type pipes chan net.Conn

func (p pipes) Accept() (net.Conn, error) {
	if conn, ok := <-p; ok {
		return conn, nil
	}
	return nil, net.ErrClosed
}
func (p pipes) Close() error { close(p); return nil }
func (pipes) Addr() net.Addr { return &net.TCPAddr{} }

// connect returns a connection to a server with these routes, in a bubble of synctest.
func connect(t *testing.T, mount func(chi.Router)) (net.Conn, *bufio.Reader) {
	t.Helper()
	srv, ends := &http.Server{Handler: behindTheServer(mount)}, make(pipes) //nolint:gosec // a server of this test
	go func() { _ = srv.Serve(ends) }()
	conn, its := net.Pipe()
	ends <- its
	t.Cleanup(func() {
		_, _ = conn.Close(), srv.Close()
		time.Sleep(time.Minute) // for what the server still has to end
	})
	return conn, bufio.NewReader(conn)
}

// Whoever sends a part and then nothing is answered, and his connection closed, when the time for a question is
// over. It does not matter why he is refused.
func TestWhoStopsInTheMiddle(t *testing.T) {
	const pieces = "Transfer-Encoding: chunked"
	long := strings.Repeat("x", maxQuestion+1)
	for name, c := range map[string]struct {
		door, how, sent string
		status          int
		code            string
	}{
		"nothing comes":                {"", "Content-Length: 10", "", 408, "bad_question"},
		"it breaks off":                {"", "Content-Length: 400", "half", 408, "bad_question"},
		"too long":                     {"", "Content-Length: 2000", long, 413, "bad_question"},
		"far too long":                 {"", "Content-Length: 1000000", long, 413, "bad_question"},
		"too long, and it asked first": {"", "Content-Length: 2000\r\nExpect: 100-continue", long, 413, "bad_question"},
		"pieces without an end":        {"", pieces, "4\r\nhalf\r\n", 408, "bad_question"},
		"too many pieces":              {"", pieces, "401\r\n" + long + "\r\n", 413, "bad_question"},
		"half a piece":                 {"", pieces, "400\r\nhalf", 408, "bad_question"},
		"over the limit":               {"full", "Content-Length: 400", "half", 429, "enough"},
		"over the limit, too long":     {"full", "Content-Length: 2000", long, 429, "enough"},
		"over the limit, in pieces":    {"full", pieces, "4\r\nhalf\r\n", 429, "enough"},
		"switched off":                 {"off", "Content-Length: 2000", long, 503, "mac_gone"},
		"switched off, in pieces":      {"off", pieces, "4\r\nhalf\r\n", 503, "mac_gone"},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				d := New(slog.New(slog.DiscardHandler), &mac{says: no(line.ErrGone)}, nil, Passes{}, nil)
				mount := d.Mount
				switch c.door {
				case "full":
					for range mostOfOne {
						d.limit.allow(sharedserver.Caller(address))
					}
				case "off":
					mount = Off
				}
				conn, from := connect(t, mount)
				begin := time.Now()
				_ = conn.SetReadDeadline(begin.Add(time.Minute))
				go func() {
					_, _ = fmt.Fprintf(conn, "POST /v1/sign-in-help/%s/ask HTTP/1.1\r\nHost: x\r\nX-Forwarded-For: %s\r\n%s\r\n\r\n%s", place, address, c.how, c.sent)
				}()
				resp, err := http.ReadResponse(from, nil)
				if err == nil && resp.StatusCode == http.StatusContinue {
					resp, err = http.ReadResponse(from, nil)
				}
				if err != nil {
					t.Fatalf("no answer after %v: %v", time.Since(begin), err)
				}
				body, err := io.ReadAll(resp.Body)
				if err != nil || resp.StatusCode != c.status || !strings.Contains(string(body), `"code":"`+c.code+`"`) {
					t.Errorf("%d %s, %v, want %d %s", resp.StatusCode, body, err, c.status, c.code)
				}
				_, err = from.ReadByte()
				if took := time.Since(begin); !errors.Is(err, io.EOF) || took > questionWithin+time.Second {
					t.Errorf("the connection after %v: %v", took, err)
				}
			})
		})
	}
}

// The time for a question is not that of the Mac, and the connection is good for the next one.
func TestTheMacHasATimeOfItsOwn(t *testing.T) {
	for name, question := range map[string]string{
		"in one":    "Content-Length: 4\r\n\r\nslow",
		"in pieces": "Transfer-Encoding: chunked\r\n\r\n4\r\nslow\r\n0\r\n\r\n",
		"empty":     "Content-Length: 0\r\n\r\n",
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				d := New(slog.New(slog.DiscardHandler), &mac{says: func(ctx context.Context) (*http.Response, error) {
					select {
					case <-time.After(answerWithin - time.Second):
						return says(200, words, "{}")(ctx)
					case <-ctx.Done():
						return nil, ctx.Err()
					}
				}}, nil, Passes{}, nil)
				conn, from := connect(t, d.Mount)
				for i := range 2 {
					go func() {
						_, _ = fmt.Fprintf(conn, "POST /v1/sign-in-help/%s/join HTTP/1.1\r\nHost: x\r\n%s", place, question)
					}()
					resp, err := http.ReadResponse(from, nil)
					if err != nil {
						t.Fatalf("question %d: %v", i, err)
					}
					if body, err := io.ReadAll(resp.Body); err != nil || resp.StatusCode != 200 || string(body) != "{}" {
						t.Errorf("question %d: %d %s, %v", i, resp.StatusCode, body, err)
					}
				}
			})
		})
	}
}

// Whoever guesses places, from however many addresses, shuts out nobody whose Mac is there.
func TestGuessesCountApart(t *testing.T) {
	w := newWorld(t, says(200, words, "{}"))
	for i := range mostInAll {
		w.door.guesses.allow(fmt.Sprint(i))
	}
	resp, err := http.Post(w.url+"ffeeddccbbaa99887766554433221100/join", words, strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != 429 {
		t.Errorf("one more guess: %d", resp.StatusCode)
	}
	if status, body, _ := w.ask(t, "join", "{}"); status != 200 {
		t.Errorf("a question to a Mac that is there: %d %s", status, body)
	}
}

// Whoever hangs up does not take his question back on the line.
func TestTheQuestionGoesOnWithoutTheIPhone(t *testing.T) {
	asked, let, ended := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	w := newWorld(t, func(ctx context.Context) (*http.Response, error) {
		close(asked)
		<-let
		ended <- ctx.Err()
		if until, ok := ctx.Deadline(); !ok || time.Until(until) > answerWithin {
			t.Error("it may take for ever")
		}
		return nil, line.ErrGone
	})
	ctx, hangUp := context.WithCancel(t.Context())
	gone := make(chan struct{})
	go func() {
		defer close(gone)
		r, _ := http.NewRequestWithContext(ctx, http.MethodPost, w.url+place+"/ask", strings.NewReader("{}"))
		if resp, err := http.DefaultClient.Do(r); err == nil {
			_ = resp.Body.Close()
			t.Error("it did not hang up")
		}
	}()
	<-asked
	hangUp()
	<-gone
	time.Sleep(200 * time.Millisecond) // so that the server has heard of it
	close(let)
	if err := <-ended; err != nil {
		t.Errorf("the question ended with the iPhone: %v", err)
	}
}

func TestTheLimits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var l limiter
		come := func(who string, times int) (in int) {
			for range times {
				if ok, _ := l.allow(who); ok {
					in++
				}
			}
			return in
		}
		if got := come("a", mostOfOne+50); got != mostOfOne {
			t.Errorf("one address: %d", got)
		}
		if got := come("", mostOfUnknown+50); got != mostOfUnknown {
			t.Errorf("all that we do not know: %d", got)
		}
		// A flood from everywhere: only so many get in, and no more addresses than that are in memory.
		in := mostOfOne + mostOfUnknown
		for i := range 2 * mostInAll {
			in += come(fmt.Sprint(i), 1)
		}
		if in != mostInAll || len(l.count) > mostInAll {
			t.Errorf("%d in all, %d addresses", in, len(l.count))
		}
		if ok, first := l.allow("b"); ok || first {
			t.Errorf("%v, and the log was told twice: %v", ok, first)
		}
		time.Sleep(time.Minute)
		synctest.Wait()
		if l.count != nil {
			t.Error("the addresses are still there after the minute")
		}
		if ok, _ := l.allow("a"); !ok {
			t.Error("the next minute does not begin")
		}
		time.Sleep(2 * time.Minute)
	})
}

func TestOneAddressIsTheOneThatTheEdgeSaw(t *testing.T) {
	w := newWorld(t, no(line.ErrGone))
	come := func(forwarded string) int {
		r := httptest.NewRequest(http.MethodPost, "/v1/sign-in-help/"+place+"/ask", strings.NewReader("{}"))
		r.Header.Set("X-Forwarded-For", forwarded)
		r.RemoteAddr = "10.0.0.1:1"
		rec := httptest.NewRecorder()
		w.door.serve(rec, r, "ask")
		return rec.Code
	}
	for i := range mostOfOne {
		if got := come(fmt.Sprintf("198.51.100.%d, %s", i, address)); got != 503 {
			t.Fatalf("question %d: %d", i, got)
		}
	}
	asked := len(w.asked)
	for _, invented := range []string{"", "192.0.2.1, "} {
		if got := come(invented + address); got != 429 {
			t.Errorf("one more: %d", got)
		}
	}
	if len(w.asked) != asked {
		t.Error("a question that is refused has asked for a place")
	}
	if got := come("203.0.113.8"); got != 503 {
		t.Errorf("another address: %d", got)
	}
	if got := come(""); got != 503 {
		t.Errorf("without one: %d", got)
	}
	log := w.log.String()
	if strings.Count(log, "are refused in this minute") != 1 {
		t.Error("a flood has to be in the log, once in a minute")
	}
	for _, not := range []string{place, address, "203.0.113.8", "198.51.100", "192.0.2"} {
		if strings.Contains(log, not) {
			t.Errorf("%s is in the log", not)
		}
	}
}

func TestOff(t *testing.T) {
	r := chi.NewRouter()
	Off(r)
	for _, what := range []string{"join", "ask"} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/v1/sign-in-help/"+place+"/"+what, strings.NewReader("{}")))
		if w.Code != 503 || !strings.Contains(w.Body.String(), `"mac_gone"`) {
			t.Errorf("%s: %d %s", what, w.Code, w.Body)
		}
	}
}
