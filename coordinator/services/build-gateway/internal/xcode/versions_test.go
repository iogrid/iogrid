package xcode

import (
	"regexp"
	"strconv"
	"strings"
	"testing"
)

func number(t *testing.T, version string) int {
	t.Helper()
	parts := append(strings.Split(version, "."), "0", "0")
	n := 0
	for _, p := range parts[:3] {
		v, err := strconv.Atoi(p)
		if err != nil {
			t.Fatalf("%q is no version", version)
		}
		n = n*100 + v
	}
	return n
}

// No tag: it could lead to another image tomorrow. The name of the macOS stays in it,
// workloads-svc reads from it which Macs can run the image.
var pinned = regexp.MustCompile(`^ghcr\.io/cirruslabs/macos-(sonoma|sequoia|tahoe|golden-gate)-xcode@sha256:[0-9a-f]{64}$`)

// The list was sorted as text, so that a version 9 would have come before 16. Each image
// has a name that every Mac can fetch, and one of its own.
func TestApproved_NewestFirst(t *testing.T) {
	last := 1 << 30
	seen := map[string]string{}
	for _, v := range Approved() {
		n := number(t, v)
		if n >= last {
			t.Errorf("%s comes after an older version", v)
		}
		last = n
		_, image, ok := Resolve(v)
		if !ok || !pinned.MatchString(image) {
			t.Errorf("%s has the image %q", v, image)
		}
		if other, twice := seen[image]; twice {
			t.Errorf("%s has the image of %s", v, other)
		}
		seen[image] = v
	}
}

// A kept phone is opened with any of these, and its data goes into no older iOS than the one that wrote it. So an image
// with another iOS comes in here only when each phone says with which iOS it was saved, and is opened with that or a newer one.
func TestForNone_AllHaveTheSameIOS(t *testing.T) {
	iOS := map[string]string{"26.5": "26.5", "26.6": "26.5"} // measured in the images, 31 December 2026
	for _, one := range ForNone() {
		if iOS[one.Version] == "" || iOS[one.Version] != iOS[Latest] {
			t.Errorf("Xcode %s has iOS %q, and Xcode %s has %q", one.Version, iOS[one.Version], Latest, iOS[Latest])
		}
	}
}

func TestResolve(t *testing.T) {
	for in, want := range map[string]string{
		"": Latest, "latest": Latest, " Latest ": Latest, "26.4": "26.4", "16.0": "16",
	} {
		if got, image, ok := Resolve(in); !ok || got != want || image == "" {
			t.Errorf("Resolve(%q) = %q, %q, %v; want %q", in, got, image, ok, want)
		}
	}
	for _, in := range []string{"12.0", "26.6 ; rm", "99", "15.1", "15.2", "15.3", "iogrid-16.2"} {
		if _, _, ok := Resolve(in); ok {
			t.Errorf("%q was accepted", in)
		}
	}
}
