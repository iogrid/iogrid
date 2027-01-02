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
//	    WorkloadType  string  // DOCKER | GPU | IOS_BUILD | ANDROID_BUILD | BANDWIDTH
//	    Quantity      int64   // bytes or seconds, never negative
//	    CostCents     int64   // computed at submission time, never negative
//	    Currency      string  // ISO 4217 — defaults to USD
//	    RecordedAt    string  // RFC3339
//	}
//
// At-least-once delivery is expected; the (workload_id) UNIQUE constraint
// in usage_event dedupes on the database side. So a dead letter that is played in
// again counts once as well. The first event of a workload is the one that stays, so
// one without its quantity or its cost must not be stored as 0: it is a dead letter.
package metering

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/nats-io/nats.go/jetstream"

	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/db"
	"github.com/iogrid/iogrid/coordinator/shared/natsconn"
)

// theVPN is the workload_type of a connection of the VPN.
const theVPN = "BANDWIDTH_VPN"

// Event is the on-wire JSON envelope. The pointers tell a number that is missing from a 0.
type Event struct {
	WorkloadID   string `json:"workload_id"`
	WorkspaceID  string `json:"workspace_id"`
	ProviderID   string `json:"provider_id,omitempty"`
	WorkloadType string `json:"workload_type"`
	Quantity     *int64 `json:"quantity"`
	CostCents    *int64 `json:"cost_cents"`
	Currency     string `json:"currency,omitempty"`
	RecordedAt   string `json:"recorded_at"`
}

// ToStoreEvent converts the wire envelope to a store.UsageEvent. Its error names the
// field that is not what it has to be, and never the value: it goes to the operators.
func (e *Event) ToStoreEvent() (store.UsageEvent, error) {
	if e == nil {
		return store.UsageEvent{}, errors.New("nil event")
	}
	workloadID, err := uuid.Parse(e.WorkloadID)
	if err != nil {
		return store.UsageEvent{}, errors.New("workload_id is not a UUID")
	}
	workspaceID, err := uuid.Parse(e.WorkspaceID)
	if err != nil {
		return store.UsageEvent{}, errors.New("workspace_id is not a UUID")
	}
	// A number of the VPN (a UUID of version 5) is nobody's account, and no row needs it. vpn-svc leaves it out as well, but a
	// message from before that, or a dead letter that is played in again, would bring back a customer who was deleted.
	if e.WorkloadType == theVPN && workspaceID.Version() == 5 {
		workspaceID = workloadID
	}
	var providerID *uuid.UUID
	if e.ProviderID != "" {
		pid, err := uuid.Parse(e.ProviderID)
		if err != nil {
			return store.UsageEvent{}, errors.New("provider_id is not a UUID")
		}
		providerID = &pid
	}
	if e.WorkloadType == "" {
		return store.UsageEvent{}, errors.New("workload_type is empty")
	}
	switch {
	case e.Quantity == nil:
		return store.UsageEvent{}, errors.New("quantity is missing")
	case *e.Quantity < 0:
		return store.UsageEvent{}, errors.New("quantity is negative")
	case e.CostCents == nil:
		return store.UsageEvent{}, errors.New("cost_cents is missing")
	case *e.CostCents < 0:
		return store.UsageEvent{}, errors.New("cost_cents is negative")
	}
	if e.Currency == "" {
		e.Currency = "USD"
	}
	t, err := time.Parse(time.RFC3339, e.RecordedAt)
	if err != nil {
		return store.UsageEvent{}, errors.New("recorded_at is not a time of RFC 3339")
	}
	return store.UsageEvent{
		WorkloadID:   workloadID,
		WorkspaceID:  workspaceID,
		ProviderID:   providerID,
		WorkloadType: e.WorkloadType,
		Quantity:     *e.Quantity,
		CostCents:    *e.CostCents,
		Currency:     e.Currency,
		RecordedAt:   t,
	}, nil
}

// Alarms is where the operators see what they have to look at: the ledger.
type Alarms interface {
	Raise(ctx context.Context, kind, reference, text string) error
	RaiseAgain(ctx context.Context, kind, reference, text string, at time.Time) error
}

// Consumer stores the metering events of the BILLING stream, and raises an alarm when
// a service has put an event aside or an event waits for too long.
type Consumer struct {
	nats    *natsconn.Client
	store   *store.Store
	alarms  Alarms
	tooLong time.Duration
}

// NewConsumer returns a Consumer ready for Run. NATS may be away.
func NewConsumer(url string, st *store.Store, alarms Alarms, tooLong time.Duration, logger *slog.Logger) (*Consumer, error) {
	client, err := natsconn.Open(url, "iogrid-billing-svc", logger, natsconn.Billing, natsconn.DeadLetters)
	if err != nil {
		return nil, err
	}
	return &Consumer{nats: client, store: st, alarms: alarms, tooLong: tooLong}, nil
}

// Run does all of it until ctx is cancelled. How often an event is tried, and why, is in
// natsconn/consumers.go.
func (c *Consumer) Run(ctx context.Context) {
	go c.nats.Consume(ctx, natsconn.DeadLetterAlarm, c.deadLetter)
	go c.watch(ctx)
	c.nats.Consume(ctx, natsconn.Metering, c.handle)
}

// watch raises an alarm a day for each consumer with an event that waits for too long. One
// that is tried again and again holds up no other, but at 1,000 of them the server
// delivers nothing more to the consumer, and nobody would hear of it. Only one that was
// there at the look before counts: after an hour without the service, the first look
// comes before the first event is stored.
func (c *Consumer) watch(ctx context.Context) {
	before := map[string]time.Time{}
	for ; ctx.Err() == nil; time.Sleep(10 * time.Second) {
		for _, of := range []natsconn.Consumer{natsconn.Metering, natsconn.AbuseFeed, natsconn.DeadLetterAlarm} {
			ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			since, err := c.nats.Oldest(ctx, of)
			if err == nil && time.Since(since) > c.tooLong && since.Equal(before[of.Name]) {
				// What fails is tried in the next round.
				_ = c.alarms.Raise(ctx, "event_waits", of.Name+" "+time.Now().UTC().Format(time.DateOnly), fmt.Sprintf(
					"%s has not stored an event of %s that is there since %s. The log of the service has the error of each try. RUNBOOKS.md, Dead letters, says what to do.",
					of.Name, of.Subject, since.UTC().Format(time.RFC3339)))
			}
			before[of.Name] = since
			cancel()
		}
	}
}

func (c *Consumer) handle(ctx context.Context, msg jetstream.Msg) error {
	row, err := read(msg.Data())
	if err != nil {
		return err
	}
	err = c.store.RecordUsageEvent(ctx, row)
	if reason, forGood := db.Refused(err); forGood {
		return natsconn.Unusable{Reason: reason}
	}
	return err
}

// read returns an event as a row, or natsconn.Unusable.
func read(data []byte) (store.UsageEvent, error) {
	var e Event
	if err := json.Unmarshal(data, &e); err != nil {
		return store.UsageEvent{}, natsconn.Unusable{Reason: natsconn.JSONFault(err)}
	}
	row, err := e.ToStoreEvent()
	if err != nil {
		return store.UsageEvent{}, natsconn.Unusable{Reason: err.Error()}
	}
	return row, nil
}

// deadLetter raises one alarm a day for each consumer that puts events aside, however
// many they are. A letter that comes after somebody closed it opens it again.
func (c *Consumer) deadLetter(ctx context.Context, msg jetstream.Msg) error {
	l := natsconn.LetterOf(msg)
	day := l.At.UTC().Format(time.DateOnly)
	return c.alarms.RaiseAgain(ctx, "dead_letter", l.Consumer+" "+day, fmt.Sprintf(
		"%s could not use an event of %s and has put it aside on %s, as dead letter %d: %s. More of them on that day raise no further alarm while this one is open. RUNBOOKS.md, Dead letters, says what to do.",
		l.Consumer, l.Subject, day, l.Number, l.Reason), l.At)
}

// Close releases the NATS connection.
func (c *Consumer) Close() { c.nats.Close() }
