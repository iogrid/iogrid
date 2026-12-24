package audit

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
)

// TestEmitter_SlogFallback verifies the emitter is usable even when
// NATS_URL is unset (the local-dev / unit-test path).
func TestEmitter_SlogFallback(t *testing.T) {
	e := New(Options{})
	defer e.Close(context.Background())
	if err := e.EmitAudit(context.Background(), AuditEvent{
		EventKind:   "accepted",
		Protocol:    "socks5",
		Destination: "example.com:443",
		CustomerID:  "cust-1",
		ProviderID:  "prov-1",
	}); err != nil {
		t.Fatalf("EmitAudit err: %v", err)
	}
}

func TestSanitiseSubjectToken(t *testing.T) {
	cases := []struct{ in, want string }{
		{"", "unknown"},
		{"Accepted", "accepted"},
		{"relay started", "relay_started"},
		{"abc-123", "abc-123"},
		{"a.b/c", "a_b_c"},
	}
	for _, c := range cases {
		if got := sanitiseSubjectToken(c.in); got != c.want {
			t.Fatalf("sanitiseSubjectToken(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// A web page is many relays, and each of them is worth less than a cent.
func TestUsagePaysSmallRelaysTogether(t *testing.T) {
	var out bytes.Buffer
	e := New(Options{Logger: slog.New(slog.NewJSONHandler(&out, nil))})
	defer e.Close(context.Background())
	const size, relays = 10 << 20, 100
	for i := 0; i < relays; i++ {
		e.EmitUsage(Relay{WorkloadID: "w", WorkspaceID: "ws", ProviderID: "p", BytesIn: size, BytesOut: 5})
		e.EmitUsage(Relay{WorkloadID: "unused", WorkspaceID: "ws", ProviderID: "p"})
	}
	var n, bytes, cents int64
	for _, line := range strings.Split(out.String(), "\n") {
		var got struct {
			Msg   string
			Event usageEvent
		}
		if json.Unmarshal([]byte(line), &got) != nil || got.Msg != "proxy_usage" {
			continue
		}
		if got.Event.WorkloadID != "w" || got.Event.WorkspaceID != "ws" || got.Event.ProviderID != "p" ||
			got.Event.WorkloadType != "BANDWIDTH" || got.Event.Currency != "USD" || got.Event.RecordedAt == "" {
			t.Fatalf("event %+v", got.Event)
		}
		n, bytes, cents = n+1, bytes+got.Event.Quantity, cents+got.Event.CostCents
	}
	if want := int64(size * relays * providerShareCentsPerGiB / bytesPerGiB); n != relays || bytes != size*relays || cents != want {
		t.Errorf("%d events, %d bytes, %d cents; want %d, %d, %d", n, bytes, cents, relays, size*relays, want)
	}
}
