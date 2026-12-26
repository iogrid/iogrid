package main

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// inKit is the folder of a kit with sources, and ready-made programs that say this of themselves.
func inKit(t *testing.T, change func(m *made)) string {
	t.Helper()
	folder := t.TempDir()
	must(t, os.Mkdir(filepath.Join(folder, readyFolder), 0o755))
	self, err := os.Executable()
	must(t, err)
	for _, s := range sources {
		must(t, os.WriteFile(filepath.Join(folder, s.file), []byte("the source of "+s.program), 0o644))
		program := filepath.Join(folder, readyFolder, s.program)
		if s.file == "sign.m" { // the test compares it with what covers the other programs
			must(t, os.WriteFile(program, []byte("our sign"), 0o755))
		} else {
			must(t, os.Symlink(self, program))
		}
	}
	sum, err := sumOf(folder)
	must(t, err)
	m := made{Sum: sum, MacOS: "26.5", Xcode: "Xcode 26.5"}
	if change != nil {
		change(&m)
	}
	raw, err := json.Marshal(m)
	must(t, errors.Join(err, os.WriteFile(filepath.Join(folder, readyFolder, madeOf), raw, 0o644)))
	return folder
}

func compiles(c string) bool { return strings.Contains(c, "swiftc") || strings.Contains(c, "clang") }

// A phone with ready-made programs starts without the compiler, and does all that the other one does.
func TestReadyMade(t *testing.T) {
	folder := inKit(t, nil)
	w := newWorld(t, func(s *settings) { s.sources = folder })
	w.connected()
	w.until("a picture", func(g got) bool { return g.picture != nil })
	w.has("xcrun simctl boot SEVENTEEN", "screen SEVENTEEN 1744 30 2500", "screen: connect", "screen: show")
	w.has("xcrun simctl bootstatus SEVENTEEN -b", "xcrun simctl spawn SEVENTEEN "+filepath.Join(w.demo.work, "letters"))
	if slices.ContainsFunc(w.calls(), compiles) {
		t.Error("it compiles")
	}
	if !strings.Contains(w.log.String(), "our programs came ready-made") {
		t.Error("the log does not say it")
	}
}

// When they do not fit, the log says why, and the machine compiles as before. Nothing of them is used then.
func TestReadyMadeForAnother(t *testing.T) {
	for name, one := range map[string]struct {
		change func(t *testing.T, folder string)
		says   string
	}{
		"other sources": {func(t *testing.T, folder string) {
			must(t, os.WriteFile(filepath.Join(folder, "screen.swift"), []byte("a later one"), 0o644))
		}, "they are from other sources"},
		"a later macOS": {func(t *testing.T, folder string) { t.Setenv("STAND_IN_MACOS", "26.4.1") }, `they were made on macOS "26.5", and this is "26.4.1"`},
		"no version":    {func(t *testing.T, folder string) { t.Setenv("STAND_IN_MACOS", "beta") }, `and this is "beta"`},
		"one is missing": {func(t *testing.T, folder string) {
			must(t, os.Remove(filepath.Join(folder, readyFolder, "sign")))
		}, "one is missing"},
		"no words about them": {func(t *testing.T, folder string) {
			must(t, os.WriteFile(filepath.Join(folder, readyFolder, madeOf), []byte("<html>"), 0o644))
		}, "made.json: "},
	} {
		t.Run(name, func(t *testing.T) {
			folder := inKit(t, nil)
			one.change(t, folder)
			w := newWorld(t, func(s *settings) { s.sources = folder })
			w.connected()
			w.until("a picture", func(g got) bool { return g.picture != nil })
			n := 0
			for _, c := range w.calls() {
				if compiles(c) {
					n++
				}
			}
			if n != len(sources) {
				t.Errorf("%d programs are compiled", n)
			}
			if log := w.log.String(); !strings.Contains(log, one.says) || !strings.Contains(log, "our programs are compiled") {
				t.Error("the log does not say why")
			}
		})
	}
	if err := takeReady(t.Context(), t.TempDir(), t.TempDir()); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a kit without any: %v", err)
	}
}

// Another flag makes another program from the same source.
func TestSumOf(t *testing.T) {
	folder := inKit(t, nil)
	was, err := sumOf(folder)
	must(t, err)
	before := sources
	t.Cleanup(func() { sources = before })
	sources = slices.Clone(sources)
	sources[1].how = append(slices.Clone(sources[1].how), "-g")
	if is, err := sumOf(folder); err != nil || is == was {
		t.Errorf("another flag gives the same sum: %v", err)
	}
}

func TestVersions(t *testing.T) {
	for _, one := range []struct {
		is, needed string
		good       bool
	}{
		{"26.5", "26.5", true}, {"26.5.1", "26.5", true}, {"26.10", "26.9", true}, {"27.0", "26.6.2", true},
		{"26.5", "26.5.1", false}, {"26.4.9", "26.5", false}, {"15.6", "26.0", false}, {"", "26.5", false}, {"26.5", "", false}, {"26.x", "26.5", false},
	} {
		if notBefore(one.is, one.needed) != one.good {
			t.Errorf("%q for %q is not %v", one.is, one.needed, one.good)
		}
	}
}

// Whoever makes them says from what, so that takeReady takes exactly these.
func TestMakeReady(t *testing.T) {
	standInsFor(t)
	folder, to := inKit(t, nil), filepath.Join(t.TempDir(), "new")
	t.Chdir(t.TempDir()) // what the compiler says goes into build
	must(t, makeReady(t.Context(), folder, to))
	must(t, errors.Join(os.RemoveAll(filepath.Join(folder, readyFolder)), os.Rename(to, filepath.Join(folder, readyFolder))))
	must(t, takeReady(t.Context(), folder, t.TempDir()))
	t.Setenv("STAND_IN_COMPILER", "error: no")
	if err := makeReady(t.Context(), folder, filepath.Join(t.TempDir(), "new")); err == nil {
		t.Error("what does not compile is ready-made")
	}
}

// A kit for the phones of others has only what programs.lock names.
func TestKitTakesNoOtherPrograms(t *testing.T) {
	kit := filepath.Join(t.TempDir(), "kit.tar.gz")
	cmd := exec.Command("bash", "kit.sh", kit)
	cmd.Env = append(os.Environ(), "PROGRAMS_FILE=/of/a/trial.tar.gz")
	said, err := cmd.CombinedOutput()
	if _, there := os.Stat(kit); err == nil || !strings.Contains(string(said), "for a trial only") || there == nil {
		t.Errorf("%v, %s, %v", err, said, there)
	}
}

// programs.lock names what was made from the sources of today, or nothing.
func TestProgramsLock(t *testing.T) {
	raw, err := os.ReadFile("programs.lock")
	must(t, err)
	lines := slices.DeleteFunc(strings.Split(strings.TrimSpace(string(raw)), "\n"), func(l string) bool { return strings.HasPrefix(l, "#") })
	if len(lines) == 0 {
		t.Skip("it names none: each machine compiles them")
	}
	form := regexp.MustCompile(`^[0-9a-f]{64} ([0-9a-f]{64}) https://github\.com/iogrid/iogrid/releases/download/\S+$`)
	m := form.FindStringSubmatch(lines[0])
	if len(lines) > 1 || m == nil {
		t.Fatalf("programs.lock has not one line of the form that programs.sh gives: %q", lines)
	}
	at := t.TempDir() // as they lie in the kit
	for _, file := range []string{"screen/screen.swift", "letters/letters.swift", "sign/sign.m"} {
		raw, err := os.ReadFile(file)
		must(t, errors.Join(err, os.WriteFile(filepath.Join(at, filepath.Base(file)), raw, 0o644)))
	}
	if sum, err := sumOf(at); err != nil || sum != m[1] {
		t.Errorf("programs.lock is for other sources: make them again (README.md), or take its line out, and each machine compiles them. %v", err)
	}
}
