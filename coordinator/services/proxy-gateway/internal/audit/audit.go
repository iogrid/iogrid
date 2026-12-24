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
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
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
	usageKey     = "iogrid:proxy:usage" // the hash in Valkey: events by workload_id
	usageMemory  = 10_000               // events that neither NATS nor Valkey has taken
	usageLimit   = time.Second          // for one call to either of them
	usagePause   = 2 * time.Second      // between two rounds
	auditLimit   = 5 * time.Second
	auditsAtOnce = 1000                 // entries of the audit on their way to NATS
)

// AuditEvent is the legal-retention audit payload. Mirrors the antiabuse
// event shape so downstream consumers can use a single schema.
type AuditEvent struct {
	// ID is a random number that EmitAudit gives the event. providers-svc shows a block
	// under it, so it must not be made from anything in the event: the provider is not
	// told the address of the customer, and could try addresses until one fits.
	ID          string            `json:"id"`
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
//
// An event of usage is in one of these places:
//
//   - memory, from the end of its relay until NATS or Valkey has said that it has
//     the event. EmitUsage tries NATS and then Valkey at once, whatever else waits.
//     When both fail, the rounds go on with it. A crash loses what is here, and
//     Close writes it to the log.
//   - Valkey, only when NATS did not take the event. The rounds of any
//     proxy-gateway send it and then remove it.
//   - NATS, from where billing-svc stores one row per workload_id.
//
// An event can come to NATS more than once: when the answer of NATS or Valkey is
// late, when two proxy-gateways send what waits in Valkey, and when one crashes
// before it has removed what it sent. For billing-svc that is one event.
type Emitter struct {
	logger  *slog.Logger
	publish func(ctx context.Context, subject string, data []byte) error // nil without NATS_URL
	valkey  *redis.Client                                                // nil without REDIS_URL
	limit   time.Duration
	pause   time.Duration
	quit    context.CancelFunc
	done    chan struct{} // closed when the rounds have ended

	natsFails atomic.Bool   // the last event that was sent did not get into NATS
	audits    chan struct{} // one place for each entry of the audit on its way

	mu       sync.Mutex
	closed   bool
	memory   map[string]unsent // by workload_id
	fraction map[string]uint64 // by provider: what is not a whole cent yet
}

// unsent is an event that is only in memory.
type unsent struct {
	body string
	left bool // EmitUsage is through with it, it is up to the rounds
}

// Options configures the Emitter.
type Options struct {
	NATSURL string
	Valkey  *redis.Client // may be nil; its calls must end at their deadline
	Logger  *slog.Logger
}

// New constructs an Emitter. NATS and Valkey may be away.
func New(opts Options) *Emitter {
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	e := &Emitter{
		logger: logger, valkey: opts.Valkey, limit: usageLimit, pause: usagePause,
		audits: make(chan struct{}, auditsAtOnce), memory: map[string]unsent{}, fraction: map[string]uint64{},
	}
	if opts.NATSURL == "" {
		logger.Error("NATS_URL is not set: usage only goes to the log, so no customer is billed and no provider is paid")
		return e
	}
	client, err := natsconn.Open(opts.NATSURL, "iogrid-proxy-gateway", logger, natsconn.Audit, natsconn.Billing)
	if err != nil {
		logger.Error("proxy emitter NATS setup failed; falling back to slog",
			slog.String("error", err.Error()))
		return e
	}
	e.start(client.Publish)
	return e
}

func (e *Emitter) start(publish func(context.Context, string, []byte) error) {
	ctx, quit := context.WithCancel(context.Background())
	e.publish, e.quit, e.done = publish, quit, make(chan struct{})
	go e.rounds(ctx)
}

// Close waits until all usage is in NATS or in Valkey, but not longer than ctx. What
// is only in memory then ends as lines of the log. The connections end with the
// process.
func (e *Emitter) Close(ctx context.Context) {
	if e.publish == nil {
		return
	}
	e.quit()
	select {
	case <-e.done:
	case <-ctx.Done():
	}
	for range cap(e.audits) { // all places are free: nothing is on its way
		select {
		case e.audits <- struct{}{}:
		case <-ctx.Done():
		}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.closed = true
	for _, u := range e.memory {
		e.lost(u.body)
	}
	clear(e.memory)
}

// EmitAudit writes an AuditEvent to the log and publishes it. No customer waits for
// NATS: what it does not take in time is only in the log.
func (e *Emitter) EmitAudit(ctx context.Context, ev AuditEvent) {
	ev.ID = uuid.NewString()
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
	if e.publish == nil {
		return
	}
	select {
	case e.audits <- struct{}{}:
	default:
		return
	}
	body, _ := json.Marshal(ev) // strings and a time
	go func() {
		defer func() { <-e.audits }()
		if err := e.send(ctx, auditLimit, AuditSubject+"."+sanitiseSubjectToken(ev.EventKind), body); err != nil {
			e.logger.Warn("proxy audit publish failed", slog.String("error", err.Error()))
		}
	}()
}

// EmitUsage reports the traffic of a finished relay. Nothing else has a record of
// it. It returns once NATS or Valkey has the event, or neither has taken it in time.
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
	if e.publish == nil {
		e.logger.Info("proxy_usage", slog.Any("event", ev))
		return
	}
	b, _ := json.Marshal(ev) // strings and numbers
	id, body := ev.WorkloadID, string(b)
	e.mu.Lock()
	closed, room := e.closed, len(e.memory) < usageMemory
	if !closed && room {
		e.memory[id] = unsent{body: body}
	}
	e.mu.Unlock()
	if closed {
		e.lost(body)
		return
	}
	first := func() error { return e.sendUsage(body) }
	second := func() error { return e.keep(map[string]string{id: body}) }
	if e.natsFails.Load() { // NATS may be silent, and only the first events wait for that
		first, second = second, first
	}
	switch {
	case first() == nil || second() == nil:
		e.forget(id)
	case room:
		e.mu.Lock()
		e.memory[id] = unsent{body: body, left: true}
		e.mu.Unlock()
	default:
		e.lost(body)
	}
}

// forget removes events that are stored from memory.
func (e *Emitter) forget(ids ...string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, id := range ids {
		delete(e.memory, id)
	}
}

// send returns nil once JetStream has stored the message, and an error after limit.
// The library does not always end with its context: it writes to a connection that
// nobody reads while it holds the lock that every other call needs.
func (e *Emitter) send(ctx context.Context, limit time.Duration, subject string, body []byte) error {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- e.publish(ctx, subject, body) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (e *Emitter) sendUsage(body string) error {
	err := e.send(context.Background(), e.limit, UsageSubject, []byte(body))
	e.natsFails.Store(err != nil)
	return err
}

// keep puts events into Valkey, where they outlast this process.
func (e *Emitter) keep(events map[string]string) error {
	if e.valkey == nil {
		return errors.New("REDIS_URL is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), e.limit)
	defer cancel()
	return e.valkey.HSet(ctx, usageKey, events).Err()
}

// rounds goes on until ctx ends and nothing is only in memory any more.
func (e *Emitter) rounds(ctx context.Context) {
	defer close(e.done)
	sent := map[string]struct{}{}
	stop := ctx.Done()
	last := ""
	for {
		what := "" // did not work: the first words of the error, the rest changes every time
		if err := e.round(ctx, sent); err != nil && !errors.Is(err, context.Canceled) {
			if what, _, _ = strings.Cut(err.Error(), ":"); what != last {
				e.logger.Warn("proxy usage waits, trying goes on", slog.String("error", err.Error()))
			}
		}
		last = what
		if ctx.Err() != nil {
			if e.nothingInMemory() {
				return
			}
			stop = nil
		}
		select {
		case <-stop:
		case <-time.After(e.pause):
		}
	}
}

// round stores what is only in memory. Then it sends what waits in Valkey, page by
// page, and removes it there. Valkey can refuse that and still answer, for example
// when its disk is full: sent has what is in NATS and not removed yet.
func (e *Emitter) round(ctx context.Context, sent map[string]struct{}) error {
	var refused error
	for cursor := uint64(0); ; {
		// Only this can get lost, so it goes before every page.
		if err := e.storeMemory(); err != nil || e.valkey == nil || ctx.Err() != nil {
			return err
		}
		call, cancel := context.WithTimeout(context.Background(), e.limit)
		page, next, err := e.valkey.HScan(call, usageKey, cursor, "", 100).Result()
		cancel()
		if err != nil {
			return fmt.Errorf("read usage in Valkey: %w", err)
		}
		events, remove := map[string]string{}, []string{}
		for i := 0; i+1 < len(page); i += 2 { // workload_id, event
			if _, ok := sent[page[i]]; ok {
				remove = append(remove, page[i])
			} else {
				events[page[i]] = page[i+1]
			}
		}
		stored, err := e.sendAll(ctx, events)
		if remove = append(remove, stored...); len(remove) > 0 {
			call, cancel := context.WithTimeout(context.Background(), e.limit)
			if no := e.valkey.HDel(call, usageKey, remove...).Err(); no != nil {
				refused = no
				for _, id := range remove {
					sent[id] = struct{}{}
				}
			}
			cancel()
		}
		if err != nil {
			return err
		}
		if cursor = next; cursor == 0 {
			break
		}
	}
	if refused != nil {
		return fmt.Errorf("remove usage that NATS has from Valkey: %w", refused)
	}
	clear(sent) // also of what another proxy-gateway has removed
	return nil
}

// storeMemory goes on with the events that EmitUsage could not store. Valkey takes
// all of them in one call.
func (e *Emitter) storeMemory() error {
	events := map[string]string{}
	e.mu.Lock()
	for id, u := range e.memory {
		if u.left {
			events[id] = u.body
		}
	}
	e.mu.Unlock()
	if len(events) == 0 {
		return nil
	}
	if refused := e.keep(events); refused != nil {
		if _, err := e.sendAll(context.Background(), events); err != nil {
			return fmt.Errorf("it is only in memory: %w; Valkey: %w", err, refused)
		}
		return nil
	}
	e.forget(slices.Collect(maps.Keys(events))...)
	return nil
}

// sendAll sends events until one does not get into NATS, or for the time of five
// calls that fail, and returns the workload_ids of those that did.
func (e *Emitter) sendAll(ctx context.Context, events map[string]string) (stored []string, err error) {
	end := time.Now().Add(5 * e.limit)
	for id, body := range events {
		if err := ctx.Err(); err != nil {
			return stored, err
		}
		if time.Now().After(end) {
			return stored, errors.New("NATS has not taken all of it yet")
		}
		if err := e.sendUsage(body); err != nil {
			return stored, fmt.Errorf("NATS: %w", err)
		}
		e.forget(id) // at once: new events need its place
		stored = append(stored, id)
	}
	return stored, nil
}

func (e *Emitter) nothingInMemory() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.memory) == 0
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
