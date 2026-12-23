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
	"fmt"
	"log/slog"
	"maps"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"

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
	usageKey     = "iogrid:proxy:usage" // in Valkey: what NATS has not stored yet, by workload_id
	usageMemory  = 10_000               // events that Valkey did not take either
	usageLook    = 10 * time.Second     // for what another proxy-gateway left in Valkey
	usageRetry   = 2 * time.Second      // pause after something did not work
	usageLastTry = 15 * time.Second     // at shutdown, for what is only in memory
	valkeyLimit  = 2 * time.Second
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
	valkey *redis.Client    // nil without REDIS_URL
	wake   chan struct{}    // there is something to send
	quit   context.CancelFunc
	done   chan struct{}       // closed when sendUsage has ended
	sent   map[string]struct{} // workload_ids that NATS has and that Valkey did not let go yet; only for sendWaiting

	mu       sync.Mutex
	closed   bool
	memory   map[string]string // usage that is not in Valkey, by workload_id
	fraction map[string]uint64 // by provider: what is not a whole cent yet
}

// Options configures the Emitter.
type Options struct {
	NATSURL string
	Valkey  *redis.Client // may be nil
	Logger  *slog.Logger
}

// New constructs an Emitter. NATS and Valkey may be away.
func New(opts Options) *Emitter {
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	e := &Emitter{logger: logger, valkey: opts.Valkey, sent: map[string]struct{}{}, memory: map[string]string{}, fraction: map[string]uint64{}}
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
	e.wake = make(chan struct{}, 1)
	e.done = make(chan struct{})
	var ctx context.Context
	ctx, e.quit = context.WithCancel(context.Background())
	go e.sendUsage(ctx)
	return e
}

// Close sends what waits, if NATS is there, and ends the connection. What is in
// Valkey can stay there, only what is in nothing but memory gets more tries.
func (e *Emitter) Close() {
	e.mu.Lock()
	first := !e.closed
	e.closed = true
	e.mu.Unlock()
	if e.nats == nil || !first {
		return
	}
	defer e.nats.Close()
	e.quit()
	<-e.done
	ctx, cancel := context.WithTimeout(context.Background(), usageLastTry)
	defer cancel()
	for {
		err := e.sendWaiting(ctx)
		left := e.inMemory()
		if len(left) == 0 {
			if err != nil {
				e.logger.Info("proxy usage that is not sent yet stays in Valkey", slog.String("error", err.Error()))
			}
			return
		}
		select {
		case <-ctx.Done():
			for _, body := range left {
				e.lost(body)
			}
			return
		case <-time.After(usageRetry):
		}
	}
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
// of it, so it waits in Valkey until NATS has stored it.
//
// It is one event per relay, with the totals: billing-svc stores one row per
// workload_id, so of several events only the first would count.
func (e *Emitter) EmitUsage(r Relay) {
	// As in vpn-svc, the larger direction is what the provider is paid for.
	bytes := max(r.BytesIn, r.BytesOut)
	if bytes == 0 {
		return
	}
	// Most relays are worth less than a cent. The rest counts for the next one.
	e.mu.Lock()
	worth := e.fraction[r.ProviderID] + bytes*providerShareCentsPerGiB
	e.fraction[r.ProviderID] = worth % bytesPerGiB
	e.mu.Unlock()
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
	body, _ := json.Marshal(ev) // strings and numbers
	kept := false
	if e.valkey != nil {
		err := e.keep(context.Background(), map[string]string{ev.WorkloadID: string(body)})
		if kept = err == nil; !kept {
			e.logger.Warn("Valkey did not take proxy usage, it waits in memory", slog.String("error", err.Error()))
		}
	}
	if !kept && !e.remember(ev.WorkloadID, string(body)) {
		e.lost(string(body))
	}
	select {
	case e.wake <- struct{}{}:
	default:
	}
}

// keep puts events into Valkey, where they outlast this process.
func (e *Emitter) keep(ctx context.Context, events map[string]string) error {
	ctx, cancel := context.WithTimeout(ctx, valkeyLimit)
	defer cancel()
	return e.valkey.HSet(ctx, usageKey, events).Err()
}

// remember puts an event into memory, if there is room and somebody to send it.
func (e *Emitter) remember(id, body string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed || len(e.memory) >= usageMemory {
		return false
	}
	e.memory[id] = body
	return true
}

// sendUsage publishes what waits until ctx ends.
func (e *Emitter) sendUsage(ctx context.Context) {
	defer close(e.done)
	last := ""
	for {
		wait, cause := usageLook, ""
		if err := e.sendWaiting(ctx); err != nil && ctx.Err() == nil {
			wait, cause = usageRetry, err.Error()
			if cause != last {
				e.logger.Warn("sending proxy usage does not work yet, trying goes on", slog.String("error", cause))
			}
		}
		last = cause
		select {
		case <-ctx.Done():
			return
		case <-e.wake:
		case <-time.After(wait):
		}
	}
}

// sendWaiting publishes every event that waits, also those that a proxy-gateway
// left in Valkey which is gone. An event can be sent twice, by two of them or
// after a crash: billing-svc stores it once. Never by two goroutines at a time.
func (e *Emitter) sendWaiting(ctx context.Context) error {
	memory := e.inMemory()
	inValkey := len(memory) > 0 && e.valkey != nil && e.keep(ctx, memory) == nil
	for id, body := range memory {
		if !inValkey {
			if err := e.nats.Publish(ctx, UsageSubject, []byte(body)); err != nil {
				return fmt.Errorf("NATS: %w", err)
			}
		}
		e.mu.Lock()
		delete(e.memory, id)
		e.mu.Unlock()
	}
	if e.valkey == nil {
		return nil
	}
	var refused redis.Error
	for cursor := uint64(0); ; {
		page, next, err := e.valkey.HScan(ctx, usageKey, cursor, "", 100).Result()
		if err != nil {
			return fmt.Errorf("read usage in Valkey: %w", err)
		}
		for i := 0; i+1 < len(page); i += 2 { // workload_id, event
			if _, sent := e.sent[page[i]]; !sent {
				if err := e.nats.Publish(ctx, UsageSubject, []byte(page[i+1])); err != nil {
					return fmt.Errorf("NATS: %w", err)
				}
				e.sent[page[i]] = struct{}{}
			}
			// With a full disk Valkey answers and takes no write. The events
			// behind this one can still be sent.
			err := e.valkey.HDel(ctx, usageKey, page[i]).Err()
			if err != nil && !errors.As(err, &refused) {
				return fmt.Errorf("take sent usage out of Valkey: %w", err)
			}
			if err == nil {
				delete(e.sent, page[i])
			}
		}
		if next == 0 {
			if refused != nil {
				return fmt.Errorf("take sent usage out of Valkey: %w", refused)
			}
			return nil
		}
		cursor = next
	}
}

func (e *Emitter) inMemory() map[string]string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return maps.Clone(e.memory)
}

// lost leaves the only trace of an event that could not be stored.
func (e *Emitter) lost(body string) {
	e.logger.Error("proxy usage was not stored; the provider is not paid for it", slog.Any("event", json.RawMessage(body)))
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
