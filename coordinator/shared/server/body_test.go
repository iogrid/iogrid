package server

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/shared/freeport"
)

// The whole way through Run. A body comes in eight parts, and the test says how many of them
// arrive and how much time is between two.
func TestBodyWithin(t *testing.T) {
	const limit = 400 * time.Millisecond
	addr := freeport.Addr(t)
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan error, 1)
	read := func(work time.Duration) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			b, err := io.ReadAll(r.Body)
			if err != nil {
				if !Late(err) || err.Error() != "the body of the request did not arrive in time" {
					t.Errorf("%s: %v", r.URL, err)
				}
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
			// Whoever only listens has no body, and no limit.
			r.Get("/feed", func(w http.ResponseWriter, r *http.Request) {
				for range 4 {
					_, _ = io.WriteString(w, "x")
					_ = http.NewResponseController(w).Flush()
					time.Sleep(limit)
				}
				if r.Context().Err() != nil {
					t.Error("the feed ended")
				}
			})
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

	for name, client := range clients {
		t.Run("a feed, "+name, func(t *testing.T) {
			t.Parallel()
			resp, err := client.Get("http://" + addr + "/feed")
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = resp.Body.Close() }()
			if b, err := io.ReadAll(resp.Body); err != nil || string(b) != "xxxx" {
				t.Errorf("%q, %v", b, err)
			}
		})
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
				// The client waits for the body before it says that there was no answer.
				defer time.AfterFunc(10*time.Second, func() { _ = parts.Close() }).Stop()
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

// A service that says nothing of it has a limit too, and plain words for it.
func TestBodyWithin_WithoutAWord(t *testing.T) {
	for _, streams := range []bool{true, false} {
		t.Run(fmt.Sprintf("with streams %v", streams), func(t *testing.T) {
			t.Parallel()
			addr := freeport.Addr(t)
			ctx, stop := context.WithCancel(context.Background())
			done := make(chan error, 1)
			go func() {
				done <- Run(ctx, Options{ListenAddr: addr, LongLivedStreams: streams, Mount: func(r chi.Router) {
					r.Post("/read", func(w http.ResponseWriter, r *http.Request) {
						_, err := io.ReadAll(r.Body)
						_, _ = fmt.Fprint(w, err)
					})
				}})
			}()
			t.Cleanup(func() { stop(); <-done })
			var conn net.Conn
			var err error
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
			_, _ = fmt.Fprint(conn, "POST /read HTTP/1.1\r\nHost: x\r\nContent-Length: 8\r\n\r\n")
			_ = conn.SetReadDeadline(begin.Add(time.Minute))
			resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
			if err != nil {
				t.Fatalf("no answer after %v: %v", time.Since(begin), err)
			}
			b, _ := io.ReadAll(resp.Body)
			// The calls of the daemon have 15 s.
			if took := time.Since(begin); took < 15*time.Second || string(b) != (lateError{}).Error() {
				t.Errorf("after %v: %s", took, b)
			}
		})
	}
}
