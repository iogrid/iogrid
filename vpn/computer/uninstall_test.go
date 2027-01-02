//go:build unix

package computer

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The script runs here in a folder in the place of the disk of a Mac. In the end the app is gone too, whatever the service says,
// unless that is still there and can be asked again.
func TestTheScriptGoesToItsEnd(t *testing.T) {
	t.Parallel()
	text, err := os.ReadFile("uninstall")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		service string
		code    int
		app     bool
	}{
		{"rm \"$0\"", 0, false},
		{"rm \"$0\"; exit 1", 1, false},
		{"exit 1", 1, true},
	} {
		root := t.TempDir()
		lay := func(name, text string) {
			t.Helper()
			file := filepath.Join(root, name)
			if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(file, []byte("#!/bin/sh\n"+text+"\n"), 0o700); err != nil { //nolint:gosec // it is started
				t.Fatal(err)
			}
		}
		lay("Library/PrivilegedHelperTools/io.iogrid.vpn", c.service)
		lay("Applications/iogridd.app/one", "")
		lay("Users/one/two", "")
		for name, says := range map[string]string{"id": "echo 0", "stat": "echo 0", "pkgutil": ""} {
			lay("bin/"+name, says)
		}
		script := strings.NewReplacer(
			"/Library/P", root+"/Library/P", "/Library/Ap", root+"/Library/Ap", "/Library/LaunchD", root+"/Library/LaunchD",
			"/Applications/", root+"/Applications/", "/Users/*", root+"/Users/*", "/var/run/", root+"/var/run/",
		).Replace(string(text))
		run := exec.Command("/bin/sh", "-c", script, "uninstall", "--app-ends-itself") //nolint:gosec // it is ours
		run.Env = []string{"PATH=" + root + "/bin:/usr/bin:/bin"}
		said, _ := run.CombinedOutput()
		if code := run.ProcessState.ExitCode(); code != c.code {
			t.Errorf("%s: %d %s", c.service, code, said)
		}
		if _, err := os.Stat(filepath.Join(root, "Applications/iogridd.app")); (err == nil) != c.app {
			t.Errorf("%s: the app: %v %s", c.service, err, said)
		}
	}
}
