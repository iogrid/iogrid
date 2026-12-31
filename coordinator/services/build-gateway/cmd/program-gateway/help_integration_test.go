//go:build integration

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"golang.org/x/net/http2"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/line"
)

// The way of an iPhone to the Mac of its own person: the real program-gateway, and a made-up Mac at the end of a
// real line. The Mac also runs a customer's program, whose requests go on whatever a stranger does at this door.

const (
	itsPlace = "00112233445566778899aabbccddeeff"
	noPlace  = "ffeeddccbbaa99887766554433221100"
	iPhone   = "203.0.113.7"
	stranger = "2001:db8:"
)

var sealed = "IOGRIDH1" + strings.Repeat("\x00\xff\r\n", 2046) // 8 KB

// mac is a made-up one.
type mac struct {
	net.Conn // only for what HTTP/2 must have
	ws       *websocket.Conn
	name     string
	rest     []byte
	ended    chan struct{} // closed: its line is over
	let      chan struct{} // closed: the questions that wait get their answers

	mu                       sync.Mutex
	open, most, count, taken int // the questions now, the most at once, all of them, and those that were taken back
	strange                  []string
	looks                    []string // the questions of iPhones that come by themselves
}

func (m *mac) Read(p []byte) (int, error) {
	for len(m.rest) == 0 {
		kind, raw, err := m.ws.Read(context.Background())
		if err != nil {
			return 0, err
		}
		if kind == websocket.MessageBinary {
			m.rest = raw
		}
	}
	n := copy(p, m.rest)
	m.rest = m.rest[n:]
	return n, nil
}

func (m *mac) Write(p []byte) (int, error) {
	return len(p), m.ws.Write(context.Background(), websocket.MessageBinary, p)
}

func (m *mac) Close() error { return m.ws.CloseNow() }

func (m *mac) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	question, _ := io.ReadAll(r.Body)
	if path, ok := strings.CutPrefix(r.RequestURI, "/v1/runs/"+itsRun+"/http"); ok {
		_, _ = fmt.Fprintf(w, "%s %s\n%s", r.Method, path, question)
		return
	}
	m.mu.Lock()
	let := m.let
	m.count++
	m.open++
	m.most = max(m.most, m.open)
	want := fmt.Sprintf("POST localhost map[Content-Length:[%d] Content-Type:[application/json]]", len(question))
	if got := fmt.Sprintf("%s %s %v", r.Method, r.Host, r.Header); got != want {
		m.strange = append(m.strange, got)
	}
	m.mu.Unlock()

	status, kind, said := http.StatusOK, "application/octet-stream", sealed
	switch {
	case strings.Contains(string(question), "wait"):
		select {
		case <-let:
		case <-r.Context().Done():
		}
	case strings.Contains(string(question), "slow"):
		time.Sleep(30 * time.Millisecond)
	case strings.Contains(string(question), "whose"):
		said = m.name
	case strings.Contains(string(question), "stranger"):
		status, kind, said = http.StatusForbidden, "application/json; charset=utf-8", `{"error": {"code": "not_let_in", "message": "Connect it."}}`
	case strings.Contains(string(question), "page"):
		kind, said = "text/html", secretBit
	}
	switch r.RequestURI {
	case "/v1/help/" + itsPlace + "/join":
		kind = "application/json"
	case "/v1/help/" + itsPlace + "/ask":
	case "/v1/help/" + itsPlace + "/let-in":
		kind, said = "application/json", `{"place":"`+itsPlace+`"}`
		m.mu.Lock()
		m.looks = append(m.looks, string(question))
		m.mu.Unlock()
	default:
		status = http.StatusNotFound
	}
	m.mu.Lock()
	m.open--
	if r.Context().Err() != nil {
		m.taken++
	}
	m.mu.Unlock()
	w.Header().Set("Content-Type", kind)
	w.Header().Set("Set-Cookie", "a=b")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, said)
}

// mac opens a line, and returns when the pod has it.
func (h *house) mac(pod *started, name, id, credential string) *mac {
	h.Helper()
	return h.macSays(pod, name, id, credential, line.Message{Help: itsPlace})
}

func (h *house) macSays(pod *started, name, id, credential string, says line.Message) *mac {
	h.Helper()
	says.Kind, says.Version = line.Hello, "0.3.0"
	ctx, cancel := context.WithTimeout(h.Context(), soon)
	defer cancel()
	stands := func() (n int) {
		for l := range strings.Lines(pod.log.String()) {
			if strings.Contains(l, "a computer has a line") && strings.Contains(l, id) {
				n++
			}
		}
		return n
	}
	before := stands()
	ws, _, err := websocket.Dial(ctx, h.way.url()+line.Path, &websocket.DialOptions{
		Subprotocols: []string{line.Protocol}, HTTPHeader: http.Header{"Authorization": {"Bearer " + credential}},
	})
	if err != nil {
		h.Fatal(err)
	}
	ws.SetReadLimit(line.MaxBinary)
	h.Cleanup(func() { _ = ws.CloseNow() })
	hello, _ := json.Marshal(says)
	if err := ws.Write(ctx, websocket.MessageText, hello); err != nil {
		h.Fatal(err)
	}
	if _, raw, err := ws.Read(ctx); err != nil || !strings.Contains(string(raw), `"welcome"`) {
		h.Fatalf("instead of a welcome: %s, %v", raw, err)
	}
	conn, _ := net.Pipe()
	m := &mac{Conn: conn, ws: ws, name: name, ended: make(chan struct{}), let: make(chan struct{})}
	go func() {
		for ws.Write(context.Background(), websocket.MessageText, []byte(`{"t":"alive"}`)) == nil {
			time.Sleep(line.SignEvery)
		}
	}()
	go func() {
		// As many as a line has: 128 requests of customers, and 4 questions.
		(&http2.Server{MaxConcurrentStreams: 132}).ServeConn(m, &http2.ServeConnOpts{Handler: m}) //nolint:staticcheck // one connection, and no listener
		close(m.ended)
	}()
	for ; stands() == before; time.Sleep(10 * time.Millisecond) {
		if ctx.Err() != nil {
			h.Fatal("the pod does not take the line")
		}
	}
	return m
}

// question is one of the iPhone.
func (h *house) question(place, what, question string) (int, string, http.Header) {
	h.Helper()
	r, err := http.NewRequest("POST", h.customer.url()+"/v1/sign-in-help/"+place+"/"+what, strings.NewReader(question))
	if err != nil {
		h.Fatal(err)
	}
	r.Header.Set("X-Forwarded-For", iPhone)
	resp, err := customers.Do(r)
	if err != nil {
		h.Errorf("%s: %v", question, err)
		return 0, "", nil
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		h.Error(err)
	}
	return resp.StatusCode, string(b), resp.Header
}

func (h *house) refuses(name, place, question string, status int, code string) {
	h.Helper()
	if got, body, _ := h.question(place, "ask", question); got != status || !strings.Contains(body, `"code":"`+code+`"`) {
		h.Errorf("%s: %d %.200s, want %d %s", name, got, body, status, code)
	}
}

// collector takes the traces, as the one of the cluster does.
type collector struct {
	*httptest.Server
	got lockedBuffer
}

func newCollector(t *testing.T) *collector {
	t.Helper()
	c := &collector{}
	c.Server = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(&c.got, r.Body)
		w.Header().Set("Content-Type", "application/grpc")
		w.Header().Set("Trailer", "Grpc-Status")
		_, _ = w.Write(make([]byte, 5)) // an empty message
		w.Header().Set("Grpc-Status", "0")
	}))
	c.Config.Protocols = new(http.Protocols)
	c.Config.Protocols.SetUnencryptedHTTP2(true)
	c.Start()
	t.Cleanup(c.Close)
	return c
}

func TestAnIPhoneAsksItsMac(t *testing.T) {
	h := build(t)
	traces := newCollector(t)
	h.env = append(h.env, "PROGRAM_GATEWAY_SIGN_IN_HELP=on", "LOG_LEVEL=debug", "OTEL_EXPORTER_OTLP_ENDPOINT="+traces.URL)
	pod, addr := h.pod()
	h.way, h.customer = newCable(t, addr), newCable(t, addr)
	h.order()
	h.exec(`DELETE FROM program_lines WHERE provider_id = $1`, another)
	h.refuses("before the Mac is there", itsPlace, secretBit, http.StatusServiceUnavailable, "mac_gone")
	m := h.mac(pod, "the first", computer, h.credential)

	// The bytes come as the Mac has written them, and nothing else of it.
	for what, want := range map[string][2]string{"join": {"application/json", `the first`}, "ask": {"application/octet-stream", sealed}} {
		question := `{"v": 1, "nonce": "` + secretBit + `"}`
		if what == "join" {
			question += "whose"
		}
		status, body, headers := h.question(itsPlace, what, question)
		if status != http.StatusOK || body != want[1] || headers.Get("Content-Type") != want[0] || headers.Get("Set-Cookie") != "" {
			t.Errorf("%s: %d, %d bytes, %v", what, status, len(body), headers)
		}
	}
	if status, body, _ := h.question(itsPlace, "ask", "stranger"); status != http.StatusForbidden || body != `{"error": {"code": "not_let_in", "message": "Connect it."}}` {
		t.Errorf("a refusal of the Mac: %d %s", status, body)
	}
	h.refuses("a page", itsPlace, "page", http.StatusBadGateway, "mac_failed")
	h.refuses("a place of nobody", noPlace, "x", http.StatusServiceUnavailable, "mac_gone")

	// A second Mac that names the same place gets a line, and no question.
	second := h.mac(pod, "the second", another, h.anothers)
	if status, body, _ := h.question(itsPlace, "ask", "whose"); status != http.StatusOK || body != "the first" {
		t.Errorf("with a second Mac: %d, %s", status, body)
	}

	// Four at once, and no more.
	answers := make(chan int, 4)
	for range 4 {
		go func() {
			status, _, _ := h.question(itsPlace, "ask", "wait")
			answers <- status
		}()
	}
	for deadline := time.Now().Add(soon); ; time.Sleep(10 * time.Millisecond) {
		m.mu.Lock()
		open := m.open
		m.mu.Unlock()
		if open == 4 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d questions are open", open)
		}
	}
	h.refuses("a fifth", itsPlace, "x", http.StatusTooManyRequests, "enough")
	h.works()
	close(m.let)
	for range 4 {
		if status := <-answers; status != http.StatusOK {
			t.Errorf("one of four: %d", status)
		}
	}

	// The line breaks while a question is open.
	m.mu.Lock()
	m.let = make(chan struct{})
	m.mu.Unlock()
	broken := make(chan string, 1)
	go func() {
		status, body, _ := h.question(itsPlace, "ask", "wait")
		broken <- fmt.Sprint(status, " ", body)
	}()
	time.Sleep(300 * time.Millisecond) // so that it is on its way
	h.way.cut()
	select {
	case got := <-broken:
		if !strings.HasPrefix(got, "503 ") || !strings.Contains(got, "mac_gone") {
			t.Errorf("the open one: %s", got)
		}
	case <-time.After(3 * time.Second):
		t.Error("the open one waits")
	}
	h.refuses("without a line", itsPlace, "x", http.StatusServiceUnavailable, "mac_gone")
	for _, m := range []*mac{m, second} {
		if m.strange != nil {
			t.Errorf("%s got %q", m.name, m.strange)
		}
	}
	if second.count != 0 {
		t.Errorf("the second Mac got %d questions", second.count)
	}

	h.halves()
	h.strangers(pod)

	log := h.hides(pod, traces, noPlace, secretBit, stranger, "198.51.100.")
	for _, ended := range []string{"answered", "not_let_in", "mac_gone", "mac_failed", "enough", "bad_question"} {
		if !strings.Contains(log, `"a question for help with signing in","service":"program-gateway","ended":"`+ended+`"}`) {
			t.Errorf("the log does not say that a question ended with %s, or says more", ended)
		}
	}
}

// hides looks whether one of these, or what no test may leave behind, is written down anywhere. It returns the log.
func (h *house) hides(pod *started, traces *collector, all ...string) string {
	h.Helper()
	resp, err := http.Get(h.customer.url() + "/v1/ai/models") // the last one, and it has a trace
	if err != nil {
		h.Fatal(err)
	}
	_ = resp.Body.Close()
	for deadline := time.Now().Add(soon); !strings.Contains(traces.got.String(), "/v1/ai/models"); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			h.Fatal("no trace comes, so this test sees nothing")
		}
	}
	if resp, err = http.Get(h.customer.url() + "/metrics"); err != nil {
		h.Fatal(err)
	}
	metrics, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil || !bytes.Contains(metrics, []byte("go_goroutines")) {
		h.Fatalf("no metrics: %v", err)
	}
	log := pod.log.String()
	for where, text := range map[string]string{"log": log, "trace": traces.got.String(), "metric": string(metrics)} {
		for _, not := range append(all, itsPlace, iPhone, "sign-in-help", "DATA RACE") {
			if strings.Contains(text, not) {
				h.Errorf("%q is in a %s", not, where)
			}
		}
	}
	return log
}

// halves send a part of a question and then nothing. Each is answered, and his connection closed.
func (h *house) halves() {
	h.Helper()
	const over = "198.51.100.9" // has asked too often
	for i := 0; ; i++ {
		r, err := http.NewRequest("POST", h.customer.url()+"/v1/sign-in-help/"+noPlace+"/ask", strings.NewReader("x"))
		if err != nil {
			h.Fatal(err)
		}
		r.Header.Set("X-Forwarded-For", over)
		resp, err := customers.Do(r)
		if err != nil {
			h.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode == http.StatusTooManyRequests {
			break
		}
		if i == 300 {
			h.Fatal("one address may ask without an end")
		}
	}
	long := strings.Repeat("x", 1025)
	var all sync.WaitGroup
	for name, c := range map[string]struct {
		from, how, sent string
		status          int
	}{
		"nothing comes":         {"198.51.100.1", "Content-Length: 10", "", 408},
		"it breaks off":         {"198.51.100.2", "Content-Length: 400", "half", 408},
		"too long":              {"198.51.100.3", "Content-Length: 2000", long, 413},
		"far too long":          {"198.51.100.4", "Content-Length: 1000000", long, 413},
		"pieces without an end": {"198.51.100.5", "Transfer-Encoding: chunked", "4\r\nhalf\r\n", 408},
		"too many pieces":       {"198.51.100.6", "Transfer-Encoding: chunked", "401\r\n" + long + "\r\n", 413},
		"over the limit":        {over, "Content-Length: 2000", long, 429},
	} {
		all.Go(func() {
			conn, err := net.Dial("tcp", strings.TrimPrefix(h.customer.url(), "http://"))
			if err != nil {
				h.Error(err)
				return
			}
			defer func() { _ = conn.Close() }()
			begin := time.Now()
			_ = conn.SetDeadline(begin.Add(soon))
			_, _ = fmt.Fprintf(conn, "POST /v1/sign-in-help/%s/ask HTTP/1.1\r\nHost: x\r\nX-Forwarded-For: %s\r\n%s\r\n\r\n%s", noPlace, c.from, c.how, c.sent)
			said, err := io.ReadAll(conn) // until it is closed
			if took := time.Since(begin); err != nil || took > 10*time.Second || !strings.HasPrefix(string(said), fmt.Sprint("HTTP/1.1 ", c.status)) {
				h.Errorf("%s: after %v %v, %.200q", name, took, err, said)
			}
		})
	}
	all.Wait()
}

// strangers do at the door whatever comes to their mind, and know the place. The line of the Mac stays, and the
// requests of a customer on it do not notice.
func (h *house) strangers(pod *started) {
	h.Helper()
	m := h.mac(pod, "the first", computer, h.credential)
	paid := h.open()
	to := strings.TrimPrefix(h.customer.url(), "http://")
	head := func(i int, path, more string) string {
		return fmt.Sprintf("POST /v1/sign-in-help/%s HTTP/1.1\r\nHost: x\r\nX-Forwarded-For: %s%x::1\r\n%s\r\n", path, stranger, i+1, more)
	}
	rare := strings.Repeat("\xf9", 200<<10)
	ideas := []struct {
		name string
		send func(i int) string
		hear bool // for an answer; else he hangs up at once
	}{
		{"hangs up", func(i int) string { return head(i, itsPlace+"/ask", "Content-Length: 4\r\n") + "slow" }, false},
		{"hangs up in the middle", func(i int) string { return head(i, itsPlace+"/ask", "Content-Length: 400\r\n") + "slow" }, false},
		{"a large question", func(i int) string {
			return head(i, itsPlace+"/ask", "Content-Length: 60000\r\n") + strings.Repeat("x", 60000)
		}, true},
		{"long headers", func(i int) string {
			return head(i, itsPlace+"/join", "Content-Length: 4\r\nContent-Type: "+rare+"\r\nX-Long: "+rare+"\r\nCookie: a=b\r\nTe: trailers\r\n") + "slow"
		}, true},
		{"pieces and trailers", func(i int) string {
			return head(i, itsPlace+"/ask", "Transfer-Encoding: chunked\r\nTrailer: X-Last\r\n") + "4\r\nslow\r\n0\r\nX-Last: 1\r\n\r\n"
		}, true},
		{"another address", func(i int) string {
			return head(i, itsPlace+"/ask%0d%0a/%2e%2e/runs/"+itsRun, "Content-Length: 4\r\n") + "slow"
		}, true},
		{"a guess", func(i int) string { return head(i, noPlace+"/ask", "Content-Length: 4\r\n") + "slow" }, true},
	}
	done := make(chan struct{})
	var strangers, all sync.WaitGroup
	for worker := range 40 {
		strangers.Go(func() {
			for i := worker; i < 1000; i += 40 {
				idea := ideas[i%len(ideas)]
				conn, err := net.Dial("tcp", to)
				if err != nil {
					h.Error(err)
					return
				}
				_ = conn.SetDeadline(time.Now().Add(soon))
				_, _ = io.WriteString(conn, idea.send(i))
				if idea.hear {
					if n, err := conn.Read(make([]byte, 100)); n == 0 {
						h.Errorf("%s: no answer, %v", idea.name, err)
					}
				}
				_ = conn.Close()
			}
		})
	}
	var works int
	var longest time.Duration
	var mu sync.Mutex
	for range 15 { // with the one that is open that is all that a program takes
		all.Go(func() {
			for {
				begin := time.Now()
				h.works()
				mu.Lock()
				works++
				longest = max(longest, time.Since(begin))
				mu.Unlock()
				select {
				case <-done:
					return
				default:
				}
			}
		})
	}
	strangers.Wait()
	close(done)
	all.Wait()
	if _, err := io.WriteString(paid.rest, " and half"); err != nil {
		h.Error(err)
	}
	_ = paid.rest.Close()
	h.hears("the request of a customer that was open all the time", paid, 5*time.Second, "200  POST /open\nhalf and half")
	select {
	case <-m.ended:
		h.Error("the line is broken")
	default:
	}
	m.mu.Lock()
	h.Logf("1000 strangers: %d questions reached the Mac, %d at once; %d requests of a customer beside them, the longest %v", m.count, m.most, works, longest)
	if m.count == 0 || m.count > 60 || m.most > 4 || m.taken != 0 || m.strange != nil {
		h.Errorf("%d questions, %d at once, %d taken back, strange: %.300q", m.count, m.most, m.taken, m.strange)
	}
	m.mu.Unlock()

	// 60 in a minute. It may have begun anew meanwhile.
	for i := 0; ; i++ {
		status, body, _ := h.question(itsPlace, "ask", "x")
		if status == http.StatusTooManyRequests && strings.Contains(body, `"enough"`) {
			break
		}
		if status != http.StatusOK || i > 60 {
			h.Errorf("question %d: %d %.200s", i, status, body)
			break
		}
	}
	h.works()
}
