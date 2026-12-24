package server

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
)

// The whole way through Run. A body comes in eight parts, and the test says how many of them
// arrive and how much time is between two.
func TestBodyWithin(t *testing.T) {
	const limit = 400 * time.Millisecond
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	_ = l.Close()
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan error, 1)
	read := func(work time.Duration) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			b, err := io.ReadAll(r.Body)
			if err != nil {
				w.WriteHeader(http.StatusRequestTimeout)
				return
			}
			time.Sleep(work)
			if r.Context().Err() != nil {
				t.Errorf("%s ended after its body was in", r.URL)
			}
			_, _ = w.Write(b)
		}
	}
	go func() {
		done <- Run(ctx, Options{ServiceName: "test", ListenAddr: addr, LongLivedStreams: true, BodyWithin: limit, Mount: func(r chi.Router) {
			r.Post("/read", read(0))
			r.Post("/work", read(2*limit))
			r.Post("/refuse", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusForbidden) })
			r.With(IdleLimit(10*limit)).Post("/file", read(0))
			r.Mount("/calls/", EndlessBody(read(0), "/calls/stream"))
		}})
	}()
	t.Cleanup(func() { stop(); <-done })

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
			break
		} else if i == 100 {
			t.Fatal(err)
		}
		time.Sleep(20 * time.Millisecond)
	}

	for _, c := range []struct {
		path  string
		parts int
		pause time.Duration
		want  int
	}{
		{"/read", 8, 0, http.StatusOK},
		{"/work", 8, 0, http.StatusOK}, // longer than the limit, after the body
		{"/read", 3, 0, http.StatusRequestTimeout},
		{"/read", 8, limit / 4, http.StatusRequestTimeout}, // each part in time, all of them not
		{"/refuse", 0, 0, http.StatusForbidden},
		{"/nothing", 0, 0, http.StatusNotFound},
		{"/file", 8, limit / 4, http.StatusOK},
		{"/calls/stream", 8, limit / 4, http.StatusOK},
		{"/calls/other", 8, limit / 4, http.StatusRequestTimeout},
	} {
		for name, client := range clients {
			t.Run(fmt.Sprintf("%s %d parts %v apart, %s", c.path, c.parts, c.pause, name), func(t *testing.T) {
				t.Parallel()
				body, parts := io.Pipe()
				t.Cleanup(func() { _ = parts.Close() })
				go func() {
					for range c.parts {
						if _, err := parts.Write([]byte("x")); err != nil {
							return
						}
						time.Sleep(c.pause)
					}
					if c.parts == 8 {
						_ = parts.Close()
					}
				}()
				req, err := http.NewRequest(http.MethodPost, "http://"+addr+c.path, body)
				if err != nil {
					t.Fatal(err)
				}
				req.ContentLength = 8
				begin := time.Now()
				resp, err := client.Do(req)
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = resp.Body.Close() }()
				if took := time.Since(begin); resp.StatusCode != c.want || took > 10*time.Second {
					t.Errorf("%s after %v, want %d", resp.Status, took, c.want)
				}
			})
		}
	}
}

// A service that says nothing of it has a limit too.
func TestBodyWithin_WithoutAWord(t *testing.T) {
	t.Parallel()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	_ = l.Close()
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, Options{ListenAddr: addr, LongLivedStreams: true}) }()
	t.Cleanup(func() { stop(); <-done })
	var conn net.Conn
	for i := 0; ; i++ {
		if conn, err = net.Dial("tcp", addr); err == nil {
			break
		} else if i == 100 {
			t.Fatal(err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	defer func() { _ = conn.Close() }()
	begin := time.Now()
	_, _ = fmt.Fprint(conn, "POST /healthz HTTP/1.1\r\nHost: x\r\nContent-Length: 8\r\n\r\n")
	_ = conn.SetReadDeadline(begin.Add(2 * bodyWithin))
	if _, err := conn.Read(make([]byte, 1)); err != nil {
		t.Errorf("no answer after %v: %v", time.Since(begin), err)
	}
}
