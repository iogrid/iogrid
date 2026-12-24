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
