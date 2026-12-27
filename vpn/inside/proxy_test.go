package inside

import (
	"bufio"
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"testing"
	"time"
)

// Go's own HTTP client speaks both kinds, so it says whether this is right.
func TestProxyForTheProgramsOfThisComputer(t *testing.T) {
	site := func(w http.ResponseWriter, r *http.Request) { _, _ = io.Copy(w, r.Body) }
	plain, secure := httptest.NewServer(http.HandlerFunc(site)), httptest.NewTLSServer(http.HandlerFunc(site))
	defer plain.Close()
	defer secure.Close()
	real := map[string]string{"plain.example:80": plain.Listener.Addr().String(), "secure.example:443": secure.Listener.Addr().String()}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ended := make(chan error, 1)
	go func() {
		ended <- Proxy(l, func(ctx context.Context, network, address string) (net.Conn, error) {
			if real[address] == "" {
				return nil, net.ErrClosed
			}
			return (&net.Dialer{}).DialContext(ctx, network, real[address])
		})
	}()
	long := strings.Repeat("all of it arrives ", 50_000)
	for _, kind := range []string{"http", "socks5h", "socks5"} {
		client := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{
			Proxy:           http.ProxyURL(&url.URL{Scheme: kind, Host: l.Addr().String()}),
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}} //nolint:gosec // a server of this test
		for _, at := range []string{"http://plain.example/", "https://secure.example/"} {
			resp, err := client.Post(at, "text/plain", strings.NewReader(long))
			if err != nil {
				t.Fatalf("%s, %s: %v", kind, at, err)
			}
			got, err := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if err != nil || resp.StatusCode != http.StatusOK || string(got) != long {
				t.Errorf("%s, %s: %d, %d bytes, %v", kind, at, resp.StatusCode, len(got), err)
			}
		}
		resp, err := client.Get("http://nobody.example/")
		if kind == "http" {
			if err != nil || resp.StatusCode != http.StatusBadGateway {
				t.Errorf("%v %v", resp, err)
			}
		} else if err == nil {
			t.Error("nobody answers?")
		}
		client.CloseIdleConnections()
	}
	_ = l.Close()
	<-ended

	open, err := net.Listen("tcp", "0.0.0.0:0")
	if err != nil {
		t.Fatal(err)
	}
	if err := Proxy(open, nil); err == nil || !strings.Contains(err.Error(), "own") {
		t.Errorf("it serves the whole network: %v", err)
	}
}

// A site answers while the request is still coming: here the second half is sent only when the answer to the first one is
// there.
func TestAnAnswerThatBeginsBeforeTheRequestHasEnded(t *testing.T) {
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		both := http.NewResponseController(w)
		if err := both.EnableFullDuplex(); err != nil {
			t.Error(err)
		}
		for part := make([]byte, 4096); ; {
			n, err := r.Body.Read(part)
			_, _ = w.Write(part[:n])
			_ = both.Flush()
			if err != nil {
				return
			}
		}
	}))
	defer site.Close()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	go func() {
		_ = Proxy(l, func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, site.Listener.Addr().String())
		})
	}()
	c, err := net.Dial("tcp", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	_ = c.SetDeadline(time.Now().Add(10 * time.Second))
	half := strings.Repeat("half of it ", 5_000)
	if _, err := fmt.Fprintf(c, "POST http://plain.example/ HTTP/1.1\r\nHost: plain.example\r\nContent-Length: %d\r\n\r\n%s", 2*len(half), half); err != nil {
		t.Fatal(err)
	}
	resp, err := http.ReadResponse(bufio.NewReader(c), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	got := make([]byte, len(half))
	if n, err := io.ReadFull(resp.Body, got); err != nil || string(got) != half {
		t.Fatalf("%d bytes of the first half, %v", n, err)
	}
	if _, err := io.WriteString(c, half); err != nil {
		t.Fatal(err)
	}
	if rest, err := io.ReadAll(resp.Body); err != nil || string(rest) != half {
		t.Errorf("%d bytes of the second half, %v", len(rest), err)
	}
}

// Two of these stacks, back to back.
func TestTwoEndsOfALine(t *testing.T) {
	a, err := New(netip.MustParseAddr("198.18.111.2"), netip.MustParseAddr("198.18.111.1"), 1280)
	if err != nil {
		t.Fatal(err)
	}
	b, err := New(netip.MustParseAddr("198.18.111.1"), netip.MustParseAddr("198.18.111.2"), 1280)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = a.Close(); _ = b.Close() }()
	pass := func(from, to *Net) {
		packets, sizes := make([][]byte, batch), make([]int, batch)
		for i := range packets {
			packets[i] = make([]byte, 16+1280)
		}
		for {
			n, err := from.Read(packets, sizes, 16)
			if err != nil {
				return
			}
			out := make([][]byte, n)
			for i := range n {
				out[i] = packets[i][:16+sizes[i]]
			}
			_, _ = to.Write(out, 16)
		}
	}
	go pass(a, b)
	go pass(b, a)
	l, err := b.Listen(80)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		c, err := l.Accept()
		if err != nil {
			return
		}
		_, _ = io.Copy(c, c)
		_ = c.Close()
	}()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	c, err := a.DialContext(ctx, "tcp", "198.18.111.1:80")
	if err != nil {
		t.Fatal(err)
	}
	text := strings.Repeat("there and back ", 200_000)
	go func() {
		_, _ = io.WriteString(c, text)
		_ = c.(interface{ CloseWrite() error }).CloseWrite()
	}()
	if got, err := io.ReadAll(c); err != nil || string(got) != text {
		t.Errorf("%d bytes, %v", len(got), err)
	}
	if _, err := a.DialContext(ctx, "tcp", "[2001:db8::1]:80"); err == nil {
		t.Error("IPv6 does not go through the home")
	}
}
