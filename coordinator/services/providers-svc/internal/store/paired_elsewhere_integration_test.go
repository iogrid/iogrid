//go:build integration

package store

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
)

type contract struct {
	*testing.T
	s Store
}

func (a contract) token(owner string) string {
	a.Helper()
	tok, err := a.s.IssuePairingToken(context.Background(), owner, "", time.Minute)
	if err != nil {
		a.Fatal(err)
	}
	return tok
}

func (a contract) mac(owner, key string) *Provider {
	a.Helper()
	p := &Provider{DisplayName: "mac", PublicKey: []byte(key)}
	if err := a.s.Pair(context.Background(), a.token(owner), p); err != nil {
		a.Fatal(err)
	}
	p.Capabilities.IOSBuildEnabled = true
	if err := a.s.UpdateProvider(context.Background(), p); err != nil {
		a.Fatal(err)
	}
	return p
}

func (a contract) get(id string) *Provider {
	a.Helper()
	p, err := a.s.GetProvider(context.Background(), id)
	if err != nil {
		a.Fatal(err)
	}
	return p
}

func both(t *testing.T, f func(a contract)) {
	t.Run("memory", func(t *testing.T) { f(contract{t, NewInMemory()}) })
	t.Run("postgres", func(t *testing.T) {
		pool, _, cleanup := pgFixture(t)
		defer cleanup()
		f(contract{t, NewPostgres(pool)})
	})
}

const ownerTerms = "2026-12-26"

// Removed by A, added by B: nothing of A's yes is on it, and A's entry cannot get one.
func TestPairedElsewhere_RemovedThenAnotherOwner(t *testing.T) {
	both(t, func(a contract) {
		ctx, admin, key := context.Background(), uuid.NewString(), uuid.NewString()
		first := a.mac(uuid.NewString(), key)
		if _, err := a.s.AskForCheck(ctx, first.ID, first.OwnerUserID, ownerTerms); err != nil {
			a.Fatal(err)
		}
		if _, err := a.s.SetBuildTrust(ctx, first.ID, true, admin, "yes", time.Time{}); err != nil {
			a.Fatal(err)
		}
		if err := a.s.RemoveProvider(ctx, first.OwnerUserID, first.ID); err != nil {
			a.Fatal(err)
		}
		second := a.mac(uuid.NewString(), key)
		if second.ID == first.ID {
			a.Fatal("B has A's entry")
		}
		if got := a.get(second.ID); got.Trusted() || got.Check != (BuildCheck{}) || len(got.BuildTrust.Key) != 0 {
			a.Errorf("B's machine: %+v %+v", got.BuildTrust, got.Check)
		}
		if got := a.get(first.ID); !got.Removed() || got.Trusted() {
			a.Errorf("A's entry: %+v", got)
		}
		if _, err := a.s.SetBuildTrust(ctx, first.ID, true, admin, "late yes", time.Time{}); !errors.Is(err, ErrNotTrustable) {
			a.Errorf("a late yes: %v", err)
		}
		if err := a.s.RemoveProvider(ctx, first.OwnerUserID, second.ID); !errors.Is(err, ErrNotFound) {
			a.Errorf("A removes B's: %v", err)
		}
		if _, err := a.s.AskForCheck(ctx, second.ID, first.OwnerUserID, ownerTerms); !errors.Is(err, ErrNotFound) {
			a.Errorf("A asks for B's: %v", err)
		}
	})
}

// A has asked, and has not removed it. B has the machine now, with its key. A yes to the
// question that still waits would mark A's entry, for which B's machine can sign.
func TestPairedElsewhere_YesForAMachineThatHasGoneToAnotherOwner(t *testing.T) {
	both(t, func(a contract) {
		ctx, admin, key := context.Background(), uuid.NewString(), uuid.NewString()
		first := a.mac(uuid.NewString(), key)
		if _, err := a.s.AskForCheck(ctx, first.ID, first.OwnerUserID, ownerTerms); err != nil {
			a.Fatal(err)
		}
		a.mac(uuid.NewString(), key)
		if a.get(first.ID).Check.Open() {
			a.Error("the question for a machine that has gone still waits for a yes")
		}
		if _, err := a.s.SetBuildTrust(ctx, first.ID, true, admin, "yes", time.Time{}); err == nil {
			a.Errorf("the yes counts: trusted %v", a.get(first.ID).Trusted())
		}
		if _, err := a.s.AskForCheck(ctx, first.ID, first.OwnerUserID, ownerTerms); err == nil {
			a.Error("A asks for a machine that he has no longer")
		}
	})
}

// The honest way back: whoever paired the machine last may ask and get his yes.
func TestPairedElsewhere_WhoPairedLastCounts(t *testing.T) {
	both(t, func(a contract) {
		ctx, admin, key := context.Background(), uuid.NewString(), uuid.NewString()
		ownerA, ownerB := uuid.NewString(), uuid.NewString()
		first, second := a.mac(ownerA, key), a.mac(ownerB, key)
		yes := func(p *Provider) {
			a.Helper()
			if _, err := a.s.AskForCheck(ctx, p.ID, p.OwnerUserID, ownerTerms); err != nil {
				a.Fatal(err)
			}
			if _, err := a.s.SetBuildTrust(ctx, p.ID, true, admin, "yes", time.Time{}); err != nil {
				a.Fatal(err)
			}
			if !a.get(p.ID).Trusted() {
				a.Fatal("not trusted")
			}
		}
		yes(second) // the buyer; A has never removed his entry
		a.mac(ownerA, key)
		if a.get(second.ID).Trusted() {
			a.Error("B's yes stands on A's machine")
		}
		yes(first)
		// B clears his entry away: A keeps the yes.
		if err := a.s.RemoveProvider(ctx, ownerB, second.ID); err != nil {
			a.Fatal(err)
		}
		if !a.get(first.ID).Trusted() {
			a.Error("A lost his yes when B removed the old entry")
		}
	})
}

// A yes and the pairing with another account at the same moment.
func TestPairedElsewhere_YesAndPairingAtOnce(t *testing.T) {
	pool, _, cleanup := pgFixture(t)
	defer cleanup()
	a := contract{t, NewPostgres(pool)}
	ctx, bad := context.Background(), 0
	for range 150 {
		key := uuid.NewString()
		first := a.mac(uuid.NewString(), key)
		tok := a.token(uuid.NewString())
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			_, _ = a.s.SetBuildTrust(ctx, first.ID, true, uuid.NewString(), "yes", time.Time{})
		}()
		go func() {
			defer wg.Done()
			if err := a.s.Pair(ctx, tok, &Provider{DisplayName: "mac", PublicKey: []byte(key)}); err != nil {
				t.Error(err)
			}
		}()
		wg.Wait()
		if a.get(first.ID).Trusted() {
			bad++
		}
	}
	if bad > 0 {
		t.Errorf("%d of 150 times the old owner's entry is trusted after the machine went to another one", bad)
	}
}

// After a step back to an image from before migration 0009, its owner made a removed machine his
// first one. He can still add machines.
func TestPair_RemovedMachineThatIsPrimary(t *testing.T) {
	pool, _, cleanup := pgFixture(t)
	defer cleanup()
	a := contract{t, NewPostgres(pool)}
	ctx, owner := context.Background(), uuid.NewString()
	p := a.mac(owner, uuid.NewString())
	if err := a.s.RemoveProvider(ctx, owner, p.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE providers SET is_primary = TRUE WHERE id = $1`, p.ID); err != nil {
		t.Fatal(err)
	}
	if other := a.mac(owner, uuid.NewString()); !a.get(other.ID).IsPrimary || a.get(p.ID).IsPrimary {
		t.Error("the new machine is not the first one")
	}
}
