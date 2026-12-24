// Package transparency consumes proxy-gateway abuse-decision audit
// events from the AUDIT JetStream and projects them into the
// providers-svc audit_events table so the per-provider transparency
// feed (StreamAuditEvents) surfaces the same EVENT_KIND_ABUSE_FLAGGED
// rows the web management plane already renders for other event kinds.
//
// Bridge subject: "iogrid.audit.proxy.abuse_flagged".
//
// Wire-up:
//
//  1. proxy-gateway emits AuditEvent{EventKind:"abuse_flagged", ...}
//     to NATS at iogrid.audit.proxy.abuse_flagged on every block.
//  2. This package subscribes to that subject with a durable consumer
//     and on each message:
//       - drops events with no provider_id (no sticky binding existed,
//         so no per-provider feed can render them; the AUDIT stream
//         still retains the legal-evidence row).
//       - maps the payload onto store.AuditEvent{Kind:
//         "EVENT_KIND_ABUSE_FLAGGED"}.
//       - calls Store.AppendAuditEvent, which both inserts into
//         audit_events AND fans out to the in-process subscriber set
//         feeding StreamAuditEvents. The row has the id of the event, so
//         an event that comes twice is one row.
//       - puts an event that can never be stored aside as a dead letter.
//
// Fail mode: bridge errors NEVER block the proxy data plane — the
// proxy's own AUDIT stream is the source of legal-retention truth.
// The bridge's only job is the per-provider projection. While NATS or
// the Store is away the events wait in the stream.
//
// Refs #360.
package transparency

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/nats-io/nats.go/jetstream"

	"github.com/iogrid/iogrid/coordinator/services/providers-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/db"
	"github.com/iogrid/iogrid/coordinator/shared/natsconn"
)

// proxyAuditEvent mirrors proxy-gateway's audit.AuditEvent shape
// (decoded from the JetStream payload). Keep the JSON tags in sync
// with coordinator/services/proxy-gateway/internal/audit.AuditEvent.
type proxyAuditEvent struct {
	ID          string            `json:"id,omitempty"`
	Timestamp   time.Time         `json:"timestamp"`
	CustomerID  string            `json:"customer_id,omitempty"`
	WorkspaceID string            `json:"workspace_id,omitempty"`
	ProviderID  string            `json:"provider_id,omitempty"`
	SessionID   string            `json:"session_id,omitempty"`
	ClientAddr  string            `json:"client_addr,omitempty"`
	Destination string            `json:"destination,omitempty"`
	Protocol    string            `json:"protocol,omitempty"`
	EventKind   string            `json:"event_kind"`
	Decision    string            `json:"decision,omitempty"`
	Reason      string            `json:"reason,omitempty"`
	Categories  []string          `json:"categories,omitempty"`
	TraceID     string            `json:"trace_id,omitempty"`
	Metadata    map[string]string `json:"metadata,omitempty"`
}

// Bridge subscribes to the AUDIT stream and projects abuse_flagged
// events into the providers-svc Store.
type Bridge struct {
	Store  store.Store
	Logger *slog.Logger
}

// Start launches the receive loop in a goroutine and returns at once with a
// func that ends it. NATS may be away. An empty natsURL disables the bridge:
// the providers-svc binary keeps running with the per-provider abuse feed
// simply empty (local dev).
func Start(ctx context.Context, b *Bridge, natsURL string) (stop func(), err error) {
	stop = func() {}
	if b == nil || b.Store == nil {
		return stop, errors.New("transparency: Bridge.Store is required")
	}
	if b.Logger == nil {
		b.Logger = slog.Default()
	}
	if natsURL == "" {
		b.Logger.Warn("transparency abuse bridge disabled (NATS_URL unset)",
			slog.String("impact", "per-provider transparency feed will not surface antiabuse blocks until NATS is wired"),
		)
		return stop, nil
	}
	client, err := natsconn.Open(natsURL, "iogrid-providers-svc-abuse-bridge", b.Logger, natsconn.Audit, natsconn.DeadLetters)
	if err != nil {
		return stop, err
	}
	// How often an event is tried, and why, is in natsconn/consumers.go.
	go client.Consume(ctx, natsconn.AbuseFeed, func(ctx context.Context, msg jetstream.Msg) error {
		_, err := b.ApplyEvent(ctx, msg.Data())
		return err
	})
	return client.Close, nil
}

// ApplyEvent appends an EVENT_KIND_ABUSE_FLAGGED row to the Store for a
// proxy-gateway audit payload (JSON bytes) and returns it. An event without a
// provider_id has no per-provider feed that could show it; it yields a zero
// value, and the AUDIT stream keeps it for legal retention. An event that no
// later try can store is natsconn.Unusable.
func (b *Bridge) ApplyEvent(ctx context.Context, payload []byte) (store.AuditEvent, error) {
	var ev proxyAuditEvent
	if err := json.Unmarshal(payload, &ev); err != nil {
		return store.AuditEvent{}, natsconn.Unusable{Reason: natsconn.JSONFault(err)}
	}
	if ev.ProviderID == "" {
		return store.AuditEvent{}, nil
	}
	if _, err := uuid.Parse(ev.ProviderID); err != nil {
		return store.AuditEvent{}, natsconn.Unusable{Reason: "provider_id is not a UUID"}
	}
	occurred := ev.Timestamp
	if occurred.IsZero() {
		occurred = time.Now().UTC()
	}
	meta := make(map[string]string, len(ev.Metadata)+6)
	for k, v := range ev.Metadata {
		meta[k] = v
	}
	meta["abuse_reason"] = ev.Reason
	if ev.Decision != "" {
		meta["abuse_decision"] = ev.Decision
	}
	if ev.Protocol != "" {
		meta["protocol"] = ev.Protocol
	}
	if ev.SessionID != "" {
		meta["session_id"] = ev.SessionID
	}
	if ev.TraceID != "" {
		meta["trace_id"] = ev.TraceID
	}
	if ev.WorkspaceID != "" {
		meta["workspace_id"] = ev.WorkspaceID
	}
	row := store.AuditEvent{
		ID:                 rowID(&ev),
		ProviderID:         ev.ProviderID,
		Kind:               "EVENT_KIND_ABUSE_FLAGGED",
		OccurredAt:         occurred,
		Category:           firstCategory(ev.Categories),
		DestinationSummary: ev.Destination,
		Metadata:           meta,
	}
	err := b.Store.AppendAuditEvent(ctx, row)
	if reason, forGood := db.Refused(err); forGood {
		err = natsconn.Unusable{Reason: reason}
	}
	if err != nil {
		return store.AuditEvent{}, err
	}
	return row, nil
}

// rowID is the random number that proxy-gateway gave the event, so an event that comes
// twice is one row. The provider sees it: it is never made from the event, which has the
// address of the customer. An event of an older proxy-gateway has none and gets one here;
// should it come twice, it is there twice.
func rowID(ev *proxyAuditEvent) string {
	id, err := uuid.Parse(ev.ID)
	if err != nil {
		id = uuid.New()
	}
	return id.String()
}

func firstCategory(cats []string) string {
	if len(cats) == 0 {
		return ""
	}
	return cats[0]
}
