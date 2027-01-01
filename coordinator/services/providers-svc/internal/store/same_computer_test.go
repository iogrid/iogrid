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
		_, err := s.UpdateLastSeen(ctx, p.ID, p.PublicKey, time.Now().UTC().Add(-ago), false)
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
		must(t, put(ctx, s, p))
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
		_, err = s.SetBuildTrust(ctx, first.ID, true, admin, "looked at it", time.Time{})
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
		if _, err := s.UpdateLastSeen(ctx, first.ID, first.PublicKey, time.Now().UTC(), false); !errors.Is(err, ErrNotFound) {
			t.Errorf("the program from before is still heard: %v", err)
		}
		if err := put(ctx, s, stale); !errors.Is(err, ErrNotFound) {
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
		// A yes for what somebody has looked at before that is none for the program that is there now.
		before := get(t, first.ID).Check.AskedAt
		asked, err := s.AskForCheck(ctx, first.ID, owner, terms)
		must(t, err)
		for what, at := range map[string]time.Time{"nothing": {}, "the question of before": before, "the first pairing": first.LastSeenAt, "this moment": time.Now().UTC()} {
			if _, err := s.SetBuildTrust(ctx, first.ID, true, admin, "looked at "+what, at); !errors.Is(err, ErrLookAgain) || get(t, first.ID).Trusted() {
				t.Errorf("a yes after a look at %s: %v", what, err)
			}
		}
		_, err = s.SetBuildTrust(ctx, first.ID, true, admin, "looked again", asked.Check.AskedAt)
		must(t, err)
		if !get(t, first.ID).Trusted() || !earns(t, first.ID) {
			t.Error("the new program cannot be marked")
		}
		must(t, s.Pair(ctx, issue(t, owner), &Provider{DisplayName: "studio", PublicKey: second.PublicKey, Hardware: mark}))
		if got := get(t, first.ID); !got.SetUpAt.Equal(second.SetUpAt) || !got.Trusted() {
			t.Errorf("the same program with another code is no new one: %+v", got)
		}
	})

	// The mark of trust ends for what comes after, not for what was done.
	t.Run("what the program from before had done stays good", func(t *testing.T) {
		admin := uuid.NewString()
		trusted := func(t *testing.T, name string, mark HardwareMark) *Provider {
			t.Helper()
			p := setUp(t, uuid.NewString(), name, mark)
			yesToBuilds(t, p)
			heard(t, p, time.Hour)
			// The console says the time of the question for each Mac. One that has its first key needs none.
			p, err := s.SetBuildTrust(ctx, p.ID, true, admin, "looked at it", time.Now().UTC())
			must(t, err)
			return p
		}
		good := func(t *testing.T, id string, want []Period, earned time.Time) {
			t.Helper()
			p := get(t, id)
			if got := p.TrustedBefore(); !slices.EqualFunc(got, want, func(a, b Period) bool { return a.From.Equal(b.From) && a.Until.Equal(b.Until) }) {
				t.Errorf("trusted before: %v, want %v", got, want)
			}
			if got := p.EarnedUntil(); !got.Equal(earned) {
				t.Errorf("earned until %v, want %v", got, earned)
			}
		}
		never := time.Time{}
		mark := hardware(uuid.NewString())
		first := trusted(t, "studio", mark)
		good(t, first.ID, nil, never)
		second := setUp(t, first.OwnerUserID, "studio", mark)
		one := Period{From: first.BuildTrust.At, Until: second.SetUpAt}
		good(t, first.ID, []Period{one}, second.SetUpAt)
		if second.Trusted() || earns(t, first.ID) {
			t.Error("the new program is trusted for what the one before had")
		}
		// Nobody has looked at the second program: its end is no period, and nothing that it earned becomes good.
		third := setUp(t, first.OwnerUserID, "studio", mark)
		good(t, first.ID, []Period{one}, second.SetUpAt)
		// A yes, and the end of that one.
		if _, err := s.SetBuildTrust(ctx, first.ID, true, admin, "looked at the second", second.SetUpAt); !errors.Is(err, ErrLookAgain) {
			t.Errorf("a yes for the second program falls on the third: %v", err)
		}
		again, err := s.SetBuildTrust(ctx, first.ID, true, admin, "looked again", third.SetUpAt)
		must(t, err)
		if !earns(t, first.ID) {
			t.Error("it earns nothing after our look")
		}
		// A write of the program changes none of it.
		must(t, put(ctx, s, &Provider{ID: third.ID, OwnerUserID: third.OwnerUserID, DisplayName: "studio", PublicKey: third.PublicKey, Status: StatusActive}))
		heard(t, third, time.Hour)
		fourth := setUp(t, first.OwnerUserID, "studio", mark)
		two := Period{From: again.BuildTrust.At, Until: fourth.SetUpAt}
		good(t, first.ID, []Period{one, two}, fourth.SetUpAt)

		// While ioGrid has stopped it nothing of it is good, and a no of ioGrid ends all of it.
		_, err = s.SetBuildTrust(ctx, first.ID, false, admin, "it was not in order", time.Time{})
		must(t, err)
		good(t, first.ID, nil, never)

		mark = hardware(uuid.NewString())
		first = trusted(t, "studio", mark)
		setUp(t, first.OwnerUserID, "studio", mark)
		must(t, s.DeactivateProvider(ctx, first.ID, "abuse"))
		good(t, first.ID, nil, never)

		// Its owner removes it: links end, as they do for each Mac that is removed, and what it has earned stays his.
		mark = hardware(uuid.NewString())
		first = trusted(t, "studio", mark)
		second = setUp(t, first.OwnerUserID, "studio", mark)
		must(t, s.RemoveProvider(ctx, first.OwnerUserID, first.ID))
		good(t, first.ID, nil, second.SetUpAt)

		// His yes to our question ends the old entry, and it is the same computer: as if we had known it.
		first = trusted(t, "studio", "")
		heard(t, first, time.Hour)
		second = setUp(t, first.OwnerUserID, "studio", "")
		must(t, s.SameComputer(ctx, first.OwnerUserID, second.ID, first.ID))
		if got := get(t, first.ID).TrustedBefore(); len(got) != 1 || !got[0].From.Equal(first.BuildTrust.At) || time.Since(got[0].Until).Abs() > time.Minute {
			t.Errorf("after his yes: %v", got)
		}
		if !earns(t, first.ID) || get(t, second.ID).Trusted() {
			t.Error("after his yes the old one earns nothing, or the new one is trusted")
		}
		// One that nobody has trusted has nothing to keep.
		mark = hardware(uuid.NewString())
		first = setUp(t, uuid.NewString(), "studio", mark)
		setUp(t, first.OwnerUserID, "studio", mark)
		good(t, first.ID, nil, never)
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
		if got := setUp(t, owner, "studio", mark); got.ID != first.ID {
			t.Errorf("the number counts as another name: %+v", got)
		}
		on(t, owner, "studio", "studio (2)")
	})

	t.Run("with another name, or with none, he is asked", func(t *testing.T) {
		for _, name := range []string{"garage", ""} {
			owner, mark := uuid.NewString(), hardware(uuid.NewString())
			first := setUp(t, owner, "studio", mark)
			heard(t, first, time.Hour)
			second := setUp(t, owner, name, mark)
			if q := asked(t, second); second.ID == first.ID || q == nil || q.ID != first.ID {
				t.Errorf("%q: %+v, he is asked: %+v", name, second, q)
			}
			if _, err := s.UpdateLastSeen(ctx, first.ID, first.PublicKey, time.Now().UTC().Add(-time.Hour), false); err != nil {
				t.Errorf("%q: the key of the first one: %v", name, err)
			}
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
		_, err := s.SetBuildTrust(ctx, first.ID, true, uuid.NewString(), "looked at it", time.Time{})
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
		if _, err := s.UpdateLastSeen(ctx, first.ID, first.PublicKey, time.Now().UTC(), false); err != nil {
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
		// A third time: there are two with that mark, so he is asked, and about the silent one.
		heard(t, second, 0)
		third := setUp(t, owner, "attic", mark)
		if q := asked(t, third); third.ID == first.ID || third.ID == second.ID || q == nil || q.ID != first.ID {
			t.Errorf("he is asked about %+v", q)
		}
		on(t, owner, "attic", "garage", "studio")
	})

	// A program that has lost us comes again after a minute at the latest.
	t.Run("one that was heard a minute ago is at work", func(t *testing.T) {
		for ago, same := range map[time.Duration]bool{time.Minute: false, 2 * time.Minute: true} {
			owner, mark := uuid.NewString(), hardware(uuid.NewString())
			first := setUp(t, owner, "studio", mark)
			paired(t, s, first.ID, 24*time.Hour)
			heard(t, first, ago)
			if second := setUp(t, owner, "studio", mark); (second.ID == first.ID) != same {
				t.Errorf("silent for %v: one entry: %v, want %v", ago, second.ID == first.ID, same)
			}
		}
	})

	t.Run("after his no nothing is taken without him", func(t *testing.T) {
		owner, mark := uuid.NewString(), hardware(uuid.NewString())
		front := setUp(t, owner, "front", mark)
		heard(t, front, 0)
		back := setUp(t, owner, "back", mark)
		heard(t, front, 10*time.Minute)
		if q := asked(t, back); q == nil || q.ID != front.ID {
			t.Fatalf("not asked: %+v", q)
		}
		must(t, s.OtherComputer(ctx, owner, back.ID))
		if !get(t, front.ID).twoComputers || !get(t, back.ID).twoComputers {
			t.Error("his no is not written down")
		}
		heard(t, back, 9*time.Hour)
		heard(t, front, 8*time.Hour)

		again := setUp(t, owner, "back", mark)
		if q := asked(t, again); q == nil || q.ID != back.ID {
			t.Errorf("he is asked about %+v, want the one with the name", q)
		}
		must(t, s.SameComputer(ctx, owner, again.ID, back.ID))
		on(t, owner, "back", "front")
		if _, err := s.UpdateLastSeen(ctx, front.ID, front.PublicKey, time.Now().UTC().Add(-time.Hour), false); err != nil {
			t.Errorf("the other computer is thrown out: %v", err)
		}
		// It holds for ever, also when the other one has gone.
		must(t, s.RemoveProvider(ctx, owner, front.ID))
		heard(t, again, time.Hour)
		third := setUp(t, owner, "back", mark)
		if q := asked(t, third); third.ID == again.ID || q == nil || q.ID != again.ID {
			t.Errorf("the no counts no more: %+v, %+v", third, q)
		}
	})

	// The program of the first one has no mark yet, and the second one is a copy of its disk.
	t.Run("a no to a name counts for the mark that comes later", func(t *testing.T) {
		owner, mark := uuid.NewString(), hardware(uuid.NewString())
		first := setUp(t, owner, "studio", "")
		heard(t, first, time.Hour)
		second := setUp(t, owner, "studio", mark)
		if q := asked(t, second); q == nil || q.ID != first.ID {
			t.Fatalf("not asked: %+v", q)
		}
		must(t, s.OtherComputer(ctx, owner, second.ID))
		heard(t, second, 9*time.Hour)

		again := setUp(t, owner, "studio", mark)
		if again.ID == second.ID || asked(t, again) == nil {
			t.Errorf("against his no it has the entry of the other one, and nobody is asked: %+v", again)
		}
		if _, err := s.UpdateLastSeen(ctx, second.ID, second.PublicKey, time.Now().UTC(), false); err != nil {
			t.Errorf("the other computer is thrown out: %v", err)
		}
	})

	t.Run("the old key comes again", func(t *testing.T) {
		owner, mark := uuid.NewString(), hardware(uuid.NewString())
		first := setUp(t, owner, "studio", mark)
		heard(t, first, time.Hour)
		second := setUp(t, owner, "studio", mark)
		if second.ID != first.ID {
			t.Fatal("two entries")
		}
		seen := func() time.Time {
			t.Helper()
			it, err := s.Program(ctx, second.ID)
			must(t, err)
			return it.OldKeySeenAt
		}
		if keys := second.KeysBefore(time.Now().Add(time.Minute)); len(keys) != 0 {
			t.Errorf("a program that ends just now is a second computer: %q", keys)
		}
		if keys := second.KeysBefore(time.Now().Add(3 * time.Minute)); len(keys) != 1 || !bytes.Equal(keys[0], first.PublicKey) {
			t.Errorf("the key from before: %q", keys)
		}
		if !seen().IsZero() {
			t.Error("the page tells of a second computer without one")
		}
		for range 2 {
			must(t, s.OldKeySeen(ctx, second.ID))
		}
		if time.Since(seen()).Abs() > time.Minute {
			t.Errorf("the page does not tell of the second computer: %v", seen())
		}
		// He sets that one up, as the page tells him.
		heard(t, second, time.Hour)
		other := setUp(t, owner, "studio", mark)
		if other.ID == second.ID {
			t.Fatal("the second computer has taken the entry of the first")
		}
		if !seen().IsZero() {
			t.Error("the page still tells of it")
		}
		heard(t, other, 2*time.Hour)
		third := setUp(t, owner, "studio", mark)
		if third.ID == second.ID || third.ID == other.ID {
			t.Error("an entry was taken without him")
		}
		// It holds also when his yes leaves one entry.
		owner, mark = uuid.NewString(), hardware(uuid.NewString())
		first = setUp(t, owner, "studio", mark)
		setUp(t, owner, "studio", mark)
		must(t, s.OldKeySeen(ctx, first.ID))
		heard(t, get(t, first.ID), time.Hour)
		other = setUp(t, owner, "studio", mark)
		must(t, s.SameComputer(ctx, owner, other.ID, first.ID))
		heard(t, other, time.Hour)
		if third = setUp(t, owner, "studio", mark); third.ID == other.ID {
			t.Error("the second computer is forgotten with his yes")
		}
		if err := s.OldKeySeen(ctx, uuid.NewString()); err != nil && !errors.Is(err, ErrNotFound) {
			t.Error(err)
		}
	})

	t.Run("the old key is paired again", func(t *testing.T) {
		owner, mark := uuid.NewString(), hardware(uuid.NewString())
		first := setUp(t, owner, "studio", mark)
		second := setUp(t, owner, "studio", mark)
		back := &Provider{DisplayName: "studio", PublicKey: first.PublicKey, Hardware: mark}
		must(t, s.Pair(ctx, issue(t, owner), back))
		if second.ID != first.ID || back.ID == first.ID {
			t.Fatal("two computers with two keys have one entry")
		}
		on(t, owner, "studio", "studio (2)")
		must(t, s.RemoveProvider(ctx, owner, back.ID))
		heard(t, second, time.Hour)
		if third := setUp(t, owner, "studio", mark); third.ID == first.ID || third.ID == back.ID {
			t.Error("an entry was taken without him")
		}
	})

	t.Run("after his yes there is one, and next time nobody is asked", func(t *testing.T) {
		for _, name := range []string{"studio", "garage"} {
			owner, mark := uuid.NewString(), hardware(uuid.NewString())
			first := setUp(t, owner, "studio", mark)
			heard(t, first, 0)
			second := setUp(t, owner, name, mark)
			if second.ID == first.ID {
				t.Fatal("one entry only")
			}
			heard(t, first, time.Hour)
			must(t, s.SameComputer(ctx, owner, second.ID, first.ID))
			on(t, owner, name) // the name that the computer has now, without a number
			heard(t, second, time.Hour)
			if third := setUp(t, owner, name, mark); third.ID != second.ID {
				t.Errorf("%q: he is asked again: %+v", name, third)
			}
		}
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

	t.Run("one that he has removed counts too, and he is asked about the one on his page", func(t *testing.T) {
		owner, mark := uuid.NewString(), hardware(uuid.NewString())
		gone := setUp(t, owner, "studio", mark)
		heard(t, gone, 0)
		stays := setUp(t, owner, "studio", mark)
		if stays.ID == gone.ID {
			t.Fatal("one entry only")
		}
		heard(t, gone, 10*time.Minute) // later than the one on his page
		must(t, s.RemoveProvider(ctx, owner, gone.ID))
		heard(t, stays, time.Hour)
		got := setUp(t, owner, "studio", mark)
		if q := asked(t, got); got.ID == gone.ID || got.ID == stays.ID || q == nil || q.ID != stays.ID {
			t.Errorf("%+v, he is asked about %+v", got, q)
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
		// The installer hears it before it has replaced anything.
		fine := setUp(t, owner, "garage", hardware(uuid.NewString()))
		for _, c := range []struct {
			what, owner string
			key         []byte
			mark        HardwareMark
			want        bool
		}{
			{"the stopped one", owner, []byte("k"), mark, true},
			{"another computer", owner, []byte("k"), hardware(uuid.NewString()), false},
			{"one without a mark", owner, []byte("k"), "", false},
			{"the same at another owner", uuid.NewString(), []byte("k"), mark, false},
			{"one that has an entry by its key", owner, fine.PublicKey, mark, false},
		} {
			if got, err := s.StoppedComputer(ctx, c.owner, c.key, c.mark); err != nil || got != c.want {
				t.Errorf("%s: %v, %v, want %v", c.what, got, err, c.want)
			}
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

	// Provider.Held is a word about the computer, and it hangs on its key.
	t.Run("one that an administrator has stopped by hand stays so with each new key", func(t *testing.T) {
		admin, owner, mark := uuid.NewString(), uuid.NewString(), hardware(uuid.NewString())
		const why = "It answers too slowly."
		hold := func(t *testing.T, p *Provider, on, was bool) {
			t.Helper()
			if got, err := s.Hold(ctx, p.ID, on, admin, why); err != nil || got != was {
				t.Errorf("held before: %v, %v, want %v", got, err, was)
			}
		}
		// is what each reader sees: the services, its own program, and its owner.
		is := func(t *testing.T, when string, p *Provider, held bool) {
			t.Helper()
			now := get(t, p.ID)
			it, err := s.Program(ctx, p.ID)
			must(t, err)
			hears, err := s.UpdateLastSeen(ctx, now.ID, now.PublicKey, time.Now().UTC().Add(-time.Hour), false)
			must(t, err)
			if now.Held() != held || now.Rests() != held || hears != (Hears{Paused: held}) || it.HeldAt.IsZero() == held || (it.HeldWhy == why) != held || held && !it.HeldHere {
				t.Errorf("%s: held %v, its program hears %v, its owner reads %v %q; want %v", when, now.Held(), hears, it.HeldAt, it.HeldWhy, held)
			}
		}
		first := setUp(t, owner, "studio", mark)
		hold(t, first, true, false)
		is(t, "stopped", first, true)
		since := get(t, first.ID).HeldAt
		second := setUp(t, owner, "studio", mark)
		if second.ID != first.ID || !second.HeldAt.Equal(since) {
			t.Errorf("the entry %s since %v, want %s since %v", second.ID, second.HeldAt, first.ID, since)
		}
		is(t, "set up again", second, true)
		if got := said(t, first.ID, "held"); len(got) != 2 || got[1].Metadata["by"] != admin || got[1].Metadata["held"] != "true" || got[1].Metadata["reason"] != why {
			t.Errorf("audit: %+v", got)
		}
		// The same program with another code is no news.
		must(t, s.Pair(ctx, issue(t, owner), &Provider{DisplayName: "studio", PublicKey: second.PublicKey, Hardware: mark}))
		if got := said(t, first.ID, "held"); len(got) != 2 {
			t.Errorf("audit after the same key: %+v", got)
		}
		must(t, s.RemoveProvider(ctx, owner, second.ID))
		third := setUp(t, owner, "studio", mark)
		is(t, "removed, and set up again", third, true)

		// The word that ends it is for the keys from before too.
		hold(t, third, false, true)
		is(t, "it goes on", third, false)
		fourth := setUp(t, owner, "studio", mark)
		is(t, "set up again after that", fourth, false)
		is(t, "with its first key", func() *Provider {
			p := &Provider{DisplayName: "studio", PublicKey: first.PublicKey, Hardware: mark}
			must(t, s.Pair(ctx, issue(t, owner), p))
			return p
		}(), false)

		// It gets an entry of its own, because it has another name now or because its owner has to be asked.
		owner = uuid.NewString()
		first = setUp(t, owner, "studio", mark)
		hold(t, first, true, false)
		beside := setUp(t, owner, "garage", mark)
		if beside.ID == first.ID {
			t.Fatal("the entry of a computer with another name is taken")
		}
		is(t, "beside the one from before", beside, true)
		if got := said(t, beside.ID, "held"); len(got) != 1 {
			t.Errorf("audit of the second entry: %+v", got)
		}
		is(t, "another computer of his", setUp(t, owner, "loft", hardware(uuid.NewString())), false)
		// Each of the two has its own word: they may be two computers.
		hold(t, beside, false, true)
		is(t, "the one from before", first, true)
	})

	t.Run("after his yes it is stopped and paused as the one from before", func(t *testing.T) {
		owner := uuid.NewString()
		first := setUp(t, owner, "studio", "")
		_, err := s.Hold(ctx, first.ID, true, uuid.NewString(), "It answers too slowly.")
		must(t, err)
		must(t, s.SetPaused(ctx, first.ID, owner, true))
		heard(t, first, time.Hour)
		first = get(t, first.ID)
		second := setUp(t, owner, "studio", hardware(uuid.NewString()))
		if second.Held() || second.Paused() {
			t.Errorf("before anybody has said that they are one: %+v", second)
		}
		must(t, s.SameComputer(ctx, owner, second.ID, first.ID))
		it, err := s.Program(ctx, second.ID)
		must(t, err)
		if now := get(t, second.ID); !now.HeldAt.Equal(first.HeldAt) || it.HeldWhy != "It answers too slowly." || !it.HeldHere || !now.PausedAt.Equal(first.PausedAt) || !now.Paused() {
			t.Errorf("stopped %v %q, paused %v; want %v, %v", now.HeldAt, it.HeldWhy, now.PausedAt, first.HeldAt, first.PausedAt)
		}
		if got := said(t, second.ID, "held"); len(got) != 1 {
			t.Errorf("audit: %+v", got)
		}
		must(t, s.SetPaused(ctx, second.ID, owner, false)) // it is his pause still
	})

	// Its program has said that it is paused. Nobody gives it anything until the new one speaks for itself.
	t.Run("one that is paused at the computer rests until its new program speaks", func(t *testing.T) {
		owner, mark := uuid.NewString(), hardware(uuid.NewString())
		first := setUp(t, owner, "studio", mark)
		_, err := s.UpdateLastSeen(ctx, first.ID, first.PublicKey, time.Now().UTC().Add(-time.Hour), true)
		must(t, err)
		second := setUp(t, owner, "studio", mark)
		if second.ID != first.ID || !second.SaysPaused || !second.Rests() || second.Paused() {
			t.Errorf("set up again: %+v", second)
		}
		heard(t, second, 0)
		if now := get(t, second.ID); now.Rests() {
			t.Errorf("its new program says that it works: %+v", now)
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
		if _, err := s.SetBuildTrust(ctx, theirs.ID, true, uuid.NewString(), "x", time.Time{}); !errors.Is(err, ErrPairedAway) {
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
		must(t, put(ctx, s, get(t, first.ID)))
		heard(t, first, time.Minute)
		if got := setUp(t, owner, "studio", mark); got.ID != first.ID {
			t.Errorf("it is not known by its mark: %+v", got)
		}
	})

	t.Run("without a mark its owner is asked once: yes", func(t *testing.T) {
		owner := uuid.NewString()
		first := setUp(t, owner, "studio", "")
		yesToBuilds(t, first)
		_, err := s.SetBuildTrust(ctx, first.ID, true, uuid.NewString(), "looked at it", time.Time{})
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

// paired moves the last pairing of a machine into the past.
func paired(t *testing.T, s Store, id string, ago time.Duration) {
	t.Helper()
	at := time.Now().UTC().Add(-ago)
	switch s := s.(type) {
	case *memStore:
		for _, pt := range s.tokens {
			if pt.ConsumedBy == id {
				pt.ConsumedAt = &at
			}
		}
	case *pgStore:
		if _, err := s.pool.Exec(context.Background(), `UPDATE pairing_tokens SET consumed_at = $2 WHERE consumed_by = $1`, id, at); err != nil {
			t.Fatal(err)
		}
	}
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
