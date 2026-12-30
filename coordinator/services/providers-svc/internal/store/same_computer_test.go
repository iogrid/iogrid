package store

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestMemStore_SameComputer(t *testing.T) { testSameComputer(t, NewInMemory()) }

// hardware is what a program sends for a computer, made of any word.
func hardware(word string) HardwareMark {
	return ReadHardwareMark(PairingID(word))
}

func TestHardwareMark(t *testing.T) {
	good := strings.Repeat("0a", 32)
	if ReadHardwareMark(good) == "" {
		t.Error("a mark is not taken")
	}
	for _, bad := range []string{"", "0a", good + "0a", strings.ToUpper(good), strings.Repeat("0x", 32), good[:62] + "\n\n"} {
		if m := ReadHardwareMark(bad); m != "" {
			t.Errorf("%q is a mark", bad)
		}
	}
	p := Provider{DisplayName: "mac", Hardware: ReadHardwareMark(good)}
	asJSON, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	var log bytes.Buffer
	slog.New(slog.NewJSONHandler(&log, nil)).Info("a pairing", "mark", p.Hardware, "machine", p)
	slog.New(slog.NewTextHandler(&log, nil)).Info("a pairing", "mark", p.Hardware, "machine", p)
	for _, shown := range []string{string(asJSON), log.String(), fmt.Sprintf("%v %+v %#v %s %x %q", p.Hardware, p, p.Hardware, p.Hardware, p.Hardware, p.Hardware)} {
		if strings.Contains(shown, good[:16]) || !strings.Contains(shown, "mac") {
			t.Errorf("the mark is shown: %s", shown)
		}
	}
	if a, b := p.Hardware.of("a"), p.Hardware.of("b"); bytes.Equal(a, b) || len(a) != 32 || !bytes.Equal(a, p.Hardware.of("a")) {
		t.Error("the mark is not bound to its owner")
	}
	if HardwareMark("").of("a") != nil {
		t.Error("no mark is a mark")
	}
}

// testSameComputer is the contract of a computer that is set up again (#1075). The Postgres store runs it too.
func testSameComputer(t *testing.T, s Store) {
	ctx := context.Background()
	const terms = "2026-12-26"
	must := func(t *testing.T, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	issue := func(t *testing.T, owner string) string {
		t.Helper()
		tok, err := s.IssuePairingToken(ctx, owner, "", time.Minute)
		must(t, err)
		return tok
	}
	get := func(t *testing.T, id string) *Provider {
		t.Helper()
		p, err := s.GetProvider(ctx, id)
		must(t, err)
		return p
	}
	// setUp is what the command of the website does on a computer: each time with a new key.
	setUp := func(t *testing.T, owner, name string, mark HardwareMark) *Provider {
		t.Helper()
		p := &Provider{DisplayName: name, PublicKey: []byte(uuid.NewString()), Hardware: mark}
		must(t, s.Pair(ctx, issue(t, owner), p))
		return get(t, p.ID)
	}
	heard := func(t *testing.T, p *Provider, ago time.Duration) {
		t.Helper()
		_, err := s.UpdateLastSeen(ctx, p.ID, p.PublicKey, time.Now().UTC().Add(-ago))
		must(t, err)
	}
	page := func(t *testing.T, owner string) []Program {
		t.Helper()
		all, err := s.Programs(ctx, owner)
		must(t, err)
		return all
	}
	names := func(t *testing.T, owner string) (out []string) {
		t.Helper()
		for _, p := range page(t, owner) {
			out = append(out, p.Name)
		}
		slices.Sort(out)
		return out
	}
	on := func(t *testing.T, owner string, want ...string) {
		t.Helper()
		if got := names(t, owner); !slices.Equal(got, want) {
			t.Errorf("on the page: %q, want %q", got, want)
		}
	}
	asked := func(t *testing.T, p *Provider) *SameAs {
		t.Helper()
		for _, it := range page(t, p.OwnerUserID) {
			if it.ProviderID == p.ID {
				return it.SameAs
			}
		}
		t.Fatal("it is not on the page")
		return nil
	}
	said := func(t *testing.T, id, transition string) (out []AuditEvent) {
		t.Helper()
		events, _, err := s.ListAuditEvents(ctx, id, AuditQuery{})
		must(t, err)
		for _, e := range events {
			if e.Metadata["transition"] == transition {
				out = append(out, e)
			}
		}
		return out
	}
	yesToBuilds := func(t *testing.T, p *Provider) {
		t.Helper()
		p.Capabilities = Capability{SupportedTypes: []string{"ios_build", "docker"}, IOSBuildEnabled: true, AndroidBuildEnabled: true, ProgramEnabled: true, InternetEnabled: true, GPUEnabled: true}
		p.HostInfo.DaemonVersion, p.HostInfo.Platform = "0.1.12", PlatformMacOS
		must(t, s.UpdateProvider(ctx, p))
	}
	earns := func(t *testing.T, id string) bool {
		t.Helper()
		ok, err := s.Earns(ctx, get(t, id))
		must(t, err)
		return ok
	}

	t.Run("set up again it is one entry, with its name and its history", func(t *testing.T) {
		owner, mark, admin := uuid.NewString(), hardware(uuid.NewString()), uuid.NewString()
		first := setUp(t, owner, "studio", mark)
		yesToBuilds(t, first)
		_, err := s.UpdateSchedulingConfig(ctx, &SchedulingConfig{ProviderID: first.ID, CPUCapPct: 17, UpdatedByUserID: owner})
		must(t, err)
		yes, version := true, "0.1.13"
		must(t, s.ProgramWanted(ctx, first.ID, owner, &version, &yes))
		_, err = s.ProgramSays(ctx, first.ID, ProgramWord{Version: "0.1.12", Can: true, State: "current"})
		must(t, err)
		must(t, s.SetPaused(ctx, first.ID, owner, true))
		_, err = s.AskForCheck(ctx, first.ID, owner, terms)
		must(t, err)
		_, err = s.SetBuildTrust(ctx, first.ID, true, admin, "looked at it")
		must(t, err)
		must(t, s.CreditEarnings(ctx, EarningsEntry{ProviderID: first.ID, WorkloadType: "ios_build", OccurredAt: time.Now().UTC(), Currency: "GRID", Micros: 5}))
		heard(t, first, time.Minute)
		stale := get(t, first.ID)

		second := setUp(t, owner, "studio", mark)
		on(t, owner, "studio")
		if second.ID != first.ID || !second.RegisteredAt.Equal(first.RegisteredAt) || !second.IsPrimary || second.Removed() || !second.Paused() {
			t.Errorf("it is not the entry from before: %+v", second)
		}
		if bytes.Equal(second.PublicKey, first.PublicKey) {
			t.Error("it has the old key")
		}
		if !first.SetUpAt.IsZero() || !second.SetUpAt.Equal(second.LastSeenAt) || second.SetUpAt.Before(first.RegisteredAt) {
			t.Errorf("set up again: %v, before that %v", second.SetUpAt, first.SetUpAt)
		}
		if cfg, err := s.GetSchedulingConfig(ctx, first.ID); err != nil || cfg.CPUCapPct != 17 {
			t.Errorf("what the owner has set: %+v, %v", cfg, err)
		}
		if total, _, _, err := s.SumEarnings(ctx, first.ID, time.Time{}, time.Now().Add(time.Hour)); err != nil || total != 5 {
			t.Errorf("earned: %d, %v", total, err)
		}

		// Nothing that was said yes to for the program from before.
		if c := second.Capabilities; len(c.SupportedTypes) > 0 || c.IOSBuildEnabled || c.AndroidBuildEnabled || c.ProgramEnabled || c.InternetEnabled || c.GPUEnabled {
			t.Errorf("yeses of the program from before: %+v", c)
		}
		if second.HostInfo.Platform != PlatformMacOS || second.HostInfo.DaemonVersion != "" {
			t.Errorf("the computer: %+v", second.HostInfo)
		}
		if second.Trusted() || second.BuildTrust.At != (time.Time{}) || second.BuildTrust.Key != nil {
			t.Errorf("the mark of ioGrid: %+v", second.BuildTrust)
		}
		if c := second.CheckNow(); c.Yes || c.Open() || c.Reason != SetUpAgain {
			t.Errorf("the owner does not read why the mark is gone: %+v", c)
		}
		if got := said(t, first.ID, "set_up_again"); len(got) != 1 {
			t.Errorf("audit: %+v", got)
		}
		if got := said(t, first.ID, "build_trust"); len(got) != 2 || got[1].Metadata["by"] != "setup" || got[1].Metadata["trusted"] != "false" {
			t.Errorf("audit of the mark: %+v", got)
		}
		it, err := s.Program(ctx, first.ID)
		if err != nil || !it.SaidAt.IsZero() || it.Word != (ProgramWord{}) || it.Pressed != "" || !it.Always {
			t.Errorf("the program: %+v, %v", it, err)
		}

		// The key from before ends at once, also for a write that was under way.
		if _, err := s.UpdateLastSeen(ctx, first.ID, first.PublicKey, time.Now().UTC()); !errors.Is(err, ErrNotFound) {
			t.Errorf("the program from before is still heard: %v", err)
		}
		if err := s.UpdateProvider(ctx, stale); !errors.Is(err, ErrNotFound) {
			t.Errorf("the program from before still writes: %v", err)
		}
		if got := get(t, first.ID); !bytes.Equal(got.PublicKey, second.PublicKey) || got.Capabilities.IOSBuildEnabled {
			t.Errorf("after that: %+v", got)
		}

		// What it did unchecked waits for our next look, as with every Mac that has lost the mark.
		if earns(t, first.ID) {
			t.Error("it earns before anybody has looked at the new program")
		}
		now := get(t, first.ID)
		yesToBuilds(t, now)
		_, err = s.AskForCheck(ctx, first.ID, owner, terms)
		must(t, err)
		_, err = s.SetBuildTrust(ctx, first.ID, true, admin, "looked again")
		must(t, err)
		if !get(t, first.ID).Trusted() || !earns(t, first.ID) {
			t.Error("the new program cannot be marked")
		}
		must(t, s.Pair(ctx, issue(t, owner), &Provider{DisplayName: "studio", PublicKey: second.PublicKey, Hardware: mark}))
		if got := get(t, first.ID); !got.SetUpAt.Equal(second.SetUpAt) || !got.Trusted() {
			t.Errorf("the same program with another code is no new one: %+v", got)
		}
	})

	t.Run("a question for the check that waits is answered", func(t *testing.T) {
		owner, mark := uuid.NewString(), hardware(uuid.NewString())
		first := setUp(t, owner, "studio", mark)
		yesToBuilds(t, first)
		_, err := s.AskForCheck(ctx, first.ID, owner, terms)
		must(t, err)
		heard(t, first, time.Minute)
		if c := setUp(t, owner, "studio", mark).Check; c.Open() || c.Yes || c.Reason != SetUpAgain {
			t.Errorf("the question: %+v", c)
		}
	})

	t.Run("the same code again, and the old code", func(t *testing.T) {
		owner, mark := uuid.NewString(), hardware(uuid.NewString())
		oldCode, newCode := issue(t, owner), issue(t, owner)
		oldKey, newKey := []byte(uuid.NewString()), []byte(uuid.NewString())
		must(t, s.Pair(ctx, oldCode, &Provider{DisplayName: "studio", PublicKey: oldKey, Hardware: mark}))
		for range 2 { // the answer to the first one was lost
			must(t, s.Pair(ctx, newCode, &Provider{DisplayName: "studio", PublicKey: newKey, Hardware: mark}))
		}
		if err := s.Pair(ctx, oldCode, &Provider{DisplayName: "studio", PublicKey: oldKey, Hardware: mark}); !errors.Is(err, ErrTokenInvalid) {
			t.Errorf("the code and the key from before: %v", err)
		}
		on(t, owner, "studio")
	})

	t.Run("the name is the one it has now, and it takes no number for itself", func(t *testing.T) {
		owner, mark := uuid.NewString(), hardware(uuid.NewString())
		setUp(t, owner, "studio", "")
		first := setUp(t, owner, "studio", mark)
		on(t, owner, "studio", "studio (2)")
		setUp(t, owner, "studio", mark)
		on(t, owner, "studio", "studio (2)")
		setUp(t, owner, "", mark)
		on(t, owner, "studio", "studio (2)")
		if got := setUp(t, owner, "garage", mark); got.ID != first.ID || got.DisplayName != "garage" {
			t.Errorf("with another name: %+v", got)
		}
	})

	t.Run("without a mark it is as before", func(t *testing.T) {
		owner := uuid.NewString()
		one, two := setUp(t, owner, "studio", ""), setUp(t, owner, "studio", "")
		if one.ID == two.ID {
			t.Error("two keys without a mark are one entry")
		}
		on(t, owner, "studio", "studio (2)")
	})

	t.Run("two computers with one name are two", func(t *testing.T) {
		owner := uuid.NewString()
		first := setUp(t, owner, "studio", hardware(uuid.NewString()))
		heard(t, first, time.Hour)
		second := setUp(t, owner, "studio", hardware(uuid.NewString()))
		on(t, owner, "studio", "studio (2)")
		if q := asked(t, second); q != nil {
			t.Errorf("he is asked although the marks say no: %+v", q)
		}
	})

	t.Run("the same computer at another owner is untouched", func(t *testing.T) {
		mark := hardware(uuid.NewString())
		first := setUp(t, uuid.NewString(), "studio", mark)
		yesToBuilds(t, first)
		_, err := s.SetBuildTrust(ctx, first.ID, true, uuid.NewString(), "looked at it")
		must(t, err)
		heard(t, first, time.Hour)
		before := fmt.Sprintf("%+v", *get(t, first.ID))
		buyer := setUp(t, uuid.NewString(), "studio", mark)
		if after := fmt.Sprintf("%+v", *get(t, first.ID)); after != before {
			t.Errorf("the other owner's entry has changed:\n%s\n%s", before, after)
		}
		if buyer.ID == first.ID || !buyer.IsPrimary || asked(t, buyer) != nil || buyer.DisplayName != "studio" {
			t.Errorf("the new owner learns of it: %+v", buyer)
		}
		if bytes.Equal(buyer.mark, first.mark) || len(buyer.mark) != 32 {
			t.Error("the two entries show that they are one computer")
		}
		on(t, first.OwnerUserID, "studio")
	})

	t.Run("one whose program is at work is not thrown out", func(t *testing.T) {
		owner, mark := uuid.NewString(), hardware(uuid.NewString())
		first := setUp(t, owner, "studio", mark)
		heard(t, first, 0)
		second := setUp(t, owner, "garage", mark)
		if second.ID == first.ID {
			t.Fatal("a computer that works has lost its entry")
		}
		if _, err := s.UpdateLastSeen(ctx, first.ID, first.PublicKey, time.Now().UTC()); err != nil {
			t.Errorf("its key: %v", err)
		}
		if q := asked(t, second); q != nil {
			t.Errorf("he is asked while both are at work: %+v", q)
		}
		// The old program has ended just then. So it was the same computer, and he can say so.
		heard(t, first, 10*time.Minute)
		if q := asked(t, second); q == nil || q.ID != first.ID || q.Name != "studio" {
			t.Errorf("he is not asked: %+v", q)
		}
		// A third time: the one that is at work stays, the silent one is it.
		heard(t, second, 0)
		if third := setUp(t, owner, "studio", mark); third.ID != first.ID {
			t.Errorf("not the silent one: %+v", third)
		}
		on(t, owner, "garage", "studio")
	})

	t.Run("one that was only paired is not at work", func(t *testing.T) {
		owner, mark := uuid.NewString(), hardware(uuid.NewString())
		first := setUp(t, owner, "studio", mark)
		if second := setUp(t, owner, "studio", mark); second.ID != first.ID {
			t.Error("two entries of two pairings in a row")
		}
	})

	t.Run("one that he has removed comes back", func(t *testing.T) {
		owner, mark := uuid.NewString(), hardware(uuid.NewString())
		first := setUp(t, owner, "studio", mark)
		must(t, s.RemoveProvider(ctx, owner, first.ID))
		on(t, owner)
		second := setUp(t, owner, "studio", mark)
		if second.ID != first.ID || second.Removed() || !second.IsPrimary {
			t.Errorf("it does not come back: %+v", second)
		}
		on(t, owner, "studio")
	})

	t.Run("one on his page goes before one that he has removed", func(t *testing.T) {
		owner, mark := uuid.NewString(), hardware(uuid.NewString())
		gone := setUp(t, owner, "studio", mark)
		heard(t, gone, 0)
		stays := setUp(t, owner, "studio", mark)
		if stays.ID == gone.ID {
			t.Fatal("one entry only")
		}
		must(t, s.RemoveProvider(ctx, owner, gone.ID))
		heard(t, stays, time.Hour)
		if got := setUp(t, owner, "studio", mark); got.ID != stays.ID {
			t.Errorf("the removed one came back next to the other: %+v", got)
		}
	})

	t.Run("one that ioGrid has stopped stays stopped", func(t *testing.T) {
		owner, mark := uuid.NewString(), hardware(uuid.NewString())
		first := setUp(t, owner, "studio", mark)
		must(t, s.DeactivateProvider(ctx, first.ID, "abuse"))
		must(t, s.RemoveProvider(ctx, owner, first.ID))
		tok := issue(t, owner)
		if err := s.Pair(ctx, tok, &Provider{DisplayName: "studio", PublicKey: []byte("k"), Hardware: mark}); !errors.Is(err, ErrBlocked) {
			t.Errorf("set up again: %v, want ErrBlocked", err)
		}
		if pt, err := s.GetPairing(ctx, owner, PairingID(tok)); err != nil || pt.ConsumedAt != nil {
			t.Errorf("the code is used up: %+v, %v", pt, err)
		}

		// Also where he has a second entry with that mark, which is in order.
		owner = uuid.NewString()
		first = setUp(t, owner, "studio", mark)
		heard(t, first, 0)
		second := setUp(t, owner, "studio", mark)
		if second.ID == first.ID {
			t.Fatal("a computer that works has lost its entry")
		}
		must(t, s.DeactivateProvider(ctx, first.ID, "abuse"))
		if err := s.Pair(ctx, issue(t, owner), &Provider{DisplayName: "studio", PublicKey: []byte("k"), Hardware: mark}); !errors.Is(err, ErrBlocked) {
			t.Errorf("set up again beside a second entry: %v, want ErrBlocked", err)
		}
	})

	t.Run("one with another name is not asked about", func(t *testing.T) {
		owner := uuid.NewString()
		for _, name := range []string{"studio", "studio two"} {
			heard(t, setUp(t, owner, name, ""), time.Hour)
		}
		for _, name := range []string{"garage", "studio 2", ""} {
			if q := asked(t, setUp(t, owner, name, hardware(uuid.NewString()))); q != nil {
				t.Errorf("he is asked whether %q is %q", name, q.Name)
			}
		}
	})

	t.Run("one whose key another owner has too is not taken", func(t *testing.T) {
		mark, key := hardware(uuid.NewString()), []byte(uuid.NewString())
		first := &Provider{DisplayName: "studio", PublicKey: key, Hardware: mark}
		must(t, s.Pair(ctx, issue(t, uuid.NewString()), first))
		theirs := &Provider{DisplayName: "studio", PublicKey: key, Hardware: mark}
		must(t, s.Pair(ctx, issue(t, uuid.NewString()), theirs))
		must(t, s.Pair(ctx, issue(t, first.OwnerUserID), &Provider{DisplayName: "studio", PublicKey: key, Hardware: mark}))
		if again := setUp(t, first.OwnerUserID, "studio", mark); again.ID == first.ID {
			t.Error("it is taken")
		}
		// Whoever paired the key last is still known: the key is in his hands.
		if _, err := s.SetBuildTrust(ctx, theirs.ID, true, uuid.NewString(), "x"); !errors.Is(err, ErrPairedAway) {
			t.Errorf("a yes for the entry of the other owner: %v", err)
		}
	})

	t.Run("a new version of the program brings the mark later", func(t *testing.T) {
		owner, mark, key := uuid.NewString(), hardware(uuid.NewString()), []byte(uuid.NewString())
		first := &Provider{DisplayName: "studio", PublicKey: key}
		must(t, s.Pair(ctx, issue(t, owner), first))
		must(t, s.Pair(ctx, issue(t, owner), &Provider{DisplayName: "studio", PublicKey: key, Hardware: mark}))
		// An old program again, and one that stores something: the mark stays.
		must(t, s.Pair(ctx, issue(t, owner), &Provider{DisplayName: "studio", PublicKey: key}))
		must(t, s.UpdateProvider(ctx, get(t, first.ID)))
		heard(t, first, time.Minute)
		if got := setUp(t, owner, "studio", mark); got.ID != first.ID {
			t.Errorf("it is not known by its mark: %+v", got)
		}
	})

	t.Run("without a mark its owner is asked once: yes", func(t *testing.T) {
		owner := uuid.NewString()
		first := setUp(t, owner, "studio", "")
		yesToBuilds(t, first)
		_, err := s.SetBuildTrust(ctx, first.ID, true, uuid.NewString(), "looked at it")
		must(t, err)
		heard(t, first, time.Minute)
		second := setUp(t, owner, "studio", hardware(uuid.NewString()))
		if q := asked(t, second); q != nil {
			t.Errorf("asked although the old one was heard a minute ago: %+v", q)
		}
		heard(t, first, 6*time.Minute)
		q := asked(t, second)
		if q == nil || q.ID != first.ID || q.Name != "studio" || time.Since(q.SeenAt) < 5*time.Minute {
			t.Fatalf("not asked: %+v", q)
		}
		if asked(t, get(t, first.ID)) != nil {
			t.Error("he is asked at the old one")
		}
		on(t, owner, "studio", "studio (2)") // nothing by itself

		stranger := uuid.NewString()
		if err := s.SameComputer(ctx, stranger, second.ID, first.ID); !errors.Is(err, ErrNotFound) {
			t.Errorf("a stranger says yes: %v", err)
		}
		if err := s.SameComputer(ctx, owner, first.ID, second.ID); !errors.Is(err, ErrNotFound) {
			t.Errorf("the other way round: %v", err)
		}
		other := setUp(t, owner, "garage", "")
		if err := s.SameComputer(ctx, owner, second.ID, other.ID); !errors.Is(err, ErrNotFound) {
			t.Errorf("one that nobody asks about: %v", err)
		}
		for range 2 { // he presses twice
			must(t, s.SameComputer(ctx, owner, second.ID, first.ID))
		}
		on(t, owner, "garage", "studio")
		if now := get(t, second.ID); now.DisplayName != "studio" || !now.IsPrimary || asked(t, now) != nil || !bytes.Equal(now.PublicKey, second.PublicKey) {
			t.Errorf("the new one: %+v", now)
		}
		if !get(t, first.ID).Removed() || !earns(t, first.ID) {
			t.Error("what the old one has earned is lost")
		}
		if got := said(t, first.ID, "removed"); len(got) != 1 {
			t.Errorf("audit: %+v", got)
		}
		if n := primaries(t, s, owner); n != 1 {
			t.Errorf("%d first machines", n)
		}
	})

	t.Run("and no", func(t *testing.T) {
		owner := uuid.NewString()
		first := setUp(t, owner, "studio (2)", "")
		heard(t, first, time.Hour)
		second := setUp(t, owner, "studio", "")
		if asked(t, second) == nil {
			t.Fatal("not asked")
		}
		if err := s.OtherComputer(ctx, uuid.NewString(), second.ID); !errors.Is(err, ErrNotFound) || asked(t, second) == nil {
			t.Errorf("a stranger says no: %v", err)
		}
		must(t, s.OtherComputer(ctx, owner, second.ID))
		if q := asked(t, second); q != nil {
			t.Errorf("asked again: %+v", q)
		}
		on(t, owner, "studio", "studio (2)")
		if err := s.SameComputer(ctx, owner, second.ID, first.ID); !errors.Is(err, ErrNotFound) {
			t.Errorf("a yes after the no: %v", err)
		}
	})

	t.Run("one that is heard again is another computer", func(t *testing.T) {
		owner := uuid.NewString()
		first := setUp(t, owner, "studio", "")
		heard(t, first, time.Hour)
		second := setUp(t, owner, "studio", "")
		heard(t, first, 0)
		if q := asked(t, second); q != nil {
			t.Errorf("asked: %+v", q)
		}
		if err := s.SameComputer(ctx, owner, second.ID, first.ID); !errors.Is(err, ErrAnotherComputer) {
			t.Errorf("a yes from a page of an hour ago: %v", err)
		}
		on(t, owner, "studio", "studio (2)")
	})
}

func primaries(t *testing.T, s Store, owner string) (n int) {
	t.Helper()
	all, _, err := s.ListProviders(context.Background(), ListOptions{OwnerUserID: owner, Removed: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range all {
		if p.IsPrimary {
			n++
		}
	}
	return n
}

func TestAsks(t *testing.T) {
	added := time.Date(2026, 12, 30, 9, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		what      string
		seen, now time.Duration // since the new one was added
		want      bool
	}{
		{"silent for a week", -7 * 24 * time.Hour, time.Minute, true},
		{"it has just gone silent", -time.Minute, time.Minute, false},
		{"and five minutes later", -time.Minute, 4 * time.Minute, true},
		{"its program ended while the new one came", time.Minute, 7 * time.Minute, true},
		{"it was at work next to the new one", 3 * time.Minute, time.Hour, false},
	} {
		if got := asks(added, added.Add(c.seen), added.Add(c.now)); got != c.want {
			t.Errorf("%s: %v", c.what, got)
		}
	}
}
