package door

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/line"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/programs"
	sharedserver "github.com/iogrid/iogrid/coordinator/shared/server"
)

const (
	key     = "a-key-of-the-customer-0001"
	program = "0123456789abcdef0123456789abcdef"
	soon    = 20 * time.Second
)

// home is a made-up computer with one run: the program behind it, and what it says itself.
type home struct {
	err   error
	asked int
}

// world has the door in front of made-up computers, whose program is a plain server.
type world struct {
	t    *testing.T
	url  string // of the door
	door *Door

	mu    sync.Mutex
	runs  []programs.Run
	homes map[string]*home // by the computer; nil: it is gone
	err   error
	log   bytes.Buffer
	to    string // the program
}

func (w *world) Ready(_ context.Context, workspace, id string) ([]programs.Run, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if workspace != "mine" || id != program {
		return nil, programs.ErrNotFound
	}
	return slices.Clone(w.runs), w.err
}

func (w *world) Alive(id string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.homes[id] != nil
}

func (w *world) Await(_ context.Context, ids ...string) bool {
	return slices.ContainsFunc(ids, w.Alive)
}

func (w *world) Helps(string) bool { return false }

func (w *world) ForOthers() []string { return nil }

func (w *world) Help(context.Context, string, string, []byte) (*http.Response, error) {
	panic("nobody asks")
}

// Do is HTTP to the program, with the rules of a line.
func (w *world) Do(ctx context.Context, id, run string, r *http.Request) (*http.Response, error) {
	w.mu.Lock()
	h := w.homes[id]
	h.asked++
	err := h.err
	w.mu.Unlock()
	if err != nil {
		return nil, err
	}
	out := r.Clone(ctx)
	out.URL.Scheme, out.URL.Host, out.Host = "http", w.to, "localhost"
	out.Header.Set("Run", run)
	return (&http.Transport{DisableCompression: true, DisableKeepAlives: true}).RoundTrip(out)
}

func newWorld(t *testing.T, behind http.HandlerFunc) *world {
	t.Helper()
	w := &world{t: t, homes: map[string]*home{"one": {}}, runs: []programs.Run{{ID: "r1", ProviderID: "one"}}}
	far := httptest.NewServer(behind)
	t.Cleanup(far.Close)
	w.to = far.Listener.Addr().String()
	customers := auth.NewStaticValidator()
	customers.Add(key, auth.Identity{WorkspaceID: "mine"})
	customers.Add("a-key-of-somebody-else-01", auth.Identity{WorkspaceID: "his"})
	w.door = New(slog.New(slog.NewTextHandler(&w.log, nil)), customers, w, w)
	r := chi.NewRouter()
	// As in program-gateway, where every body has 20 s but these.
	r.Use(sharedserver.BodyWithin(200 * time.Millisecond))
	r.Handle("/v1/programs/{id}/http", w.door)
	r.Handle("/v1/programs/{id}/http/*", w.door)
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	w.url = srv.URL + "/v1/programs/" + program + "/http"
	return w
}

func (w *world) ask(method, path string, body io.Reader, headers ...string) *http.Request {
	w.t.Helper()
	r, err := http.NewRequest(method, w.url+path, body)
	if err != nil {
		w.t.Fatal(err)
	}
	r.Header.Set("Authorization", "Bearer "+key)
	for i := 0; i < len(headers); i += 2 {
		r.Header.Set(headers[i], headers[i+1])
	}
	return r
}

// do returns the status, the answer and its headers.
func (w *world) do(r *http.Request) (int, string, http.Header) {
	w.t.Helper()
	resp, err := (&http.Client{Timeout: soon}).Do(r)
	if err != nil {
		w.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		w.t.Fatal(err)
	}
	return resp.StatusCode, string(b), resp.Header
}

// refused checks that the door has answered and not the program.
func (w *world) refused(what string, r *http.Request, status int, code string) http.Header {
	w.t.Helper()
	got, body, h := w.do(r)
	var said struct{ Error, Message string }
	if err := json.Unmarshal([]byte(body), &said); err != nil || got != status || said.Error != code || said.Message == "" || h.Get("Iogrid-Error") != code {
		w.t.Errorf("%s: %d %s %v, want %d %s", what, got, body, h, status, code)
	}
	return h
}

// nothingOpen waits until every place is free again. A customer may see the end of his answer a little before.
func (w *world) nothingOpen() {
	w.t.Helper()
	for deadline := time.Now().Add(soon); ; time.Sleep(5 * time.Millisecond) {
		w.door.mu.Lock()
		n := len(w.door.open)
		w.door.mu.Unlock()
		if n == 0 {
			return
		}
		if time.Now().After(deadline) {
			w.t.Fatalf("%d places are not free", n)
		}
	}
}

func TestARequestReachesTheProgram(t *testing.T) {
	w := newWorld(t, func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		w.Header().Set("Iogrid-Error", "of the program")
		w.Header().Set("X-Its", "1")
		w.Header()["Date"], w.Header()["Content-Type"] = nil, nil
		w.WriteHeader(http.StatusUnauthorized)
		r.Header.Del("Accept-Encoding")
		r.Header.Del("Connection") // of this test's own way to it
		_, _ = fmt.Fprintf(w, "%s %s %v %s", r.Method, r.RequestURI, r.Header, b)
	})
	for _, c := range []struct {
		what, path, want string
		headers          []string
	}{
		{"no path", "", "POST / map[Content-Length:[5] Run:[r1] User-Agent:[me]] hello", nil},
		{"as it was written", "/a%2Fb//../c%20d?e=f&g", "POST /a%2Fb//../c%20d?e=f&g map[Content-Length:[5] Run:[r1] User-Agent:[me]] hello", nil},
		{"its own Authorization", "/", "POST / map[Authorization:[Basic its] Content-Length:[5] Run:[r1] User-Agent:[me]] hello",
			[]string{"X-Iogrid-Api-Key", key, "Authorization", "Basic its"}},
		{"the key in two places and more", "/", "POST / map[Content-Length:[5] Cookie:[a=b] Run:[r1] User-Agent:[me]] hello",
			[]string{"X-Iogrid-Api-Key", key, "X-Copy", "x " + key + " y", "Cookie", "a=b"}},
		{"what our edge has put in", "/", "POST / map[Content-Length:[5] Run:[r1] User-Agent:[me]] hello",
			[]string{"X-Forwarded-For", "192.0.2.1", "X-Forwarded-Proto", "https", "X-Real-Ip", "192.0.2.1", "Forwarded", "for=x", "X-Iogrid-User-Id", "u"}},
	} {
		r := w.ask("POST", c.path, strings.NewReader("hello"), append(c.headers, "User-Agent", "me")...)
		status, got, h := w.do(r)
		if status != http.StatusUnauthorized || got != c.want {
			t.Errorf("%s: %d %s\nwant %s", c.what, status, got, c.want)
		}
		if h.Get("Iogrid-Error") != "" || h.Get("X-Its") != "1" || h.Get("Content-Type") != "" {
			t.Errorf("%s: %v", c.what, h)
		}
	}
	if w.log.Len() > 0 {
		t.Errorf("a customer's request is in the log: %s", &w.log)
	}
	w.nothingOpen()
}

func TestOnlyWhoMay(t *testing.T) {
	w := newWorld(t, func(http.ResponseWriter, *http.Request) { t.Error("it came to the program") })
	bare := w.ask("GET", "/", nil)
	bare.Header.Del("Authorization")
	w.refused("no key", bare, http.StatusUnauthorized, "invalid_api_key")
	w.refused("a wrong key", w.ask("GET", "/", nil, "Authorization", "Bearer "+key+"x"), http.StatusUnauthorized, "invalid_api_key")
	w.refused("a wrong key beside a right one", w.ask("GET", "/", nil, "X-Iogrid-Api-Key", "x"), http.StatusUnauthorized, "invalid_api_key")
	w.refused("somebody else's key", w.ask("GET", "/", nil, "Authorization", "Bearer a-key-of-somebody-else-01"), http.StatusNotFound, "not_found")
	for _, id := range []string{strings.Repeat("0", 32), "x", "%00", strings.Repeat("0", 31) + "%2F"} {
		r := w.ask("GET", "/", nil)
		u, err := r.URL.Parse("/v1/programs/" + id + "/http/")
		if err != nil {
			t.Fatal(err)
		}
		r.URL = u
		w.refused("the program "+id, r, http.StatusNotFound, "not_found")
	}
}

func TestWhatTheDoorSaysItself(t *testing.T) {
	w := newWorld(t, func(_ http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body) // before that the server does not see that we hang up
		<-r.Context().Done()
	})
	w.door.within = 300 * time.Millisecond
	w.refused("too slow", w.ask("GET", "/", nil), http.StatusGatewayTimeout, "too_slow")
	body, _ := io.Pipe()
	w.refused("a customer who does not send all of it", w.ask("POST", "/", body), http.StatusGatewayTimeout, "too_slow")
	for _, c := range []struct {
		err    error
		status int
		code   string
	}{
		{line.ErrGone, http.StatusServiceUnavailable, "computer_gone"},
		{line.ErrNoRun, http.StatusServiceUnavailable, "not_ready"},
		{line.ErrBusy, http.StatusTooManyRequests, "too_many"},
		{line.ErrProgram, http.StatusBadGateway, "program_failed"},
		{errors.New("whatever"), http.StatusBadGateway, "program_failed"},
	} {
		h := &home{err: c.err}
		w.homes["one"] = h
		w.refused(c.code, w.ask("POST", "/", strings.NewReader("x")), c.status, c.code)
		if h.asked != 1 {
			t.Errorf("%s: it was sent %d times", c.code, h.asked)
		}
	}
	w.homes["one"] = nil
	w.refused("no computer", w.ask("GET", "/", nil), http.StatusServiceUnavailable, "computer_gone")
	w.runs = nil
	if h := w.refused("nothing ready", w.ask("GET", "/", nil), http.StatusServiceUnavailable, "not_ready"); h.Get("Retry-After") == "" {
		t.Error("it does not say when to come again")
	}
	w.err = programs.ErrNoPort
	w.refused("no port", w.ask("GET", "/", nil), http.StatusConflict, "no_port")
	w.err = errors.New("the database is away")
	w.refused("no database", w.ask("GET", "/", nil), http.StatusServiceUnavailable, "unavailable")
	w.nothingOpen()
}

// A customer who sends a whole request before looking for the answer, and the end of it late, reads our no and
// does not find a broken connection.
func TestANoIsHeardByWhoStillSends(t *testing.T) {
	w := newWorld(t, func(http.ResponseWriter, *http.Request) { t.Error("it came to the program") })
	const size = 2 << 20
	no := func(what, program, key string, status int, code string) {
		t.Helper()
		conn, err := net.Dial("tcp", strings.TrimPrefix(strings.Split(w.url, "/v1")[0], "http://"))
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = conn.Close() }()
		_, err = fmt.Fprintf(conn, "POST /v1/programs/%s/http/ HTTP/1.1\r\nHost: x\r\nAuthorization: Bearer %s\r\nContent-Length: %d\r\n\r\n", program, key, size)
		for range 2 {
			if err == nil {
				_, err = conn.Write(make([]byte, size/2))
			}
			time.Sleep(500 * time.Millisecond)
		}
		if err != nil {
			t.Errorf("%s: it cannot be sent: %v", what, err)
		}
		_ = conn.SetReadDeadline(time.Now().Add(soon))
		resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
		if err != nil || resp.StatusCode != status || resp.Header.Get("Iogrid-Error") != code {
			t.Errorf("%s: %+v, %v, want %d %s", what, resp, err, status, code)
		}
	}
	no("a wrong key", program, key+"x", http.StatusUnauthorized, "invalid_api_key")
	no("no such program", strings.Repeat("0", 32), key, http.StatusNotFound, "not_found")
	free := make([]func(), atOnce)
	for i := range free {
		free[i], _ = w.door.enter("mine/"+program, atOnce)
	}
	no("sixteen at once", program, key, http.StatusTooManyRequests, "too_many")
	for _, f := range free {
		f()
	}
	w.homes["one"] = nil
	no("no computer", program, key, http.StatusServiceUnavailable, "computer_gone")
	w.runs = nil
	no("nothing ready", program, key, http.StatusServiceUnavailable, "not_ready")
	w.err = errors.New("the database is away")
	no("no database", program, key, http.StatusServiceUnavailable, "unavailable")
	w.nothingOpen()
}

func TestEightMegabytesEachWay(t *testing.T) {
	w := newWorld(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/long" {
			w.Header().Set("Content-Length", fmt.Sprint(maxBody+1))
			return
		}
		b, _ := io.ReadAll(r.Body)
		_, _ = w.Write(append(b, r.URL.RawQuery...))
	})
	most := bytes.Repeat([]byte("x"), maxBody)
	// With and without a length that is known before.
	for _, wrap := range []func(io.Reader) io.Reader{func(r io.Reader) io.Reader { return r }, func(r io.Reader) io.Reader { return io.MultiReader(r) }} {
		if status, got, _ := w.do(w.ask("POST", "/", wrap(bytes.NewReader(most)))); status != http.StatusOK || got != string(most) {
			t.Errorf("8 MB: %d, %d bytes", status, len(got))
		}
	}
	w.refused("more than that, as it says", w.ask("POST", "/", bytes.NewReader(append(most, 'x'))), http.StatusRequestEntityTooLarge, "too_large")
	w.refused("large headers", w.ask("GET", "/", nil, "X", strings.Repeat("x", maxHeaders)), http.StatusRequestEntityTooLarge, "too_large")
	w.refused("an answer that says it is larger", w.ask("GET", "/long", nil), http.StatusBadGateway, "program_failed")
	if status, _, h := w.do(w.ask("HEAD", "/long", nil)); status != http.StatusOK || h.Get("Content-Length") != fmt.Sprint(maxBody+1) {
		t.Errorf("only its headers: %d %v", status, h)
	}
	resp, err := http.DefaultClient.Do(w.ask("POST", "/?and-one-more", io.MultiReader(bytes.NewReader(most))))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if n, err := io.Copy(io.Discard, resp.Body); err == nil {
		t.Errorf("an answer that is too long looks whole after %d bytes", n)
	}

	// One that says it, and one that is too large and does not say so before. Both send first and then look for the
	// answer; the second one sees it only if it stops sending.
	for name, rest := range map[string]string{
		"it says so":  fmt.Sprintf("Content-Length: %d\r\n\r\n%sx", maxBody+1, most),
		"it does not": fmt.Sprintf("Transfer-Encoding: chunked\r\n\r\n%x\r\n%s\r\n1\r\nx\r\n", maxBody, most),
	} {
		conn, err := net.Dial("tcp", strings.TrimPrefix(strings.Split(w.url, "/v1")[0], "http://"))
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = conn.Close() }()
		if _, err := fmt.Fprintf(conn, "POST /v1/programs/%s/http/ HTTP/1.1\r\nHost: x\r\nAuthorization: Bearer %s\r\n%s", program, key, rest); err != nil {
			t.Errorf("one byte more, %s: it cannot be sent: %v", name, err)
		}
		_ = conn.SetReadDeadline(time.Now().Add(soon))
		refused, err := http.ReadResponse(bufio.NewReader(conn), nil)
		if err != nil || refused.StatusCode != http.StatusRequestEntityTooLarge {
			t.Errorf("one byte more, %s: %+v, %v", name, refused, err)
		}
	}
}

func TestBothWaysAtOnceAndAsItComes(t *testing.T) {
	w := newWorld(t, func(w http.ResponseWriter, r *http.Request) {
		c := http.NewResponseController(w)
		_ = c.EnableFullDuplex()
		_ = c.Flush()
		buf := make([]byte, 100)
		for {
			n, err := r.Body.Read(buf)
			_, _ = w.Write(buf[:n])
			_ = c.Flush()
			if err != nil {
				return
			}
		}
	})
	body, send := io.Pipe()
	resp, err := http.DefaultClient.Do(w.ask("POST", "/", body))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	buf := make([]byte, 100)
	for i := range 5 {
		_, _ = fmt.Fprint(send, i)
		if n, err := resp.Body.Read(buf); string(buf[:n]) != fmt.Sprint(i) {
			t.Fatalf("%q, %v, want %d", buf[:n], err, i)
		}
		time.Sleep(100 * time.Millisecond) // together longer than a plain body may take
	}
	_ = send.Close()
	if b, err := io.ReadAll(resp.Body); err != nil || len(b) > 0 {
		t.Errorf("%q, %v", b, err)
	}
}

// An answer that comes before the request is all in reaches the customer whole.
func TestAnAnswerBeforeTheEndOfTheRequest(t *testing.T) {
	const size = 1 << 20
	w := newWorld(t, func(w http.ResponseWriter, _ *http.Request) {
		_ = http.NewResponseController(w).EnableFullDuplex()
		w.WriteHeader(http.StatusForbidden)
		for range 16 {
			_, _ = w.Write(make([]byte, size/16))
			time.Sleep(10 * time.Millisecond)
		}
	})
	body, _ := io.Pipe() // of which nothing comes
	status, got, _ := w.do(w.ask("POST", "/", body))
	if status != http.StatusForbidden || len(got) != size {
		t.Errorf("%d with %d bytes", status, len(got))
	}
}

// Who sends the next request as soon as he has an answer finds his place free, with and without a length.
func TestSixteenCustomersOneAfterAnother(t *testing.T) {
	w := newWorld(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/chunks" {
			_ = http.NewResponseController(w).Flush()
		}
		_, _ = io.WriteString(w, "all of it")
	})
	client := &http.Client{Transport: &http.Transport{MaxIdleConnsPerHost: atOnce}, Timeout: soon}
	var all sync.WaitGroup
	for i := range atOnce {
		all.Go(func() {
			path := []string{"/", "/chunks"}[i%2]
			for range 200 {
				resp, err := client.Do(w.ask("GET", path, nil))
				if err != nil {
					t.Error(err)
					return
				}
				b, err := io.ReadAll(resp.Body)
				_ = resp.Body.Close()
				if resp.StatusCode != http.StatusOK || string(b) != "all of it" || err != nil {
					t.Errorf("%s: %d %s, %v", path, resp.StatusCode, b, err)
					return
				}
			}
		})
	}
	all.Wait()
}

func TestSixteenAtOnceAndTheFreestCopy(t *testing.T) {
	let := make(chan struct{})
	w := newWorld(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, r.Header.Get("Run"))
		_ = http.NewResponseController(w).Flush()
		if r.URL.Path == "/long" {
			<-let
		}
	})
	w.homes["two"], w.homes["three"] = &home{}, nil
	w.runs = append(w.runs, programs.Run{ID: "r2", ProviderID: "two"}, programs.Run{ID: "r3", ProviderID: "three"})
	got := map[string]int{}
	var open []*http.Response
	for range atOnce {
		resp, err := http.DefaultClient.Do(w.ask("GET", "/long", nil))
		if err != nil {
			t.Fatal(err)
		}
		b := make([]byte, 2)
		_, _ = io.ReadFull(resp.Body, b)
		got[string(b)]++
		open = append(open, resp)
	}
	if got["r1"] != atOnce/2 || got["r2"] != atOnce/2 {
		t.Errorf("the copies got %v", got)
	}
	w.refused("one more", w.ask("GET", "/", nil), http.StatusTooManyRequests, "too_many")
	// Who hangs up makes room.
	_ = open[0].Body.Close()
	for deadline := time.Now().Add(soon); ; time.Sleep(10 * time.Millisecond) {
		if status, _, _ := w.do(w.ask("GET", "/", nil)); status == http.StatusOK {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no place becomes free")
		}
	}
	close(let)
	for _, resp := range open[1:] {
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
	}
}
