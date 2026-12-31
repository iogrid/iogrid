package main

import (
	"cmp"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// What the tool does with a build that has failed.

const report = "it broke here\n"

func reportOf(name string) artifact {
	sum := sha256.Sum256([]byte(report))
	return artifact{name, int64(len(report)), hex.EncodeToString(sum[:])}
}

// failed is a build whose command has ended with 65 and whose report came back.
func failed() buildView {
	v := buildView{Status: "failed", ExitCode: 65, Failure: "command", ArtifactsOnFailure: []artifact{reportOf("run.log")}}
	raw := `{"xcode":"26.5","xcode_build":"17F42","ios_sdk":"26.5","macos":"26.5","macos_build":"25F71","commit":"x",
		"simulators":[{"name":"iPhone 17","os":"iOS 26.5"},{"name":"Apple Watch","os":"watchOS 26.5"},{"name":"iPad","os":"iOS 26.5"}]}`
	if err := json.Unmarshal([]byte(raw), &v.Measured); err != nil {
		panic(err)
	}
	return v
}

// They go beside the results, the exit code is that of the command, and the tool says who
// failed and what the build was made with.
func TestOnFailure_FilesComeBeside(t *testing.T) {
	s, c, said := startService(t, failed())
	dir := t.TempDir()
	write(t, dir, "a.swift", "x")
	o := &buildOptions{dir: dir, out: filepath.Join(dir, "out"), command: "make", results: listFlag{"*.ipa"}, onFailure: listFlag{"logs/**"}}
	if code := runBuild(context.Background(), c, o, io.Discard); code != 65 {
		t.Fatalf("exit code %d\n%s", code, said)
	}
	if !slices.Equal(s.got.ArtifactPathsOnFailure, []string{"logs/**"}) || !slices.Equal(s.got.ArtifactPaths, []string{"*.ipa"}) {
		t.Errorf("ordered %+v", s.got)
	}
	if got, err := os.ReadFile(filepath.Join(dir, "out-on-failure", "run.log")); err != nil || string(got) != report {
		t.Errorf("%q, %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "out")); !os.IsNotExist(err) {
		t.Errorf("a folder for results that are none: %v", err)
	}
	for _, line := range []string{
		"built with Xcode 26.5 (17F42), iOS SDK 26.5, macOS 26.5 (25F71)\n",
		"simulators with iOS 26.5: iPhone 17, iPad\n",
		"the build failed (exit code 65, failure: command)\n",
	} {
		if !strings.Contains(said.String(), line) {
			t.Errorf("it does not say %q:\n%s", line, said)
		}
	}
	// They are no source of the next build, also where somebody has made the folder.
	if err := os.Remove(filepath.Join(dir, "out-on-failure", ".gitignore")); err != nil {
		t.Fatal(err)
	}
	s, c, said = startService(t, buildView{Status: "failed", ExitCode: 65})
	if code := runBuild(context.Background(), c, o, io.Discard); code != 65 {
		t.Fatalf("exit code %d\n%s", code, said)
	}
	if got := unpacked(t, s.source); !slices.Equal(got, []string{"a.swift"}) {
		t.Errorf("the next build sends %v", got)
	}
}

// Whatever becomes of these files, the build has ended as it has.
func TestOnFailure_ChangesNoExitCode(t *testing.T) {
	for name, view := range map[string]func(*buildView){
		"one that is not there": func(v *buildView) { v.ArtifactsOnFailure = []artifact{reportOf("gone.log"), reportOf("run.log")} },
		"a name with a folder":  func(v *buildView) { v.ArtifactsOnFailure = []artifact{reportOf("../run.log"), reportOf("run.log")} },
	} {
		v := failed()
		view(&v)
		_, c, said := startService(t, v)
		out := filepath.Join(t.TempDir(), "out")
		if code := runBuild(context.Background(), c, &buildOptions{attach: "b1", out: out}, io.Discard); code != 65 {
			t.Errorf("%s: exit code %d", name, code)
		}
		if !strings.Contains(said.String(), v.ArtifactsOnFailure[0].Name+"\" of the failed build is not here: ") {
			t.Errorf("%s: it says\n%s", name, said)
		}
		if _, err := os.Stat(filepath.Join(out+"-on-failure", "run.log")); err != nil {
			t.Errorf("%s: the other one: %v", name, err)
		}
	}
	// Ctrl-C while they come: the next one is not asked for.
	v := failed()
	v.ArtifactsOnFailure = []artifact{reportOf("run.log"), reportOf("gone.log")}
	s, c, said := startService(t, v)
	ctx, cancel := context.WithCancel(context.Background())
	s.onFile = cancel
	if code := runBuild(ctx, c, &buildOptions{attach: "b1", out: filepath.Join(t.TempDir(), "out")}, io.Discard); code != 65 ||
		!strings.Contains(said.String(), "no more files of the failed build are fetched; \"iogrid build --attach b1") {
		t.Errorf("Ctrl-C: exit code %d\n%s", code, said)
	}
	if slices.Contains(s.calls, "GET /v1/builds/b1/artifacts-on-failure/gone.log") || strings.Contains(said.String(), "gone.log") {
		t.Errorf("after Ctrl-C it goes on: %q\n%s", s.calls, said)
	}
	// The folder cannot be made.
	_, c, said = startService(t, failed())
	dir := t.TempDir()
	write(t, dir, "out-on-failure", "a file")
	if code := runBuild(context.Background(), c, &buildOptions{attach: "b1", out: filepath.Join(dir, "out")}, io.Discard); code != 65 ||
		!strings.Contains(said.String(), "the files of the failed build are not fetched: ") {
		t.Errorf("no folder: exit code %d\n%s", code, said)
	}
	// Nothing came back, and the service says why.
	v = failed()
	v.ArtifactsOnFailure, v.ResultsNote = nil, "no files come back for a build that was cancelled"
	for _, signed := range []bool{false, true} {
		_, c, said = startService(t, v)
		o := &buildOptions{attach: "b1", out: filepath.Join(t.TempDir(), "out")}
		if signed {
			o.signedBy = []macKey{newMacKey(make(ed25519.PublicKey, ed25519.PublicKeySize))}
		}
		if code := runBuild(context.Background(), c, o, io.Discard); code != 65 || !strings.Contains(said.String(), v.ResultsNote) {
			t.Errorf("signed: %v: exit code %d\n%s", signed, code, said)
		}
	}
}

// Files of an earlier build stay where they are, and the tool names them each time: whoever
// opens a picture has to know of which build it is.
func TestOnFailure_FilesFromBefore(t *testing.T) {
	named := func(files string) string {
		return "out-on-failure has files that did not come just now, perhaps of another build: " + files + "\n"
	}
	none, two := failed(), failed()
	none.ArtifactsOnFailure = nil
	two.ArtifactsOnFailure = append(two.ArtifactsOnFailure, reportOf("gone.log"))
	keys := []macKey{newMacKey(make(ed25519.PublicKey, ed25519.PublicKeySize))}
	for _, c := range []struct {
		what   string
		before []string
		view   buildView
		signed bool
		want   int
		says   string // "": nothing about it
	}{
		{"it fails and returns nothing", []string{"Shot.png"}, none, false, 65, named(`"Shot.png"`)},
		{"it succeeds", []string{"Shot.png"}, buildView{Status: "succeeded"}, false, 0, named(`"Shot.png"`)},
		{"it was cancelled", []string{"Shot.png"}, buildView{Status: "cancelled"}, false, exitCancelled, named(`"Shot.png"`)},
		{"it returns others", []string{"Shot.png", statementFile}, failed(), false, 65, named(`"Shot.png", "` + statementFile + `"`)},
		{"it returns the same", []string{"run.log"}, failed(), false, 65, ""},
		{"one does not come", []string{"gone.log"}, two, false, 65, named(`"gone.log"`)},
		{"its own are not signed", []string{"run.log"}, failed(), true, 65, named(`"run.log"`)},
		{"many", []string{"1", "2", "3", "4", "5", "6", "7"}, none, false, 65, named(`"1", "2", "3", "4", "5" and 2 more`)},
		{"an empty folder", []string{".gitignore"}, none, false, 65, ""},
		{"no folder", nil, none, false, 65, ""},
	} {
		_, client, said := startService(t, c.view)
		o := &buildOptions{attach: "b1", out: filepath.Join(t.TempDir(), "out")}
		if c.signed {
			o.signedBy = keys
		}
		for _, name := range c.before {
			write(t, o.outOnFailure(), name, "old")
		}
		if code := runBuild(context.Background(), client, o, io.Discard); code != c.want {
			t.Errorf("%s: exit code %d\n%s", c.what, code, said)
		}
		if got := said.String(); strings.Count(got, "did not come just now") != min(len(c.says), 1) || !strings.Contains(got, c.says) {
			t.Errorf("%s: it says\n%s", c.what, got)
		}
		for _, name := range c.before {
			if _, err := os.Stat(filepath.Join(o.outOnFailure(), name)); err != nil {
				t.Errorf("%s: %v", c.what, err)
			}
		}
	}
}

// With --detach the tool does not wait for the build, so it knows nothing about its files.
func TestOnFailure_DetachSaysNothingAboutFiles(t *testing.T) {
	_, c, said := startService(t, buildView{Status: "queued"})
	dir := t.TempDir()
	write(t, dir, "a.swift", "x")
	o := &buildOptions{dir: dir, out: filepath.Join(dir, "out"), command: "make", detach: true, onFailure: listFlag{"*.log"}}
	write(t, o.outOnFailure(), "Shot.png", "old")
	if code := runBuild(context.Background(), c, o, io.Discard); code != 0 || strings.Contains(said.String(), "Shot.png") {
		t.Errorf("exit code %d\n%s", code, said)
	}
}

// signedFailure is what the Mac signs about the failed build b1 that srv has, whose report is
// run.log, after change.
func signedFailure(t *testing.T, srv *service, key ed25519.PrivateKey, source []byte, change func(st map[string]any)) json.RawMessage {
	return sealed(key, payloadType, changed(t, readSamples(t).Failed, func(st map[string]any) {
		file := reportOf("run.log")
		st["subject"] = []any{map[string]any{"name": file.Name, "digest": map[string]any{"sha256": file.SHA256}, "annotations": map[string]any{"size": file.Size}}}
		at(st, "predicate", "buildDefinition")["resolvedDependencies"] = []any{map[string]any{"name": "source", "digest": map[string]any{"sha256": sumOf(string(source))}}}
		for name, is := range map[string]any{"command": "make", "env": map[string]any{}, "secrets": []any{}, "results": []any{"*.ipa"},
			"results_on_failure": []any{"*.log"}, "nonce": srv.got.Nonce} {
			orderOf(name, is)(st)
		}
		at(st, "predicate", "runDetails", "metadata")["invocationId"] = "b1/" + sampleAttempt
		change(st)
	}))
}

// The folder for these files is treated like that of the results: what another run of the tool
// or somebody else puts there while the build runs stays, and the tool says how to go on. What
// the last failed build has returned goes when the new files come.
func TestOnFailure_ChangedMeanwhile(t *testing.T) {
	s := readSamples(t)
	keys, err := macKeys([]string{s.PublicKey})
	if err != nil {
		t.Fatal(err)
	}
	const mine, another = "of the other one", "another run of the tool has put files into"
	for _, c := range []struct {
		what, file, says string
		returned         bool // by another build, and what was there is gone
	}{
		{"nobody", "", "", false},
		{"a file of the last build", "Shot.png", `has "Shot.png", changed since the last build, and`, false},
		{"one that comes again", "run.log", `has "run.log", changed since the last build, and`, false},
		{"a new one", "notes.txt", `has "notes.txt", and`, false},
		{"another build", "Other.png", another, true},
		{"another build with the same name", "run.log", another, true},
		{"another build that loads its files just now", ".Other.png.part", another, false},
	} {
		for _, attach := range []string{"", "b1"} {
			what := c.what + ", " + attach
			dir := t.TempDir()
			out := filepath.Join(dir, "out")
			there := out + "-on-failure"
			write(t, dir, "a.swift", "x")
			write(t, there, statementFile, string(s.Failed))
			write(t, there, "Shot.png", "a picture")
			write(t, there, "run.log", "it broke")
			write(t, there, ".Shot.png.part", "a pic") // of a run that was killed
			srv, client, said := startService(t, failed())
			srv.statement = func(source []byte) json.RawMessage {
				if c.returned {
					if err := os.RemoveAll(there); err != nil {
						t.Error(err)
					}
					write(t, there, statementFile, string(sealed(sampleKey, payloadType, changed(t, s.Failed, func(st map[string]any) {
						st["subject"] = []any{map[string]any{"name": c.file, "digest": map[string]any{"sha256": sumOf(mine)}, "annotations": map[string]any{"size": len(mine)}}}
					}))))
				}
				if c.file != "" {
					write(t, there, c.file, mine)
				}
				return signedFailure(t, srv, sampleKey, source, func(map[string]any) {})
			}
			o := &buildOptions{dir: dir, out: out, command: "make", attach: attach, results: listFlag{"*.ipa"}, signedBy: keys}
			if attach == "" {
				o.onFailure = listFlag{"*.log"}
			}
			if code := runBuild(context.Background(), client, o, io.Discard); code != 65 || !strings.Contains(said.String(), c.says) {
				t.Errorf("%s: exit code %d\n%s", what, code, said)
			}
			again := strings.Contains(said.String(), "--nonce "+cmp.Or(o.nonce, noNonce)+"\" looks at it again")
			left := map[string]string{"Shot.png": "a picture", "run.log": "it broke", ".Shot.png.part": ""}
			switch {
			case c.file == "":
				left = map[string]string{"Shot.png": "", "run.log": report, ".Shot.png.part": ""}
				if last, err := makeRoom(there); err != nil || !slices.Equal(last, []string{"run.log"}) {
					t.Errorf("%s: the next build: %q, %v", what, last, err)
				}
			case c.returned:
				left = map[string]string{"Shot.png": ""}
				fallthrough
			default:
				left[c.file] = mine
			}
			if again != (c.file != "") {
				t.Errorf("%s: it says how to go on: %v\n%s", what, again, said)
			}
			for name, want := range left {
				got, err := os.ReadFile(filepath.Join(there, name))
				if string(got) != want || (err == nil) != (want != "") {
					t.Errorf("%s: %s is %.40q now, %v", what, name, got, err)
				}
			}
		}
	}
}

// With --signed-by the files of a failed build count only if the Mac has signed them, as such
// and for this order: nobody can show the customer pictures of another build. Whatever comes
// of it, the exit code is that of the command, and nothing lies among the results.
func TestOnFailure_SignedBy(t *testing.T) {
	s := readSamples(t)
	keys, err := macKeys([]string{s.PublicKey})
	if err != nil {
		t.Fatal(err)
	}
	metadata := func(st map[string]any) map[string]any { return at(st, "predicate", "runDetails", "metadata") }
	ok := func(map[string]any) {}
	for _, c := range []struct {
		what   string
		change func(st map[string]any) // nil: there is no statement
		key    ed25519.PrivateKey
		view   func(*buildView)
		swap   bool
		attach string
		old    string // a file that is there before
		want   int    // default: 65
		says   string
		again  bool // the tool says how to look again
	}{
		{what: "signed", change: ok, says: "signed by the Mac with the key " + keys[0].id + ", as files of a failed build\n"},
		{what: "signed, seen again", change: ok, attach: "b1", says: "NOT compared with an order of yours: source, platform, command, "},
		{what: "nobody has signed", says: "nobody has signed these files"},
		{what: "another key", change: ok, key: otherKey(t), says: "not signed with a key of --signed-by", again: true},
		{what: "another build", change: func(st map[string]any) { metadata(st)["invocationId"] = "b2/" + sampleAttempt }, says: "another build"},
		{what: "another command", change: orderOf("command", "make pretty pictures"), says: "the command is not yours"},
		{what: "other patterns", change: orderOf("results_on_failure", []any{"*.png"}), says: "the patterns for a failed build are not yours"},
		{what: "an older build of the same order", change: orderOf("nonce", "OLD"), says: "perhaps of an older one"},
		{what: "another exit code", change: func(st map[string]any) { metadata(st)["iogrid_exit_code"] = 1 }, says: "with the exit code 1, not 65"},
		{what: "no exit code", change: func(st map[string]any) { delete(metadata(st), "iogrid_exit_code") }, says: "does not know"},
		{what: "signed as results", change: func(st map[string]any) {
			at(st, "predicate", "buildDefinition")["buildType"] = buildTypes + "ios-build-v1"
		}, says: "has signed them as results"},
		{what: "a file less", change: func(st map[string]any) {
			st["subject"] = append(st["subject"].([]any), map[string]any{"name": "Shot.png"})
		},
			says: `missing that the Mac has signed: "Shot.png"`},
		{what: "a file more", change: ok, view: func(v *buildView) { v.ArtifactsOnFailure = append(v.ArtifactsOnFailure, reportOf("Shot.png")) }, says: `"Shot.png"`},
		{what: "a file of somebody else in the folder", change: ok, old: "notes.txt", want: exitUsage, says: `"notes.txt"`},
		{what: "a file of somebody else, seen again", change: ok, old: "notes.txt", attach: "b1", says: `"notes.txt"`, again: true},
		// This one is known by its bytes only.
		{what: "another file is sent", change: ok, swap: true, says: "\"run.log\" of the failed build is not here: what the service sends is not the file that the Mac has signed"},
	} {
		v := failed()
		v.Artifacts = []artifact{reportOf("App.ipa")}
		if c.view != nil {
			c.view(&v)
		}
		srv, client, said := startService(t, v)
		srv.swap = c.swap
		if c.change != nil {
			srv.statement = func(source []byte) json.RawMessage {
				key := c.key
				if key == nil {
					key = sampleKey
				}
				return signedFailure(t, srv, key, source, c.change)
			}
		}
		dir := t.TempDir()
		out := filepath.Join(dir, "out")
		write(t, dir, "a.swift", "x")
		if c.old != "" {
			write(t, out+"-on-failure", c.old, "old")
		}
		o := &buildOptions{dir: dir, out: out, command: "make", attach: c.attach, results: listFlag{"*.ipa"}, signedBy: keys}
		if c.attach == "" {
			o.onFailure = listFlag{"*.log"}
		}
		if c.want == 0 {
			c.want = 65
		}
		code := runBuild(context.Background(), client, o, io.Discard)
		if code != c.want || !strings.Contains(said.String(), c.says) {
			t.Errorf("%s: exit code %d, want %d; said:\n%s", c.what, code, c.want, said)
		}
		if older := strings.Contains(said.String(), "did not come just now"); older != (c.old != "" && c.attach != "") {
			t.Errorf("%s: it names other files: %v\n%s", c.what, older, said)
		}
		if again := strings.Contains(said.String(), "looks at it again"); again != c.again {
			t.Errorf("%s: it says how to look again: %v", c.what, again)
		}
		if ordered := srv.got.BuildCommand != ""; ordered != (c.attach == "" && c.want == 65) {
			t.Errorf("%s: ordered: %v", c.what, ordered)
		}
		good := strings.HasPrefix(c.what, "signed, ") || c.what == "signed"
		if _, err := os.Stat(filepath.Join(out+"-on-failure", "run.log")); (err == nil) != good {
			t.Errorf("%s: the file: %v", c.what, err)
		}
		if _, err := os.Stat(out); !os.IsNotExist(err) {
			t.Errorf("%s: a folder for results that are none: %v", c.what, err)
		}
		if !good {
			continue
		}
		verify := []string{"verify", "--signed-by", s.PublicKey}
		if code, said := saidOf(t, append(verify, "--failed", "--build", "b1", out+"-on-failure")); code != 0 ||
			!strings.Contains(said, "as files of a failed build") || !strings.Contains(said, `exit code 65, failure "command"`) {
			t.Errorf("%s: verify --failed: exit code %d\n%s", c.what, code, said)
		}
		// The next build that fails puts its files in their place.
		if last, err := makeRoom(o.outOnFailure()); err != nil || !slices.Equal(last, []string{"run.log"}) {
			t.Errorf("%s: the next build: %q, %v", c.what, last, err)
		}
	}
}

// Files of a failed build are signed, and still no results. Whoever asks for signed results
// does not get them, and neither does a tool that knows the type of good results only.
func TestVerify_FilesOfAFailedBuild(t *testing.T) {
	s := readSamples(t)
	var e envelope
	var st statement
	if err := errors.Join(json.Unmarshal(s.Failed, &e), json.Unmarshal(e.Payload, &st)); err != nil {
		t.Fatal(err)
	}
	if kind := st.Predicate.BuildDefinition.BuildType; kind != buildTypes+"ios-build-that-failed-v1" {
		t.Errorf("the type is %s", kind)
	}
	t.Chdir(t.TempDir())
	write(t, "iogrid-results", statementFile, string(s.Upload))
	write(t, "iogrid-results", "App.ipa", "the app")
	write(t, "iogrid-results", "Log.zip", "the log")
	write(t, "iogrid-results-on-failure", statementFile, string(s.Failed))
	write(t, "iogrid-results-on-failure", "Shot.png", "a picture")
	write(t, "iogrid-results-on-failure", "run.log", "it broke")
	nonce := newNonce(ordered{sumOf("the source"), "make", map[string]string{"COLOUR": "blue"}, []string{"TOKEN"}, []string{"build/**/*.ipa"}, "", 0, ""})
	write(t, "ordered", statementFile, string(sealed(sampleKey, payloadType, changed(t, s.Failed, func(st map[string]any) {
		orderOf("nonce", nonce)(st)
		orderOf("command", "make")(st)
	}))))
	write(t, "ordered", "Shot.png", "a picture")
	write(t, "ordered", "run.log", "it broke")
	for _, c := range []struct {
		args []string
		want int
		says string
	}{
		{nil, 0, "signed by the Mac with the key"},
		{[]string{"--failed"}, 0, "as files of a failed build\n"},
		{[]string{"--failed", "iogrid-results-on-failure/run.log"}, 0, "\n  on failure    \"build/*.log\", \"*.png\"\n"},
		{[]string{"iogrid-results-on-failure"}, exitUnproven, "these are no results: the Mac has signed them as files of a failed build (exit code 65)"},
		{[]string{"--nonce", nonce, "ordered"}, exitUnproven, "these are no results"},
		{[]string{"iogrid-results-on-failure/run.log"}, exitUnproven, "these are no results"},
		{[]string{"--failed", "iogrid-results"}, exitUnproven, "signed them as results, and not as files of a failed build"},
		// The patterns are no part of the random value, so the person has to look at them.
		{[]string{"--failed", "--nonce", nonce, "ordered"}, 0, "NOT compared with an order of yours: patterns of --result-on-failure.\n"},
	} {
		if code, said := saidOf(t, append([]string{"verify", "--signed-by", s.PublicKey}, c.args...)); code != c.want || !strings.Contains(said, c.says) {
			t.Errorf("%q: exit code %d\n%s", c.args, code, said)
		}
	}
	write(t, "iogrid-results-on-failure", "Shot.png", "another picture")
	if code, said := saidOf(t, []string{"verify", "--signed-by", s.PublicKey, "--failed"}); code != exitUnproven || !strings.Contains(said, "Shot.png is not the file") {
		t.Errorf("another picture: exit code %d\n%s", code, said)
	}
}

// An older service refuses the field. The build runs without, and the tool says so.
func TestOnFailure_OlderService(t *testing.T) {
	s, c, said := startService(t, buildView{Status: "failed", ExitCode: 65})
	s.older = true
	dir := t.TempDir()
	write(t, dir, "a.swift", "x")
	o := &buildOptions{dir: dir, out: filepath.Join(dir, "out"), command: "make", onFailure: listFlag{"logs/**"}}
	if code := runBuild(context.Background(), c, o, io.Discard); code != 65 {
		t.Fatalf("exit code %d\n%s", code, said)
	}
	if len(s.source) == 0 || s.got.ArtifactPathsOnFailure != nil {
		t.Errorf("ordered %+v", s.got)
	}
	if !strings.Contains(said.String(), "does not return files of a failed build yet") {
		t.Errorf("it says\n%s", said)
	}
	if n := len(slices.Compact(slices.Clone(s.keys))); n != 2 {
		t.Errorf("another order needs another key: %q", s.keys)
	}
	if !strings.HasSuffix(strings.TrimSpace(said.String()), "the build failed (exit code 65)") {
		t.Errorf("it says more than it knows:\n%s", said)
	}
	// Another mistake in the order is none that goes away without the field.
	s, c, said = startService(t, buildView{Status: "failed", ExitCode: 65})
	s.refused = `json: unknown field "lease_secs"`
	if code := runBuild(context.Background(), c, o, io.Discard); code != exitService || !strings.Contains(said.String(), "lease_secs") {
		t.Errorf("another field: exit code %d\n%s", code, said)
	}
	if n := len(slices.Compact(slices.Clone(s.keys))); n != 1 || s.got.ArtifactPathsOnFailure == nil {
		t.Errorf("another field: ordered with %d keys, at last %+v", n, s.got)
	}
}

// What went wrong stands at the end, and not only somewhere in the log.
func TestBuild_NamesTheErrors(t *testing.T) {
	var view buildView
	if err := json.Unmarshal([]byte(`{"status": "failed", "exit_code": 65, "failure": "command", "errors": [
		{"text": "error: cannot find 'x' in scope", "file": "App/View.swift", "line": 12}, {"text": "** BUILD FAILED **"}]}`), &view); err != nil {
		t.Fatal(err)
	}
	_, c, said := startService(t, view)
	if code := runBuild(context.Background(), c, &buildOptions{attach: "b1"}, io.Discard); code != 65 {
		t.Errorf("exit code %d", code)
	}
	if want := "errors in the log:\n  App/View.swift:12: error: cannot find 'x' in scope\n  ** BUILD FAILED **\n" +
		"the build failed (exit code 65, failure: command)\n"; !strings.HasSuffix(said.String(), want) {
		t.Errorf("it says\n%s", said)
	}
}

// The limit of a key for a day does not pass within the minutes in which the tool would ask again.
func TestSubmit_LimitOfTheKey(t *testing.T) {
	asked := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		asked++
		w.Header().Set("Retry-After", "3600")
		w.WriteHeader(http.StatusTooManyRequests)
		fmt.Fprint(w, `{"error": "daily_limit_reached", "message": "the limit of this key is reached"}`)
	}))
	defer srv.Close()
	dir, said := t.TempDir(), &strings.Builder{}
	write(t, dir, "a.swift", "x")
	c := newBuildClient(srv.URL, "key", func(format string, args ...any) { fmt.Fprintf(said, format+"\n", args...) })
	o := &buildOptions{dir: dir, out: filepath.Join(dir, "out"), command: "make"}
	if code := runBuild(context.Background(), c, o, io.Discard); code != exitService || asked != 1 {
		t.Errorf("exit code %d after %d tries", code, asked)
	}
	if !strings.HasSuffix(said.String(), "\nthe limit of this key is reached\n") {
		t.Errorf("it says\n%s", said)
	}
}

// The answer to the first try is lost. Every try has the same key, and no other build has it.
func TestSubmit_OneKeyForOneOrder(t *testing.T) {
	var before []string
	for range 2 {
		s, c, said := startService(t, buildView{Status: "succeeded"})
		dir := t.TempDir()
		write(t, dir, "a.swift", "x")
		if code := runBuild(context.Background(), c, &buildOptions{dir: dir, out: "out", command: "make", results: listFlag{}}, io.Discard); code != 0 {
			t.Fatalf("exit code %d\n%s", code, said)
		}
		if len(s.keys) != 2 || s.keys[0] != s.keys[1] || len(s.keys[0]) < 20 || slices.Contains(before, s.keys[0]) {
			t.Errorf("keys %q, before %q", s.keys, before)
		}
		before = s.keys
	}
	// The service compares the whole order with the first one, also the patterns that the tool names
	// for Android without a word of the customer: every try has to have them.
	s, c, said := startService(t, buildView{})
	dir := t.TempDir()
	write(t, dir, "a.kt", "x")
	o, err := parseBuild([]string{"--command", "make", "--platform", android, "--dir", dir, "--detach"})
	if err != nil {
		t.Fatal(err)
	}
	if code := runBuild(context.Background(), c, o, io.Discard); code != 0 {
		t.Fatalf("exit code %d\n%s", code, said)
	}
	if len(s.keys) != 2 || s.keys[0] != s.keys[1] || s.orders[0] != s.orders[1] || !slices.Equal(s.got.ArtifactPathsOnFailure, androidOnFailure) {
		t.Errorf("the tries %q with the keys %q", s.orders, s.keys)
	}
}

func TestParseBuild_OnFailure(t *testing.T) {
	t.Setenv("IOGRID_BUILD_RESULTS_ON_FAILURE", "logs/**\n\n *.xcresult \n")
	for _, c := range []struct {
		args []string
		want []string
	}{
		{[]string{"--command", "make"}, []string{"logs/**", "*.xcresult"}},
		{[]string{"--command", "make", "--no-results"}, []string{"logs/**", "*.xcresult"}},
		{[]string{"--command", "make", "--result-on-failure", "a", "--result-on-failure", "b"}, []string{"a", "b"}},
	} {
		if o, err := parseBuild(c.args); err != nil || !slices.Equal(o.onFailure, c.want) {
			t.Errorf("%q: %+v, %v", c.args, o, err)
		}
	}
	for out, want := range map[string]string{
		"iogrid-results": "iogrid-results-on-failure", "dist/": "dist-on-failure", "a/b": filepath.Join("a", "b-on-failure"),
		".": "on-failure", "..": filepath.Join("..", "on-failure"),
	} {
		if got := (&buildOptions{out: out}).outOnFailure(); got != want {
			t.Errorf("%s: %s, want %s", out, got, want)
		}
	}
}
