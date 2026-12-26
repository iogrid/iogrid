// Package metering tells billing-svc how many minutes a build ran, for the customer's page
// about their usage.
//
// It carries no money: what a build cost is the charge of its hold (ADR 0004), and what its
// machine earns is counted from that. The event goes to the NATS JetStream stream BILLING
// (see Subject). The interface here lets us test without NATS.
package metering

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"time"
)

// Event is the build-domain metering record. The NATS emitter maps it onto
// the billing-svc wire envelope (BillingWireEvent) at publish time, so this
// stays readable in build terms (build_id, billable_minutes) while the wire
// carries what billing-svc's consumer expects (workload_id, quantity, …).
type Event struct {
	BuildID string `json:"build_id"`
	// Platform is "ios", also if it is empty, or "android".
	Platform        string    `json:"platform,omitempty"`
	WorkspaceID     string    `json:"workspace_id"`
	AttemptID       string    `json:"attempt_id,omitempty"`
	TerminalStatus  string    `json:"terminal_status"`
	StartedAt       time.Time `json:"started_at"`
	FinishedAt      time.Time `json:"finished_at"`
	BillableMinutes int64     `json:"billable_minutes"`
	Plan            string    `json:"plan,omitempty"`
}

// Emitter publishes billing events.
type Emitter interface {
	// Emit records a single billable event. SHOULD be idempotent on
	// (BuildID, AttemptID) — the dispatcher may resend on reconnect.
	Emit(ctx context.Context, ev Event) error
}

// --- InMemory implementation ------------------------------------------------

// InMemory captures every emitted event in a slice. Used for tests and as
// the default when no NATS connection is wired.
type InMemory struct {
	mu     sync.Mutex
	events []Event
}

// NewInMemory builds an empty emitter.
func NewInMemory() *InMemory {
	return &InMemory{}
}

// Emit implements Emitter.
func (e *InMemory) Emit(_ context.Context, ev Event) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.events = append(e.events, ev)
	return nil
}

// Events returns a defensive copy of every event emitted so far.
func (e *InMemory) Events() []Event {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]Event, len(e.events))
	copy(out, e.events)
	return out
}

// --- NATS / billing-svc wire ------------------------------------------------

// Subject is the BILLING JetStream subject billing-svc subscribes to via
// `BILLING.metering.>` (natsconn.Metering). Keep the prefix in sync.
const (
	Subject        = "BILLING.metering.ios_build"
	SubjectAndroid = "BILLING.metering.android_build"
)

// WireWorkloadType is the workload_type slug billing-svc stores on the
// usage_event row.
const (
	WireWorkloadType        = "IOS_BUILD"
	WireWorkloadTypeAndroid = "ANDROID_BUILD"
)

// wireNames fails for a platform that has no price: it must not pass for another one.
func wireNames(platform string) (subject, workloadType string, err error) {
	switch platform {
	case "", "ios":
		return Subject, WireWorkloadType, nil
	case "android":
		return SubjectAndroid, WireWorkloadTypeAndroid, nil
	}
	return "", "", fmt.Errorf("metering: a build for %q has no price", platform)
}

// BillingWireEvent is the exact JSON envelope billing-svc's metering consumer
// decodes (internal/metering.Event in billing-svc). Field tags MUST match it
// verbatim — workload_id, not build_id. CostCents is always 0: billing-svc adds it up, also
// as the earnings of the provider that an event names, so a build names neither.
type BillingWireEvent struct {
	WorkloadID   string `json:"workload_id"`
	WorkspaceID  string `json:"workspace_id"`
	WorkloadType string `json:"workload_type"`
	Quantity     int64  `json:"quantity"`
	CostCents    int64  `json:"cost_cents"`
	Currency     string `json:"currency,omitempty"`
	RecordedAt   string `json:"recorded_at"`
}

// toWire projects a build-domain Event onto the billing wire envelope. The
// build id doubles as the workload id (billing dedupes on workload_id), and the
// quantity is the minutes.
func toWire(ev Event, workloadType string) BillingWireEvent {
	return BillingWireEvent{
		WorkloadID:   ev.BuildID,
		WorkspaceID:  ev.WorkspaceID,
		WorkloadType: workloadType,
		Quantity:     ev.BillableMinutes,
		Currency:     "USD",
		RecordedAt:   ev.FinishedAt.UTC().Format(time.RFC3339),
	}
}

// Publisher is natsconn.Client: Publish returns nil only once the event is
// stored, because the build is marked as settled then.
type Publisher interface {
	Publish(ctx context.Context, subject string, data []byte) error
}

// NATSEmitter is the production Emitter: it marshals the billing wire envelope
// and publishes it to the BILLING stream, so that billing-svc writes a usage_event.
type NATSEmitter struct {
	Pub Publisher
}

// Emit implements Emitter.
func (n *NATSEmitter) Emit(ctx context.Context, ev Event) error {
	if n == nil || n.Pub == nil {
		return nil
	}
	subject, workloadType, err := wireNames(ev.Platform)
	if err != nil {
		return err
	}
	body, err := json.Marshal(toWire(ev, workloadType))
	if err != nil {
		return err
	}
	return n.Pub.Publish(ctx, subject, body)
}
