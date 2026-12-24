package server

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/go-chi/chi/v5"
)

func TestClientIP(t *testing.T) {
	const peer = "192.0.2.1:1234"
	xff := func(v ...string) http.Header { return http.Header{"X-Forwarded-For": v} }
	for name, tc := range map[string]struct {
		header http.Header
		hops   int
		want   string
	}{
		"added by the proxy":         {xff("203.0.113.7"), 1, "203.0.113.7"},
		"after what the client sent": {xff("198.51.100.1, 203.0.113.7"), 1, "203.0.113.7"},
		"in a header of its own":     {xff("198.51.100.1", "203.0.113.7"), 1, "203.0.113.7"},
		"IPv6":                       {xff("2001:db8::7"), 1, "2001:db8::7"},
		"two proxies":                {xff("198.51.100.1, 203.0.113.7, 10.0.0.5"), 2, "203.0.113.7"},
		"fewer entries than proxies": {xff("198.51.100.1"), 2, "192.0.2.1"},
		"no proxy":                   {xff("198.51.100.1"), 0, "192.0.2.1"},
		"no address":                 {xff("198.51.100.1, x"), 1, "192.0.2.1"},
		"headers only a client sets": {http.Header{
			"X-Real-Ip": {"198.51.100.1"}, "Forwarded": {"for=198.51.100.2"},
			"True-Client-Ip": {"198.51.100.3"}, "Cf-Connecting-Ip": {"198.51.100.4"},
		}, 1, "192.0.2.1"},
	} {
		t.Run(name, func(t *testing.T) {
			if got := clientIP(tc.header, peer, tc.hops); got != tc.want {
				t.Errorf("clientIP = %q, want %q", got, tc.want)
			}
		})
	}
	if got := ClientIP(xff("198.51.100.1, 203.0.113.7"), peer); got != "203.0.113.7" {
		t.Errorf("without the setting: %q, want the last entry", got)
	}
}

func TestFromOutside(t *testing.T) {
	addr := netip.MustParseAddr
	for address, want := range map[string]bool{
		"8.8.8.8": true, "203.0.113.7": true, "::ffff:203.0.113.7": true, "2001:db8::7": true,
		// Just outside the carrier's NAT and the private 172.16.0.0/12.
		addr("100.64.0.0").Prev().String(): true, addr("100.127.255.255").Next().String(): true,
		addr("172.16.0.0").Prev().String(): true, addr("172.31.255.255").Next().String(): true,

		"10.42.0.1": false, "172.16.0.0": false, "172.31.255.255": false, "192.168.1.1": false, // private
		"127.0.0.1": false, "::1": false,
		"169.254.3.4": false, "fe80::1": false, "fe80::1%eth0": false,
		"100.64.0.0": false, "100.127.255.255": false, // carrier's NAT
		"fd00::1": false, "fc00::1": false,
		"0.0.0.0": false, "::": false, "255.255.255.255": false, "224.0.0.1": false, "ff02::1": false,
		"::ffff:10.42.0.1": false, "::ffff:100.64.0.7": false, "::ffff:127.0.0.1": false,
		"240.0.0.1": false, "fec0::1": false, "febf::1": false, "fec0::": false,
		"64:ff9b::cb00:7107": true, "64:ff9b::a2a:1": false, // 203.0.113.7 and 10.42.0.1
		"": false, "@": false, "gateway": false, "203.0.113.7:4711": false, "[2001:db8::7]:4711": false, "203.0.113.7, 10.42.0.1": false,
	} {
		if got := FromOutside(address); got != want {
			t.Errorf("%q: %v, want %v", address, got, want)
		}
	}
}

func TestCaller(t *testing.T) {
	for address, want := range map[string]string{
		"203.0.113.7":               "203.0.113.7",
		"::ffff:203.0.113.7":        "203.0.113.7",
		"64:ff9b::cb00:7107":        "203.0.113.7",
		"2001:db8:1:2::1":           "2001:db8:1:2::/64",
		"2001:db8:1:2:aaaa::2":      "2001:db8:1:2::/64",
		"2001:db8:1:2:aaaa::2%eth0": "2001:db8:1:2::/64",
		"2001:db8:1:3::1":           "2001:db8:1:3::/64",
		"10.42.0.1":                 "",
		"fd00::1":                   "",
		"":                          "",
		"@":                         "",
	} {
		if got := Caller(address); got != want {
			t.Errorf("%q: %q, want %q", address, got, want)
		}
	}
}

// Whether the caller's address is known is up to our proxies: nothing that the
// caller sends changes it.
func TestWhoseAddressIsKnown(t *testing.T) {
	const inside = "10.42.0.9:4711"
	xff := func(v ...string) http.Header { return http.Header{"X-Forwarded-For": v} }
	for name, tc := range map[string]struct {
		header http.Header
		peer   string
		hops   int
		want   bool
	}{
		"the proxy passes it on":               {xff("203.0.113.7"), inside, 1, true},
		"IPv6":                                 {xff("2001:db8::7"), "[fd00::9]:4711", 1, true},
		"the proxy adds an inside address":     {xff("10.42.0.1"), inside, 1, false},
		"an inside IPv6 address":               {xff("fd00::1"), "[fd00::9]:4711", 1, false},
		"the proxy adds nothing":               {nil, inside, 1, false},
		"the entry has a port":                 {xff("203.0.113.7:4711"), inside, 1, false},
		"an outside address is invented":       {xff("198.51.100.1, 10.42.0.1"), inside, 1, false},
		"in a header of its own":               {xff("198.51.100.1", "10.42.0.1"), inside, 1, false},
		"an inside address is invented":        {xff("10.42.0.1, 203.0.113.7"), inside, 1, true},
		"an unreadable one is invented":        {xff("x, ,203.0.113.7"), inside, 1, true},
		"two proxies":                          {xff("198.51.100.1, 203.0.113.7, 10.0.0.5"), inside, 2, true},
		"two proxies, the first is hidden":     {xff("198.51.100.1, 10.42.0.1, 10.0.0.5"), inside, 2, false},
		"two proxies, the call came past one":  {xff("203.0.113.7"), inside, 2, false},
		"no proxy, from outside":               {xff("10.42.0.1"), "203.0.113.7:4711", 0, true},
		"no proxy, from outside, IPv6":         {nil, "[2001:db8::7]:4711", 0, true},
		"no proxy, an outside one is invented": {xff("198.51.100.1"), inside, 0, false},
		"no proxy, over a socket file":         {nil, "@", 0, false},
		"no peer":                              {nil, "", 1, false},
		"headers that only a client sets":      {http.Header{"X-Real-Ip": {"198.51.100.1"}, "Forwarded": {"for=198.51.100.2"}}, inside, 1, false},
		"the same, and the proxy passes it on": {http.Header{"X-Real-Ip": {"10.42.0.1"}, "X-Forwarded-For": {"203.0.113.7"}}, inside, 1, true},
	} {
		t.Run(name, func(t *testing.T) {
			if ip := clientIP(tc.header, tc.peer, tc.hops); FromOutside(ip) != tc.want {
				t.Errorf("%q counts as known: %v, want %v", ip, !tc.want, tc.want)
			}
		})
	}
}

func TestUnknownCallersAreLoggedOnceAtTheStart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var out bytes.Buffer
		var callers UnknownCallers
		log := slog.New(slog.NewTextHandler(&out, nil))
		lines := func(want int) {
			t.Helper()
			if got := strings.Count(out.String(), "\n"); got != want {
				t.Errorf("%d lines, want %d:\n%s", got, want, out.String())
			}
		}
		var all sync.WaitGroup
		for range 50 {
			all.Go(func() { callers.Seen(log, "10.42.0.1") })
		}
		all.Wait()
		for range 30 {
			time.Sleep(10 * time.Minute)
			callers.Seen(log, "10.42.0.1")
		}
		lines(1)
		if !strings.Contains(out.String(), "level=WARN") || !strings.Contains(out.String(), "address=10.42.0.1") {
			t.Errorf("the line does not say what is wrong: %s", out.String())
		}
		time.Sleep(time.Hour)
		callers.Seen(log, "10.42.0.1")
		callers.Seen(log, "10.42.0.1")
		lines(2)
	})
}

func TestTrustedHops(t *testing.T) {
	if mustHops("") != 1 || mustHops("0") != 0 || mustHops("2") != 2 {
		t.Error("TRUSTED_PROXY_HOPS is not read as a number, 1 by default")
	}
	defer func() {
		if recover() == nil {
			t.Error("a setting that is no number must stop the start")
		}
	}()
	mustHops("one")
}

// One port answers HTTP/1.1 and HTTP/2 without TLS, and an open stream does not
// keep the process from stopping.
func TestRun(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	_ = l.Close()

	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	stopped := make(chan error, 1)
	go func() {
		stopped <- Run(ctx, Options{
			ServiceName:      "test",
			ListenAddr:       addr,
			LongLivedStreams: true,
			Mount: func(r chi.Router) {
				r.Post("/echo", func(w http.ResponseWriter, r *http.Request) {
					rc := http.NewResponseController(w)
					buf := make([]byte, 16)
					for {
						n, err := r.Body.Read(buf)
						if _, werr := w.Write(buf[:n]); err != nil || werr != nil || rc.Flush() != nil {
							return
						}
					}
				})
			},
		})
	}()

	client := func(set func(*http.Protocols, bool)) *http.Client {
		var p http.Protocols
		set(&p, true)
		return &http.Client{Transport: &http.Transport{Protocols: &p}}
	}
	h1 := client((*http.Protocols).SetHTTP1)
	h2 := client((*http.Protocols).SetUnencryptedHTTP2)

	var resp *http.Response
	for range 50 {
		if resp, err = h1.Get("http://" + addr + "/healthz"); err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.ProtoMajor != 1 {
		t.Fatalf("GET /healthz: %s %s", resp.Proto, resp.Status)
	}

	body, send := io.Pipe()
	defer func() { _ = send.Close() }()
	go func() { _, _ = send.Write([]byte("hello")) }()
	resp, err = h2.Post("http://"+addr+"/echo", "text/plain", body)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	got := make([]byte, 5)
	if _, err := io.ReadFull(resp.Body, got); err != nil || string(got) != "hello" || resp.ProtoMajor != 2 {
		t.Fatalf("stream over %s: %q, %v", resp.Proto, got, err)
	}

	stop()
	select {
	case err := <-stopped:
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("Run did not stop while a stream was open")
	}
}

// An event stream has no end of its own. It must not hold the stop of a service,
// and the calls that do have an end must still get their answer.
func TestStopEndsStreamsAndLetsCallsFinish(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	_ = l.Close()

	ctx, stop := context.WithCancel(context.Background()) // as SIGTERM does
	defer stop()
	open := make(chan string, 2)
	stopped := make(chan error, 1)
	go func() {
		stopped <- Run(ctx, Options{ListenAddr: addr, Mount: func(r chi.Router) {
			r.Get("/stream", func(w http.ResponseWriter, r *http.Request) {
				ctx, cancel := UntilStop(r.Context())
				defer cancel()
				_, _ = io.WriteString(w, "event")
				w.(http.Flusher).Flush()
				open <- "stream"
				<-ctx.Done()
			})
			r.Get("/call", func(w http.ResponseWriter, r *http.Request) {
				open <- "call"
				select {
				case <-r.Context().Done():
				case <-time.After(time.Second):
					_, _ = io.WriteString(w, "answer")
				}
			})
		}})
	}()
	got := map[string]chan string{"/stream": make(chan string, 1), "/call": make(chan string, 1)}
	for path, body := range got {
		go func() {
			for i := 0; i < 100; i++ {
				if resp, err := http.Get("http://" + addr + path); err == nil {
					b, err := io.ReadAll(resp.Body)
					_ = resp.Body.Close()
					if err != nil {
						b = []byte(err.Error())
					}
					body <- string(b)
					return
				}
				time.Sleep(20 * time.Millisecond)
			}
		}()
	}
	for range got {
		select {
		case <-open:
		case <-time.After(5 * time.Second):
			t.Fatal("the server does not answer")
		}
	}

	stop()
	select {
	case err := <-stopped:
		if err != nil {
			t.Errorf("Run returned %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run waits for the stream")
	}
	for path, want := range map[string]string{"/stream": "event", "/call": "answer"} {
		if b := <-got[path]; b != want {
			t.Errorf("%s got %q, want %q", path, b, want)
		}
	}
}

// With StayFor the streams end at the signal, and calls are answered for some time
// more: over HTTP/1.1 on connections that nobody keeps, over HTTP/2 on the one that
// is there.
func TestStayFor(t *testing.T) {
	const stay = time.Second
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	_ = l.Close()
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	streamEnded, stopped := make(chan time.Time, 1), make(chan time.Time, 1)
	go func() {
		if err := Run(ctx, Options{ListenAddr: addr, LongLivedStreams: true, StayFor: stay, Mount: func(r chi.Router) {
			r.Get("/stream", func(w http.ResponseWriter, r *http.Request) {
				ctx, cancel := UntilStop(r.Context())
				defer cancel()
				w.(http.Flusher).Flush()
				<-ctx.Done()
				streamEnded <- time.Now()
			})
			r.Post("/home", func(_ http.ResponseWriter, r *http.Request) { _, _ = io.Copy(io.Discard, r.Body) })
		}}); err != nil {
			t.Error(err)
		}
		stopped <- time.Now()
	}()
	var h2c http.Protocols
	h2c.SetUnencryptedHTTP2(true)
	var dials atomic.Int32
	edge := &http.Client{Transport: &http.Transport{Protocols: &h2c, DialContext: func(_ context.Context, network, addr string) (net.Conn, error) {
		dials.Add(1)
		return net.Dial(network, addr)
	}}}
	defer edge.CloseIdleConnections()
	var stream *http.Response
	for range 100 {
		if stream, err = edge.Get("http://" + addr + "/stream"); err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = stream.Body.Close() }()

	told := time.Now()
	stop()
	if took := (<-streamEnded).Sub(told); took > stay/2 {
		t.Errorf("the stream ended after %s", took)
	}
	resp, err := http.Get("http://" + addr + "/healthz")
	if err != nil {
		t.Fatalf("a call after the signal: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !resp.Close {
		t.Errorf("a call after the signal: %s, connection given up: %t", resp.Status, resp.Close)
	}
	// The edge has one connection for all homes. It has to carry who comes meanwhile.
	for dialled := dials.Load(); time.Since(told) < stay*3/4; time.Sleep(20 * time.Millisecond) {
		resp, err := edge.Post("http://"+addr+"/home", "", strings.NewReader("hello"))
		if err != nil {
			t.Fatalf("a home %s after the signal: %v", time.Since(told), err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		if resp.ProtoMajor != 2 || resp.StatusCode != http.StatusOK || dials.Load() != dialled {
			t.Fatalf("a home %s after the signal: %s %s, %d new connections", time.Since(told), resp.Proto, resp.Status, dials.Load()-dialled)
		}
	}
	if took := (<-stopped).Sub(told); took < stay || took > stay+3*time.Second {
		t.Errorf("Run returned after %s, want %s", took, stay)
	}
}

// Outside Run, as in the unit tests of the handlers, there is nothing to end with.
func TestUntilStopWithoutAServer(t *testing.T) {
	ctx, cancel := UntilStop(context.Background())
	if ctx.Err() != nil {
		t.Error("it has ended already")
	}
	cancel()
	if ctx.Err() == nil {
		t.Error("cancel does not end it")
	}
}
