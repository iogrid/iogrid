// Package metering consumes per-workload completion events from the
// `BILLING` NATS JetStream stream and persists them to the usage_event
// table. A scheduled job rolls today's events into usage_aggregate_daily
// at 00:05 UTC.
//
// The event schema is intentionally minimal:
//
//	type MeteringEvent struct {
//	    WorkloadID    string  // UUID — dedupe key
//	    WorkspaceID   string  // UUID — customer side
//	    ProviderID    string  // UUID — provider side (optional for
//	                          //   workloads that don't have a single
//	                          //   provider, e.g. bandwidth pools)
//	    WorkloadType  string  // DOCKER | GPU | IOS_BUILD | BANDWIDTH
//	    Quantity      int64   // bytes or seconds
//	    CostCents     int64   // computed at submission time
//	    Currency      string  // ISO 4217 — defaults to USD
//	    RecordedAt    string  // RFC3339
//	}
//
// At-least-once delivery is expected; the (workload_id) UNIQUE constraint
// in usage_event dedupes on the database side.
package metering

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/nats-io/nats.go/jetstream"

	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/natsconn"
)

// SubjectMetering is the wildcard subject pattern: BILLING.metering.<what>.
const SubjectMetering = "BILLING.metering.>"

// ConsumerName is the durable consumer used by billing-svc.
const ConsumerName = "billing-svc-metering"

// redeliverAfter is the pause before an event that the database did not take is
// tried again.
const redeliverAfter = 10 * time.Second

// storeLimit is the time that the database has for one event.
const storeLimit = 10 * time.Second

// Event is the on-wire JSON envelope.
type Event struct {
	WorkloadID   string `json:"workload_id"`
	WorkspaceID  string `json:"workspace_id"`
	ProviderID   string `json:"provider_id,omitempty"`
	WorkloadType string `json:"workload_type"`
	Quantity     int64  `json:"quantity"`
	CostCents    int64  `json:"cost_cents"`
	Currency     string `json:"currency,omitempty"`
	RecordedAt   string `json:"recorded_at"`
}

// ToStoreEvent converts the wire envelope to a store.UsageEvent. Returns
// an error if the required UUID fields fail to parse.
func (e *Event) ToStoreEvent() (store.UsageEvent, error) {
	if e == nil {
		return store.UsageEvent{}, errors.New("nil event")
	}
	workloadID, err := uuid.Parse(e.WorkloadID)
	if err != nil {
		return store.UsageEvent{}, fmt.Errorf("workload_id: %w", err)
	}
	workspaceID, err := uuid.Parse(e.WorkspaceID)
	if err != nil {
		return store.UsageEvent{}, fmt.Errorf("workspace_id: %w", err)
	}
	var providerID *uuid.UUID
	if e.ProviderID != "" {
		pid, err := uuid.Parse(e.ProviderID)
		if err != nil {
			return store.UsageEvent{}, fmt.Errorf("provider_id: %w", err)
		}
		providerID = &pid
	}
	if e.WorkloadType == "" {
		return store.UsageEvent{}, errors.New("workload_type empty")
	}
	if e.Currency == "" {
		e.Currency = "USD"
	}
	t, err := time.Parse(time.RFC3339, e.RecordedAt)
	if err != nil {
		return store.UsageEvent{}, fmt.Errorf("recorded_at: %w", err)
	}
	return store.UsageEvent{
		WorkloadID:   workloadID,
		WorkspaceID:  workspaceID,
		ProviderID:   providerID,
		WorkloadType: e.WorkloadType,
		Quantity:     e.Quantity,
		CostCents:    e.CostCents,
		Currency:     e.Currency,
		RecordedAt:   t,
	}, nil
}

// Consumer stores the metering events of the BILLING stream.
type Consumer struct {
	nats   *natsconn.Client
	store  *store.Store
	logger *slog.Logger
}

// NewConsumer returns a Consumer ready for Run. NATS may be away.
func NewConsumer(url string, st *store.Store, logger *slog.Logger) (*Consumer, error) {
	client, err := natsconn.Open(url, "iogrid-billing-svc", logger, natsconn.Billing)
	if err != nil {
		return nil, err
	}
	return &Consumer{nats: client, store: st, logger: logger}, nil
}

// Run stores events until ctx is cancelled.
func (c *Consumer) Run(ctx context.Context) {
	c.nats.Consume(ctx, natsconn.Billing, jetstream.ConsumerConfig{
		Durable:       ConsumerName,
		FilterSubject: SubjectMetering,
		AckPolicy:     jetstream.AckExplicitPolicy,
		// No MaxDeliver: the sender has already marked the event as billed, so
		// it must outlast any time that the database is away.
	}, c.handle)
}

func (c *Consumer) handle(ctx context.Context, msg jetstream.Msg) {
	var e Event
	err := json.Unmarshal(msg.Data(), &e)
	var row store.UsageEvent
	if err == nil {
		row, err = e.ToStoreEvent()
	}
	if err == nil {
		// Without an end, one silent connection would hold all events after this one.
		ctx, cancel := context.WithTimeout(ctx, storeLimit)
		defer cancel()
		err = c.store.RecordUsageEvent(ctx, row)
		if err != nil && !unusable(err) {
			c.logger.Error("metering: persist failed, will redeliver",
				slog.String("workload_id", e.WorkloadID),
				slog.String("error", err.Error()))
			_ = msg.NakWithDelay(redeliverAfter)
			return
		}
	}
	if err != nil {
		c.logger.Error("metering: event cannot be used, dropping it",
			slog.String("event", string(msg.Data())),
			slog.String("subject", msg.Subject()),
			slog.String("error", err.Error()))
		_ = msg.Term()
		return
	}
	_ = msg.Ack()
}

// unusable says that the database will never take this event, however often it is
// tried: its values are not possible (class 22) or not allowed (class 23).
func unusable(err error) bool {
	var refused *pgconn.PgError
	return errors.As(err, &refused) && (strings.HasPrefix(refused.Code, "22") || strings.HasPrefix(refused.Code, "23"))
}

// Close releases the NATS connection.
func (c *Consumer) Close() { c.nats.Close() }
