package store

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	pb "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/vpn/v1"
)

// The bind contract, run against BOTH stores: here for
// Memory, in bind_contract_postgres_integration_test.go for Postgres. The two
// drifted apart before, and the in-memory tests stayed green while real
// sessions were never bound (#709, #816).

func TestMemory_BindContract(t *testing.T) {
	runBindContract(t, func(*testing.T) Store { return NewMemory() })
}

const (
	custKey1 = "Y3VzdG9tZXJfa2V5XzE="
	custKey2 = "Y3VzdG9tZXJfa2V5XzI="
	provKeyA = "cHJvdmlkZXJfa2V5X0E="
	provKeyB = "cHJvdmlkZXJfa2V5X0I="
)

type bindFixture struct {
	t   *testing.T
	ctx context.Context
	st  Store
}

// session creates a session on `provider` that is `age` old and has had no
// activity since. ttl 0 = no expiry; negative = already expired.
func (f bindFixture) session(provider uuid.UUID, customerKey string, age, ttl time.Duration) uuid.UUID {
	f.t.Helper()
	at := time.Now().UTC().Add(-age)
	s := &Session{
		ID:                  uuid.New(),
		CustomerID:          uuid.New(),
		Region:              "us-east-1",
		PrimaryProvider:     provider,
		CurrentProvider:     provider,
		State:               pb.VpnSessionState_VPN_SESSION_STATE_CREATING,
		CreatedAt:           at,
		LastActivityAt:      at,
		CustomerWgPublicKey: customerKey,
	}
	if ttl != 0 {
		exp := time.Now().UTC().Add(ttl)
		s.ExpiresAt = &exp
	}
	if err := f.st.CreateSession(f.ctx, s); err != nil {
		f.t.Fatalf("CreateSession: %v", err)
	}
	return s.ID
}

func (f bindFixture) must(err error) {
	f.t.Helper()
	if err != nil {
		f.t.Fatal(err)
	}
}

func contains(list []*Session, id uuid.UUID) bool {
	for _, s := range list {
		if s.ID == id {
			return true
		}
	}
	return false
}

// polls asserts what the daemon of `provider` sees for one session: in the
// 5 s bind poll, and in the startup/60 s reconcile query.
func (f bindFixture) polls(when string, provider, id uuid.UUID, wantAssigned, wantBound bool) {
	f.t.Helper()
	assigned, err := f.st.ListAssignedSessions(f.ctx, provider)
	f.must(err)
	bound, err := f.st.ListBoundSessions(f.ctx, provider)
	f.must(err)
	if got := contains(assigned, id); got != wantAssigned {
		f.t.Errorf("%s: in assigned-sessions = %v, want %v", when, got, wantAssigned)
	}
	if got := contains(bound, id); got != wantBound {
		f.t.Errorf("%s: in bound-sessions = %v, want %v", when, got, wantBound)
	}
}

func (f bindFixture) providerKey(id uuid.UUID) string {
	f.t.Helper()
	s, err := f.st.GetSession(f.ctx, id)
	f.must(err)
	return s.ProviderWgPublicKey
}

func runBindContract(t *testing.T, newStore func(*testing.T) Store) {
	run := func(name string, fn func(f bindFixture)) {
		t.Run(name, func(t *testing.T) {
			fn(bindFixture{t: t, ctx: context.Background(), st: newStore(t)})
		})
	}

	run("bind takes a session out of the bind poll and keeps it recoverable", func(f bindFixture) {
		a := uuid.New()
		id := f.session(a, custKey1, time.Minute, 24*time.Hour)
		f.polls("before bind", a, id, true, true)
		f.must(f.st.BindProviderToSession(f.ctx, id, provKeyA))
		f.polls("after bind", a, id, false, true)
	})

	// A failover moves the session to a provider that has never seen this
	// customer. Whatever its age, that provider's bind poll must return it.
	run("failover rebinds on the new provider at any session age", func(f bindFixture) {
		for _, age := range []time.Duration{time.Minute, AssignedSessionMaxAge + time.Hour} {
			a, b := uuid.New(), uuid.New()
			id := f.session(a, custKey1, age, 0)
			f.must(f.st.BindProviderToSession(f.ctx, id, provKeyA))
			f.must(f.st.TriggerFailover(f.ctx, id, a, b))

			if got := f.providerKey(id); got != "" {
				f.t.Errorf("age %s: session still carries the old provider's key %q", age, got)
			}
			f.polls("old provider after failover", a, id, false, false)
			f.polls("new provider after failover", b, id, true, true)
			f.must(f.st.BindProviderToSession(f.ctx, id, provKeyB))
			f.polls("new provider after bind", b, id, false, true)
		}
	})

	// A reconnecting client may present a new key on the same session. The
	// daemon's peer map is keyed by that key, so it must see the session again.
	run("customer key change rebinds at any session age", func(f bindFixture) {
		for _, age := range []time.Duration{time.Minute, AssignedSessionMaxAge + time.Hour} {
			a := uuid.New()
			id := f.session(a, custKey1, age, 0)
			f.must(f.st.BindProviderToSession(f.ctx, id, provKeyA))
			f.must(f.st.BindCustomerWgKey(f.ctx, id, custKey2))
			f.polls("after key change", a, id, true, true)
			f.must(f.st.BindProviderToSession(f.ctx, id, provKeyA))
			f.polls("after rebind", a, id, false, true)
		}
	})

	run("same customer key again leaves the binding alone", func(f bindFixture) {
		a := uuid.New()
		id := f.session(a, custKey1, time.Minute, 0)
		f.must(f.st.BindProviderToSession(f.ctx, id, provKeyA))
		f.must(f.st.BindCustomerWgKey(f.ctx, id, custKey1))
		if got := f.providerKey(id); got != provKeyA {
			f.t.Errorf("provider key = %q, want it unchanged", got)
		}
		f.polls("after same key", a, id, false, true)
	})

	// The first key can arrive late: the session is created without one.
	run("first customer key on an old session is bound", func(f bindFixture) {
		a := uuid.New()
		id := f.session(a, "", AssignedSessionMaxAge+time.Hour, 0)
		f.polls("no key, idle", a, id, false, false)
		f.must(f.st.BindCustomerWgKey(f.ctx, id, custKey1))
		f.polls("after first key", a, id, true, true)
	})

	// #730: the bind poll must still drop abandoned attempts.
	run("idle bring-up leaves the bind poll", func(f bindFixture) {
		a := uuid.New()
		id := f.session(a, custKey1, AssignedSessionMaxAge+time.Minute, 24*time.Hour)
		f.polls("idle", a, id, false, true)
	})

	run("terminated and expired sessions are never offered or rebound", func(f bindFixture) {
		a, b := uuid.New(), uuid.New()
		ended := f.session(a, custKey1, time.Minute, 24*time.Hour)
		f.must(f.st.TerminateSession(f.ctx, ended, "client_disconnect"))
		expired := f.session(a, custKey1, 25*time.Hour, -time.Hour)
		expiredFresh := f.session(a, custKey1, time.Minute, -time.Second)

		for name, id := range map[string]uuid.UUID{
			"terminated": ended, "expired": expired, "expired within the bind window": expiredFresh,
		} {
			f.polls(name, a, id, false, false)
			// The caller must learn that nobody will bind it.
			if err := f.st.BindCustomerWgKey(f.ctx, id, custKey2); err == nil {
				f.t.Errorf("%s: BindCustomerWgKey reported success", name)
			}
			if err := f.st.BindProviderToSession(f.ctx, id, provKeyA); err == nil {
				f.t.Errorf("%s: BindProviderToSession reported success", name)
			}
			f.polls(name+" after bind attempts", a, id, false, false)
			f.must(f.st.TriggerFailover(f.ctx, id, a, b))
			f.polls(name+" after failover", b, id, false, false)
		}
	})

	run("binding an unknown session is an error", func(f bindFixture) {
		if err := f.st.BindCustomerWgKey(f.ctx, uuid.New(), custKey1); err == nil {
			f.t.Error("BindCustomerWgKey reported success")
		}
		if err := f.st.BindProviderToSession(f.ctx, uuid.New(), provKeyA); err == nil {
			f.t.Error("BindProviderToSession reported success")
		}
	})
}
