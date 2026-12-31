package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/providers-svc/internal/store"
)

func TestVersions(t *testing.T) {
	const operator = "11111111-1111-4111-8111-111111111111"
	st := store.NewInMemory()
	ctx := context.Background()
	mac := "22222222-2222-4222-8222-222222222222"
	if err := st.CreateProvider(ctx, &store.Provider{ID: mac, DisplayName: "Studio\x1b[2J", OwnerUserID: operator, HostInfo: store.HostInfo{Platform: store.PlatformMacOS}}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ProgramSays(ctx, mac, store.ProgramWord{Version: "0.1.7", Can: true, State: "waiting", Wanted: "0.1.8", Customers: 2}); err != nil {
		t.Fatal(err)
	}
	there := func(_ context.Context, version string) (bool, error) { return version == "0.1.8", nil }
	who := []string{"-by", operator, "-reason", "a trial"}
	order := func(version string, more ...string) []string {
		return append(append([]string{"versions", "order", "-version", version, "-what", "Phones start faster."}, who...), more...)
	}
	for _, c := range []struct {
		args []string
		code int
		says []string
	}{
		{nil, 2, []string{"usage:"}},
		{[]string{"versions", "burn"}, 2, []string{"usage:"}},
		{[]string{"versions", "log", "x"}, 2, []string{"usage:"}},
		{[]string{"versions"}, 0, []string{"Studio [2J", "0.1.7", "waits for 2", "0.1.7:"}},
		{order("0.1.9", "-share", "100"), 1, []string{"no signed package of 0.1.9"}},
		{order("0.1.8", "-machines", operator), 1, []string{"there is no machine"}},
		{order("0.1.8", "-way", "must", "-share", "100"), 1, []string{`"must" needs the time`}},
		{order("0.1.8", "-way", "must", "-share", "100", "-due", "tomorrow"), 2, []string{"-due"}},
		{order("0.1.8", "-share", "ten"), 2, []string{"-share"}},
		{order("0.1.8", "0.1.9"), 2, []string{"not known"}},
		{order("0.1.8", "-machines", mac), 0, []string{"0.1.8, offer: 1 machines"}},
		{order("0.1.8", "-way", "must", "-share", "100", "-due", "2026-12-26T09:00:00+04:00", "-now"), 1, []string{"not ordered: no Mac has run 0.1.8", "With -insist"}},
		{order("0.1.8", "-way", "must", "-share", "100", "-due", "2026-12-26T09:00:00+04:00", "-now", "-insist"), 0, []string{"0.1.8, must: 1 machines"}},
		{[]string{"versions"}, 0, []string{"0.1.8 must 2026-12-26T05:00Z", "gets no orders"}},
		{append([]string{"versions", "stop", "-version", "0.1.8"}, who...), 0, []string{"0.1.8 is not wanted anywhere"}},
		{[]string{"versions"}, 0, []string{"0.1.7    -       waits for 2"}},
		{[]string{"versions", "log"}, 0, []string{operator, "a trial", "Phones start faster.", "2026-12-26T05:00Z now", "must, insisted"}},
	} {
		var out strings.Builder
		if code := versions(ctx, st, there, c.args, &out, &out); code != c.code {
			t.Errorf("%q: exit %d, want %d: %s", c.args, code, c.code, out.String())
		}
		for _, words := range c.says {
			if !strings.Contains(out.String(), words) {
				t.Errorf("%q does not say %q:\n%s", c.args, words, out.String())
			}
		}
		if strings.Contains(out.String(), "\x1b") {
			t.Errorf("%q: the name of a machine moves the terminal", c.args)
		}
	}
}

// The code goes to standard output alone, and what it says of itself is what happens.
func TestPairCode(t *testing.T) {
	const owner = "11111111-1111-4111-8111-111111111111"
	st := store.NewInMemory()
	with := func(args ...string) []string {
		return append([]string{"--owner", owner, "--only", "ios_build"}, args...)
	}
	for _, c := range []struct {
		args []string
		says string
	}{
		{nil, "-owner"},
		{[]string{"--owner", "me", "--only", "ios_build"}, "-owner"},
		{[]string{"--owner", owner}, "-only"},
		{[]string{"--owner", owner, "--only", ""}, "there is no kind"},
		{[]string{"--owner", owner, "--only", "ios_build,vpn"}, `there is no kind "vpn"`},
		{with("--minutes", "0"), "1 to 60"},
		{with("--minutes", "61"), "1 to 60"},
		{with("--minutes", "9223372036854775807"), "1 to 60"},
		{with("--label", strings.Repeat("x", 101)), "-label"},
		{with("now"), "not known"},
	} {
		var out, errs strings.Builder
		if code := pairCode(t.Context(), st, c.args, &out, &errs); code != 2 || out.String() != "" || !strings.Contains(errs.String(), c.says) {
			t.Errorf("%q: exit %d, %q, %q", c.args, code, out.String(), errs.String())
		}
	}
	const nobody = "00000000-0000-0000-0000-000000000000"
	if made, _, err := st.ListAuditEvents(t.Context(), nobody, store.AuditQuery{}); err != nil || len(made) != 0 {
		t.Fatalf("a refused command leaves %+v, %v", made, err)
	}

	for _, c := range []struct {
		args    []string
		minutes time.Duration
	}{
		{with(), 30},
		{with("--minutes", "5", "--label", "the builders"), 5},
	} {
		var out, errs strings.Builder
		if code := pairCode(t.Context(), st, c.args, &out, &errs); code != 0 {
			t.Fatalf("%q: exit %d: %s", c.args, code, errs.String())
		}
		tok := strings.TrimSuffix(out.String(), "\n")
		if tok == "" || strings.ContainsAny(tok, " \n") || strings.Contains(errs.String(), tok) || !strings.Contains(errs.String(), "only for: ios_build") {
			t.Errorf("%q: %q, %q", c.args, out.String(), errs.String())
		}
		made, err := st.GetPairing(t.Context(), owner, store.LimitedPairingID(tok))
		if left := time.Until(made.ExpiresAt); err != nil || left > c.minutes*time.Minute || left < (c.minutes-1)*time.Minute {
			t.Errorf("%q: good for %v, %v", c.args, left, err)
		}
		entries, _, err := st.ListAuditEvents(t.Context(), nobody, store.AuditQuery{})
		if err != nil || !slices.ContainsFunc(entries, func(e store.AuditEvent) bool {
			return e.Metadata["transition"] == "code_made" && e.Metadata["only_kinds"] == "ios_build" && e.Metadata["pairing_id"] == store.LimitedPairingID(tok)
		}) || strings.Contains(fmt.Sprint(entries), tok) {
			t.Errorf("%q: the entries %+v, %v", c.args, entries, err)
		}
		mac := &store.Provider{PublicKey: []byte(tok), Capabilities: store.Capability{IOSBuildEnabled: true, AndroidBuildEnabled: true}}
		if err := st.Pair(t.Context(), tok, mac); err != nil || !mac.Capabilities.IOSBuildEnabled || mac.Capabilities.AndroidBuildEnabled {
			t.Errorf("%q: the Mac that used it: %+v, %v", c.args, mac.Capabilities, err)
		}
		if err := st.Pair(t.Context(), tok, &store.Provider{PublicKey: []byte("another one")}); !errors.Is(err, store.ErrTokenInvalid) {
			t.Errorf("%q: the second Mac: %v", c.args, err)
		}
	}
}

// Without the entry nobody gets the code.
func TestPairCode_NoEntryNoCode(t *testing.T) {
	var out, errs strings.Builder
	args := []string{"--owner", "11111111-1111-4111-8111-111111111111", "--only", "ios_build"}
	if code := pairCode(t.Context(), noEntries{store.NewInMemory()}, args, &out, &errs); code != 1 || out.String() != "" || errs.String() != "the database is full\n" {
		t.Errorf("exit %d, %q, %q", code, out.String(), errs.String())
	}
}

type noEntries struct{ store.Store }

func (noEntries) AppendAuditEvent(context.Context, store.AuditEvent) error {
	return errors.New("the database is full")
}

func TestComputers(t *testing.T) {
	st := store.NewInMemory()
	const mac, owner = "22222222-2222-4222-8222-222222222222", "11111111-1111-4111-8111-111111111111"
	if err := st.CreateProvider(t.Context(), &store.Provider{ID: mac, DisplayName: "Studio\x1b[2J", OwnerUserID: owner}); err != nil {
		t.Fatal(err)
	}
	for _, r := range []store.AIReport{
		{Version: "0.1.9", Chip: "Apple M1", MacOS: "15.7", Cores: 8, FastCores: 4, GraphicsCores: 7, MemoryMiB: 8192, GraphicsMiB: 5461,
			Missing: []string{"no room for a larger one"}, Measured: []store.AIMeasured{
				{Model: "whisper-small.en", MiddleMS: 700, SlowMS: 811, FirstMS: 690, LoadedMS: 900, Work: 20000, LongestSoundS: 150, WrongPercent: new(2)},
				{Model: "whisper-small.en", Neural: true, Why: "a \x1b reason"},
				{Model: "gemma-4-e2b", Kind: "chat", MiddleMS: 2000, Work: 64},
			}},
		{Version: "0.1.10", Chip: "Apple M1"},
	} {
		if err := st.AISays(t.Context(), mac, r); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct{ machine, list, says string }{
		{"all", "a,b", "all: a, b\n"}, {mac, "c", mac + ": c\n"}, {mac, "-", mac + ": iogridd decides\n"},
	} {
		var out strings.Builder
		if err := listen(t.Context(), st, c.machine, c.list, &out); err != nil || out.String() != c.says {
			t.Errorf("listen %s %s: %q, %v", c.machine, c.list, out.String(), err)
		}
	}
	for _, c := range [][2]string{{"nobody", "a"}, {"all", "a b"}} {
		if err := listen(t.Context(), st, c[0], c[1], io.Discard); err == nil {
			t.Errorf("listen %q is taken", c)
		}
	}
	if got, err := st.AIListeners(t.Context(), mac); err != nil || len(got) != 2 {
		t.Errorf("it shall have %q, %v", got, err)
	}
	var out strings.Builder
	if err := computers(t.Context(), st, &out); err != nil {
		t.Fatal(err)
	}
	if strings.Count(out.String(), notAgreed) != 1 {
		t.Errorf("not once that its owner has not agreed:\n%s", out.String())
	}
	if err := st.AnswerTerms(t.Context(), owner, store.TermsForPrograms, true); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := computers(t.Context(), st, &out); err != nil || strings.Contains(out.String(), notAgreed) {
		t.Errorf("after the yes (%v):\n%s", err, out.String())
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 6 || strings.Contains(out.String(), "\x1b") {
		t.Errorf("%d lines:\n%s", len(lines), out.String())
	}
	for _, words := range []string{"Apple M1, 4+4 cores, 7 for graphics", "5461 MiB", "graphics       700     811      690    900     28.6 times real time  2m30s          2 %", "neural engine", "32 tokens a second", "a reason", "no room for a larger one", "0.1.10"} {
		if !strings.Contains(out.String(), words) {
			t.Errorf("it does not say %q:\n%s", words, out.String())
		}
	}
}
