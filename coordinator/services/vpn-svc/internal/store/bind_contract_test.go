package store

import (
	"context"
	"errors"
	"maps"
	"testing"
	"time"

	"github.com/google/uuid"

	pb "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/vpn/v1"
	"github.com/iogrid/iogrid/coordinator/shared/uplink"
)

// The bind + provider-selection contract, run against BOTH stores: here for
// Memory, in bind_contract_postgres_integration_test.go for Postgres. The two
// drifted apart before, and the in-memory tests stayed green while real
// sessions were never bound (#709, #816).

func TestMemory_BindContract(t *testing.T) {
	runBindContract(t, func(*testing.T) Store { return NewMemory() })
}

func TestMemory_ProviderSelectionContract(t *testing.T) {
	runProviderSelectionContract(t, func(*testing.T) Store { return NewMemory() })
}

func TestMemory_KindContract(t *testing.T) {
	runKindContract(t, func(*testing.T) Store { return NewMemory() })
}

func TestMemory_SecondKeyContract(t *testing.T) {
	runSecondKeyContract(t, func(*testing.T) Store { return NewMemory() })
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
		f.must(f.st.BindProviderToSession(f.ctx, id, provKeyA, BindExpectation{}))
		f.polls("after bind", a, id, false, true)
	})

	// A failover moves the session to a provider that has never seen this
	// customer. Whatever its age, that provider's bind poll must return it.
	run("failover rebinds on the new provider at any session age", func(f bindFixture) {
		for _, age := range []time.Duration{time.Minute, AssignedSessionMaxAge + time.Hour} {
			a, b := uuid.New(), uuid.New()
			id := f.session(a, custKey1, age, 0)
			f.must(f.st.BindProviderToSession(f.ctx, id, provKeyA, BindExpectation{}))
			f.must(f.st.TriggerFailover(f.ctx, id, a, b))

			if got := f.providerKey(id); got != "" {
				f.t.Errorf("age %s: session still carries the old provider's key %q", age, got)
			}
			f.polls("old provider after failover", a, id, false, false)
			f.polls("new provider after failover", b, id, true, true)
			f.must(f.st.BindProviderToSession(f.ctx, id, provKeyB, BindExpectation{}))
			f.polls("new provider after bind", b, id, false, true)
		}
	})

	// A reconnecting client may present a new key on the same session. The
	// daemon's peer map is keyed by that key, so it must see the session again.
	run("customer key change rebinds at any session age", func(f bindFixture) {
		for _, age := range []time.Duration{time.Minute, AssignedSessionMaxAge + time.Hour} {
			a := uuid.New()
			id := f.session(a, custKey1, age, 0)
			f.must(f.st.BindProviderToSession(f.ctx, id, provKeyA, BindExpectation{}))
			f.must(f.st.BindCustomerWgKey(f.ctx, id, custKey2))
			f.polls("after key change", a, id, true, true)
			f.must(f.st.BindProviderToSession(f.ctx, id, provKeyA, BindExpectation{}))
			f.polls("after rebind", a, id, false, true)
		}
	})

	run("same customer key again leaves the binding alone", func(f bindFixture) {
		a := uuid.New()
		id := f.session(a, custKey1, time.Minute, 0)
		f.must(f.st.BindProviderToSession(f.ctx, id, provKeyA, BindExpectation{}))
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

	// Decided: a daemon restart must not cut off a phone that is still
	// connected. Its session outlives the 24 h ExpiresAt, because nothing
	// renews that; the restarted daemon has only the reconcile query to
	// learn the peer from.
	run("a bound session older than 24 h survives a daemon restart", func(f bindFixture) {
		a := uuid.New()
		id := f.session(a, custKey1, 48*time.Hour, -24*time.Hour)
		// Bound while it was live. PersistSessionPeerConfig because the
		// bind call itself rightly refuses an expired session.
		f.must(f.st.PersistSessionPeerConfig(f.ctx, id, provKeyA, ""))
		f.polls("restarted daemon", a, id, false, true)

		bound, err := f.st.ListBoundSessions(f.ctx, a)
		f.must(err)
		if len(bound) != 1 || bound[0].CustomerWgPublicKey != custKey1 {
			f.t.Errorf("restarted daemon gets %d rows, want the one peer key it lost", len(bound))
		}
		// Only ending the session takes the peer away.
		f.must(f.st.TerminateSession(f.ctx, id, "client_disconnect"))
		f.polls("restarted daemon, session ended", a, id, false, false)
	})

	// The bind POST of a daemon can still be in flight when the session moves
	// on. Accepting it would mark the session as bound, hide it from the bind
	// poll and leave the real peer missing.
	run("a late bind from the previous provider is refused", func(f bindFixture) {
		a, b := uuid.New(), uuid.New()
		id := f.session(a, custKey1, time.Minute, 24*time.Hour)
		f.must(f.st.TriggerFailover(f.ctx, id, a, b))

		late := BindExpectation{ProviderID: a, CustomerWgPublicKey: custKey1}
		if err := f.st.BindProviderToSession(f.ctx, id, provKeyA, late); !errors.Is(err, ErrSessionNotLive) {
			f.t.Errorf("late bind: err = %v, want ErrSessionNotLive", err)
		}
		if got := f.providerKey(id); got != "" {
			f.t.Errorf("late bind stored the previous provider's key %q", got)
		}
		f.polls("new provider after the late bind", b, id, true, true)

		f.must(f.st.BindProviderToSession(f.ctx, id, provKeyB, BindExpectation{ProviderID: b, CustomerWgPublicKey: custKey1}))
		if err := f.st.BindProviderToSession(f.ctx, id, provKeyA, late); err == nil {
			f.t.Error("late bind accepted after the new provider's bind")
		}
		if got := f.providerKey(id); got != provKeyB {
			f.t.Errorf("provider key = %q, want the new provider's", got)
		}
	})

	run("a late bind for a previous customer key is refused", func(f bindFixture) {
		a := uuid.New()
		id := f.session(a, custKey1, time.Minute, 24*time.Hour)
		f.must(f.st.BindCustomerWgKey(f.ctx, id, custKey2))

		late := BindExpectation{ProviderID: a, CustomerWgPublicKey: custKey1}
		if err := f.st.BindProviderToSession(f.ctx, id, provKeyA, late); !errors.Is(err, ErrSessionNotLive) {
			f.t.Errorf("late bind: err = %v, want ErrSessionNotLive", err)
		}
		f.polls("after the late bind", a, id, true, true)
		f.must(f.st.BindProviderToSession(f.ctx, id, provKeyA, BindExpectation{ProviderID: a, CustomerWgPublicKey: custKey2}))
		f.polls("after the current bind", a, id, false, true)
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
			// The reconcile query keeps an expired one: it may be a phone
			// that is still connected (see the 24 h case above).
			recoverable := id != ended
			f.polls(name, a, id, false, recoverable)
			s, err := f.st.GetSession(f.ctx, id)
			f.must(err)
			if s.Live(time.Now()) {
				f.t.Errorf("%s: GetSession returns it as live", name)
			}
			// The caller must learn that nobody will bind it.
			if err := f.st.BindCustomerWgKey(f.ctx, id, custKey2); err == nil {
				f.t.Errorf("%s: BindCustomerWgKey reported success", name)
			}
			if err := f.st.BindProviderToSession(f.ctx, id, provKeyA, BindExpectation{}); err == nil {
				f.t.Errorf("%s: BindProviderToSession reported success", name)
			}
			if err := f.st.TriggerFailover(f.ctx, id, a, b); !errors.Is(err, ErrSessionNotLive) {
				f.t.Errorf("%s: TriggerFailover: err = %v, want ErrSessionNotLive", name, err)
			}
			f.polls(name+" after bind and failover attempts", a, id, false, recoverable)
			f.polls(name+" at the other provider", b, id, false, false)
		}
	})

	run("binding an unknown session is an error", func(f bindFixture) {
		if err := f.st.BindCustomerWgKey(f.ctx, uuid.New(), custKey1); err == nil {
			f.t.Error("BindCustomerWgKey reported success")
		}
		if err := f.st.BindProviderToSession(f.ctx, uuid.New(), provKeyA, BindExpectation{}); err == nil {
			f.t.Error("BindProviderToSession reported success")
		}
	})
}

func runProviderSelectionContract(t *testing.T, newStore func(*testing.T) Store) {
	ctx := context.Background()
	const region = "us-east-1"

	register := func(t *testing.T, st Store, status string, lastSeen time.Duration) uuid.UUID {
		t.Helper()
		id := uuid.New()
		if err := st.RegisterProvider(ctx, &ProviderInfo{
			ID: id, Region: region, Status: status,
			LastSeenAt: time.Now().UTC().Add(-lastSeen), WgPublicKey: provKeyA,
		}); err != nil {
			t.Fatal(err)
		}
		return id
	}
	// Every way a customer can be sent to a provider.
	selectors := map[string]func(Store) (uuid.UUID, error){
		"SelectProviderForSession": func(st Store) (uuid.UUID, error) {
			return st.SelectProviderForSession(ctx, region, "")
		},
		"SelectAlternateProvider": func(st Store) (uuid.UUID, error) {
			return st.SelectAlternateProvider(ctx, region, "", []uuid.UUID{uuid.New()})
		},
		"SelectProviderAcrossRegions": func(st Store) (uuid.UUID, error) {
			id, _, err := st.SelectProviderAcrossRegions(ctx, "", "")
			return id, err
		},
	}

	for name, sel := range selectors {
		// #817: the provider's daemon is gone, or is now one that withholds
		// registration. Its old row says "healthy" and has the lowest load.
		t.Run(name+" skips a provider that stopped heartbeating", func(t *testing.T) {
			st := newStore(t)
			register(t, st, "healthy", ProviderStaleAfter+time.Minute)
			if id, err := sel(st); err == nil {
				t.Fatalf("selected silent provider %s", id)
			}
			alive := register(t, st, "healthy", time.Second)
			for i := 0; i < 3; i++ {
				if id, err := sel(st); err != nil || id != alive {
					t.Fatalf("got %s, %v; want the live provider %s", id, err, alive)
				}
			}
		})

		t.Run(name+" skips a provider that withdrew", func(t *testing.T) {
			st := newStore(t)
			id := register(t, st, "healthy", time.Second)
			if err := st.UpdateProviderHealth(ctx, id, "offline", time.Now().UTC()); err != nil {
				t.Fatal(err)
			}
			if got, err := sel(st); err == nil {
				t.Fatalf("selected withdrawn provider %s", got)
			}
		})

		// Being selected is not a sign of life. When it counted as one, a
		// dead provider never went stale while customers were sent to it.
		t.Run(name+" does not refresh last_seen_at", func(t *testing.T) {
			st := newStore(t)
			register(t, st, "healthy", ProviderStaleAfter-time.Minute)
			if _, err := sel(st); err != nil {
				t.Fatal(err)
			}
			got, err := st.GetProvidersInRegion(ctx, region)
			if err != nil || len(got) != 1 {
				t.Fatalf("GetProvidersInRegion: %d rows, %v", len(got), err)
			}
			if age := time.Since(got[0].LastSeenAt); age < ProviderStaleAfter-2*time.Minute {
				t.Errorf("last_seen_at is %s old after selection, want it untouched (~4m)", age)
			}
		})
	}

	t.Run("listings show no capacity from a silent provider", func(t *testing.T) {
		st := newStore(t)
		register(t, st, "healthy", ProviderStaleAfter+time.Minute)
		probes, err := st.SelectTopProvidersInRegion(ctx, region, 10)
		if err != nil || len(probes) != 0 {
			t.Errorf("SelectTopProvidersInRegion: %d providers, %v; want 0", len(probes), err)
		}
		providers, err := st.GetProvidersInRegion(ctx, region)
		if err != nil || len(providers) != 0 {
			t.Errorf("GetProvidersInRegion: %d providers, %v; want 0", len(providers), err)
		}
		regions, err := st.ListRegions(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range regions {
			if r.HealthyProviders != 0 {
				t.Errorf("region %s: %d healthy providers, want 0", r.Region, r.HealthyProviders)
			}
		}
		register(t, st, "offline", time.Second)
		alive := register(t, st, "healthy", time.Second)
		if ids, err := st.HealthyProviders(ctx); err != nil || len(ids) != 1 || ids[0] != alive {
			t.Errorf("HealthyProviders: %v, %v; want %v alone", ids, err, alive)
		}
	})
}

// Who asks for a kind of computer gets that one or nobody, also when it has more to do than the others. The list says how
// many of each kind are on.
func runKindContract(t *testing.T, newStore func(*testing.T) Store) {
	ctx, st := t.Context(), newStore(t)
	computer := func(region, status string, load int32, u uplink.Uplink) uuid.UUID {
		t.Helper()
		id := uuid.New()
		if err := st.RegisterProvider(ctx, &ProviderInfo{ID: id, Region: region, Status: status, LastSeenAt: time.Now().UTC(), SessionCount: load}); err != nil {
			t.Fatal(err)
		}
		if u != (uplink.Uplink{}) {
			if err := st.SetUplink(ctx, id, u); err != nil {
				t.Fatal(err)
			}
		}
		return id
	}
	home := uplink.Uplink{Kind: uplink.Home, Address: uplink.Changing}
	cloud := uplink.Uplink{Kind: uplink.DataCenter, Address: uplink.Fixed}
	pick := func(kind string) map[string]func() (uuid.UUID, error) {
		return map[string]func() (uuid.UUID, error){
			"for a session": func() (uuid.UUID, error) { return st.SelectProviderForSession(ctx, "it-milan", kind) },
			"another one": func() (uuid.UUID, error) {
				return st.SelectAlternateProvider(ctx, "it-milan", kind, []uuid.UUID{uuid.New()})
			},
			"in any country": func() (uuid.UUID, error) { id, _, err := st.SelectProviderAcrossRegions(ctx, kind, ""); return id, err },
		}
	}

	computer("it-milan", "healthy", 0, uplink.Uplink{}) // nobody knows yet what it is
	computer("it-milan", "offline", 0, home)
	for name, one := range pick(uplink.Home) {
		if id, err := one(); !errors.Is(err, ErrNoProvider) {
			t.Errorf("%s, and no home is on: %s, %v", name, id, err)
		}
	}
	inHome, inCloud := computer("it-milan", "healthy", 90, home), computer("it-milan", "healthy", 50, cloud)
	computer("it-milan", "healthy", 50, cloud)
	for kind, want := range map[string]uuid.UUID{uplink.Home: inHome, uplink.DataCenter: inCloud} {
		for name, one := range pick(kind) {
			id, err := one()
			if err != nil || (kind == uplink.Home && id != want) || (kind == uplink.DataCenter && id == inHome) {
				t.Errorf("%s, %s: %s, %v", name, kind, id, err)
			}
		}
	}
	for name, one := range pick("") {
		if _, err := one(); err != nil {
			t.Errorf("%s, any: %v", name, err)
		}
	}

	// It has moved into the cloud, and registers again, which says nothing about that.
	if err := st.SetUplink(ctx, inHome, uplink.Uplink{Kind: uplink.DataCenter, Address: uplink.Unknown}); err != nil {
		t.Fatal(err)
	}
	if err := st.RegisterProvider(ctx, &ProviderInfo{ID: inHome, Region: "it-milan", Status: "healthy", LastSeenAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	computer("fr-paris", "offline", 0, cloud)
	regions, err := st.ListRegions(ctx)
	if err != nil || len(regions) != 1 || regions[0].HealthyProviders != 4 || regions[0].TotalProviders != 5 {
		t.Fatalf("the list: %+v, %v", regions, err)
	}
	got := map[uplink.Uplink]int32{}
	for _, u := range regions[0].Uplinks {
		got[u.Uplink] += u.Computers
	}
	want := map[uplink.Uplink]int32{cloud: 2, {Kind: uplink.DataCenter, Address: uplink.Unknown}: 1, {Kind: uplink.Unknown, Address: uplink.Unknown}: 1}
	if !maps.Equal(got, want) || len(regions[0].Uplinks) != len(want) {
		t.Errorf("the kinds: %+v, want %+v", regions[0].Uplinks, want)
	}

	// A session remembers what was asked for.
	for _, create := range []func(*Session) error{
		func(s *Session) error { return st.CreateSession(ctx, s) },
		func(s *Session) error { _, err := st.CreateMobileSession(ctx, s); return err },
	} {
		s := &Session{ID: uuid.New(), CustomerID: uuid.New(), Region: "it-milan", AskedKind: uplink.Home, State: pb.VpnSessionState_VPN_SESSION_STATE_CREATING,
			PrimaryProvider: inHome, CurrentProvider: inHome, CreatedAt: time.Now().UTC(), LastActivityAt: time.Now().UTC(), CustomerWgPublicKey: custKey1}
		if err := create(s); err != nil {
			t.Fatal(err)
		}
		if is, err := st.GetSession(ctx, s.ID); err != nil || is.AskedKind != uplink.Home {
			t.Errorf("the session: %+v, %v", is, err)
		}
	}
}

// What the phone asks with and what its provider answers go through us once, and nothing of it stays (ADR 0025).
func runSecondKeyContract(t *testing.T, newStore func(*testing.T) Store) {
	ctx := context.Background()
	begin := func(t *testing.T, st Store, ask string) (session, provider uuid.UUID) {
		t.Helper()
		s := &Session{
			ID: uuid.New(), CustomerID: uuid.New(), Region: "us-east-1", State: pb.VpnSessionState_VPN_SESSION_STATE_CREATING,
			PrimaryProvider: uuid.New(), CreatedAt: time.Now().UTC(), LastActivityAt: time.Now().UTC(),
			CustomerWgPublicKey: custKey1, ClientPublicKey: custKey1, SecondKeyAsk: ask,
		}
		s.CurrentProvider = s.PrimaryProvider
		if _, err := st.CreateMobileSession(ctx, s); err != nil {
			t.Fatal(err)
		}
		return s.ID, s.PrimaryProvider
	}
	bind := func(st Store, session, provider uuid.UUID, answer string) error {
		return st.BindProviderToSession(ctx, session, provKeyA, BindExpectation{ProviderID: provider, CustomerWgPublicKey: custKey1, SecondKey: answer})
	}
	take := func(t *testing.T, st Store, session uuid.UUID, want string) {
		t.Helper()
		if got, err := st.TakeSecondKey(ctx, session); err != nil || got != want {
			t.Errorf("the phone gets %q, %v; want %q", got, err, want)
		}
	}
	look := func(t *testing.T, st Store, provider uuid.UUID, isBound bool, ask string, has bool) {
		t.Helper()
		all, err := st.ListAssignedSessions(ctx, provider)
		if isBound && err == nil {
			all, err = st.ListBoundSessions(ctx, provider)
		}
		if err != nil || len(all) != 1 || all[0].SecondKeyAsk != ask || all[0].HasSecondKey != has {
			t.Fatalf("the provider sees %+v, %v; want the question %q, a second key: %v", all, err, ask, has)
		}
	}

	t.Run("an answer in time", func(t *testing.T) {
		st := newStore(t)
		session, provider := begin(t, st, "ask")
		look(t, st, provider, false, "ask", false)
		if err := bind(st, session, provider, "answer"); err != nil {
			t.Fatal(err)
		}
		take(t, st, session, "answer")
		take(t, st, session, "") // once
		look(t, st, provider, true, "", true)
		if err := st.TriggerFailover(ctx, session, provider, provider); err != nil {
			t.Fatal(err)
		}
		look(t, st, provider, false, "", false) // the next one knows no second key
	})
	t.Run("an answer that comes too late", func(t *testing.T) {
		st := newStore(t)
		session, provider := begin(t, st, "ask")
		take(t, st, session, "")
		if err := bind(st, session, provider, "answer"); !errors.Is(err, ErrSessionNotLive) {
			t.Fatalf("the late answer: %v", err)
		}
		look(t, st, provider, false, "", false) // it asks again and hears that there is no question
		if err := bind(st, session, provider, ""); err != nil {
			t.Fatal(err)
		}
		look(t, st, provider, true, "", false)
	})
	t.Run("a provider without a second key", func(t *testing.T) {
		st := newStore(t)
		session, provider := begin(t, st, "ask")
		if err := bind(st, session, provider, ""); err != nil {
			t.Fatal(err)
		}
		take(t, st, session, "")
		look(t, st, provider, true, "", false)
	})
	t.Run("a phone that does not ask", func(t *testing.T) {
		st := newStore(t)
		session, provider := begin(t, st, "")
		if err := bind(st, session, provider, "answer"); !errors.Is(err, ErrSessionNotLive) {
			t.Fatalf("an answer to nobody: %v", err)
		}
	})
	if _, err := newStore(t).TakeSecondKey(ctx, uuid.New()); !errors.Is(err, ErrNotFound) {
		t.Errorf("the second key of a session that is not there: %v", err)
	}
}
