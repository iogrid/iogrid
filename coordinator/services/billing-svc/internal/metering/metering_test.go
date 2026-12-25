package metering

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/shared/natsconn"
)

func TestEventToStoreEvent_Happy(t *testing.T) {
	workloadID := uuid.New().String()
	workspaceID := uuid.New().String()
	providerID := uuid.New().String()
	now := time.Now().UTC().Format(time.RFC3339)
	e := &Event{
		WorkloadID:   workloadID,
		WorkspaceID:  workspaceID,
		ProviderID:   providerID,
		WorkloadType: "DOCKER",
		Quantity:     1024,
		CostCents:    250,
		RecordedAt:   now,
	}
	row, err := e.ToStoreEvent()
	if err != nil {
		t.Fatalf("ToStoreEvent: %v", err)
	}
	if row.WorkloadID.String() != workloadID {
		t.Errorf("workload id round-trip failed")
	}
	if row.ProviderID == nil || row.ProviderID.String() != providerID {
		t.Errorf("provider id round-trip failed")
	}
	if row.Currency != "USD" {
		t.Errorf("currency default failed, got %q", row.Currency)
	}
	if row.WorkloadType != "DOCKER" {
		t.Errorf("workload_type round-trip failed")
	}
	if row.Quantity != 1024 || row.CostCents != 250 {
		t.Errorf("quantity / cost round-trip failed")
	}
}

func TestEventToStoreEvent_BadUUIDs(t *testing.T) {
	cases := []struct {
		name string
		e    *Event
	}{
		{"bad workload", &Event{WorkloadID: "nope", WorkspaceID: uuid.New().String(), WorkloadType: "DOCKER", RecordedAt: time.Now().Format(time.RFC3339)}},
		{"bad workspace", &Event{WorkloadID: uuid.New().String(), WorkspaceID: "nope", WorkloadType: "DOCKER", RecordedAt: time.Now().Format(time.RFC3339)}},
		{"bad provider", &Event{WorkloadID: uuid.New().String(), WorkspaceID: uuid.New().String(), ProviderID: "nope", WorkloadType: "DOCKER", RecordedAt: time.Now().Format(time.RFC3339)}},
		{"missing type", &Event{WorkloadID: uuid.New().String(), WorkspaceID: uuid.New().String(), RecordedAt: time.Now().Format(time.RFC3339)}},
		{"bad time", &Event{WorkloadID: uuid.New().String(), WorkspaceID: uuid.New().String(), WorkloadType: "DOCKER", RecordedAt: "not-rfc3339"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if _, err := c.e.ToStoreEvent(); err == nil {
				t.Errorf("expected error")
			}
		})
	}
}

func TestEventToStoreEvent_NoProvider(t *testing.T) {
	e := &Event{
		WorkloadID:   uuid.New().String(),
		WorkspaceID:  uuid.New().String(),
		WorkloadType: "BANDWIDTH",
		Quantity:     1 << 30,
		CostCents:    10,
		RecordedAt:   time.Now().UTC().Format(time.RFC3339),
	}
	row, err := e.ToStoreEvent()
	if err != nil {
		t.Fatalf("ToStoreEvent: %v", err)
	}
	if row.ProviderID != nil {
		t.Errorf("expected nil ProviderID for bandwidth pool workload")
	}
}

// An event that can never be stored says why, and no value of it: the reason goes to
// the operators.
func TestReadSaysWhyAndNoValue(t *testing.T) {
	const id, mark = "11111111-1111-4111-8111-111111111111", "someone@example.org"
	event := func(field, value string) string {
		fields := map[string]string{
			"workload_id": `"` + id + `"`, "workspace_id": `"` + id + `"`, "provider_id": `"` + id + `"`,
			"workload_type": `"DOCKER"`, "quantity": "1", "cost_cents": "1", "recorded_at": `"2026-12-25T00:00:00Z"`,
		}
		if field != "" {
			fields[field] = value
		}
		list := []string{}
		for k, v := range fields {
			list = append(list, `"`+k+`":`+v)
		}
		return "{" + strings.Join(list, ",") + "}"
	}
	if _, err := read([]byte(event("", ""))); err != nil {
		t.Fatalf("a whole event: %v", err)
	}
	quoted := `"` + mark + `"`
	for data, want := range map[string]string{
		mark:                          "it is not JSON of the agreed form",
		event("quantity", quoted):     `the field "quantity" has the wrong type`,
		event("workload_id", quoted):  "workload_id is not a UUID",
		event("workspace_id", quoted): "workspace_id is not a UUID",
		event("provider_id", quoted):  "provider_id is not a UUID",
		event("workload_type", `""`):  "workload_type is empty",
		event("recorded_at", quoted):  "recorded_at is not a time of RFC 3339",
		event("workspace_id", `""`):   "workspace_id is not a UUID",
	} {
		_, err := read([]byte(data))
		var unusable natsconn.Unusable
		if !errors.As(err, &unusable) || unusable.Reason != want {
			t.Errorf("%s: %v, want %q", data, err, want)
		}
	}
}
