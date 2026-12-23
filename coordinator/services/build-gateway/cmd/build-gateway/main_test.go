package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/metering"
)

// TestBuildValidator_SingleKey keeps the original single-key form working: a
// deployment that only sets BUILD_GATEWAY_STATIC_API_KEY (+ _WORKSPACE/_USER/
// _PLAN) must validate that one key unchanged.
func TestBuildValidator_SingleKey(t *testing.T) {
	t.Setenv("BUILD_GATEWAY_STATIC_API_KEY", "single-key")
	t.Setenv("BUILD_GATEWAY_STATIC_WORKSPACE", "ws-1")
	t.Setenv("BUILD_GATEWAY_STATIC_USER", "user-1")
	t.Setenv("BUILD_GATEWAY_STATIC_PLAN", "enterprise")
	t.Setenv("BUILD_GATEWAY_STATIC_API_KEYS", "")

	v := buildValidator(slog.Default())

	id, err := v.Validate(context.Background(), "single-key")
	if err != nil {
		t.Fatalf("single key must validate: %v", err)
	}
	if id.WorkspaceID != "ws-1" || id.UserID != "user-1" || id.Plan != "enterprise" {
		t.Fatalf("identity mismatch: %+v", id)
	}
	if _, err := v.Validate(context.Background(), "nope"); err != auth.ErrInvalidKey {
		t.Fatalf("unknown key must 401, got %v", err)
	}
}

// TestBuildValidator_MultiKeyCoexists is the #806 dog-food seam: a dedicated
// internal key provisioned via BUILD_GATEWAY_STATIC_API_KEYS must validate
// alongside — not evict — the original single key.
func TestBuildValidator_MultiKeyCoexists(t *testing.T) {
	t.Setenv("BUILD_GATEWAY_STATIC_API_KEY", "ping-key")
	t.Setenv("BUILD_GATEWAY_STATIC_WORKSPACE", "ping-ws")
	t.Setenv("BUILD_GATEWAY_STATIC_USER", "ping-user")
	t.Setenv("BUILD_GATEWAY_STATIC_PLAN", "enterprise")
	// Two extra entries: one fully specified (newline-separated), one with
	// only a workspace (user/plan default).
	t.Setenv("BUILD_GATEWAY_STATIC_API_KEYS",
		"dogfood-key=iogrid-ws:iogrid-user:enterprise\nbare-key=bare-ws")

	v := buildValidator(slog.Default())

	// Original key still valid.
	if id, err := v.Validate(context.Background(), "ping-key"); err != nil || id.WorkspaceID != "ping-ws" {
		t.Fatalf("original key must survive: id=%+v err=%v", id, err)
	}
	// Dedicated dog-food key valid with its own workspace/user/plan.
	id, err := v.Validate(context.Background(), "dogfood-key")
	if err != nil {
		t.Fatalf("dogfood key must validate: %v", err)
	}
	if id.WorkspaceID != "iogrid-ws" || id.UserID != "iogrid-user" || id.Plan != "enterprise" {
		t.Fatalf("dogfood identity mismatch: %+v", id)
	}
	// Bare entry: workspace only, defaults applied.
	bare, err := v.Validate(context.Background(), "bare-key")
	if err != nil {
		t.Fatalf("bare key must validate: %v", err)
	}
	if bare.WorkspaceID != "bare-ws" || bare.UserID != "" || bare.Plan != "free" {
		t.Fatalf("bare identity mismatch: %+v", bare)
	}
}

// TestBuildValidator_MultiKeyOnly proves the extra-keys env works even when the
// singular BUILD_GATEWAY_STATIC_API_KEY is unset (semicolon-separated form).
func TestBuildValidator_MultiKeyOnly(t *testing.T) {
	t.Setenv("BUILD_GATEWAY_STATIC_API_KEY", "")
	t.Setenv("BUILD_GATEWAY_STATIC_API_KEYS", "k1=ws1:u1:pro ; k2=ws2")

	v := buildValidator(slog.Default())

	if id, err := v.Validate(context.Background(), "k1"); err != nil || id.WorkspaceID != "ws1" || id.Plan != "pro" {
		t.Fatalf("k1 mismatch: id=%+v err=%v", id, err)
	}
	if id, err := v.Validate(context.Background(), "k2"); err != nil || id.WorkspaceID != "ws2" || id.Plan != "free" {
		t.Fatalf("k2 mismatch: id=%+v err=%v", id, err)
	}
}

// serveNATS speaks as much of the NATS protocol as a publisher needs, and sends
// the payload of every message it gets to got.
func serveNATS(l net.Listener, got chan<- string) {
	for {
		c, err := l.Accept()
		if err != nil {
			return
		}
		go func() {
			defer c.Close()
			_, _ = fmt.Fprint(c, `INFO {"server_id":"test","version":"2.10.0","proto":1,"max_payload":1048576}`+"\r\n")
			r := bufio.NewReader(c)
			for {
				line, err := r.ReadString('\n')
				if err != nil {
					return
				}
				switch f := strings.Fields(line); {
				case len(f) == 0:
				case f[0] == "PING":
					_, _ = fmt.Fprint(c, "PONG\r\n")
				case f[0] == "PUB":
					n, _ := strconv.Atoi(f[len(f)-1])
					body := make([]byte, n+len("\r\n"))
					if _, err := io.ReadFull(r, body); err != nil {
						return
					}
					got <- f[1] + " " + string(body[:n])
				}
			}
		}()
	}
}

// #843: everything restarts together and the gateway is up before NATS. An event
// that was not sent must be an error, or its build is marked as settled without
// ever reaching the provider's earnings. Once NATS is there, the next try gets
// through, without a restart and without the tries from before.
func TestBuildMeteringEmitter_NATSStartsLater(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	_ = l.Close()
	t.Setenv("NATS_URL", "nats://"+addr)
	em := buildMeteringEmitter(slog.Default())
	for i := 0; i < 3; i++ {
		start := time.Now()
		if err := em.Emit(context.Background(), metering.Event{BuildID: "early"}); err == nil {
			t.Fatal("the event was accepted while NATS was away")
		}
		if d := time.Since(start); d > 5*time.Second {
			t.Fatalf("it took %s to find that out; a settlement has one minute for everything", d)
		}
	}

	if l, err = net.Listen("tcp", addr); err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	got := make(chan string, 100)
	go serveNATS(l, got)
	deadline := time.Now().Add(20 * time.Second)
	for em.Emit(context.Background(), metering.Event{BuildID: "late"}) != nil {
		if time.Now().After(deadline) {
			t.Fatal("the gateway never connected to NATS")
		}
		time.Sleep(50 * time.Millisecond)
	}
	// Emit has returned, so the server has everything that was sent before.
	if msg := <-got; !strings.HasPrefix(msg, metering.Subject+" ") || !strings.Contains(msg, `"workload_id":"late"`) {
		t.Fatalf("published %q", msg)
	}
	if len(got) != 0 {
		t.Fatalf("published as well: %q", <-got)
	}
}

// A NATS_URL that cannot be used at all must not pass for metering either.
func TestBuildMeteringEmitter_BadURL(t *testing.T) {
	t.Setenv("NATS_URL", "nats://bad host:4222")
	if err := buildMeteringEmitter(slog.Default()).Emit(context.Background(), metering.Event{BuildID: "b"}); err == nil {
		t.Fatal("the event was accepted")
	}
}
