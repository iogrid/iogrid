package xcode

import (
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

// The list was sorted as text, so that a version 9 would have come before 16. Each image
// has a name that every Mac can fetch.
func TestApproved_NewestFirst(t *testing.T) {
	last := 1 << 30
	for _, v := range Approved() {
		n := number(t, v)
		if n >= last {
			t.Errorf("%s comes after an older version", v)
		}
		last = n
		if _, image, ok := Resolve(v); !ok || !strings.HasPrefix(image, "ghcr.io/") || !strings.HasSuffix(image, ":"+v) {
			t.Errorf("%s has the image %q", v, image)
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
	if !strings.HasPrefix(approvedImage(Latest), sequoia) {
		t.Errorf("the default needs a newer macOS than Sequoia: %s", approvedImage(Latest))
	}
}

func approvedImage(v string) string {
	_, image, _ := Resolve(v)
	return image
}
