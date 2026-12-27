//go:build integration

package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/iogrid/iogrid/coordinator/direct"
)

// connect is a customer's end of the direct way to the program. It returns how it ends.
func (h *house) connect(key string) (*direct.End, <-chan error) {
	h.Helper()
	end, err := direct.New(direct.Config{
		URL: h.customer.url() + "/v1/programs/" + program + "/direct", Header: http.Header{"Authorization": {"Bearer " + key}}, Version: "test",
	})
	if err != nil {
		h.Fatal(err)
	}
	ctx, stop := context.WithCancel(context.Background())
	var all sync.WaitGroup
	over := make(chan error, 1)
	all.Go(func() { over <- end.Run(ctx) })
	h.Cleanup(func() { stop(); all.Wait() })
	return end, over
}

// directly asks the program over the connection itself. It says which way that has gone.
func (h *house) directly(what string, end *direct.End) string {
	h.Helper()
	homes := end.Nearest()
	if len(homes) == 0 || homes[0].Now() == nil {
		return "no connection"
	}
	r, err := http.NewRequestWithContext(h.Context(), http.MethodPost, "http://localhost/"+secretBit, strings.NewReader("hello"))
	if err != nil {
		h.Fatal(err)
	}
	answer, err := homes[0].RoundTrip(r)
	if err != nil {
		h.Errorf("%s: %v", what, err)
		return "failed"
	}
	defer func() { _ = answer.Body.Close() }()
	if said, err := io.ReadAll(answer.Body); err != nil || string(said) != "POST /"+secretBit+"\nhello" {
		h.Errorf("%s: %q %v", what, said, err)
	}
	return homes[0].Now().Way
}

func (h *house) soon(what string, is func() bool) {
	h.Helper()
	for began := time.Now(); !is(); time.Sleep(10 * time.Millisecond) {
		if time.Since(began) > soon {
			h.Fatal(what)
		}
	}
}

// A customer's end reaches the program without us, through the real gateway and the daemon's own line. The door goes on
// as before.
func TestADirectWay(t *testing.T) {
	h := build(t)
	old, addr := h.pod() // it makes the tables, and the switch is off
	h.move(addr)
	_, over := h.connect(mine)
	select {
	case err := <-over:
		if err == nil {
			t.Error("the switch is off, and somebody is introduced")
		}
		t.Logf("while the switch is off a customer's end says: %v", err)
	case <-time.After(soon):
		t.Error("the switch is off, and a customer's end does not know")
	}
	_ = old.cmd.Process.Signal(syscall.SIGTERM)
	old.hasEnded(t)

	// No server of the internet is asked in a test. Both are on this computer and need none.
	h.env = append(h.env, "PROGRAM_GATEWAY_DIRECT=on", "PROGRAM_GATEWAY_STUN=127.0.0.1:9")
	pod, addr := h.pod()
	h.way.to.Store(&addr)
	h.customer.to.Store(&addr)
	home := h.computer("DIRECT=1")
	h.works()

	_, over = h.connect(his)
	select {
	case err := <-over:
		if !errors.Is(err, direct.ErrRefused) {
			t.Errorf("somebody else's key: %v", err)
		}
	case <-time.After(soon):
		t.Error("somebody else's key is not refused")
	}

	end, over := h.connect(mine)
	h.soon("there is no direct way", func() bool { return h.directly("the first ones", end) == direct.ByDirect })
	h.works()
	if _, _, metrics := h.get(addr, "/metrics"); !strings.Contains(metrics, `program_gateway_ways_total{kind="host",way="direct"} 1`) {
		t.Error("nobody counts the direct ways")
	}

	// The computer has no line to us, and the customer's end none either: the two need nobody.
	h.way.closed.Store(true)
	h.customer.closed.Store(true)
	h.way.cut()
	h.customer.cut()
	home.says(t, "down")
	for range 20 {
		if way := h.directly("without us", end); way != direct.ByDirect {
			t.Fatalf("without us: %s", way)
		}
		time.Sleep(50 * time.Millisecond)
	}
	h.way.closed.Store(false)
	h.customer.closed.Store(false)
	home.says(t, "up")
	h.works()

	// A new version of ours: the direct connection stays, and the old pod does not wait for it.
	next, to := h.pod()
	_ = pod.cmd.Process.Signal(syscall.SIGTERM)
	h.way.to.Store(&to)
	h.customer.to.Store(&to)
	ended := make(chan struct{})
	go func() { defer close(ended); pod.hasEnded(t) }()
	for done := false; !done; time.Sleep(50 * time.Millisecond) {
		if way := h.directly("during the change", end); way != direct.ByDirect {
			t.Fatalf("during the change: %s", way)
		}
		select {
		case <-ended:
			done = true
		default:
		}
	}
	h.works()

	// The program is not this customer's any more.
	h.exec(`UPDATE programs SET workspace_id = $2 WHERE id = $1`, program, hisSpace)
	select {
	case err := <-over:
		if !errors.Is(err, direct.ErrRefused) {
			t.Error(err)
		}
	case <-time.After(soon):
		t.Error("the program belongs to somebody else, and the connection goes on")
	}

	_ = home.input.Close()
	home.hasEnded(t)
	_ = next.cmd.Process.Signal(syscall.SIGTERM)
	next.hasEnded(t)
	for _, not := range []string{secretBit, mine, his, token, h.credential, "DATA RACE"} {
		for _, one := range []*started{old, pod, next, home} {
			if strings.Contains(one.log.String(), not) {
				t.Errorf("%q is in a log", not)
			}
		}
	}
}

func (h *house) get(addr, path string) (int, http.Header, string) {
	h.Helper()
	answer, err := http.Get("http://" + addr + path) //nolint:noctx // our own address
	if err != nil {
		h.Fatal(err)
	}
	defer func() { _ = answer.Body.Close() }()
	body, err := io.ReadAll(answer.Body)
	if err != nil {
		h.Fatal(err)
	}
	return answer.StatusCode, answer.Header, string(body)
}
