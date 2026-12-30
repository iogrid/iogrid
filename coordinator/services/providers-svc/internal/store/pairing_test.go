package store

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
)

// testPairing is the contract of Pair and GetPairing. The Postgres store runs
// it too, see store_pg_test.go.
func testPairing(t *testing.T, s Store) {
	ctx := context.Background()
	issue := func(t *testing.T, owner string) string {
		t.Helper()
		tok, err := s.IssuePairingToken(ctx, owner, "", time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		return tok
	}
	pair := func(t *testing.T, owner, key, name string) *Provider {
		t.Helper()
		p := &Provider{DisplayName: name, PublicKey: []byte(key)}
		if err := s.Pair(ctx, issue(t, owner), p); err != nil {
			t.Fatalf("pair %s: %v", name, err)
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
	count := func(t *testing.T, owner string, want int) {
		t.Helper()
		rows, _, err := s.ListProviders(ctx, ListOptions{OwnerUserID: owner})
		if err != nil || len(rows) != want {
			t.Errorf("the owner has %d machines, want %d (%v)", len(rows), want, err)
		}
	}

	t.Run("a token pairs one machine and says which", func(t *testing.T) {
		owner, tok := uuid.NewString(), ""
		tok = issue(t, owner)
		before, err := s.GetPairing(ctx, owner, PairingID(tok))
		if err != nil || before.ConsumedAt != nil || before.ConsumedBy != "" || !before.ExpiresAt.After(time.Now()) {
			t.Errorf("unused token: %+v, %v", before, err)
		}
		p := &Provider{DisplayName: "laptop", PublicKey: []byte("k1")}
		if err := s.Pair(ctx, tok, p); err != nil {
			t.Fatal(err)
		}
		if p.OwnerUserID != owner || p.Status != StatusActive || !p.IsPrimary {
			t.Errorf("paired machine: %+v", p)
		}
		after, err := s.GetPairing(ctx, owner, PairingID(tok))
		if err != nil || after.ConsumedBy != p.ID || after.ConsumedAt == nil {
			t.Fatalf("used token: %+v, %v", after, err)
		}
		// Later than ConsumedAt means that the program has reported in.
		if got := get(t, p.ID).LastSeenAt; !got.Equal(*after.ConsumedAt) {
			t.Errorf("last seen %v, paired %v: want the same time", got, *after.ConsumedAt)
		}
		if err := s.Pair(ctx, tok, &Provider{PublicKey: []byte("k2")}); !errors.Is(err, ErrTokenInvalid) {
			t.Errorf("second use: %v, want ErrTokenInvalid", err)
		}
		count(t, owner, 1)
	})

	t.Run("the answer got lost: the same token and key give the same machine", func(t *testing.T) {
		owner := uuid.NewString()
		tok, err := s.IssuePairingToken(ctx, owner, "", 1500*time.Millisecond)
		if err != nil {
			t.Fatal(err)
		}
		first := &Provider{DisplayName: "laptop", PublicKey: []byte("k1")}
		if err := s.Pair(ctx, tok, first); err != nil {
			t.Fatal(err)
		}
		time.Sleep(1600 * time.Millisecond) // it has expired since
		again := &Provider{DisplayName: "laptop", PublicKey: []byte("k1")}
		if err := s.Pair(ctx, tok, again); err != nil {
			t.Fatalf("the same machine once more: %v", err)
		}
		if again.ID != first.ID || again.DisplayName != "laptop" {
			t.Errorf("got %s %q, want %s", again.ID, again.DisplayName, first.ID)
		}
		// Its program has not reported in by asking twice.
		if pt, err := s.GetPairing(ctx, owner, PairingID(tok)); err != nil || !get(t, first.ID).LastSeenAt.Equal(*pt.ConsumedAt) {
			t.Errorf("used token: %+v, %v", pt, err)
		}
		if got, err := s.PairingOwner(ctx, tok, []byte("k1")); err != nil || got != owner {
			t.Errorf("owner for the same machine: %q, %v", got, err)
		}
		for _, key := range []string{"k2", ""} {
			if _, err := s.PairingOwner(ctx, tok, []byte(key)); !errors.Is(err, ErrTokenInvalid) {
				t.Errorf("owner for key %q: %v, want ErrTokenInvalid", key, err)
			}
		}
		count(t, owner, 1)

		// A blocked machine stays blocked on this way too.
		again.Status = StatusSuspended
		if err := s.UpdateProvider(ctx, again); err != nil {
			t.Fatal(err)
		}
		if err := s.Pair(ctx, tok, &Provider{PublicKey: []byte("k1")}); !errors.Is(err, ErrBlocked) {
			t.Errorf("suspended since: %v, want ErrBlocked", err)
		}
	})

	// The new owner has the key file, and can sign with it for the old row as well.
	t.Run("a machine that gets another owner is trusted nowhere", func(t *testing.T) {
		admin, key := uuid.NewString(), uuid.NewString()
		mac, other := pair(t, uuid.NewString(), key, "mac"), pair(t, uuid.NewString(), uuid.NewString(), "another mac")
		for _, p := range []*Provider{mac, other} {
			if _, err := s.SetBuildTrust(ctx, p.ID, true, admin, "agreed with the owner", time.Time{}); err != nil {
				t.Fatal(err)
			}
		}
		if again := pair(t, mac.OwnerUserID, key, "mac"); again.ID != mac.ID || !get(t, mac.ID).Trusted() {
			t.Errorf("paired again by its owner: %s, trusted %v", again.ID, get(t, mac.ID).Trusted())
		}
		// A pairing that does not take place changes nothing.
		if err := s.Pair(ctx, "no-token", &Provider{PublicKey: []byte(key)}); err == nil || !get(t, mac.ID).Trusted() {
			t.Errorf("without a token: %v, trusted %v", err, get(t, mac.ID).Trusted())
		}
		events, stop := s.SubscribeAuditEvents(mac.ID)
		defer stop()
		sold := pair(t, uuid.NewString(), key, "mac")
		for _, c := range []struct {
			what string
			p    *Provider
			want bool
		}{{"what its first owner has earned", mac, true}, {"its new owner, whom nobody has checked", sold, false}, {"another Mac", other, true}} {
			if got, err := s.Earns(ctx, get(t, c.p.ID)); err != nil || got != c.want {
				t.Errorf("%s: earns %v, %v", c.what, got, err)
			}
		}
		if get(t, mac.ID).Trusted() || get(t, sold.ID).Trusted() || !get(t, other.ID).Trusted() {
			t.Errorf("trusted: old row %v, new row %v, another Mac %v",
				get(t, mac.ID).Trusted(), get(t, sold.ID).Trusted(), get(t, other.ID).Trusted())
		}
		if p := get(t, mac.ID); p.OwnerUserID != mac.OwnerUserID || p.Status != StatusActive {
			t.Errorf("the old row = %+v", p)
		}
		audit, _, err := s.ListAuditEvents(ctx, mac.ID, AuditQuery{})
		ended := slices.IndexFunc(audit, func(e AuditEvent) bool { return e.Metadata["trusted"] == "false" })
		if err != nil || len(audit) != 2 || ended < 0 || audit[ended].Metadata["by"] != "pairing" {
			t.Errorf("audit = %+v, %v", audit, err)
		}
		select {
		case e := <-events:
			if e.Metadata["trusted"] != "false" {
				t.Errorf("told %+v", e)
			}
		case <-time.After(5 * time.Second):
			t.Error("nobody was told")
		}
	})

	t.Run("the same machine twice at the same time is one machine", func(t *testing.T) {
		owner := uuid.NewString()
		tok := issue(t, owner)
		var wg sync.WaitGroup
		errs := make([]error, 6)
		for i := range errs {
			wg.Add(1)
			go func() {
				defer wg.Done()
				errs[i] = s.Pair(ctx, tok, &Provider{DisplayName: "laptop", PublicKey: []byte("k1")})
			}()
		}
		wg.Wait()
		if err := errors.Join(errs...); err != nil {
			t.Error(err)
		}
		count(t, owner, 1)
	})

	t.Run("PairingOwner uses nothing up", func(t *testing.T) {
		owner := uuid.NewString()
		tok := issue(t, owner)
		for range 2 {
			if got, err := s.PairingOwner(ctx, tok, []byte("k1")); err != nil || got != owner {
				t.Errorf("owner: %q, %v", got, err)
			}
		}
		if _, err := s.PairingOwner(ctx, "does-not-exist", []byte("k1")); !errors.Is(err, ErrTokenInvalid) {
			t.Errorf("unknown token: %v, want ErrTokenInvalid", err)
		}
		if err := s.Pair(ctx, tok, &Provider{PublicKey: []byte("k1")}); err != nil {
			t.Errorf("the token afterwards: %v", err)
		}
	})

	t.Run("unknown, expired and stored values are no token", func(t *testing.T) {
		owner := uuid.NewString()
		expired, err := s.IssuePairingToken(ctx, owner, "", -time.Second)
		if err != nil {
			t.Fatal(err)
		}
		for name, tok := range map[string]string{
			"unknown": "does-not-exist", "expired": expired, "the stored id": PairingID(issue(t, owner)),
		} {
			if err := s.Pair(ctx, tok, &Provider{PublicKey: []byte("k")}); !errors.Is(err, ErrTokenInvalid) {
				t.Errorf("%s: %v, want ErrTokenInvalid", name, err)
			}
		}
		count(t, owner, 0)
	})

	t.Run("a pairing is its owner's", func(t *testing.T) {
		id := PairingID(issue(t, uuid.NewString()))
		for _, owner := range []string{uuid.NewString(), ""} {
			if _, err := s.GetPairing(ctx, owner, id); !errors.Is(err, ErrNotFound) {
				t.Errorf("owner %q: %v, want ErrNotFound", owner, err)
			}
		}
	})

	t.Run("the key identifies the machine", func(t *testing.T) {
		owner := uuid.NewString()
		first := pair(t, owner, "k1", "laptop")
		again := pair(t, owner, "k1", "renamed")
		if again.ID != first.ID || !again.IsPrimary || get(t, first.ID).DisplayName != "renamed" {
			t.Errorf("paired again: %+v, first time %+v", again, first)
		}
		count(t, owner, 1)
		// The installer says only its name, and what the machine is was known before.
		known := get(t, first.ID)
		known.HostInfo = HostInfo{Platform: PlatformMacOS, CPUModel: "Apple M1", GPUModels: []string{}}
		if err := s.UpdateProvider(ctx, known); err != nil {
			t.Fatal(err)
		}
		pair(t, owner, "k1", "laptop")
		if got := get(t, first.ID).HostInfo; !reflect.DeepEqual(got, known.HostInfo) {
			t.Errorf("the machine after a new pairing: %+v, want %+v", got, known.HostInfo)
		}
		if other := pair(t, uuid.NewString(), "k1", "laptop"); other.ID == first.ID {
			t.Error("the machine of another owner was taken over")
		}
	})

	t.Run("two machines with one name", func(t *testing.T) {
		owner := uuid.NewString()
		first := pair(t, owner, "k1", "raspberrypi")
		second := pair(t, owner, "k2", "raspberrypi")
		if first.ID == second.ID || string(get(t, first.ID).PublicKey) != "k1" {
			t.Error("the second machine took the place of the first")
		}
		if second.IsPrimary {
			t.Error("the second machine became the primary one")
		}
		if a, b := get(t, first.ID).DisplayName, get(t, second.ID).DisplayName; a != "raspberrypi" || b != "raspberrypi (2)" {
			t.Errorf("names %q and %q", a, b)
		}
		if again := pair(t, owner, "k2", "raspberrypi"); again.DisplayName != "raspberrypi (2)" {
			t.Errorf("paired again it is called %q", again.DisplayName)
		}
		if a, b := pair(t, owner, "k3", ""), pair(t, owner, "k4", ""); a.DisplayName == "" || a.DisplayName == b.DisplayName {
			t.Errorf("without a host name: %q and %q", a.DisplayName, b.DisplayName)
		}
		count(t, owner, 4)
	})

	t.Run("a blocked machine stays blocked", func(t *testing.T) {
		for _, status := range []Status{StatusSuspended, StatusDeactivated} {
			owner := uuid.NewString()
			p := pair(t, owner, "k1", "laptop")
			p.Status = status
			if err := s.UpdateProvider(ctx, p); err != nil {
				t.Fatal(err)
			}
			tok := issue(t, owner)
			if err := s.Pair(ctx, tok, &Provider{PublicKey: []byte("k1")}); !errors.Is(err, ErrBlocked) {
				t.Errorf("%s: %v, want ErrBlocked", status, err)
			}
			if got := get(t, p.ID).Status; got != status {
				t.Errorf("%s: now %s", status, got)
			}
			// The token is left for another machine.
			if err := s.Pair(ctx, tok, &Provider{PublicKey: []byte("k2")}); err != nil {
				t.Errorf("%s: the token after the refusal: %v", status, err)
			}
		}
	})

	t.Run("at the same time", func(t *testing.T) {
		owner := uuid.NewString()
		const n = 8
		var wg sync.WaitGroup
		errs := make([]error, n)
		tokens := make([]string, n)
		for i := range n {
			tokens[i] = issue(t, owner)
		}
		for i := range n {
			wg.Add(1)
			go func() {
				defer wg.Done()
				errs[i] = s.Pair(ctx, tokens[i], &Provider{DisplayName: "laptop", PublicKey: []byte{byte(i)}})
			}()
		}
		wg.Wait()
		if err := errors.Join(errs...); err != nil {
			t.Fatal(err)
		}
		rows, _, err := s.ListProviders(ctx, ListOptions{OwnerUserID: owner})
		if err != nil || len(rows) != n {
			t.Fatalf("%d machines, want %d (%v)", len(rows), n, err)
		}
		names, primary := map[string]bool{}, 0
		for _, p := range rows {
			names[p.DisplayName] = true
			if p.IsPrimary {
				primary++
			}
		}
		if len(names) != n || primary != 1 {
			t.Errorf("%d different names and %d primary machines, want %d and 1", len(names), primary, n)
		}
	})
}

func TestMemStore_Pairing(t *testing.T) { testPairing(t, NewInMemory()) }

// Whoever can read the store must not be able to pair a machine with it.
func TestMemStore_PairingTokenIsStoredHashed(t *testing.T) {
	s := NewInMemory().(*memStore)
	tok, err := s.IssuePairingToken(context.Background(), "owner", "", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := s.tokens[tok]; ok || s.tokens[PairingID(tok)] == nil {
		t.Error("the store must hold the hash of the token, not the token")
	}
}
