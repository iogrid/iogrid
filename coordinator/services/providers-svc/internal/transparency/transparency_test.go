package transparency

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/iogrid/iogrid/coordinator/services/providers-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/natsconn"
)

// TestBridge_ApplyEvent_ProjectsToAuditEvent — the canonical happy
// path. Inputs a proxy-gateway abuse_flagged AuditEvent (carrying a
// provider_id from a sticky binding) and asserts the bridge writes
// an EVENT_KIND_ABUSE_FLAGGED row into the providers Store with the
// abuse_reason metadata carried through.
func TestBridge_ApplyEvent_ProjectsToAuditEvent(t *testing.T) {
	st := store.NewInMemory()
	pid := uuid.NewString()

	payload, err := json.Marshal(map[string]any{
		"timestamp":    time.Now().UTC().Format(time.RFC3339Nano),
		"customer_id":  "cust-1",
		"workspace_id": "ws-1",
		"provider_id":  pid,
		"session_id":   "sess-1",
		"destination":  "malware.testing.google.test:443",
		"protocol":     "socks5",
		"event_kind":   "abuse_flagged",
		"decision":     "block",
		"reason":       "phishtank_listed",
		"trace_id":     "trace-1",
		"metadata":     map[string]string{"client_addr": "203.0.113.7:55001"},
	})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	b := &Bridge{Store: st}
	row, err := b.ApplyEvent(context.Background(), payload)
	if err != nil {
		t.Fatalf("ApplyEvent: %v", err)
	}
	if row.Kind != "EVENT_KIND_ABUSE_FLAGGED" {
		t.Fatalf("kind = %q, want EVENT_KIND_ABUSE_FLAGGED", row.Kind)
	}
	if row.ProviderID != pid {
		t.Fatalf("provider_id = %q, want %q", row.ProviderID, pid)
	}
	if row.DestinationSummary != "malware.testing.google.test:443" {
		t.Fatalf("destination_summary = %q", row.DestinationSummary)
	}
	if row.Metadata["abuse_reason"] != "phishtank_listed" {
		t.Fatalf("metadata[abuse_reason] = %q", row.Metadata["abuse_reason"])
	}
	if row.Metadata["protocol"] != "socks5" {
		t.Fatalf("metadata[protocol] = %q", row.Metadata["protocol"])
	}
	if row.Metadata["trace_id"] != "trace-1" {
		t.Fatalf("metadata[trace_id] = %q", row.Metadata["trace_id"])
	}
	if row.Metadata["client_addr"] != "203.0.113.7:55001" {
		t.Fatalf("metadata[client_addr] dropped from passthrough; got %v", row.Metadata)
	}

	// And the store must surface it on List.
	events, _, err := st.ListAuditEvents(context.Background(), pid, store.AuditQuery{})
	if err != nil {
		t.Fatalf("ListAuditEvents: %v", err)
	}
	if len(events) != 1 || events[0].Kind != "EVENT_KIND_ABUSE_FLAGGED" {
		t.Fatalf("store list = %+v", events)
	}
}

// TestBridge_ApplyEvent_DropsEventsWithoutProviderID — events with
// no provider_id (no sticky binding) MUST be dropped from the per-
// provider feed. The AUDIT stream in NATS still retains the row for
// legal evidence; this bridge's sole job is the per-provider
// projection. Dropping returns a zero-value row + no error.
func TestBridge_ApplyEvent_DropsEventsWithoutProviderID(t *testing.T) {
	st := store.NewInMemory()
	payload, _ := json.Marshal(map[string]any{
		"event_kind":  "abuse_flagged",
		"reason":      "outbound_port_blocked",
		"destination": "mail.example:25",
	})

	b := &Bridge{Store: st}
	row, err := b.ApplyEvent(context.Background(), payload)
	if err != nil {
		t.Fatalf("ApplyEvent: %v", err)
	}
	if row.Kind != "" {
		t.Fatalf("expected zero row when provider_id is empty; got %+v", row)
	}
	// And no row landed in the store.
	events, _, _ := st.ListAuditEvents(context.Background(), "any", store.AuditQuery{})
	if len(events) != 0 {
		t.Fatalf("expected zero rows; got %+v", events)
	}
}

// An event that can never be stored becomes a dead letter. Its reason names no value,
// and no key of a map either.
func TestBridge_ApplyEvent_Unusable(t *testing.T) {
	const mark = "203.0.113.7"
	b := &Bridge{Store: store.NewInMemory()}
	for payload, want := range map[string]string{
		mark:                              "it is not JSON of the agreed form",
		`{"provider_id":"` + mark + `"}`:  "provider_id is not a UUID",
		`{"reason":["` + mark + `"]}`:     `the field "reason" has the wrong type`,
		`{"metadata":{"` + mark + `":1}}`: `the field "metadata" has the wrong type`,
		`{"timestamp":"` + mark + `"}`:    "it is not JSON of the agreed form",
	} {
		_, err := b.ApplyEvent(context.Background(), []byte(payload))
		var unusable natsconn.Unusable
		if !errors.As(err, &unusable) || unusable.Reason != want {
			t.Errorf("%s: %v, want %q", payload, err, want)
		}
	}
}

type refusing struct {
	store.Store
	err error
}

func (r refusing) AppendAuditEvent(context.Context, store.AuditEvent) error { return r.err }

func TestBridge_ApplyEvent_StoreErrors(t *testing.T) {
	payload := []byte(`{"provider_id":"` + uuid.NewString() + `"}`)
	for code, forGood := range map[string]bool{"22021": true, "57P01": false} {
		b := &Bridge{Store: refusing{err: fmt.Errorf("insert audit event: %w", &pgconn.PgError{Code: code})}}
		_, err := b.ApplyEvent(context.Background(), payload)
		var unusable natsconn.Unusable
		if err == nil || errors.As(err, &unusable) != forGood {
			t.Errorf("%s: %v", code, err)
		}
	}
}

// The stream delivers at least once, and a dead letter can be played in again.
func TestBridge_ApplyEvent_TwiceIsOnce(t *testing.T) {
	st, pid := store.NewInMemory(), uuid.NewString()
	sub, cancel := st.SubscribeAuditEvents(pid)
	defer cancel()
	b := &Bridge{Store: st}
	one, two := uuid.NewString(), uuid.NewString()
	for _, id := range []string{one, two, one} {
		row, err := b.ApplyEvent(context.Background(), []byte(`{"id":"`+id+`","timestamp":"2026-12-25T00:00:00Z","provider_id":"`+pid+`"}`))
		if err != nil || row.ID != id {
			t.Fatalf("%s is the row %s (%v)", id, row.ID, err)
		}
	}
	events, _, err := st.ListAuditEvents(context.Background(), pid, store.AuditQuery{})
	if err != nil || len(events) != 2 || len(sub) != 2 {
		t.Errorf("%d rows, %d sent to the page, want 2 and 2 (%v)", len(events), len(sub), err)
	}
}

// The provider sees the id. One that is made from the event would tell him the address of
// the customer: he could try one after the other.
func TestBridge_ApplyEvent_WithoutAnIDItIsRandom(t *testing.T) {
	b, seen := &Bridge{Store: store.NewInMemory()}, map[string]bool{}
	for _, id := range []string{"", "", "203.0.113.7", "203.0.113.7"} {
		row, err := b.ApplyEvent(context.Background(), []byte(`{"id":"`+id+`","client_addr":"203.0.113.7:1","timestamp":"2026-12-25T00:00:00Z","provider_id":"`+uuid.Nil.String()+`"}`))
		if _, bad := uuid.Parse(row.ID); err != nil || bad != nil || seen[row.ID] {
			t.Errorf("with the id %q: %+v (%v)", id, row, err)
		}
		seen[row.ID] = true
	}
}

// TestBridge_ApplyEvent_StreamFanout — when the bridge writes a row
// the in-process StreamAuditEvents subscriber gets the same row on
// its channel. This is the load-bearing wire-up between proxy-gateway
// abuse decisions and the provider's live transparency feed.
func TestBridge_ApplyEvent_StreamFanout(t *testing.T) {
	st := store.NewInMemory()
	pid := uuid.NewString()
	sub, cancel := st.SubscribeAuditEvents(pid)
	defer cancel()

	payload, _ := json.Marshal(map[string]any{
		"provider_id": pid,
		"event_kind":  "abuse_flagged",
		"reason":      "phishtank_listed",
		"destination": "phishing-test.iogrid.org:443",
	})
	b := &Bridge{Store: st}
	if _, err := b.ApplyEvent(context.Background(), payload); err != nil {
		t.Fatalf("ApplyEvent: %v", err)
	}

	select {
	case got := <-sub:
		if got.Kind != "EVENT_KIND_ABUSE_FLAGGED" {
			t.Fatalf("subscriber received kind=%q, want EVENT_KIND_ABUSE_FLAGGED", got.Kind)
		}
		if got.DestinationSummary != "phishing-test.iogrid.org:443" {
			t.Fatalf("subscriber dest=%q", got.DestinationSummary)
		}
	case <-time.After(time.Second):
		t.Fatal("subscriber did not receive event in 1s")
	}
}
