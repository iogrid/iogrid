package meet

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/synctest"
	"time"

	"github.com/coder/websocket"

	"github.com/iogrid/iogrid/coordinator/direct"
)

// A home that floods us with words loses its pipe. So many as it may say pass.
func TestAHomeThatFloodsUsIsCutOff(t *testing.T) {
	again := direct.AppendRecord(nil, direct.RecordText, direct.Message{Kind: direct.Again}.Write())
	for n, want := range map[int]error{wordsOfHome.Most: io.EOF, wordsOfHome.Most + 1: errFlood} {
		synctest.Test(t, func(t *testing.T) {
			service := &Service{Open: func(_ context.Context, _ Run, up io.Reader) (io.ReadCloser, error) {
				go func() { _, _ = io.Copy(io.Discard, up) }()
				return io.NopCloser(bytes.NewReader(bytes.Repeat(again, n))), nil
			}}
			c := &customer{service: service, words: make(chan []byte, 9), packets: direct.NewWaiting()}
			h := &home{customer: c, over: make(chan struct{}), words: make(chan []byte, 9), packets: direct.NewWaiting()}
			if err := h.open(t.Context()); !errors.Is(err, want) {
				t.Errorf("%d words: %v, not %v", n, err, want)
			}
		})
	}
}

// The same for a customer's end.
func TestACustomerWhoFloodsUsIsCutOff(t *testing.T) {
	s := &Service{Log: slog.New(slog.DiscardHandler)}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.Serve(w, r, func(context.Context, string) (To, error) {
			return To{Who: "a", Runs: func(context.Context) ([]Run, error) { return nil, nil }}, nil
		})
	}))
	defer server.Close()
	ctx, stop := context.WithTimeout(t.Context(), time.Minute)
	defer stop()
	ws, _, err := websocket.Dial(ctx, server.URL, &websocket.DialOptions{Subprotocols: []string{direct.Protocol}})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ws.CloseNow() }()
	say := func(m direct.Message) error { return ws.Write(ctx, websocket.MessageText, m.Write()) }
	if err := say(direct.Message{Kind: direct.Hello, Version: "test", Cert: newKey(t).Cert()}); err != nil {
		t.Fatal(err)
	}
	ended := make(chan string, 1)
	go func() {
		for {
			_, raw, err := ws.Read(ctx)
			if err != nil {
				ended <- err.Error()
				return
			}
			if m, _ := direct.Read(raw); m.Kind == direct.Bye {
				ended <- m.Why
				return
			}
		}
	}()
	way := direct.Message{Kind: direct.Way, Slot: 1, Way: direct.ByDirect}
	for range words.Most {
		if err := say(way); err != nil {
			t.Fatalf("it is cut off too early: %v", err)
		}
	}
	if err := ws.Ping(ctx); err != nil {
		t.Fatalf("so many are usual: %v", err)
	}
	// Any computer says more than 200 in a second.
	for began := time.Now(); time.Since(began) < 20*time.Second && say(way) == nil; {
		select {
		case why := <-ended:
			if why != "words" {
				t.Errorf("it ends with %q", why)
			}
			return
		default:
		}
	}
	select {
	case why := <-ended:
		if why != "words" {
			t.Errorf("it ends with %q", why)
		}
	case <-time.After(5 * time.Second):
		t.Error("it goes on")
	}
}
