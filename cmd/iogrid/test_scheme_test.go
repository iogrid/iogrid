package main

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestTest_Order(t *testing.T) {
	s, c, said := startService(t, buildView{Status: "succeeded"})
	dir := t.TempDir()
	write(t, dir, "a.swift", "x")
	o, err := parseBuild([]string{"--test", "Bob's App", "--device", "iPhone 17", "--project-directory", dir, "--detach"})
	if err != nil {
		t.Fatal(err)
	}
	if code := runBuild(context.Background(), c, o, io.Discard); code != 0 {
		t.Fatalf("exit code %d\n%s", code, said)
	}
	if want := "scheme='Bob'\\''s App'\ndevice='iPhone 17'\n" + testScheme; s.got.BuildCommand != want {
		t.Errorf("command\n%s", s.got.BuildCommand)
	}
	// The service takes 8192 characters.
	if len(testScheme) > 7000 {
		t.Errorf("%d characters leave too little for the names", len(testScheme))
	}
	want := []string{"build/tests.xcresult", "build/tests.mp4", "build/screenshots/*.png"}
	if !slices.Equal(s.got.ArtifactPaths, want) || !slices.Equal(s.got.ArtifactPathsOnFailure, want) {
		t.Errorf("results %q, on failure %q", s.got.ArtifactPaths, s.got.ArtifactPathsOnFailure)
	}

	for _, c := range []struct {
		args               []string
		results, onFailure []string
	}{
		{[]string{"--no-results"}, []string{}, nil},
		{[]string{"--result", "a", "--result-on-failure", "b"}, []string{"a"}, []string{"b"}},
	} {
		o, err := parseBuild(append([]string{"--test", "App"}, c.args...))
		if err != nil || !slices.Equal(o.results, c.results) || !slices.Equal(o.onFailure, c.onFailure) {
			t.Errorf("%q: %+v, %v", c.args, o, err)
		}
	}
}

func TestTest_WrongCalls(t *testing.T) {
	for _, c := range []struct {
		args []string
		says string
	}{
		{[]string{"--test", "App", "--command", "make"}, "leave out --command"},
		{[]string{"--test", "App", "--platform", android}, "--test is for the iPhone"},
		{[]string{"--command", "make", "--device", "iPhone 17"}, "--device goes with --test"},
		{[]string{"--device", "iPhone 17"}, "--device goes with --test"},
		{[]string{"--test", ""}, "--command or --test is needed"},
	} {
		var wrong usageError
		if _, err := parseBuild(c.args); !errors.As(err, &wrong) || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%q: %v", c.args, err)
		}
	}
	t.Setenv("IOGRID_BUILD_COMMAND", "make")
	if _, err := parseBuild([]string{"--test", "App"}); err == nil || !strings.Contains(err.Error(), "IOGRID_BUILD_COMMAND") {
		t.Errorf("a command in the environment: %v", err)
	}
	// So the GitHub action passes an input that nobody has set.
	t.Setenv("IOGRID_BUILD_COMMAND", "")
	if _, err := parseBuild([]string{"--test", "App"}); err != nil {
		t.Error(err)
	}
}

// What the script starts on a Mac. Each says what it was called with. The film begins and ends as
// the one of simctl: it ends with SIGINT, also when it was started with that ignored.
const (
	fakeXcrun = `#!/bin/bash
[ "$2" = io ] || echo "xcrun $*" >> "$FAKE/calls"
case "$*" in
  "simctl list devices available") cat "$FAKE/devices" ;;
  "simctl io"*)
    exec perl -e '
      open my $calls, ">>", "$ENV{FAKE}/calls"; $calls->autoflush;
      print $calls "xcrun @ARGV\n";
      $SIG{INT} = sub { print $calls "the film ends\n"; open my $f, ">", $ARGV[-1]; print $f "film"; truncate $f, $ENV{FILM} if $ENV{FILM}; close $f; exit };
      open my $f, ">", "$ENV{FAKE}/films"; close $f;
      sleep 1 while 1' "$@" ;;
  "xcresulttool export attachments"*) [ -z "${NO_SHOTS:-}" ] && cp "$FAKE/attachments/"* "${@: -1}" ;;
esac
`
	fakeXcodebuild = `#!/bin/bash
for _ in $(seq 100); do [ ! -e "$FAKE/films" ] || break; sleep 0.1; done
echo "xcodebuild $*" >> "$FAKE/calls"
[ ! -e build/tests.xcresult ] || echo "an old report" >> "$FAKE/calls"
mkdir build/tests.xcresult
exit "${CODE:-0}"
`
	fakeSips = `#!/bin/bash
cp "$4" "$6"
`
	devices = `== Devices ==
-- iOS 18.6 --
    iPhone 16 (00000000-0000-0000-0000-000000000016) (Shutdown)
    iPhone 99 (00000000-0000-0000-0000-000000000099) (Shutdown)
-- iOS 26.5 --
    iPad (A16) (00000000-0000-0000-0000-0000000000A1) (Shutdown)
    iPhone 17 Pro (00000000-0000-0000-0000-00000000017A) (Shutdown)
    iPhone 17 (00000000-0000-0000-0000-000000000017) (Booted)
    iPhone 16 (00000000-0000-0000-0000-000000000026) (Shutdown)
-- watchOS 27.0 --
    Apple Watch (00000000-0000-0000-0000-000000000030) (Shutdown)
`
)

func TestTest_OnTheMac(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the script runs on a Mac")
	}
	const uuid = "_0_11111111-2222-3333-4444-555555555555"
	manifest := `[{"testIdentifier": "AppUITests/testSignIn()", "attachments": [
		{"exportedFileName": "b.png", "suggestedHumanReadableName": "after` + uuid + `.png", "timestamp": 2},
		{"exportedFileName": "a.png", "suggestedHumanReadableName": "the first / page` + uuid + `.png", "timestamp": 1},
		{"exportedFileName": "c.heic", "suggestedHumanReadableName": "after` + uuid + `.heic", "timestamp": 3},
		{"exportedFileName": "d.txt", "suggestedHumanReadableName": "App UI hierarchy` + uuid + `.txt", "timestamp": 3}]},
		{"testIdentifier": "AppUITests/testOther()", "attachments": []}]`
	const (
		iPhone17 = "00000000-0000-0000-0000-000000000017"
		tests    = " -parallel-testing-enabled NO -resultBundlePath build/tests.xcresult"
	)
	// calls is what is started around the tests, in this order.
	calls := func(phone, xcodebuild string) string {
		return "xcrun simctl list devices available\nxcrun simctl bootstatus " + phone + " -b\n" +
			"xcrun simctl io " + phone + " recordVideo --codec h264 --force build/tests.mp4\n" +
			"xcodebuild test " + xcodebuild + " -destination platform=iOS Simulator,id=" + phone + tests + "\n" +
			"the film ends\n" +
			"xcrun xcresulttool export attachments --path build/tests.xcresult --output-path DIR\n"
	}
	// Fifty files are the most that a build returns, with the report and the film.
	var many []string
	manyMade := ""
	for i := range 60 {
		name := fmt.Sprintf("n%02d.png", i)
		if manyMade += fmt.Sprintf(`,{"exportedFileName": %q, "suggestedHumanReadableName": %q, "timestamp": %d}`, name, name, i); i < 48 {
			many = append(many, "test-"+name)
		}
	}
	shots := []string{"testSignIn-after-2.png", "testSignIn-after.png", "testSignIn-the_first_page.png"}
	for name, c := range map[string]struct {
		scheme, device string
		env            string
		manifest       string
		files          []string // in the project
		code           int
		calls          string
		shots          []string
		says           string
		noFilm         bool
	}{
		"all pass": {scheme: "Bob's App", calls: calls(iPhone17, "-scheme Bob's App"), shots: shots},
		"one fails": {scheme: "App", env: "CODE=65", code: 65, calls: calls(iPhone17, "-scheme App"), shots: shots,
			files: []string{"build/tests.xcresult/old", "build/screenshots/old.png"}},
		"a workspace": {scheme: "App", files: []string{"App.xcworkspace/contents", "App.xcodeproj/project"},
			calls: calls(iPhone17, "-workspace App.xcworkspace -scheme App"), shots: shots},
		"two workspaces": {scheme: "App", files: []string{"A.xcworkspace/contents", "B.xcworkspace/contents"},
			calls: calls(iPhone17, "-scheme App"), shots: shots},
		"its newest iOS": {scheme: "App", device: "iPhone 16", calls: calls("00000000-0000-0000-0000-000000000026", "-scheme App"), shots: shots},
		"a name with brackets": {scheme: "App", device: "iPad (A16)",
			calls: calls("00000000-0000-0000-0000-0000000000A1", "-scheme App"), shots: shots},
		"no such phone": {scheme: "App", device: "iPhone 12", code: 1, says: "error: this Mac has no simulated iPhone 12. It has:\n== Devices ==",
			calls: "xcrun simctl list devices available\nxcrun simctl list devices available\n"},
		"no pictures": {scheme: "App", env: "NO_SHOTS=1", calls: calls(iPhone17, "-scheme App"),
			says: "the screenshots are only in build/tests.xcresult"},
		"sixty pictures": {scheme: "App", calls: calls(iPhone17, "-scheme App"), shots: many,
			manifest: `[{"testIdentifier": "test()", "attachments": [` + manyMade[1:] + `]}]`,
			says:     "12 more screenshots are in build/tests.xcresult"},
		"a very long film": {scheme: "App", env: "FILM=400000000", calls: calls(iPhone17, "-scheme App"), shots: shots,
			says: "the film is larger than 300 MB and does not come back", noFilm: true},
	} {
		t.Run(name, func(t *testing.T) {
			dir, fake := t.TempDir(), t.TempDir()
			for file, text := range map[string]string{"xcrun": fakeXcrun, "xcodebuild": fakeXcodebuild, "sips": fakeSips} {
				write(t, fake, file, text)
				if err := os.Chmod(filepath.Join(fake, file), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			write(t, fake, "devices", devices)
			for file, text := range map[string]string{"manifest.json": cmp.Or(c.manifest, manifest), "a.png": "a", "b.png": "b", "c.heic": "c", "d.txt": "d"} {
				write(t, fake, "attachments/"+file, text)
			}
			for i := range 60 {
				write(t, fake, fmt.Sprintf("attachments/n%02d.png", i), "n")
			}
			for _, file := range c.files {
				write(t, dir, file, "x")
			}
			// The Mac puts the first line there.
			cmd := exec.Command("bash", "-c", "set -euo pipefail\n"+testCommand(c.scheme, c.device))
			cmd.Dir = dir
			cmd.Env = append(os.Environ(), "FAKE="+fake, "PATH="+fake+":"+os.Getenv("PATH"), c.env)
			said, err := cmd.CombinedOutput()
			if code := cmd.ProcessState.ExitCode(); code != c.code {
				t.Errorf("exit code %d, want %d (%v)", code, c.code, err)
			}
			if !strings.Contains(string(said), c.says) || c.says == "" && len(said) > 0 {
				t.Errorf("it says\n%s", said)
			}
			raw, _ := os.ReadFile(filepath.Join(fake, "calls"))
			if before, dir, ok := bytes.Cut(raw, []byte("--output-path ")); ok && len(dir) > 2 {
				raw = append(before, "--output-path DIR\n"...)
			}
			if string(raw) != c.calls {
				t.Errorf("calls\n%swant\n%s", raw, c.calls)
			}
			if c.code == 1 {
				return
			}
			if film, err := os.ReadFile(filepath.Join(dir, "build/tests.mp4")); c.noFilm {
				if !errors.Is(err, os.ErrNotExist) {
					t.Errorf("the film is still there (%v)", err)
				}
			} else if string(film) != "film" {
				t.Errorf("the film is %q", film)
			}
			var got []string
			entries, _ := os.ReadDir(filepath.Join(dir, "build/screenshots"))
			for _, e := range entries {
				got = append(got, e.Name())
			}
			if !slices.Equal(got, c.shots) {
				t.Errorf("screenshots %q, want %q", got, c.shots)
			}
		})
	}
}
