//go:build integration

package builds

import (
	"context"
	"encoding/json"
	"image/png"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// agent is a program that uses a phone with the tool, by one command after the other, and with its workspace's key (docs/adr/0013).
type agent struct {
	w      *world
	t      *testing.T
	key    string
	folder string // its own computer
}

// does runs one command of "iogrid phone" and wants this exit code.
func (a *agent) does(want int, args ...string) string {
	a.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, filepath.Join(a.w.bin, "iogrid"), append([]string{"phone"}, args...)...)
	cmd.Dir = a.folder
	cmd.Env = append(os.Environ(), "IOGRID_BUILD_URL="+a.w.front.build, "SSL_CERT_FILE="+a.w.ca, "XDG_STATE_HOME="+a.folder, "IOGRID_API_KEY="+a.key)
	out, err := cmd.CombinedOutput()
	if code := cmd.ProcessState.ExitCode(); code != want {
		a.t.Fatalf("iogrid phone %s: %d, want %d (%v)\n%s", strings.Join(args, " "), code, want, err, out)
	}
	if strings.Contains(string(out), a.key) {
		a.t.Errorf("iogrid phone %s: it prints the key", args[0])
	}
	return string(out)
}

func (a *agent) says(out, want string) {
	a.t.Helper()
	if !strings.Contains(out, want) {
		a.t.Errorf("it does not say %q:\n%s", want, out)
	}
}

// An agent makes a phone with its app by one command, uses it, pauses it and finds its app and what that has saved again. It goes the whole way: the tool, the rules of the
// public edge, the services with their database and store, the Mac and the program of the device.
func phoneOfAProgram(t *testing.T, w *world) {
	m := w.androidMac(t, 1)
	m.trust(t)
	m.start(t)
	persons := w.newPhone(t) // on the website
	a := &agent{w: w, t: t, key: w.apiKey, folder: t.TempDir()}
	if out, err := exec.Command(filepath.Join(w.bin, "make-apk"), a.folder, "Shop", "com.example.shop", "1.4.0", "0").CombinedOutput(); err != nil {
		t.Fatalf("make-apk: %v\n%s", err, out)
	}

	a.says(a.does(0, "list"), "no phones yet")
	made := a.does(0, "new", "--name", "Test phone", "--app", "unsigned.apk")
	id := regexp.MustCompile(`id ([0-9a-f]{32})`).FindStringSubmatch(made)
	if id == nil {
		t.Fatalf("no id: %s", made)
	}
	// Nothing of a person's phone, and nothing for another workspace.
	for _, command := range []string{"open", "pause", "delete"} {
		a.does(3, command, persons.ID)
	}
	stranger := &agent{w: w, t: t, key: w.foreignKey, folder: t.TempDir()}
	a.says(stranger.does(0, "list"), "no phones yet")
	stranger.does(3, "open", id[1])

	a.says(a.does(0, "list"), "paused   \"Test phone\"\n    size: normal\n    apps: Shop (com.example.shop)")
	a.does(4, "look", "Test phone")
	a.says(a.does(0, "open", "test phone", "--idle", "1h"), "is open")
	home := a.does(0, "look", id[1], "--out", "home.png")
	a.says(home, `"Shop"`)
	a.says(home, "no order to you")
	f, err := os.Open(filepath.Join(a.folder, "home.png"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if is, err := png.Decode(f); err != nil || is.Bounds().Dy() < 300 {
		t.Errorf("the picture: %v", err)
	}
	a.says(a.does(5, "type", id[1], "hello"), "nothing was typed")
	a.does(0, "tap", id[1], "--text", "Shop")
	a.does(5, "tap", id[1], "--text", "Pay now")
	a.does(0, "tap", id[1], "0.5", "0.8")
	a.says(a.does(0, "type", id[1], "me@example.org", "--look", "-"), `"me@example.org"`)
	begun := time.Now()
	a.says(a.does(0, "tap", id[1], "--text", "Sign in", "--look", "after.jpg"), `"Part tapped"`)
	t.Logf("a tap at a text and a look took %s", time.Since(begun).Round(time.Millisecond))
	a.does(0, "key", id[1], "home")
	a.does(7, "start", id[1], "com.example.none")
	a.does(0, "start", id[1], "com.example.shop")
	a.does(0, "key", id[1], "home")
	a.says(a.does(0, "start", id[1], "shop"), "started Shop (com.example.shop)")

	// The next build does not get onto the open phone, and each command that shows the app says so.
	if out, err := exec.Command(filepath.Join(w.bin, "make-apk"), a.folder, "Shop", "com.example.shop", "1.5.0", "0").CombinedOutput(); err != nil {
		t.Fatalf("make-apk: %v\n%s", err, out)
	}
	older := regexp.MustCompile(`"Shop" is on the open phone as an older build, unsigned\.apk of (.+) UTC\. The newer one, unsigned\.apk of (.+) UTC, waits: `)
	for _, command := range [][]string{{"bring", id[1], "unsigned.apk"}, {"start", id[1], "com.example.shop"}, {"look", id[1]}, {"list"}, {"open", id[1], "--idle", "1h"}} {
		if of := older.FindStringSubmatch(a.does(0, command...)); of == nil || of[1] >= of[2] {
			t.Errorf("%s does not say which build runs: %q", command[0], of)
		}
	}
	a.does(0, "link", id[1], "https://example.org/")

	// The website shows it to the owner of the workspace, who can end it.
	var seen struct {
		State   string
		WithKey bool `json:"made_with_key"`
	}
	w.asOwner(t, "GET", "/"+id[1], "", 200, &seen)
	if seen.State != "running" || !seen.WithKey {
		t.Errorf("the website sees %+v", seen)
	}
	a.says(a.does(0, "pause", id[1]), "Open apps are closed")
	a.does(4, "tap", id[1], "0.5", "0.5")
	a.does(0, "open", id[1]) // it waits until all is saved
	for _, command := range [][]string{{"look", id[1]}, {"list"}} {
		if out := a.does(0, command...); strings.Contains(out, "older build") {
			t.Errorf("%s after a new opening: %s", command[0], out)
		}
	}
	a.does(0, "tap", id[1], "--text", "Shop")
	a.says(a.does(0, "look", id[1]), `"Part tapped"`) // where it was

	// An app that the phone does not take: nobody knows it before the phone, and then each command says it, and why.
	if out, err := exec.Command(filepath.Join(w.bin, "make-apk"), a.folder, "Notes", "com.example.notes.broken", "1.0.0", "0").CombinedOutput(); err != nil { // see whole.go of the made-up device
		t.Fatalf("make-apk: %v\n%s", err, out)
	}
	a.says(a.does(0, "bring", id[1], "unsigned.apk"), "gets the app at its next opening")
	a.does(0, "pause", id[1])
	const refused = `"Notes" did not get onto the phone: "Android cannot read this APK (INSTALL_PARSE_FAILED: it is broken)"`
	for _, command := range [][]string{{"open", id[1], "--idle", "1h"}, {"look", id[1]}, {"list"}} {
		a.says(a.does(0, command...), refused)
	}
	for _, app := range []string{"notes", "com.example.notes.broken"} {
		a.says(a.does(7, "start", id[1], app), refused)
	}
	a.does(0, "start", id[1], "shop")
	w.asOwner(t, "POST", "/"+id[1]+"/pause", "", 204, nil)
	a.says(a.does(4, "look", id[1]), "paused")
	eventually(t, "all to be saved", func() bool {
		w.asOwner(t, "GET", "/"+id[1], "", 200, &seen)
		return seen.State == "paused"
	})
	a.does(0, "delete", id[1])
	w.asOwner(t, "DELETE", "/"+persons.ID, "", 204, nil)

	// With a key in hand but without the tool: a person's phone is not even there.
	code, answer := call(t, w.client, http.MethodGet, w.front.build+"/v1/phones/"+persons.ID, w.apiKey, "")
	var no struct{ Error string }
	if err := json.Unmarshal([]byte(answer), &no); err != nil || code != 404 || no.Error != "not_found" {
		t.Errorf("a person's phone: %d %s", code, answer)
	}
	m.nothingLeft(t)
}
