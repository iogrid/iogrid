package store

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	pb "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/vpn/v1"
)

// Address reuse, run against BOTH stores: here for Memory, in
// inner_ip_postgres_integration_test.go for Postgres.
func TestMemory_InnerIPContract(t *testing.T) {
	runInnerIPContract(t, func(*testing.T) Store { return NewMemory() })
}

// innerIPPoolSize is how many sessions of one provider can hold an address.
const innerIPPoolSize = innerIPLastY - innerIPFirstY + 1

// mobileSession is a session as the mobile handler builds it.
func mobileSession(provider, customer uuid.UUID, key string) *Session {
	now := time.Now().UTC()
	expires := now.Add(24 * time.Hour)
	return &Session{
		ID: uuid.New(), CustomerID: customer, Region: "us-east-1",
		PrimaryProvider: provider, CurrentProvider: provider,
		State:     pb.VpnSessionState_VPN_SESSION_STATE_CREATING,
		CreatedAt: now, LastActivityAt: now, ExpiresAt: &expires,
		ClientPublicKey: key, CustomerWgPublicKey: key,
	}
}

// connect creates the mobile session of a device not seen before.
func connect(ctx context.Context, st Store, provider uuid.UUID) (id uuid.UUID, ip string, err error) {
	s := mobileSession(provider, uuid.New(), uuid.NewString())
	_, err = st.CreateMobileSession(ctx, s)
	return s.ID, s.InnerIP, err
}

// reconnect creates another mobile session of the customer's one device.
func reconnect(ctx context.Context, st Store, provider, customer uuid.UUID) (ip string, err error) {
	s := mobileSession(provider, customer, custKey1)
	_, err = st.CreateMobileSession(ctx, s)
	return s.InnerIP, err
}

func runInnerIPContract(t *testing.T, newStore func(*testing.T) Store) {
	ctx := context.Background()
	mustConnect := func(t *testing.T, st Store, provider uuid.UUID) (uuid.UUID, string) {
		t.Helper()
		id, ip, err := connect(ctx, st, provider)
		if err != nil {
			t.Fatal(err)
		}
		return id, ip
	}
	mustReconnect := func(t *testing.T, st Store, provider, customer uuid.UUID) string {
		t.Helper()
		ip, err := reconnect(ctx, st, provider, customer)
		if err != nil {
			t.Fatal(err)
		}
		return ip
	}
	terminate := func(t *testing.T, st Store, id uuid.UUID) {
		t.Helper()
		if err := st.TerminateSession(ctx, id, "client_disconnect"); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("a provider outlives its address range and never reuses a held address", func(t *testing.T) {
		st, provider := newStore(t), uuid.New()
		_, held := mustConnect(t, st, provider)
		lastUse := map[string]int{}
		for i := 0; i < 2*innerIPPoolSize; i++ {
			id, ip := mustConnect(t, st, provider)
			if ip == held {
				t.Fatalf("connection %d got %s, which a live session holds", i, ip)
			}
			// As late as possible: every other free address goes first.
			if prev, seen := lastUse[ip]; seen && i-prev != innerIPPoolSize-1 {
				t.Fatalf("%s reused after %d connections, want %d", ip, i-prev, innerIPPoolSize-1)
			}
			lastUse[ip] = i
			terminate(t, st, id)
		}
	})

	t.Run("exhausted only while every address is held", func(t *testing.T) {
		st, provider := newStore(t), uuid.New()
		ids := map[string]uuid.UUID{}
		for i := 0; i < innerIPPoolSize; i++ {
			id, ip := mustConnect(t, st, provider)
			if other, dup := ids[ip]; dup {
				t.Fatalf("%s given to live sessions %s and %s", ip, other, id)
			}
			ids[ip] = id
		}
		if _, ip, err := connect(ctx, st, provider); err == nil {
			t.Fatalf("connection %d got %s, want an error", innerIPPoolSize+1, ip)
		}
		freed := innerIPPrefix(provider) + "100"
		terminate(t, st, ids[freed])
		if _, ip := mustConnect(t, st, provider); ip != freed {
			t.Errorf("got %s, want the freed %s", ip, freed)
		}
	})

	t.Run("a session that failed over keeps its address for the way back", func(t *testing.T) {
		st, a, b := newStore(t), uuid.New(), uuid.New()
		id, moved := mustConnect(t, st, a)
		if err := st.TriggerFailover(ctx, id, a, b); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < innerIPPoolSize+1; i++ {
			other, ip := mustConnect(t, st, a)
			if ip == moved {
				t.Fatalf("%s given away while its session is on another provider", ip)
			}
			terminate(t, st, other)
		}
		if err := st.TriggerFailover(ctx, id, b, a); err != nil {
			t.Errorf("failover back: %v", err)
		}
	})

	// The device's tunnel may still be running with its address when it opens
	// a new session, see CreateMobileSession.
	t.Run("a device keeps its address through reconnects and nobody else gets it", func(t *testing.T) {
		st, provider, customer := newStore(t), uuid.New(), uuid.New()
		inUse := mustReconnect(t, st, provider, customer)
		const free, reconnects = 7, 100
		for i := 0; i < innerIPPoolSize-1-free; i++ {
			mustConnect(t, st, provider)
		}

		moved, early, takenAfter := 0, 0, 0
		lastUse := map[string]int{}
		for i := 1; i <= reconnects; i++ {
			if mustReconnect(t, st, provider, customer) != inUse {
				moved++
			}
			other, ip := mustConnect(t, st, provider)
			if ip == inUse && takenAfter == 0 {
				takenAfter = i
			}
			// Keeping an address must not disturb the search for new ones.
			if prev, seen := lastUse[ip]; seen && i-prev != free {
				early++
			}
			lastUse[ip] = i
			terminate(t, st, other)
		}
		if moved != 0 {
			t.Errorf("%d of %d reconnects changed the device's address", moved, reconnects)
		}
		if takenAfter != 0 {
			t.Errorf("another customer got the device's address after %d reconnects", takenAfter)
		}
		if early != 0 {
			t.Errorf("%d addresses of other customers not reused as late as possible", early)
		}
	})

	t.Run("reconnects of a device at once end with one session and one address", func(t *testing.T) {
		st, provider, customer := newStore(t), uuid.New(), uuid.New()
		inUse := mustReconnect(t, st, provider, customer)
		for round := 0; round < 25; round++ {
			var ips [2]string
			var other string
			var errs [3]error
			start := make(chan struct{})
			var wg sync.WaitGroup
			for i := range errs {
				wg.Add(1)
				go func() {
					defer wg.Done()
					<-start
					if i < len(ips) {
						ips[i], errs[i] = reconnect(ctx, st, provider, customer)
					} else {
						_, other, errs[i] = connect(ctx, st, provider)
					}
				}()
			}
			close(start)
			wg.Wait()
			if err := errors.Join(errs[:]...); err != nil {
				t.Fatal(err)
			}
			if ips != [2]string{inUse, inUse} || other == inUse {
				t.Fatalf("round %d: the device got %v and another customer %s, want %s for the device only", round, ips, other, inUse)
			}
			sessions, err := st.ListSessionsByCustomer(ctx, customer)
			if err != nil {
				t.Fatal(err)
			}
			var live []string
			for _, s := range sessions {
				if s.TerminatedAt == nil {
					live = append(live, s.InnerIP)
				}
			}
			if len(live) != 1 || live[0] != inUse {
				t.Fatalf("round %d: the device's live sessions hold %v, want one with %s", round, live, inUse)
			}
		}
	})

	t.Run("a device gets another address when a second session holds its own", func(t *testing.T) {
		st, a, b, customer := newStore(t), uuid.UUID{42, 1}, uuid.UUID{99, 1}, uuid.New()
		s := mobileSession(a, customer, custKey1)
		if _, err := st.CreateMobileSession(ctx, s); err != nil {
			t.Fatal(err)
		}
		if err := st.TriggerFailover(ctx, s.ID, a, b); err != nil {
			t.Fatal(err)
		}
		second := mobileSession(a, uuid.New(), custKey2)
		second.InnerIP = s.InnerIP
		if err := st.CreateSession(ctx, second); err != nil {
			t.Fatal(err)
		}
		if ip := mustReconnect(t, st, a, customer); ip == s.InnerIP {
			t.Errorf("got %s, which another live session holds", ip)
		}
	})

	t.Run("a device on another provider gets an address there", func(t *testing.T) {
		st, a, b, customer := newStore(t), uuid.UUID{42, 1}, uuid.UUID{99, 1}, uuid.New()
		mustConnect(t, st, a)
		if ip := mustReconnect(t, st, a, customer); ip != "10.66.42.3" {
			t.Errorf("first provider gave %s, want 10.66.42.3", ip)
		}
		if ip := mustReconnect(t, st, b, customer); ip != "10.66.99.2" {
			t.Errorf("second provider gave %s, want 10.66.99.2", ip)
		}
	})

	t.Run("an address cannot be stored for two live sessions", func(t *testing.T) {
		st, provider := newStore(t), uuid.New()
		id, ip := mustConnect(t, st, provider)
		dup := func() error {
			now := time.Now().UTC()
			return st.CreateSession(ctx, &Session{
				ID: uuid.New(), CustomerID: uuid.New(), Region: "us-east-1",
				PrimaryProvider: provider, CurrentProvider: provider,
				CreatedAt: now, LastActivityAt: now, InnerIP: ip,
			})
		}
		if err := dup(); err == nil {
			t.Fatalf("second live session stored with %s", ip)
		}
		terminate(t, st, id)
		if err := dup(); err != nil {
			t.Errorf("address of a terminated session refused: %v", err)
		}
	})
}

func TestMemoryInnerIP_ProviderUsesItsOwnXOctet(t *testing.T) {
	m := NewMemory().(*Memory)
	// Construct two providers with distinct first bytes — they
	// should land on distinct X octets.
	p1 := uuid.UUID{42, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}
	p2 := uuid.UUID{99, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}

	_, ip1, err := connect(context.Background(), m, p1)
	if err != nil {
		t.Fatalf("p1: %v", err)
	}
	_, ip2, err := connect(context.Background(), m, p2)
	if err != nil {
		t.Fatalf("p2: %v", err)
	}
	if ip1 == ip2 {
		t.Fatalf("distinct providers should get distinct X octets: %s vs %s", ip1, ip2)
	}
	// Check the actual X octets: p1[0]=42, p2[0]=99
	wantP1 := "10.66.42."
	wantP2 := "10.66.99."
	if got := ip1[:len(wantP1)]; got != wantP1 {
		t.Errorf("p1: want prefix %s, got %s", wantP1, ip1)
	}
	if got := ip2[:len(wantP2)]; got != wantP2 {
		t.Errorf("p2: want prefix %s, got %s", wantP2, ip2)
	}
}

func TestMemoryPersistSessionPeerConfig_SetsProviderWgPublicKey(t *testing.T) {
	m := NewMemory().(*Memory)
	sessionID := uuid.New()
	customerID := uuid.New()
	// Seed a session.
	if err := m.CreateSession(context.Background(), &Session{
		ID:         sessionID,
		CustomerID: customerID,
		Region:     "us-east-1",
	}); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	if err := m.PersistSessionPeerConfig(context.Background(), sessionID,
		"AAAA1111BBBB2222CCCC3333DDDD4444=", "203.0.113.42:51820"); err != nil {
		t.Fatalf("PersistSessionPeerConfig: %v", err)
	}

	got, err := m.GetSession(context.Background(), sessionID)
	if err != nil {
		t.Fatalf("GetSession: %v", err)
	}
	if got.ProviderWgPublicKey != "AAAA1111BBBB2222CCCC3333DDDD4444=" {
		t.Errorf("provider wg key: want set, got %q", got.ProviderWgPublicKey)
	}
}

func TestMemoryPersistSessionPeerConfig_NotFoundError(t *testing.T) {
	m := NewMemory().(*Memory)
	err := m.PersistSessionPeerConfig(context.Background(), uuid.New(),
		"key=", "203.0.113.4:5678")
	if err == nil {
		t.Fatal("expected error for unknown session, got nil")
	}
}
