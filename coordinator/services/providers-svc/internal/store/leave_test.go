package store

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestMemStore_EndOwner(t *testing.T) { testEndOwner(t, NewInMemory()) }

// leaver is an owner with two computers, one of them given back long ago, and an unused code.
func leaver(t *testing.T, s Store) (owner, code string, machines []*Provider) {
	t.Helper()
	ctx, owner := context.Background(), uuid.NewString()
	token := func() string {
		tok, err := s.IssuePairingToken(ctx, owner, "", time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		return tok
	}
	for _, key := range []string{"one", "two"} {
		p := &Provider{DisplayName: "zoe's " + key, PublicKey: []byte(owner + key),
			NetworkInfo: NetworkInfo{PublicIP: "192.0.2.7", ISP: "zoenet", RegionSlug: "zoeville", RegionName: "zoeville", CountryCode: "OM"}}
		if err := s.Pair(ctx, token(), p); err != nil {
			t.Fatal(err)
		}
		if err := s.UpdateProvider(ctx, p); err != nil {
			t.Fatal(err)
		}
		if _, err := s.UpdateSchedulingConfig(ctx, &SchedulingConfig{ProviderID: p.ID, DestinationBlocklist: []string{"zoe.example"}, UpdatedByUserID: owner}); err != nil {
			t.Fatal(err)
		}
		if err := s.AISays(ctx, p.ID, AIReport{Version: "1.0", Chip: "a chip", Models: []string{"piper"}, Missing: []string{"zoe has no room for more"}}); err != nil {
			t.Fatal(err)
		}
		if err := s.SetAIListeners(ctx, p.ID, []string{"piper"}); err != nil {
			t.Fatal(err)
		}
		machines = append(machines, p)
	}
	if err := s.RemoveProvider(ctx, owner, machines[1].ID); err != nil {
		t.Fatal(err)
	}
	if err := s.AnswerTerms(ctx, owner, TermsForPrograms, true); err != nil {
		t.Fatal(err)
	}
	return owner, token(), machines
}

func testEndOwner(t *testing.T, s Store) {
	ctx := context.Background()
	owner, code, machines := leaver(t, s)
	_, theirCode, theirs := leaver(t, s)
	want := []string{machines[0].ID, machines[1].ID}
	slices.Sort(want)

	for _, when := range []string{"the first call", "the same call again"} {
		got, err := s.(Leaver).EndOwner(ctx, owner)
		if slices.Sort(got); err != nil || !slices.Equal(got, want) {
			t.Fatalf("%s: %q, %v; want %q", when, got, err, want)
		}
		for _, id := range got {
			p, err := s.GetProvider(ctx, id)
			if err != nil || !p.Removed() || p.DisplayName != "" || p.NetworkInfo != (NetworkInfo{}) || p.OwnerUserID != owner {
				t.Errorf("%s: %+v, %v", when, p, err)
			}
			if models, err := s.AIListeners(ctx, id); err != nil || len(models) != 0 {
				t.Errorf("%s: a computer that is given back shall have %q, %v", when, models, err)
			}
		}
		if err := s.Pair(ctx, code, &Provider{DisplayName: "late", PublicKey: []byte("late")}); err == nil {
			t.Errorf("%s: an old code still pairs a computer", when)
		}
		if terms, err := s.OwnerTerms(ctx, owner); err != nil || terms != (OwnerTerms{}) {
			t.Errorf("%s: the answers to the terms are still there: %+v, %v", when, terms, err)
		}
	}
	if p, err := s.GetProvider(ctx, theirs[0].ID); err != nil || p.Removed() || p.DisplayName != "zoe's one" || p.NetworkInfo.PublicIP == "" {
		t.Errorf("somebody else's: %+v, %v", p, err)
	}
	if said, err := s.AIComputers(ctx); err != nil || !slices.ContainsFunc(said, func(c AIComputer) bool { return c.ProviderID == theirs[0].ID }) {
		t.Errorf("what somebody else's computer has said: %+v, %v", said, err)
	}
	if models, err := s.AIListeners(ctx, theirs[0].ID); err != nil || !slices.Equal(models, []string{"piper"}) {
		t.Errorf("what somebody else's computer shall have: %q, %v", models, err)
	}
	if terms, err := s.OwnerTerms(ctx, theirs[0].OwnerUserID); err != nil || !terms.ForPrograms() {
		t.Errorf("what somebody else has agreed to: %+v, %v", terms, err)
	}
	if err := s.Pair(ctx, theirCode, &Provider{DisplayName: "new", PublicKey: []byte("new")}); err != nil {
		t.Errorf("somebody else's code: %v", err)
	}
	if got, err := s.(Leaver).EndOwner(ctx, uuid.NewString()); err != nil || got == nil || len(got) != 0 {
		t.Errorf("somebody without a computer: %q, %v", got, err)
	}
}
