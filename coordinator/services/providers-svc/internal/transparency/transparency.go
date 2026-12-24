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
//         feeding StreamAuditEvents.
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
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/nats-io/nats.go/jetstream"

	"github.com/iogrid/iogrid/coordinator/services/providers-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/natsconn"
)

// AbuseSubject is the proxy-gateway abuse_flagged subject (a NATS
// subject token, lower-cased + dot-free, matches proxy-gateway's
// sanitiseSubjectToken("abuse_flagged")).
const AbuseSubject = "iogrid.audit.proxy.abuse_flagged"

// ConsumerName is the durable consumer name. One per providers-svc
// replica; JetStream load-balances delivery across replicas with the
// same durable name + same filter subject.
const ConsumerName = "providers-svc-abuse-bridge"

// redeliverAfter is the pause before an event that the Store did not take is
// tried again.
const redeliverAfter = 10 * time.Second

// proxyAuditEvent mirrors proxy-gateway's audit.AuditEvent shape
// (decoded from the JetStream payload). Keep the JSON tags in sync
// with coordinator/services/proxy-gateway/internal/audit.AuditEvent.
type proxyAuditEvent struct {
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
	client, err := natsconn.Open(natsURL, "iogrid-providers-svc-abuse-bridge", b.Logger, natsconn.Audit)
	if err != nil {
		return stop, err
	}
	// The default is to deliver everything that the stream still has: a block
	// that proxy-gateway reported before this consumer existed counts too.
	go client.Consume(ctx, natsconn.Audit, jetstream.ConsumerConfig{
		Durable:       ConsumerName,
		FilterSubject: AbuseSubject,
		AckPolicy:     jetstream.AckExplicitPolicy,
	}, b.handleMessage)
	return client.Close, nil
}

// errUnusable is an event that no later try can store.
var errUnusable = errors.New("unusable event")

func (b *Bridge) handleMessage(ctx context.Context, msg jetstream.Msg) {
	_, err := b.ApplyEvent(ctx, msg.Data())
	switch {
	case errors.Is(err, errUnusable):
		b.Logger.Warn("transparency abuse bridge: dropping an event", slog.String("error", err.Error()))
		_ = msg.Term()
	case err != nil:
		b.Logger.Warn("transparency abuse bridge: store insert failed, will redeliver",
			slog.String("error", err.Error()))
		_ = msg.NakWithDelay(redeliverAfter)
	default:
		_ = msg.Ack()
	}
}

// ApplyEvent appends an EVENT_KIND_ABUSE_FLAGGED row to the Store for a
// proxy-gateway audit payload (JSON bytes) and returns it. An event without a
// provider_id has no per-provider feed that could show it; it yields a zero
// value, and the AUDIT stream keeps it for legal retention.
func (b *Bridge) ApplyEvent(ctx context.Context, payload []byte) (store.AuditEvent, error) {
	var ev proxyAuditEvent
	if err := json.Unmarshal(payload, &ev); err != nil {
		return store.AuditEvent{}, fmt.Errorf("%w: decode: %w", errUnusable, err)
	}
	if ev.ProviderID == "" {
		return store.AuditEvent{}, nil
	}
	if _, err := uuid.Parse(ev.ProviderID); err != nil {
		return store.AuditEvent{}, fmt.Errorf("%w: provider_id: %w", errUnusable, err)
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
		ProviderID:         ev.ProviderID,
		Kind:               "EVENT_KIND_ABUSE_FLAGGED",
		OccurredAt:         occurred,
		Category:           firstCategory(ev.Categories),
		DestinationSummary: ev.Destination,
		Metadata:           meta,
	}
	if err := b.Store.AppendAuditEvent(ctx, row); err != nil {
		return store.AuditEvent{}, err
	}
	return row, nil
}

func firstCategory(cats []string) string {
	if len(cats) == 0 {
		return ""
	}
	return cats[0]
}
