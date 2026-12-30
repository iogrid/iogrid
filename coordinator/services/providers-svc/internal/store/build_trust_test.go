package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
)

// The same on Postgres: ../server/build_trust_pg_integration_test.go.
func TestBuildTrust(t *testing.T) {
	ctx, s := context.Background(), NewInMemory()
	owner, admin := uuid.NewString(), uuid.NewString()
	p := &Provider{OwnerUserID: owner, DisplayName: "mac", PublicKey: []byte("key-1")}
	if err := s.CreateProvider(ctx, p); err != nil {
		t.Fatal(err)
	}
	trusted := func(want bool, when string) *Provider {
		t.Helper()
		got, err := s.GetProvider(ctx, p.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.Trusted() != want {
			t.Fatalf("%s: trusted = %v", when, got.Trusted())
		}
		return got
	}
	mark := func(to bool) {
		t.Helper()
		got, err := s.SetBuildTrust(ctx, p.ID, to, admin, "agreed with the owner", time.Time{})
		if err != nil {
			t.Fatal(err)
		}
		if got.Trusted() != to {
			t.Fatalf("marked as %v, the answer says %v", to, got.Trusted())
		}
	}
	trusted(false, "after pairing")
	mark(true)
	got := trusted(true, "after the mark")
	if got.BuildTrust.By != admin || time.Since(got.BuildTrust.At).Abs() > time.Minute {
		t.Fatalf("mark = %+v", got.BuildTrust)
	}
	audit, _, err := s.ListAuditEvents(ctx, p.ID, AuditQuery{})
	if err != nil || len(audit) != 1 || audit[0].Metadata["transition"] != "build_trust" ||
		audit[0].Metadata["trusted"] != "true" || audit[0].Metadata["by"] != admin || audit[0].Metadata["reason"] == "" {
		t.Fatalf("audit = %+v, %v", audit, err)
	}

	// What the daemon and the owner do does not change the mark.
	got.DisplayName, got.Status = "renamed", StatusOffline
	if err := s.UpdateProvider(ctx, got); err != nil {
		t.Fatal(err)
	}
	trusted(true, "after an update")
	got.Status = StatusSuspended
	if err := s.UpdateProvider(ctx, got); err != nil {
		t.Fatal(err)
	}
	trusted(false, "suspended")
	if _, err := s.SetBuildTrust(ctx, p.ID, true, admin, "x", time.Time{}); !errors.Is(err, ErrNotTrustable) {
		t.Fatalf("marking a suspended one: %v", err)
	}

	// The row has another key, however that came: the mark was for the one before. How a machine gets a new key is
	// in same_computer_test.go.
	got.Status = StatusActive
	if err := s.UpdateProvider(ctx, got); err != nil {
		t.Fatal(err)
	}
	trusted(true, "active again")
	s.(*memStore).providers[p.ID].PublicKey = []byte("key-2")
	trusted(false, "with another key")
	mark(true)
	trusted(true, "marked again")
	mark(false)
	trusted(false, "after the mark was taken")

	for _, id := range []string{uuid.NewString(), "no-uuid"} {
		if _, err := s.SetBuildTrust(ctx, id, true, admin, "x", time.Time{}); !errors.Is(err, ErrNotFound) {
			t.Fatalf("unknown provider: %v", err)
		}
	}
}
