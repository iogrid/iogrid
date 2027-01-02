package earnings

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/vpn-svc/internal/store"
)

type fakePublisher struct {
	mu     sync.Mutex
	got    [][]byte
	failOn int
	calls  int
}

func (p *fakePublisher) Publish(_ context.Context, _ string, body []byte) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls++
	if p.failOn > 0 && p.calls == p.failOn {
		return errors.New("synthetic publish failure")
	}
	cp := make([]byte, len(body))
	copy(cp, body)
	p.got = append(p.got, cp)
	return nil
}

func mkSession(t *testing.T, st store.Store, bytesIn, bytesOut uint64) *store.Session {
	t.Helper()
	id := uuid.New()
	custID := uuid.New()
	provID := uuid.New()
	if err := st.RegisterProvider(context.Background(), &store.ProviderInfo{
		ID: provID, Region: "us-east-1", Status: "healthy", LastSeenAt: time.Now(),
	}); err != nil {
		t.Fatalf("register provider: %v", err)
	}
	s := &store.Session{
		ID:              id,
		CustomerID:      custID,
		Region:          "us-east-1",
		PrimaryProvider: provID,
		CurrentProvider: provID,
		BytesIn:         bytesIn,
		BytesOut:        bytesOut,
		CreatedAt:       time.Now().Add(-1 * time.Hour),
		LastActivityAt:  time.Now().Add(-1 * time.Hour),
	}
	if err := st.CreateSession(context.Background(), s); err != nil {
		t.Fatalf("create session: %v", err)
	}
	if err := st.TerminateSession(context.Background(), id, "test"); err != nil {
		t.Fatalf("terminate: %v", err)
	}
	got, err := st.GetSession(context.Background(), id)
	if err != nil {
		t.Fatalf("get session: %v", err)
	}
	return got
}

func TestBatcher_PublishesUnbilledTerminatedSessions(t *testing.T) {
	st := store.NewMemory()
	mkSession(t, st, 5*uint64(bytesPerGiB), 1*uint64(bytesPerGiB))
	mkSession(t, st, 0, 0)

	pub := &fakePublisher{}
	b, err := New(Config{Store: st, Publisher: pub})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Tick(context.Background()); err != nil {
		t.Fatalf("tick: %v", err)
	}
	if len(pub.got) != 1 {
		t.Fatalf("expected 1 publish (nothing for the unused session), got %d", len(pub.got))
	}
	var saw5GiB bool
	for _, body := range pub.got {
		var e Event
		if err := json.Unmarshal(body, &e); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if e.WorkloadType != WorkloadType {
			t.Errorf("workload_type=%q want %q", e.WorkloadType, WorkloadType)
		}
		if e.Quantity == int64(5*bytesPerGiB) {
			saw5GiB = true
			// 5 GiB × 28 ¢/GiB = 140 ¢
			if e.CostCents != 5*providerShareCentsPerGiB {
				t.Errorf("cost_cents=%d want %d", e.CostCents, 5*providerShareCentsPerGiB)
			}
		}
	}
	if !saw5GiB {
		t.Errorf("missing 5 GiB session in published set: %v", pub.got)
	}
}

func TestBatcher_SecondTickIsNoop(t *testing.T) {
	st := store.NewMemory()
	mkSession(t, st, 1024*1024, 0)
	pub := &fakePublisher{}
	b, _ := New(Config{Store: st, Publisher: pub})
	if err := b.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := b.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(pub.got) != 1 {
		t.Fatalf("expected 1 publish across 2 ticks (billed_at gates the second), got %d", len(pub.got))
	}
}

// A phone never terminates its sessions; the next one it opens ends them. Each
// is then billed once, for its own bytes, and not at all if it carried none.
func TestBatcher_ReconnectBillsEachUsedSessionOnce(t *testing.T) {
	ctx, st := context.Background(), store.NewMemory()
	pub := &fakePublisher{}
	b, _ := New(Config{Store: st, Publisher: pub})
	provider, customer := uuid.New(), uuid.New()
	var ids []string
	for _, gib := range []uint64{5, 0, 2, 1} { // the last session stays open
		s := &store.Session{
			ID: uuid.New(), CustomerID: customer, Region: "us-east-1",
			PrimaryProvider: provider, CurrentProvider: provider, CustomerWgPublicKey: "device-key",
		}
		if _, err := st.CreateMobileSession(ctx, s); err != nil {
			t.Fatal(err)
		}
		if err := st.UpdateSessionMetrics(ctx, s.ID, gib*bytesPerGiB, 0, 0, 0); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, s.ID.String())
		for i := 0; i < 2; i++ {
			if err := b.Tick(ctx); err != nil {
				t.Fatal(err)
			}
		}
	}
	want := []Event{
		{WorkloadID: ids[0], Quantity: 5 * int64(bytesPerGiB), CostCents: 5 * providerShareCentsPerGiB},
		{WorkloadID: ids[2], Quantity: 2 * int64(bytesPerGiB), CostCents: 2 * providerShareCentsPerGiB},
	}
	if len(pub.got) != len(want) {
		t.Fatalf("%d events, want %d: %s", len(pub.got), len(want), pub.got)
	}
	for i, body := range pub.got {
		var e Event
		if err := json.Unmarshal(body, &e); err != nil {
			t.Fatal(err)
		}
		if e.WorkloadID != want[i].WorkloadID || e.Quantity != want[i].Quantity || e.CostCents != want[i].CostCents {
			t.Errorf("event %d = %+v, want %+v", i, e, want[i])
		}
	}
}

func TestBatcher_PublishFailureKeepsBilledAtNil(t *testing.T) {
	st := store.NewMemory()
	mkSession(t, st, 1024*1024, 0)
	pub := &fakePublisher{failOn: 1}
	b, _ := New(Config{Store: st, Publisher: pub})
	_ = b.Tick(context.Background())
	pending, err := st.ListUnbilledTerminatedSessions(context.Background(), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 1 {
		t.Errorf("expected the failed-publish row to remain unbilled, got %d pending", len(pending))
	}
	// Next tick succeeds.
	if err := b.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(pub.got) != 1 {
		t.Errorf("expected the retry to publish, got %d publishes total", len(pub.got))
	}
}

func TestBatcher_SkipsActiveSessions(t *testing.T) {
	st := store.NewMemory()
	id := uuid.New()
	provID := uuid.New()
	_ = st.RegisterProvider(context.Background(), &store.ProviderInfo{
		ID: provID, Region: "us-east-1", Status: "healthy", LastSeenAt: time.Now(),
	})
	_ = st.CreateSession(context.Background(), &store.Session{
		ID:              id,
		CustomerID:      uuid.New(),
		Region:          "us-east-1",
		PrimaryProvider: provID,
		CurrentProvider: provID,
		BytesIn:         9999,
		CreatedAt:       time.Now(),
		LastActivityAt:  time.Now(),
	})
	pub := &fakePublisher{}
	b, _ := New(Config{Store: st, Publisher: pub})
	if err := b.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(pub.got) != 0 {
		t.Errorf("active sessions must not be billed, got %d publishes", len(pub.got))
	}
}

func TestNew_RejectsNilDeps(t *testing.T) {
	if _, err := New(Config{Publisher: &fakePublisher{}}); err == nil {
		t.Errorf("expected error on nil store")
	}
	if _, err := New(Config{Store: store.NewMemory()}); err == nil {
		t.Errorf("expected error on nil publisher")
	}
}

// A message waits for two weeks, and for a month when nobody can read it. So the number of a phone is not in it, or whoever
// had it deleted would be there again. An account stays in it: that one sees its own use,
// but not that of a signed-in device, which its balance has by the day.
func TestBatcher_TheNumberOfAPhoneStaysHere(t *testing.T) {
	st := store.NewMemory()
	phone, account, signedIn := uuid.NewSHA1(uuid.NameSpaceOID, []byte("1234567890123456")), uuid.New(), uuid.New()
	itself := func(session uuid.UUID) uuid.UUID { return session }
	for customer, want := range map[uuid.UUID]func(session uuid.UUID) uuid.UUID{
		phone:    itself,
		signedIn: itself,
		account:  func(uuid.UUID) uuid.UUID { return account },
	} {
		s := mkSession(t, st, 1<<30, 0)
		s.CustomerID = customer
		s.KeyID = uuid.NullUUID{UUID: uuid.New(), Valid: customer == signedIn}
		e := buildEvent(s)
		if e.WorkspaceID != want(s.ID).String() || e.WorkloadID != s.ID.String() || e.ProviderID != s.CurrentProvider.String() || e.CostCents != providerShareCentsPerGiB {
			t.Errorf("the message of a connection of %s: %+v", customer, e)
		}
	}
}
