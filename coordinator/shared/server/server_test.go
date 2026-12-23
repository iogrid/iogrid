package server

import (
	"context"
	"io"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
)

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
