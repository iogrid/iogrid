package store

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestMemStore_CheckAndRemoval(t *testing.T) { testCheckAndRemoval(t, NewInMemory()) }

// testCheckAndRemoval is the contract of AskForCheck and RemoveProvider. The Postgres store runs
// it too, see store_pg_test.go.
func testCheckAndRemoval(t *testing.T, s Store) {
	ctx := context.Background()
	const terms = "2026-12-26"
	admin := uuid.NewString()
	token := func(t *testing.T, owner string) string {
		t.Helper()
		tok, err := s.IssuePairingToken(ctx, owner, "", time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		return tok
	}
	// mac pairs a machine whose owner has said yes to builds.
	mac := func(t *testing.T, owner, key string) *Provider {
		t.Helper()
		p := &Provider{DisplayName: "mac", PublicKey: []byte(key)}
		if err := s.Pair(ctx, token(t, owner), p); err != nil {
			t.Fatal(err)
		}
		p.Capabilities.IOSBuildEnabled = true
		if err := s.UpdateProvider(ctx, p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	get := func(t *testing.T, id string) *Provider {
		t.Helper()
		p, err := s.GetProvider(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	ask := func(t *testing.T, p *Provider) {
		t.Helper()
		if _, err := s.AskForCheck(ctx, p.ID, p.OwnerUserID, terms); err != nil {
			t.Fatal(err)
		}
	}
	decide := func(t *testing.T, p *Provider, yes bool, reason string) {
		t.Helper()
		if _, err := s.SetBuildTrust(ctx, p.ID, yes, admin, reason, time.Time{}); err != nil {
			t.Fatal(err)
		}
	}
	remove := func(t *testing.T, p *Provider) {
		t.Helper()
		if err := s.RemoveProvider(ctx, p.OwnerUserID, p.ID); err != nil {
			t.Fatal(err)
		}
	}
	listed := func(t *testing.T, opts ListOptions) (ids []string) {
		t.Helper()
		opts.PageSize = 1000
		rows, _, err := s.ListProviders(ctx, opts)
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range rows {
			ids = append(ids, p.ID)
		}
		return ids
	}
	transitions := func(t *testing.T, id string) (out []string) {
		t.Helper()
		events, _, err := s.ListAuditEvents(ctx, id, AuditQuery{})
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range events {
			out = append(out, e.Metadata["transition"])
		}
		slices.Sort(out)
		return out
	}

	t.Run("an owner asks, and a yes answers him", func(t *testing.T) {
		p := mac(t, uuid.NewString(), uuid.NewString())
		if c := get(t, p.ID).Check; c != (BuildCheck{}) || c.Open() {
			t.Errorf("before he asks: %+v", c)
		}
		ask(t, p)
		first := get(t, p.ID).Check
		if !first.Open() || first.AskedBy != p.OwnerUserID || first.TermsVersion != terms || time.Since(first.AskedAt).Abs() > time.Minute {
			t.Errorf("asked: %+v", first)
		}
		if get(t, p.ID).Trusted() {
			t.Error("the question alone made the Mac a checked one")
		}
		ask(t, p) // he presses twice
		if again := get(t, p.ID).Check; again != first {
			t.Errorf("asked twice: %+v, want %+v", again, first)
		}
		decide(t, p, true, "seen on the phone")
		got := get(t, p.ID)
		if !got.Trusted() || got.Check.Open() || !got.Check.Yes || got.Check.Reason != "seen on the phone" || got.Check.TermsVersion != terms {
			t.Errorf("after the yes: trusted %v, %+v", got.Trusted(), got.Check)
		}
		ask(t, p) // nothing to ask any more
		if again := get(t, p.ID).Check; again != got.Check {
			t.Errorf("asked again when checked: %+v", again)
		}
		if got := transitions(t, p.ID); !slices.Equal(got, []string{"build_check_asked", "build_trust"}) {
			t.Errorf("audit entries: %v", got)
		}
	})

	t.Run("a no has its reason, and he may ask again", func(t *testing.T) {
		p := mac(t, uuid.NewString(), uuid.NewString())
		ask(t, p)
		decide(t, p, false, "the disk is full")
		got := get(t, p.ID)
		if got.Trusted() || got.Check.Open() || got.Check.Yes || got.CheckNow().Reason != "the disk is full" {
			t.Errorf("after the no: %+v", got.Check)
		}
		ask(t, p)
		if c := get(t, p.ID).Check; !c.Open() || c.Reason != "" || !c.AskedAt.After(got.Check.AskedAt) {
			t.Errorf("asked again: %+v", c)
		}
		decide(t, p, true, "fine now")
		decide(t, p, false, "sold")
		if c := get(t, p.ID).Check; c.Open() || c.Yes || c.Reason != "sold" {
			t.Errorf("after the mark was taken away: %+v", c)
		}
	})

	t.Run("a decision without a question asks nothing for him", func(t *testing.T) {
		p := mac(t, uuid.NewString(), uuid.NewString())
		decide(t, p, true, "a Mac of ours")
		if got := get(t, p.ID); !got.Trusted() || got.Check != (BuildCheck{}) {
			t.Errorf("trusted %v, %+v", got.Trusted(), got.Check)
		}
	})

	t.Run("who may not ask", func(t *testing.T) {
		p := mac(t, uuid.NewString(), uuid.NewString())
		for _, c := range []struct{ id, by string }{{p.ID, uuid.NewString()}, {uuid.NewString(), p.OwnerUserID}, {"no-uuid", p.OwnerUserID}} {
			if _, err := s.AskForCheck(ctx, c.id, c.by, terms); !errors.Is(err, ErrNotFound) {
				t.Errorf("%s asks for %s: %v, want ErrNotFound", c.by, c.id, err)
			}
		}
		off := &Provider{DisplayName: "no builds", PublicKey: []byte(uuid.NewString())}
		if err := s.Pair(ctx, token(t, p.OwnerUserID), off); err != nil {
			t.Fatal(err)
		}
		if _, err := s.AskForCheck(ctx, off.ID, off.OwnerUserID, terms); !errors.Is(err, ErrNoBuilds) {
			t.Errorf("without builds: %v, want ErrNoBuilds", err)
		}
		p.Status = StatusSuspended
		if err := s.UpdateProvider(ctx, p); err != nil {
			t.Fatal(err)
		}
		if _, err := s.AskForCheck(ctx, p.ID, p.OwnerUserID, terms); !errors.Is(err, ErrNotTrustable) {
			t.Errorf("suspended: %v, want ErrNotTrustable", err)
		}
		if c := get(t, p.ID).Check; c != (BuildCheck{}) {
			t.Errorf("a refused question was stored: %+v", c)
		}
	})

	t.Run("a removed machine is nowhere, and what it was stays", func(t *testing.T) {
		owner := uuid.NewString()
		p, other := mac(t, owner, uuid.NewString()), mac(t, owner, uuid.NewString())
		decide(t, p, true, "agreed")
		remove(t, p)
		if got := listed(t, ListOptions{OwnerUserID: owner}); !slices.Equal(got, []string{other.ID}) {
			t.Errorf("his list: %v", got)
		}
		if got := listed(t, ListOptions{Status: StatusActive}); slices.Contains(got, p.ID) {
			t.Error("it is still among the active machines")
		}
		if got := listed(t, ListOptions{Removed: true}); !slices.Contains(got, p.ID) {
			t.Error("an administrator cannot see it")
		}
		got := get(t, p.ID)
		if !got.Removed() || got.IsPrimary || got.Trusted() || len(got.BuildTrust.Key) != 0 || got.OwnerUserID != owner {
			t.Errorf("removed: %+v", got)
		}
		if best, err := s.SelectProviderForOwner(ctx, owner); err != nil || best == nil || best.ID != other.ID || !best.IsPrimary {
			t.Errorf("his first machine now: %+v, %v", best, err)
		}
		if _, err := s.SetPrimaryProvider(ctx, owner, p.ID); !errors.Is(err, ErrNotFound) {
			t.Errorf("made the first one again: %v", err)
		}
		if _, err := s.SetBuildTrust(ctx, p.ID, true, admin, "x", time.Time{}); !errors.Is(err, ErrNotTrustable) {
			t.Errorf("marked after that: %v", err)
		}
		if _, err := s.AskForCheck(ctx, p.ID, owner, terms); !errors.Is(err, ErrNotFound) {
			t.Errorf("asked after that: %v", err)
		}
		remove(t, p) // twice does nothing
		if again := get(t, p.ID); !again.RemovedAt.Equal(got.RemovedAt) {
			t.Errorf("removed twice: %v, then %v", got.RemovedAt, again.RemovedAt)
		}
		if got := transitions(t, p.ID); !slices.Equal(got, []string{"build_trust", "removed"}) {
			t.Errorf("audit entries: %v", got)
		}
		// Its program reports once more what it can do: that brings nothing back.
		p.DisplayName = "late"
		if err := s.UpdateProvider(ctx, p); err != nil {
			t.Fatal(err)
		}
		if !get(t, p.ID).Removed() {
			t.Error("a late report brought it back")
		}
	})

	t.Run("what a machine has earned is its owner's", func(t *testing.T) {
		earns := func(t *testing.T, when, id string, want bool) {
			t.Helper()
			if got, err := s.Earns(ctx, get(t, id)); err != nil || got != want {
				t.Errorf("%s: earns %v, %v", when, got, err)
			}
		}
		owner, key := uuid.NewString(), uuid.NewString()
		p := mac(t, owner, key)
		earns(t, "nobody has checked it", p.ID, false)
		decide(t, p, true, "agreed")
		earns(t, "checked", p.ID, true)
		remove(t, p)
		earns(t, "removed by its owner", p.ID, true)
		if err := s.Pair(ctx, token(t, owner), &Provider{PublicKey: []byte(key)}); err != nil {
			t.Fatal(err)
		}
		earns(t, "added again, not checked again", p.ID, false)
		decide(t, p, true, "agreed again")
		earns(t, "checked again", p.ID, true)
		decide(t, p, false, "it broke the rules")
		earns(t, "the mark was taken", p.ID, false)
		remove(t, p)
		earns(t, "the mark was taken, then removed", p.ID, false)

		gone := mac(t, uuid.NewString(), uuid.NewString())
		decide(t, gone, true, "agreed")
		remove(t, gone)
		decide(t, gone, false, "found out later")
		earns(t, "a no after it was removed", gone.ID, false)

		for _, status := range []Status{StatusSuspended, StatusDeactivated} {
			q := mac(t, uuid.NewString(), uuid.NewString())
			decide(t, q, true, "agreed")
			q = get(t, q.ID)
			q.Status = status
			if err := s.UpdateProvider(ctx, q); err != nil {
				t.Fatal(err)
			}
			earns(t, string(status), q.ID, false)
			remove(t, q)
			earns(t, string(status)+", then removed", q.ID, false)
		}
	})

	t.Run("an open question ends with the machine", func(t *testing.T) {
		p := mac(t, uuid.NewString(), uuid.NewString())
		ask(t, p)
		remove(t, p)
		if c := get(t, p.ID).Check; c.Open() || c.Yes || c.Reason == "" {
			t.Errorf("%+v", c)
		}
	})

	t.Run("only its owner removes a machine", func(t *testing.T) {
		p := mac(t, uuid.NewString(), uuid.NewString())
		for _, c := range []struct{ owner, id string }{{uuid.NewString(), p.ID}, {p.OwnerUserID, uuid.NewString()}, {p.OwnerUserID, "no-uuid"}, {"", p.ID}} {
			if err := s.RemoveProvider(ctx, c.owner, c.id); !errors.Is(err, ErrNotFound) {
				t.Errorf("%q removes %s: %v, want ErrNotFound", c.owner, c.id, err)
			}
		}
		if get(t, p.ID).Removed() {
			t.Error("somebody else has removed it")
		}
	})

	t.Run("the same Mac joins again", func(t *testing.T) {
		owner, key := uuid.NewString(), uuid.NewString()
		first := token(t, owner)
		p := &Provider{DisplayName: "mac", PublicKey: []byte(key)}
		if err := s.Pair(ctx, first, p); err != nil {
			t.Fatal(err)
		}
		p.Capabilities.IOSBuildEnabled = true
		if err := s.UpdateProvider(ctx, p); err != nil {
			t.Fatal(err)
		}
		ask(t, p)
		decide(t, p, true, "agreed")
		remove(t, p)
		// The command from before has had its use.
		if err := s.Pair(ctx, first, &Provider{PublicKey: []byte(key)}); !errors.Is(err, ErrTokenInvalid) {
			t.Errorf("with the old command: %v, want ErrTokenInvalid", err)
		}
		if _, err := s.PairingOwner(ctx, first, []byte(key)); !errors.Is(err, ErrTokenInvalid) {
			t.Errorf("the owner of the old command: %v, want ErrTokenInvalid", err)
		}
		if !get(t, p.ID).Removed() {
			t.Fatal("the old command brought it back")
		}
		again := &Provider{DisplayName: "mac", PublicKey: []byte(key)}
		if err := s.Pair(ctx, token(t, owner), again); err != nil {
			t.Fatal(err)
		}
		got := get(t, p.ID)
		if again.ID != p.ID || got.Removed() || !got.IsPrimary || got.DisplayName != "mac" {
			t.Errorf("paired again: %s, want %s; %+v", again.ID, p.ID, got)
		}
		if got.Trusted() {
			t.Error("nobody has checked it since, and it counts as checked")
		}
		if c := got.CheckNow(); c != (BuildCheck{}) {
			t.Errorf("the old yes still says something: %+v", c)
		}
		ask(t, got) // the old yes is no answer to that
		if c := get(t, p.ID).CheckNow(); !c.Open() {
			t.Errorf("asked again: %+v", c)
		}
		// Nobody has answered, so there is no no either.
		remove(t, p)
		if err := s.Pair(ctx, token(t, owner), &Provider{DisplayName: "mac", PublicKey: []byte(key)}); err != nil {
			t.Fatal(err)
		}
		if got := get(t, p.ID); got.Removed() || got.CheckNow() != (BuildCheck{}) {
			t.Errorf("joined a second time: %+v", got.CheckNow())
		}
		if got := listed(t, ListOptions{OwnerUserID: owner}); !slices.Equal(got, []string{p.ID}) {
			t.Errorf("his list: %v", got)
		}
	})

	t.Run("to remove a machine lifts no suspension", func(t *testing.T) {
		for _, status := range []Status{StatusSuspended, StatusDeactivated} {
			owner, key := uuid.NewString(), uuid.NewString()
			p := mac(t, owner, key)
			p.Status = status
			if err := s.UpdateProvider(ctx, p); err != nil {
				t.Fatal(err)
			}
			remove(t, p)
			for range 2 {
				if err := s.Pair(ctx, token(t, owner), &Provider{PublicKey: []byte(key)}); !errors.Is(err, ErrBlocked) {
					t.Errorf("%s, removed, paired again: %v, want ErrBlocked", status, err)
				}
				remove(t, p)
			}
			if got := get(t, p.ID); got.Status != status || !got.Removed() {
				t.Errorf("%s: now %s, removed %v", status, got.Status, got.Removed())
			}
		}
	})

	t.Run("at the same time", func(t *testing.T) {
		owner := uuid.NewString()
		var all []*Provider
		for range 6 {
			all = append(all, mac(t, owner, uuid.NewString()))
		}
		var wg sync.WaitGroup
		errs := make([]error, 12)
		for i := range 5 {
			wg.Add(2)
			go func() { defer wg.Done(); errs[i] = s.RemoveProvider(ctx, owner, all[i].ID) }()
			go func() { defer wg.Done(); _, errs[6+i] = s.AskForCheck(ctx, all[5].ID, owner, terms) }()
		}
		wg.Wait()
		if err := errors.Join(errs...); err != nil {
			t.Fatal(err)
		}
		if got := listed(t, ListOptions{OwnerUserID: owner}); !slices.Equal(got, []string{all[5].ID}) || !get(t, all[5].ID).IsPrimary {
			t.Errorf("left: %v, the first one: %v", got, get(t, all[5].ID).IsPrimary)
		}
		if got := transitions(t, all[5].ID); !slices.Equal(got, []string{"build_check_asked"}) {
			t.Errorf("asked five times at once: %v", got)
		}
	})
}
