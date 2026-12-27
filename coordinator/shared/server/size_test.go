package server

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/shared/freeport"
)

// The whole way through Run, over both protocols, with a body that says its length and with
// one that does not.
func TestBodySize(t *testing.T) {
	const mb = 1 << 20
	for _, streams := range []bool{true, false} {
		addr := freeport.Addr(t)
		ctx, stop := context.WithCancel(context.Background())
		done := make(chan error, 1)
		count := func(w http.ResponseWriter, r *http.Request) {
			n, err := io.Copy(io.Discard, r.Body)
			if err != nil {
				http.Error(w, "the handler: "+err.Error(), BodyStatus(err))
				return
			}
			_, _ = fmt.Fprint(w, n)
		}
		go func() {
			done <- Run(ctx, Options{ListenAddr: addr, LongLivedStreams: streams,
				LargerBodies: map[string]int64{
					"POST /orders": mb, "PUT /orders/{id}/file": OwnSize, "POST /own.Service/*": OwnSize,
				},
				Mount: func(r chi.Router) {
					r.Post("/json", count)
					r.Post("/login", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusForbidden) })
					r.Route("/orders", func(r chi.Router) {
						r.Post("/", count)
						r.Post("/{id}", count)
						r.Put("/{id}/file", count)
						r.Post("/{id}/file", count)
					})
					r.Mount("/own.Service/", http.HandlerFunc(count))
				}})
		}()
		t.Cleanup(func() { stop(); <-done })
		clients := protocols(t, addr)

		const small, large = `"message":"the body of the request is larger than 64 KB"`, `"message":"the body of the request is larger than 1024 KB"`
		for _, c := range []struct {
			method, path string
			size         int
			want         int
			text         string // of the answer
		}{
			{"POST", "/json", 0, 200, "0"},
			{"POST", "/json", JSONSize, 200, "65536"},
			{"POST", "/json", JSONSize + 1, 413, small},
			{"POST", "/json", 5 * mb, 413, small},
			{"GET", "/json", JSONSize + 1, 413, small},
			{"POST", "/login", JSONSize, 403, ""},
			{"POST", "/login", JSONSize + 1, 413, small},
			{"POST", "/a-route-of-tomorrow", JSONSize, 404, ""},
			{"POST", "/a-route-of-tomorrow", JSONSize + 1, 413, small},
			{"POST", "/orders", mb, 200, "1048576"},
			{"POST", "/orders", mb + 1, 413, large},
			{"POST", "/orders/7", JSONSize + 1, 413, small},
			{"PUT", "/orders/7/file", 5 * mb, 200, "5242880"},
			{"POST", "/orders/7/file", JSONSize + 1, 413, small},
			{"PUT", "/orders/a%2Fb/file", 5 * mb, 200, "5242880"}, // one name, as chi reads it
			{"PUT", "/orders/7%2Ffile", JSONSize + 1, 413, small}, // no file
			{"POST", "/own.Service/Call", 5 * mb, 200, "5242880"},
			{"POST", "/own.ServiceOfAnother/Call", JSONSize + 1, 413, small},
		} {
			for protocol, client := range clients {
				for _, length := range []string{"its length", "no length"} {
					t.Run(fmt.Sprintf("%s %s with %d bytes and %s, %s, streams %v", c.method, c.path, c.size, length, protocol, streams), func(t *testing.T) {
						t.Parallel()
						var body io.Reader = strings.NewReader(strings.Repeat("x", c.size))
						if length == "no length" {
							body = io.MultiReader(body) // the client cannot ask this one
						}
						status, text, h := send(t, client, c.method, "http://"+addr+c.path, body, nil)
						if c.size > mb && c.path == "/orders" && length == "no length" {
							// Its handler counts it, and has to ask for the status.
							if status != 413 || text != "the handler: the body of the request is larger than 1024 KB\n" {
								t.Errorf("%d %s", status, text)
							}
							return
						}
						if status != c.want || !strings.Contains(text, c.text) {
							t.Errorf("%d %s, want %d %s", status, text, c.want, c.text)
						}
						if status == 413 && (h.Get("Content-Type") != "application/json" || h.Get("Cache-Control") != "no-store" || !strings.Contains(text, `"code":"too_large","error":"too_large"`)) {
							t.Errorf("%v: %s", h, text)
						}
					})
				}
			}
		}
		for protocol, client := range clients {
			for _, c := range []struct {
				header, value, path string
				want                int
			}{
				{"Content-Encoding", "gzip", "/json", 415},
				{"Connect-Content-Encoding", "gzip", "/json", 415},
				{"Grpc-Encoding", "gzip", "/json", 415},
				{"Content-Encoding", "br", "/json", 415},
				{"Content-Encoding", "gzip", "/orders", 415},
				{"Content-Encoding", "identity", "/json", 200},
				{"Content-Encoding", "gzip", "/own.Service/Call", 200}, // it counts what it unpacks
			} {
				t.Run(fmt.Sprintf("%s: %s on %s, %s, streams %v", c.header, c.value, c.path, protocol, streams), func(t *testing.T) {
					t.Parallel()
					status, text, h := send(t, client, "POST", "http://"+addr+c.path, strings.NewReader("x"), map[string]string{c.header: c.value})
					if status != c.want {
						t.Errorf("%d %s, want %d", status, text, c.want)
					}
					if status == 415 && (h.Get("Accept-Encoding") != "identity" || h.Get("Cache-Control") != "no-store" || !strings.Contains(text, `"message":"a compressed body is not taken here"`)) {
						t.Errorf("%v %s", h, text)
					}
				})
			}
		}
	}
}

// Most callers send all of a body before they look for an answer. They hear that it is too large as well.
func TestBodySize_SendsFirst(t *testing.T) {
	const mb = 1 << 20
	addr := freeport.Addr(t)
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- Run(ctx, Options{ListenAddr: addr, LongLivedStreams: true, LargerBodies: map[string]int64{"POST /orders": 8 * mb},
			Mount: func(r chi.Router) {
				never := func(http.ResponseWriter, *http.Request) { t.Error("the handler runs") }
				r.Post("/orders", never)
				r.Post("/json", never)
			}})
	}()
	t.Cleanup(func() { stop(); <-done })
	protocols(t, addr)
	for _, c := range []struct {
		path   string
		size   int
		length bool
	}{
		{"/orders", 8*mb + 1, true}, {"/orders", 16 * mb, true}, {"/json", JSONSize + 1, true}, {"/json", 6 * JSONSize, true}, {"/json", 6 * JSONSize, false},
	} {
		conn, err := net.Dial("tcp", addr)
		if err != nil {
			t.Fatal(err)
		}
		head, end := fmt.Sprintf("Content-Length: %d\r\n\r\n", c.size), ""
		if !c.length {
			head, end = fmt.Sprintf("Transfer-Encoding: chunked\r\n\r\n%x\r\n", c.size), "\r\n0\r\n\r\n"
		}
		_, err = io.WriteString(conn, "POST "+c.path+" HTTP/1.1\r\nHost: x\r\n"+head+strings.Repeat("x", c.size)+end)
		if err != nil {
			t.Errorf("%+v: it cannot be sent: %v", c, err)
		}
		_ = conn.SetReadDeadline(time.Now().Add(20 * time.Second))
		if resp, err := http.ReadResponse(bufio.NewReader(conn), nil); err != nil || resp.StatusCode != http.StatusRequestEntityTooLarge {
			t.Errorf("%+v: %+v, %v", c, resp, err)
		}
		_ = conn.Close()
	}

	// Who asks before he sends hears it at once, and is not told to send.
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	_, _ = fmt.Fprintf(conn, "POST /orders HTTP/1.1\r\nHost: x\r\nExpect: 100-continue\r\nContent-Length: %d\r\n\r\n", 9*mb)
	_ = conn.SetReadDeadline(time.Now().Add(readOnWithin / 2))
	if resp, err := http.ReadResponse(bufio.NewReader(conn), nil); err != nil || resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Errorf("who asks before: %+v, %v", resp, err)
	}
}

// Who sends a little now and then is not waited for longer than the others, also where a file may take its time.
func TestReadOn_AnEndlessBody(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(IdleLimit(time.Minute)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ReadOn(w, r, 1<<20)
		w.WriteHeader(http.StatusUnauthorized)
	})))
	t.Cleanup(srv.Close)
	conn, err := net.Dial("tcp", srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	_, _ = fmt.Fprintf(conn, "POST / HTTP/1.1\r\nHost: x\r\nContent-Length: %d\r\n\r\n", 1<<20)
	go func() {
		for { // until it is closed
			if _, err := conn.Write([]byte("x")); err != nil {
				return
			}
			time.Sleep(readOnWithin / 20)
		}
	}()
	_ = conn.SetReadDeadline(time.Now().Add(3 * readOnWithin))
	if resp, err := http.ReadResponse(bufio.NewReader(conn), nil); err != nil || resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("%+v, %v", resp, err)
	}
}

// A body without a length that ends too early or comes too late is no whole one for its
// handler, although a part of it was read before.
func TestBodySize_NotWhole(t *testing.T) {
	const limit = 300 * time.Millisecond
	got := make(chan error, 1)
	addr := freeport.Addr(t)
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- Run(ctx, Options{ListenAddr: addr, LongLivedStreams: true, BodyWithin: limit, Mount: func(r chi.Router) {
			r.Post("/json", func(w http.ResponseWriter, r *http.Request) {
				b, err := io.ReadAll(r.Body)
				if string(b) != "half" {
					t.Errorf("the handler got %q", b)
				}
				got <- err
				w.WriteHeader(BodyStatus(err))
			})
		}})
	}()
	t.Cleanup(func() { stop(); <-done })
	for protocol, client := range protocols(t, addr) {
		body, in := io.Pipe()
		go func() { _, _ = in.Write([]byte("half")) }()
		status, _, _ := send(t, client, "POST", "http://"+addr+"/json", body, nil)
		if err := <-got; status != http.StatusRequestTimeout || !Late(err) {
			t.Errorf("late, %s: %d %v", protocol, status, err)
		}

		body, in = io.Pipe()
		go func() {
			_, _ = in.Write([]byte("half"))
			_ = in.CloseWithError(io.ErrClosedPipe)
		}()
		req, err := http.NewRequest("POST", "http://"+addr+"/json", body)
		if err != nil {
			t.Fatal(err)
		}
		if resp, err := client.Do(req); err == nil {
			_ = resp.Body.Close()
		}
		if err := <-got; err == nil {
			t.Errorf("cut, %s: the handler takes the half for all of it", protocol)
		}
	}
}

// protocols returns a client for each protocol once the server answers.
func protocols(t *testing.T, addr string) map[string]*http.Client {
	t.Helper()
	clients := map[string]*http.Client{}
	for name, set := range map[string]func(*http.Protocols, bool){
		"HTTP/1": (*http.Protocols).SetHTTP1, "HTTP/2": (*http.Protocols).SetUnencryptedHTTP2,
	} {
		var p http.Protocols
		set(&p, true)
		clients[name] = &http.Client{Transport: &http.Transport{Protocols: &p}, Timeout: 20 * time.Second}
	}
	for i := 0; ; i++ {
		if resp, err := clients["HTTP/1"].Get("http://" + addr + "/healthz"); err == nil {
			_ = resp.Body.Close()
			return clients
		} else if i == 100 {
			t.Fatal(err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func send(t *testing.T, client *http.Client, method, url string, body io.Reader, headers map[string]string) (int, string, http.Header) {
	t.Helper()
	req, err := http.NewRequest(method, url, body)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b), resp.Header
}
