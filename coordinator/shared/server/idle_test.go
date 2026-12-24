package server

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestIdleLimit(t *testing.T) {
	const limit = 200 * time.Millisecond
	wrote := make(chan error, 1)
	mux := http.NewServeMux()
	mux.HandleFunc("/read", func(w http.ResponseWriter, r *http.Request) {
		b, err := io.ReadAll(r.Body)
		time.Sleep(2 * limit) // storing it takes longer than the limit
		if err == nil && r.Context().Err() != nil {
			t.Error("the request ended while its body was being stored")
		}
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
		}
		_, _ = w.Write(b)
	})
	mux.HandleFunc("/refuse", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusForbidden) })
	mux.HandleFunc("/write", func(w http.ResponseWriter, _ *http.Request) {
		buf := make([]byte, 1<<20)
		for {
			if _, err := w.Write(buf); err != nil {
				wrote <- err
				return
			}
		}
	})
	srv := httptest.NewServer(IdleLimit(limit)(mux))
	t.Cleanup(srv.Close) // after the connections below are closed: it waits for them

	// send returns the status line of the answer.
	send := func(path string, parts ...string) string {
		t.Helper()
		conn, err := net.Dial("tcp", srv.Listener.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.Close() })
		_, _ = fmt.Fprintf(conn, "PUT %s HTTP/1.1\r\nHost: x\r\nContent-Length: 8\r\n\r\n", path)
		for _, p := range parts {
			_, _ = fmt.Fprint(conn, p) // the answer says whether it arrived
			time.Sleep(limit / 2)
		}
		_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
		line, err := bufio.NewReader(conn).ReadString('\n')
		if err != nil {
			t.Fatalf("%s: no answer: %v", path, err)
		}
		return line
	}
	if got := send("/read", "ab", "cd", "ef", "gh"); !strings.Contains(got, " 200 ") {
		t.Errorf("a slow client: %q", got)
	}
	if got := send("/read", "ab"); !strings.Contains(got, " 400 ") {
		t.Errorf("a client that stops: %q", got)
	}
	if got := send("/refuse"); !strings.Contains(got, " 403 ") {
		t.Errorf("a client that is refused and sends nothing: %q", got)
	}

	resp, err := http.Get(srv.URL + "/write") // and takes nothing
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	select {
	case <-wrote:
	case <-time.After(10 * time.Second):
		t.Error("a client that takes nothing is not cut off")
	}
}
