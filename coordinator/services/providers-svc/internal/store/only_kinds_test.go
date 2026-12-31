package store

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/shared/providerauth"
)

func TestMemStore_OnlyKinds(t *testing.T) { testOnlyKinds(t, NewInMemory()) }

// everything is what a machine reports that can do all, and it is no matter whether it may.
func everything() (Capability, []Card) {
	return Capability{
		SupportedTypes: slices.Clone(providerauth.AllKinds),
		GPUEnabled:     true, IOSBuildEnabled: true, AndroidBuildEnabled: true, ProgramEnabled: true, InternetEnabled: true,
	}, []Card{{Name: "a card", MemoryMiB: 8192}}
}

// does is what the rest of ioGrid sees that a machine can do.
func does(p *Provider) []string {
	can := slices.Clone(p.Capabilities.SupportedTypes)
	for name, on := range map[string]bool{
		"gpu flag": p.Capabilities.GPUEnabled, "iphone flag": p.Capabilities.IOSBuildEnabled, "android flag": p.Capabilities.AndroidBuildEnabled,
		"program flag": p.Capabilities.ProgramEnabled, "internet flag": p.Capabilities.InternetEnabled, "cards": len(p.HostInfo.Cards) > 0,
	} {
		if on {
			can = append(can, name)
		}
	}
	slices.Sort(can)
	return can
}

// testOnlyKinds is the contract of a pairing with a limit, for both stores: nothing that happens to the
// machine afterwards gives it more to do.
func testOnlyKinds(t *testing.T, s Store) {
	const none = "" // a code without a limit
	ctx, admin := context.Background(), uuid.NewString()
	phones, vpn, both := providerauth.KindIOSBuild, providerauth.KindBandwidth, providerauth.KindIOSBuild+","+providerauth.KindBandwidth
	code := func(t *testing.T, owner, only string) string {
		t.Helper()
		var kinds []string
		switch only {
		case none:
		case both:
			kinds = []string{phones, vpn}
		default:
			kinds = []string{only}
		}
		tok, err := s.IssuePairingToken(ctx, owner, "", time.Minute, kinds...)
		if err != nil {
			t.Fatal(err)
		}
		return tok
	}
	// report is a program that says it can do everything.
	report := func(t *testing.T, id string) {
		t.Helper()
		p, err := s.GetProvider(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		p.Capabilities, p.HostInfo.Cards = everything()
		if err := put(ctx, s, p); err != nil {
			t.Fatal(err)
		}
	}
	pair := func(t *testing.T, owner, key, only string) *Provider {
		t.Helper()
		p := &Provider{DisplayName: "mac", PublicKey: []byte(key)}
		p.Capabilities, p.HostInfo.Cards = everything()
		if err := s.Pair(ctx, code(t, owner, only), p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	see := func(t *testing.T, when, id string, want ...string) {
		t.Helper()
		slices.Sort(want)
		p, err := s.GetProvider(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if got := does(p); !slices.Equal(got, want) {
			t.Errorf("%s: it does %q, want %q", when, got, want)
		}
	}
	all := does(func() *Provider {
		p := &Provider{}
		p.Capabilities, p.HostInfo.Cards = everything()
		return p
	}())
	builds := []string{phones, "iphone flag"}

	t.Run("without a limit it does everything", func(t *testing.T) {
		p := pair(t, uuid.NewString(), uuid.NewString(), none)
		report(t, p.ID)
		see(t, "after its report", p.ID, all...)
	})

	t.Run("a limited one does what the code says, for everybody who asks", func(t *testing.T) {
		owner := uuid.NewString()
		p := pair(t, owner, uuid.NewString(), phones)
		if got := does(p); !slices.Equal(got, builds) {
			t.Errorf("the answer to the pairing: %q", got)
		}
		other := pair(t, owner, uuid.NewString(), none)
		report(t, p.ID)
		report(t, other.ID)
		see(t, "after its report", p.ID, builds...)
		see(t, "another machine of the same person", other.ID, all...)

		listed, _, err := s.ListProviders(ctx, ListOptions{OwnerUserID: owner})
		if err != nil || len(listed) != 2 {
			t.Fatalf("the list: %d, %v", len(listed), err)
		}
		first, err := s.SetPrimaryProvider(ctx, owner, p.ID)
		if err != nil {
			t.Fatal(err)
		}
		selected, err := s.SelectProviderForOwner(ctx, owner)
		if err != nil {
			t.Fatal(err)
		}
		for name, q := range map[string]*Provider{"made the first one": first, "the first one": selected, "in the list": listed[slices.IndexFunc(listed, func(q *Provider) bool { return q.ID == p.ID })]} {
			if got := does(q); q.ID != p.ID || !slices.Equal(got, builds) {
				t.Errorf("%s: %q", name, got)
			}
		}
	})

	t.Run("no switch of its owner or of an administrator lifts it", func(t *testing.T) {
		owner := uuid.NewString()
		p := pair(t, owner, uuid.NewString(), phones)
		cfg, err := s.GetSchedulingConfig(ctx, p.ID)
		if err != nil {
			t.Fatal(err)
		}
		_, saved := s.UpdateSchedulingConfig(ctx, cfg)
		_, asked := s.AskForCheck(ctx, p.ID, owner, "2026-12-26")
		_, trusted := s.SetBuildTrust(ctx, p.ID, true, admin, "yes", time.Time{})
		_, said := s.ProgramSays(ctx, p.ID, ProgramWord{Version: "0.1.8"})
		_, seen := s.UpdateLastSeen(ctx, p.ID, p.PublicKey, time.Now(), false)
		if err := errors.Join(saved, asked, trusted, said, seen, s.AnswerTerms(ctx, owner, TermsForPrograms, true),
			s.SetPaused(ctx, p.ID, owner, true), s.SetPaused(ctx, p.ID, owner, false)); err != nil {
			t.Fatal(err)
		}
		report(t, p.ID)
		see(t, "after all of them", p.ID, builds...)

		got, err := s.GetProvider(ctx, p.ID)
		if err != nil {
			t.Fatal(err)
		}
		for name, limit := range map[string]providerauth.Limit{"none": nil, "a wider one": providerauth.AllKinds} {
			got.OnlyKinds = limit
			got.Capabilities, got.HostInfo.Cards = everything()
			if err := put(ctx, s, got); err != nil {
				t.Fatal(err)
			}
			see(t, "saved with another limit, "+name, p.ID, builds...)
		}
	})

	// The two have nothing to do with each other: the limit lasts, and the stop ends with a word of an administrator.
	t.Run("an administrator stops a limited one", func(t *testing.T) {
		owner, second, key := uuid.NewString(), uuid.NewString(), uuid.NewString()
		p := pair(t, owner, key, phones)
		stopped := func(when, id string, want bool) {
			t.Helper()
			report(t, id)
			see(t, when, id, builds...)
			got, err := s.GetProvider(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			if got.Held() != want || got.Rests() != want || got.OnlyKinds == nil {
				t.Errorf("%s: held %v, rests %v, the limit %q; want %v", when, got.Held(), got.Rests(), got.OnlyKinds, want)
			}
		}
		hold := func(id string, on bool) {
			t.Helper()
			if was, err := s.Hold(ctx, id, on, admin, "why"); err != nil || was == on {
				t.Fatalf("held before: %v, %v", was, err)
			}
		}
		stopped("before", p.ID, false)
		hold(p.ID, true)
		stopped("stopped", p.ID, true)
		pair(t, owner, key, phones)
		stopped("paired once more with a limit", p.ID, true)
		pair(t, owner, key, none)
		stopped("paired once more without one", p.ID, true)
		elsewhere := pair(t, second, key, none)
		stopped("with another person", elsewhere.ID, true)
		for _, leaves := range []string{owner, second} {
			if _, err := s.(Leaver).EndOwner(ctx, leaves); err != nil {
				t.Fatal(err)
			}
		}
		later := pair(t, uuid.NewString(), key, none)
		stopped("with a third one, and the accounts of the others are gone", later.ID, true)
		hold(later.ID, false)
		stopped("it may go on", later.ID, false)
	})

	t.Run("no other pairing lifts it", func(t *testing.T) {
		owner, second, key := uuid.NewString(), uuid.NewString(), uuid.NewString()
		p := pair(t, owner, key, phones)
		if again := pair(t, owner, key, none); again.ID != p.ID {
			t.Fatal("it is another machine now")
		}
		report(t, p.ID)
		see(t, "a second pairing without a limit", p.ID, builds...)

		pair(t, owner, key, both)
		report(t, p.ID)
		see(t, "a second pairing with a wider one", p.ID, builds...)

		elsewhere := pair(t, second, key, none)
		if elsewhere.ID == p.ID {
			t.Fatal("the other person has the entry of the first one")
		}
		report(t, elsewhere.ID)
		see(t, "with another person", elsewhere.ID, builds...)

		if err := s.RemoveProvider(ctx, owner, p.ID); err != nil {
			t.Fatal(err)
		}
		if back := pair(t, owner, key, none); back.ID != p.ID {
			t.Fatal("it came back as another machine")
		}
		report(t, p.ID)
		see(t, "removed and added again", p.ID, builds...)
	})

	// The program has a new key then, see same_computer.go. The limit goes with the computer, as a stop and a pause do.
	t.Run("set up again it keeps the limit", func(t *testing.T) {
		// It says that it can do everything, and is silent then: else the next one is another computer.
		setUp := func(t *testing.T, owner, name string, mark HardwareMark, key, only string) *Provider {
			t.Helper()
			p := &Provider{DisplayName: name, PublicKey: []byte(key), Hardware: mark}
			if err := s.Pair(ctx, code(t, owner, only), p); err != nil {
				t.Fatal(err)
			}
			report(t, p.ID)
			if _, err := s.UpdateLastSeen(ctx, p.ID, p.PublicKey, time.Now().UTC().Add(-time.Hour), false); err != nil {
				t.Fatal(err)
			}
			return p
		}
		owner, mark, old := uuid.NewString(), hardware(uuid.NewString()), uuid.NewString()
		first := setUp(t, owner, "studio", mark, old, phones)
		if _, err := s.Hold(ctx, first.ID, true, admin, "why"); err != nil {
			t.Fatal(err)
		}
		if err := s.SetPaused(ctx, first.ID, owner, true); err != nil {
			t.Fatal(err)
		}
		for when, only := range map[string]string{"with a code without a limit": none, "with a wider one": both} {
			setUp(t, owner, "studio", mark, uuid.NewString(), only)
			see(t, when, first.ID, builds...)
			if got, err := s.GetProvider(ctx, first.ID); err != nil || string(got.PublicKey) == old || !got.Held() || !got.Paused() {
				t.Errorf("%s: it is not the entry from before with its stop and its pause: %+v, %v", when, got, err)
			}
		}
		if err := s.RemoveProvider(ctx, owner, first.ID); err != nil {
			t.Fatal(err)
		}
		if back := setUp(t, owner, "studio", mark, uuid.NewString(), none); back.ID != first.ID {
			t.Error("removed and set up again it is another machine")
		}
		see(t, "removed and set up again", first.ID, builds...)
		renamed := setUp(t, owner, "another name", mark, uuid.NewString(), none)
		if renamed.ID == first.ID {
			t.Fatal("with another name it took the entry without a question")
		}
		see(t, "with an entry of its own", renamed.ID, builds...)
		see(t, "its first key again, with another person", setUp(t, uuid.NewString(), "studio", "", old, none).ID, builds...)

		see(t, "another computer of the same person", setUp(t, owner, "studio", hardware(uuid.NewString()), uuid.NewString(), none).ID, all...)
		// The mark is bound to its owner, so nobody can say that it is the same computer.
		see(t, "a new key with another person", setUp(t, uuid.NewString(), "studio", mark, uuid.NewString(), none).ID, all...)

		// Without a mark its owner is asked, and it is the same computer from his yes on.
		first = setUp(t, uuid.NewString(), "studio", "", uuid.NewString(), phones)
		next := setUp(t, first.OwnerUserID, "studio", "", uuid.NewString(), both)
		see(t, "before he has said it", next.ID, phones, vpn, "iphone flag")
		if err := s.SameComputer(ctx, first.OwnerUserID, next.ID, first.ID); err != nil {
			t.Fatal(err)
		}
		see(t, "after his yes", next.ID, builds...)
	})

	t.Run("it reaches a machine that is there already, with everybody who has it", func(t *testing.T) {
		key := uuid.NewString()
		first := pair(t, uuid.NewString(), key, none)
		report(t, first.ID)
		second := pair(t, uuid.NewString(), key, both)
		for _, id := range []string{first.ID, second.ID} {
			see(t, "before another report", id, phones, vpn, "iphone flag")
			report(t, id)
			see(t, "after another report", id, phones, vpn, "iphone flag")
		}
		pair(t, uuid.NewString(), key, phones)
		see(t, "a narrower one", first.ID, builds...)
	})

	t.Run("two limits with nothing in common leave nothing", func(t *testing.T) {
		owner, key := uuid.NewString(), uuid.NewString()
		p := pair(t, owner, key, phones)
		pair(t, owner, key, vpn)
		for range 2 {
			report(t, p.ID)
			see(t, "after both", p.ID)
			pair(t, owner, key, none)
		}
		if got, err := s.GetProvider(ctx, p.ID); err != nil || got.OnlyKinds == nil {
			t.Errorf("a machine that may do nothing looks like one without a limit (%v)", err)
		}
	})

	// It looks for a code under PairingID alone, and would leave the limit out.
	t.Run("a server from before there were limits does not find the code", func(t *testing.T) {
		owner := uuid.NewString()
		tok, free := code(t, owner, phones), code(t, owner, none)
		if _, err := s.GetPairing(ctx, owner, PairingID(tok)); !errors.Is(err, ErrNotFound) {
			t.Errorf("a code with a limit: %v", err)
		}
		if _, err := s.GetPairing(ctx, owner, PairingID(free)); err != nil {
			t.Errorf("a code without one: %v", err)
		}
		if got, err := s.GetPairing(ctx, owner, LimitedPairingID(tok)); err != nil || !slices.Equal(got.OnlyKinds, providerauth.Limit{phones}) {
			t.Errorf("under its own id: %q, %v", got.OnlyKinds, err)
		}
		key := []byte(uuid.NewString())
		if got, err := s.PairingOwner(ctx, tok, key); err != nil || got != owner {
			t.Errorf("whose it is: %q, %v", got, err)
		}
		for name, id := range map[string]string{"with a limit": LimitedPairingID(tok), "without": PairingID(free)} {
			if err := s.Pair(ctx, id, &Provider{PublicKey: key}); !errors.Is(err, ErrTokenInvalid) {
				t.Errorf("the stored id of a code %s: %v", name, err)
			}
		}
	})

	t.Run("a code is for one machine and for its time", func(t *testing.T) {
		owner, key := uuid.NewString(), uuid.NewString()
		tok := code(t, owner, phones)
		p := &Provider{PublicKey: []byte(key)}
		if err := s.Pair(ctx, tok, p); err != nil {
			t.Fatal(err)
		}
		if err := s.Pair(ctx, tok, &Provider{PublicKey: []byte(uuid.NewString())}); !errors.Is(err, ErrTokenInvalid) {
			t.Errorf("used by another machine: %v", err)
		}
		if err := s.Pair(ctx, tok, &Provider{PublicKey: []byte(key)}); err != nil {
			t.Errorf("its answer got lost: %v", err)
		}
		report(t, p.ID)
		see(t, "after the same code again", p.ID, builds...)
		old, err := s.IssuePairingToken(ctx, owner, "", -time.Second, phones)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.Pair(ctx, old, &Provider{PublicKey: []byte(uuid.NewString())}); !errors.Is(err, ErrTokenInvalid) {
			t.Errorf("an old one: %v", err)
		}
	})
}
