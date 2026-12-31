package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestMemStore_Hold(t *testing.T) { testHold(t, NewInMemory()) }

// testHold is the contract of Hold. The Postgres store runs it too, see store_pg_test.go.
func testHold(t *testing.T, s Store) {
	ctx := context.Background()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	admin, owner, other := uuid.NewString(), uuid.NewString(), uuid.NewString()
	pair := func(who string) *Provider {
		t.Helper()
		code, err := s.IssuePairingToken(ctx, who, "", time.Minute)
		check(err)
		p := &Provider{DisplayName: "mac", PublicKey: []byte("key of the mac"), NetworkInfo: NetworkInfo{PublicIP: "192.0.2.7"}}
		check(s.Pair(ctx, code, p))
		return p
	}
	mac := pair(owner)
	// want is what each reader sees: the services, the program with its heartbeat, and its owner.
	want := func(when, id string, held bool, why string) time.Time {
		t.Helper()
		p, err := s.GetProvider(ctx, id)
		check(err)
		it, err := s.Program(ctx, id)
		check(err)
		heard, err := s.UpdateLastSeen(ctx, id, p.PublicKey, time.Now().UTC(), false)
		check(err)
		if p.Held() != held || heard != (Hears{Paused: held}) || it.HeldAt.IsZero() == held || it.HeldWhy != why || !it.HeldAt.Equal(p.HeldAt) {
			t.Errorf("%s: %v, the heartbeat hears %v, its owner reads %v %q; want %v %q", when, p.Held(), heard, it.HeldAt, it.HeldWhy, held, why)
		}
		return p.HeldAt
	}
	hold := func(id string, on, wantWas bool, why string) {
		t.Helper()
		if was, err := s.Hold(ctx, id, on, admin, why); err != nil || was != wantWas {
			t.Errorf("%q: it was held: %v, %v; want %v", why, was, err, wantWas)
		}
	}
	want("at first", mac.ID, false, "")

	if _, err := s.Hold(ctx, uuid.NewString(), true, admin, "why"); !errors.Is(err, ErrNotFound) {
		t.Errorf("one that nobody has: %v", err)
	}
	bare := &Provider{OwnerUserID: owner, DisplayName: "never paired"}
	check(s.CreateProvider(ctx, bare))
	if _, err := s.Hold(ctx, bare.ID, true, admin, "why"); !errors.Is(err, ErrNotTrustable) {
		t.Errorf("one without a key: %v", err)
	}

	hold(mac.ID, true, false, "It answers too slowly.")
	since := want("stopped", mac.ID, true, "It answers too slowly.")
	time.Sleep(2 * time.Millisecond)
	hold(mac.ID, true, true, "It answers with errors.")
	if again := want("with a better reason", mac.ID, true, "It answers with errors."); !again.Equal(since) {
		t.Errorf("since %v, then since %v", since, again)
	}
	p, err := s.GetProvider(ctx, mac.ID)
	check(err)
	if p.Stopped() || p.Removed() || !p.canConnect() {
		t.Errorf("it has to reach us, or what runs there is lost: %+v", p)
	}

	// Nothing that its owner or its program does ends it.
	p.DisplayName, p.HeldAt = "renamed", time.Time{}
	check(put(ctx, s, p))
	want("after a report", mac.ID, true, "It answers with errors.")
	check(s.SetPaused(ctx, mac.ID, owner, true))
	if heard, err := s.UpdateLastSeen(ctx, mac.ID, mac.PublicKey, time.Now().UTC(), false); err != nil || heard != (Hears{Paused: true, ByOwner: true}) {
		t.Errorf("its owner has paused it too, and the heartbeat hears %+v, %v", heard, err)
	}
	check(s.SetPaused(ctx, mac.ID, owner, false))
	want("after a pause", mac.ID, true, "It answers with errors.")
	check(s.RemoveProvider(ctx, owner, mac.ID))
	if back := pair(owner); back.ID != mac.ID {
		t.Fatalf("it came back as %s", back.ID)
	}
	want("removed and added again", mac.ID, true, "It answers with errors.")
	elsewhere := pair(other)
	want("added to another account", elsewhere.ID, true, "It answers with errors.")

	// The reason is about the account in which it was stopped last. Both entries are in the list of the stopped ones.
	here := func(when, id string) {
		t.Helper()
		all, err := s.StoppedPrograms(ctx)
		check(err)
		if len(all) != 2 {
			t.Errorf("%s: %d entries of the stopped computer", when, len(all))
		}
		for _, it := range all {
			if it.HeldHere != (it.ProviderID == id) || it.HeldAt.IsZero() || it.HeldWhy == "" || it.AddedAt.IsZero() || it.Address != "192.0.2.7" {
				t.Errorf("%s: %+v, want the reason to be about %s", when, it, id)
			}
		}
	}
	here("stopped in the first account", mac.ID)
	hold(elsewhere.ID, true, true, "Its new owner has not repaired it.")
	here("and then in the second", elsewhere.ID)

	hold(elsewhere.ID, false, true, "It is repaired.")
	want("it works again", mac.ID, false, "")
	want("there too", elsewhere.ID, false, "")
	if all, err := s.StoppedPrograms(ctx); err != nil || len(all) != 0 {
		t.Errorf("still in the list: %+v, %v", all, err)
	}
	hold(mac.ID, false, false, "Once more.")

	entries, _, err := s.ListAuditEvents(ctx, mac.ID, AuditQuery{PageSize: 50})
	check(err)
	var said []string
	for _, e := range entries {
		if e.Metadata["transition"] == "held" {
			said = append(said, e.Metadata["held"]+" "+e.Metadata["reason"])
			if e.Metadata["by"] != admin {
				t.Errorf("by %q", e.Metadata["by"])
			}
		}
	}
	if len(said) != 3 {
		t.Errorf("the entries: %q", said)
	}
}
