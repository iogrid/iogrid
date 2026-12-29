package store

import (
	"context"
	"testing"

	"github.com/google/uuid"
)

func TestMemStore_OwnerTerms(t *testing.T) { testOwnerTerms(t, NewInMemory()) }

// testOwnerTerms is the contract of the store about the terms for owners. The Postgres store runs it too, see
// store_pg_test.go.
func testOwnerTerms(t *testing.T, s Store) {
	ctx := context.Background()
	owner, other := uuid.NewString(), uuid.NewString()
	is := func(when, who string, want OwnerTerms, forPrograms bool) {
		t.Helper()
		if got, err := s.OwnerTerms(ctx, who); err != nil || got != want || got.ForPrograms() != forPrograms {
			t.Errorf("%s: %+v, for programs %v, %v", when, got, got.ForPrograms(), err)
		}
	}
	answer := func(who, version string, yes bool) {
		t.Helper()
		if err := s.AnswerTerms(ctx, who, version, yes); err != nil {
			t.Fatal(err)
		}
	}
	is("never asked", owner, OwnerTerms{}, false)
	answer(owner, "2026-12-26", true)
	is("joined before", owner, OwnerTerms{Accepted: "2026-12-26", Answered: "2026-12-26"}, false)
	answer(owner, TermsForPrograms, false)
	is("a no", owner, OwnerTerms{Accepted: "2026-12-26", Answered: TermsForPrograms}, false)
	answer(owner, TermsForPrograms, true)
	answer(owner, TermsForPrograms, true)
	is("and then a yes", owner, OwnerTerms{Accepted: TermsForPrograms, Answered: TermsForPrograms}, true)
	answer(owner, "2027-01-15", false)
	is("a later text changes nothing without a yes", owner, OwnerTerms{Accepted: TermsForPrograms, Answered: "2027-01-15"}, true)
	answer(owner, TermsForPrograms, false)
	is("the yes is taken back", owner, OwnerTerms{Accepted: "2026-12-26", Answered: "2027-01-15"}, false)
	is("another one", other, OwnerTerms{}, false)
	is("no id", "", OwnerTerms{}, false)

	// Who asks for the check of a Mac accepts the text that stands beside the button.
	mac := &Provider{OwnerUserID: other, DisplayName: "mac", PublicKey: []byte("key"), Capabilities: Capability{IOSBuildEnabled: true}}
	if err := s.CreateProvider(ctx, mac); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AskForCheck(ctx, mac.ID, other, "2027-02-01"); err != nil {
		t.Fatal(err)
	}
	is("the check was asked for", other, OwnerTerms{Accepted: "2027-02-01", Answered: "2027-02-01"}, true)
	answer(other, "2027-02-01", false)
	if _, err := s.AskForCheck(ctx, mac.ID, other, "2027-02-01"); err != nil {
		t.Fatal(err)
	}
	is("a no since, and the check is asked for again", other, OwnerTerms{Answered: "2027-02-01"}, false)
	if _, err := s.AskForCheck(ctx, mac.ID, uuid.NewString(), "2027-02-01"); err == nil {
		t.Error("somebody else asked for the check")
	}
}
