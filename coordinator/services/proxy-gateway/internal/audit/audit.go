// Package audit emits the structured audit events docs/LEGAL.md requires
// to be retained for 90 days, and the metering events the billing-svc
// consumes to invoice customers + pay providers.
//
// Two JetStream streams are used, both defined in shared/natsconn:
//
//   - AUDIT — every customer auth, every abuse-filter decision, every
//     connection accept/reject, on iogrid.audit.proxy.<event_kind>.
//
//   - BILLING — the traffic of every finished relay, on UsageSubject.
//
// When NATS_URL is unset both emitters fall back to slog so unit tests
// and local dev work offline.
package audit

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/iogrid/iogrid/coordinator/shared/natsconn"
)

// AuditSubject is the subject prefix used by the proxy-gateway. A dotted
// suffix (event_kind) is appended at publish time.
const AuditSubject = "iogrid.audit.proxy"

// UsageSubject is where billing-svc finds the traffic of the relays: its
// consumer takes BILLING.metering.> and nothing else.
const UsageSubject = "BILLING.metering.bandwidth"

// UsageWorkloadType is the workload_type of the usage_event row.
const UsageWorkloadType = "BANDWIDTH"

// providerShareCentsPerGiB is what the provider earns for customer traffic, the
// same as in vpn-svc (internal/earnings).
const providerShareCentsPerGiB = 28

const (
	bytesPerGiB  = 1 << 30
	usageQueue   = 10_000          // relays that ended while NATS was away
	usageRetry   = 2 * time.Second // pause between two tries
	usageLastTry = 5 * time.Second // for what is still queued at shutdown
)

// AuditEvent is the legal-retention audit payload. Mirrors the antiabuse
// event shape so downstream consumers can use a single schema.
type AuditEvent struct {
	Timestamp   time.Time         `json:"timestamp"`
	CustomerID  string            `json:"customer_id,omitempty"`
	WorkspaceID string            `json:"workspace_id,omitempty"`
	ProviderID  string            `json:"provider_id,omitempty"`
	SessionID   string            `json:"session_id,omitempty"`
	ClientAddr  string            `json:"client_addr,omitempty"`
	Destination string            `json:"destination,omitempty"`
	Protocol    string            `json:"protocol,omitempty"` // socks5 | http_connect
	EventKind   string            `json:"event_kind"`         // accepted | rejected | relay_started | relay_ended | failover
	Decision    string            `json:"decision,omitempty"` // allow | block | review
	Reason      string            `json:"reason,omitempty"`
	Categories  []string          `json:"categories,omitempty"`
	TraceID     string            `json:"trace_id,omitempty"`
	Metadata    map[string]string `json:"metadata,omitempty"`
}

// Relay is one finished relay.
type Relay struct {
	WorkloadID  string
	WorkspaceID string
	ProviderID  string
	BytesIn     uint64
	BytesOut    uint64
}

// usageEvent is the JSON envelope that billing-svc's metering consumer decodes.
// Field tags MUST match its metering.Event verbatim.
type usageEvent struct {
	WorkloadID   string `json:"workload_id"`
	WorkspaceID  string `json:"workspace_id"`
	ProviderID   string `json:"provider_id,omitempty"`
	WorkloadType string `json:"workload_type"`
	Quantity     int64  `json:"quantity"`
	CostCents    int64  `json:"cost_cents"`
	Currency     string `json:"currency,omitempty"`
	RecordedAt   string `json:"recorded_at"`
}

// Emitter publishes AuditEvent and usage records to JetStream.
type Emitter struct {
	logger *slog.Logger
	nats   *natsconn.Client // nil without NATS_URL
	usage  chan usageEvent
	sent   chan struct{} // closed when nothing is left to send
	quit   context.CancelFunc

	mu       sync.Mutex
	closed   bool
	fraction map[string]uint64 // by provider: what is not a whole cent yet
}

// Options configures the Emitter.
type Options struct {
	NATSURL string
	Logger  *slog.Logger
}

// New constructs an Emitter. NATS may be away.
func New(opts Options) *Emitter {
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	e := &Emitter{logger: logger, fraction: map[string]uint64{}}
	if opts.NATSURL == "" {
		logger.Info("proxy audit/billing emitter using slog fallback (NATS_URL unset)")
		return e
	}
	client, err := natsconn.Open(opts.NATSURL, "iogrid-proxy-gateway", logger, natsconn.Audit, natsconn.Billing)
	if err != nil {
		logger.Error("proxy emitter NATS setup failed; falling back to slog",
			slog.String("error", err.Error()))
		return e
	}
	e.nats = client
	e.usage = make(chan usageEvent, usageQueue)
	e.sent = make(chan struct{})
	var ctx context.Context
	ctx, e.quit = context.WithCancel(context.Background())
	go e.sendUsage(ctx)
	return e
}

// Close sends what is still queued, if NATS is there, and ends the connection.
func (e *Emitter) Close() {
	e.mu.Lock()
	first := !e.closed
	e.closed = true
	e.mu.Unlock()
	if e.nats == nil || !first {
		return
	}
	close(e.usage)
	select {
	case <-e.sent:
	case <-time.After(usageLastTry):
	}
	e.quit()
	<-e.sent
	e.nats.Close()
}

// EmitAudit publishes an AuditEvent. Always logs at INFO so even if
// JetStream is unavailable the operator gets a structured line.
func (e *Emitter) EmitAudit(ctx context.Context, ev AuditEvent) error {
	if ev.Timestamp.IsZero() {
		ev.Timestamp = time.Now()
	}
	e.logger.Info("proxy_audit",
		slog.String("event_kind", ev.EventKind),
		slog.String("protocol", ev.Protocol),
		slog.String("destination", ev.Destination),
		slog.String("decision", ev.Decision),
		slog.String("reason", ev.Reason),
		slog.String("customer_id", ev.CustomerID),
		slog.String("provider_id", ev.ProviderID),
		slog.String("session_id", ev.SessionID),
		slog.String("trace_id", ev.TraceID),
	)
	if e.nats == nil {
		return nil
	}
	body, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	subj := AuditSubject + "." + sanitiseSubjectToken(ev.EventKind)
	err = e.nats.Publish(ctx, subj, body)
	if err != nil && !errors.Is(err, context.Canceled) {
		e.logger.Warn("proxy audit publish failed", slog.String("error", err.Error()))
		return err
	}
	return nil
}

// EmitUsage reports the traffic of a finished relay. Nothing else has a record
// of it, so it waits in memory while NATS is away.
//
// It is one event per relay, with the totals: billing-svc stores one row per
// workload_id, so of several events only the first would count.
func (e *Emitter) EmitUsage(r Relay) {
	// As in vpn-svc, the larger direction is what the provider is paid for.
	bytes := max(r.BytesIn, r.BytesOut)
	if bytes == 0 {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	// Most relays are worth less than a cent. The rest counts for the next one.
	worth := e.fraction[r.ProviderID] + bytes*providerShareCentsPerGiB
	e.fraction[r.ProviderID] = worth % bytesPerGiB
	ev := usageEvent{
		WorkloadID:   r.WorkloadID,
		WorkspaceID:  r.WorkspaceID,
		ProviderID:   r.ProviderID,
		WorkloadType: UsageWorkloadType,
		Quantity:     int64(bytes),
		CostCents:    int64(worth / bytesPerGiB),
		Currency:     "USD",
		RecordedAt:   time.Now().UTC().Format(time.RFC3339),
	}
	if e.nats == nil {
		e.logger.Info("proxy_usage", slog.Any("event", ev))
		return
	}
	if !e.closed {
		select {
		case e.usage <- ev:
			return
		default:
		}
	}
	e.lost(ev)
}

// sendUsage publishes the queued events, each until it is stored.
func (e *Emitter) sendUsage(ctx context.Context) {
	defer close(e.sent)
	for ev := range e.usage {
		body, err := json.Marshal(ev)
		for err == nil && ctx.Err() == nil {
			if perr := e.nats.Publish(ctx, UsageSubject, body); perr == nil {
				break
			}
			select {
			case <-ctx.Done():
			case <-time.After(usageRetry):
			}
		}
		if err != nil || ctx.Err() != nil {
			e.lost(ev)
		}
	}
}

// lost leaves the only trace of an event that could not be stored.
func (e *Emitter) lost(ev usageEvent) {
	e.logger.Error("proxy usage was not stored; the provider is not paid for it", slog.Any("event", ev))
}

// sanitiseSubjectToken keeps NATS subject tokens lowercase and dot-free.
func sanitiseSubjectToken(s string) string {
	if s == "" {
		return "unknown"
	}
	out := make([]rune, 0, len(s))
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z',
			r >= '0' && r <= '9',
			r == '_', r == '-':
			out = append(out, r)
		case r >= 'A' && r <= 'Z':
			out = append(out, r+('a'-'A'))
		default:
			out = append(out, '_')
		}
	}
	return string(out)
}
