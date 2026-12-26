package android

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A real shell reads the line, and what it hands on is the link as it was.
func TestViewScript(t *testing.T) {
	folder := t.TempDir()
	if err := os.WriteFile(filepath.Join(folder, "am"), []byte("#!/bin/sh\nprintf '%s\\0' \"$@\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, link := range []string{
		"example://connect?to=a&ask=b", "example:'", "example:''", `example:\'`, `example:"a"`, "example:$(touch${IFS}here)`touch${IFS}here`$HOME",
		"example:a;touch${IFS}here", "example:a&touch${IFS}here&", "example:a|b>here<c", "example:*?[a-z]~#!{a,b}%0A", "example:a\nb",
		"example:" + strings.Repeat("'", 2040),
	} {
		for _, pkg := range []string{"com.example.shop", ""} {
			sh := exec.Command("/bin/sh", "-c", viewScript(pkg, link))
			sh.Dir, sh.Env = folder, []string{"PATH=" + folder + ":/usr/bin:/bin"}
			said, err := sh.CombinedOutput()
			want := []string{"start", "-a", "android.intent.action.VIEW", "-d", link}
			if pkg != "" {
				want = append(want, "-p", pkg)
			}
			if got := strings.Split(strings.TrimSuffix(string(said), "\x00"), "\x00"); err != nil || !slices.Equal(got, want) {
				t.Errorf("%q became %q, %v", link, got, err)
			}
		}
	}
	if left, err := os.ReadDir(folder); err != nil || len(left) != 1 {
		t.Errorf("the shell has done something else: %v, %v", left, err)
	}
}
