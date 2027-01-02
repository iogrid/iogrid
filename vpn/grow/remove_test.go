//go:build unix

package grow

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/iogrid/iogrid/vpn/earn"
)

const (
	images = state + "/tart/vms/iogridd-image-26.5-one/disk.img"
	robot  = state + "/tart/vms/iogridd-android-34/disk.img"
	marks  = state + "/ios-image/macos-has-started"
	models = state + "/ai/models/one.gguf"
	key    = state + "/key.pem"
)

// keptNote is what iogridd writes when a person keeps all there is. Both images need the mark that macOS has started once.
const keptNote = `{"kept":[` +
	`{"id":"iphone","name":"Downloads for iPhone apps","bytes":91,"whole":true,"places":["tart/vms/iogridd-image-26.5-one","ios-image/macos-has-started"]},` +
	`{"id":"android","name":"Downloads for Android apps","bytes":7,"whole":true,"places":["tart/vms/iogridd-android-34","ios-image/macos-has-started"]},` +
	`{"id":"models","name":"AI models","bytes":5,"whole":false,"places":["ai","ai-marks"]},` +
	`{"id":"settings","name":"Settings","bytes":1,"whole":true,"places":["key.pem"]}]}`

// withKept is a Mac on which ioGrid was once and has left all that can stay.
func withKept(t *testing.T) *made {
	t.Helper()
	m := aMac(t)
	m.Removes = "the script"
	for _, one := range []string{images, robot, marks, models, key} {
		m.lay(t, one, one)
	}
	m.lay(t, state+note, keptNote)
	m.lay(t, public+note, keptNote)
	return m
}

func (m *made) all(t *testing.T, folder string) []string {
	t.Helper()
	all := []string{}
	_ = filepath.WalkDir(m.at(folder), func(file string, one fs.DirEntry, err error) error {
		if err == nil && !one.IsDir() {
			all = append(all, strings.TrimPrefix(file, m.Root))
		}
		return nil
	})
	return all
}

func TestWhatCouldStay(t *testing.T) {
	t.Parallel()
	said := func(m *made) string {
		text, err := json.Marshal(m.Sizes(t.Context()))
		if err != nil {
			t.Fatal(err)
		}
		return string(text)
	}
	m := aMac(t)
	m.lay(t, app+"/Contents/MacOS/one", "12345")
	m.lay(t, vpn, "123")
	if got := said(m); got != `{"kept_can":[],"always_bytes":8}` {
		t.Error("the VPN alone: ", got)
	}
	// ioGrid was here before, and has left something.
	m.lay(t, public+note, keptNote)
	const first = `{"kept_can":[{"id":"iphone","name":"Downloads for iPhone apps","bytes":91},`
	if got := said(m); !strings.HasPrefix(got, first) || !strings.HasSuffix(got, `{"id":"settings","name":"Settings","bytes":1}],"always_bytes":8}`) {
		t.Error(got)
	}
	// Now it is here again, and what it says counts.
	m.answer2 = map[string]string{"sizes": `{"ok":true,"kept":[{"id":"models","name":"AI models","bytes":6,"whole":true,"places":["ai"]}]}` + "\n"}
	m.installs(t)
	if got := said(m); got != `{"kept_can":[{"id":"models","name":"AI models","bytes":6}],"always_bytes":8}` {
		t.Error(got)
	}
	m.answer2["sizes"] = `{"ok":true,"kept":[]}` + "\n"
	if got := said(m); got != `{"kept_can":[],"always_bytes":8}` {
		t.Error("nothing was downloaded yet: ", got)
	}
	// It says nothing, or is from before. The old note is not all that is here by now.
	m.answer2["sizes"] = `{"ok":false,"error":"this iogridd does not know that"}` + "\n"
	for _, when := range []string{"too old", "silent"} {
		if got := m.Sizes(t.Context()); len(got.Kept) != 4 || got.Kept[0] != (Stay{ID: "iphone", Name: "Downloads for iPhone apps"}) {
			t.Errorf("%s: %+v", when, got)
		}
		_ = m.socket.Close()
	}
}

// What was kept needs no download, with and without the program that finds it.
func TestWhatIsHereNeedsNoDownload(t *testing.T) {
	t.Parallel()
	m := withKept(t)
	a := m.Parts(t.Context())
	if p := a.part("iphone"); !p.There || p.DownloadBytes != 0 || p.On || p.State != earn.StateOff {
		t.Errorf("kept: %+v", p)
	}
	if p := a.part("models"); p.There || p.DownloadBytes != 5*gb {
		t.Errorf("half of it was kept: %+v", p)
	}
	m.installs(t)
	yes, no := true, false
	m.is.Parts[1].Here, m.is.Parts[3].Here = &yes, &no
	a = m.Parts(t.Context())
	if p := a.part("models"); !p.There || p.DownloadBytes != 0 {
		t.Errorf("here: %+v", p)
	}
	if p := a.part("iphone"); p.There || p.DownloadBytes != 69*gb {
		t.Errorf("not here: %+v", p)
	}
	if p := a.part("internet"); !p.There {
		t.Errorf("it needs nothing: %+v", p)
	}
}

// removes plays iogridd and the script of the VPN. fails says at which command it stops.
func (m *made) removes(fails func(command string) (said string, err error)) {
	m.Run = func(_ context.Context, heard func(string), command ...string) error {
		m.runs = append(m.runs, strings.ReplaceAll(strings.Join(command, " "), m.Root, ""))
		if said, err := fails(m.runs[len(m.runs)-1]); err != nil {
			heard(said)
			return err
		}
		if slices.Contains(command, "remove-service") {
			_ = os.Remove(m.at(label))
			if !slices.Contains(command, "--keep") {
				_ = errors.Join(os.RemoveAll(m.at(state)), os.RemoveAll(m.at(public)))
			}
		}
		return nil
	}
}

func never(string) (string, error) { return "", nil }

func (m *made) laysAll(t *testing.T) {
	t.Helper()
	for _, file := range []string{label, program, laidDown} {
		m.lay(t, file, "")
	}
	m.lay(t, command, "")
	link := m.at(command)
	if err := errors.Join(os.Remove(link), os.Symlink(program, link)); err != nil {
		t.Fatal(err)
	}
}

func TestTheWholeOfItGoes(t *testing.T) {
	t.Parallel()
	const last = "/bin/sh -c the script uninstall --app-ends-itself"
	for _, c := range []struct {
		keep   []string
		forget bool
		want   []string
		stays  []string
	}{
		{nil, true, []string{program + " remove-service", "/usr/sbin/pkgutil --forget org.iogrid.daemon", last + " --forget"}, []string{}},
		{
			[]string{"iphone", "android", "models", "settings"}, false,
			[]string{program + " remove-service --keep iphone,android,models,settings", "/usr/sbin/pkgutil --forget org.iogrid.daemon", last},
			[]string{models, marks, state + note, key, robot, images},
		},
	} {
		m := withKept(t)
		m.laysAll(t)
		m.removes(never)
		if err := m.Remove(t.Context(), c.keep, c.forget); err != nil {
			t.Fatal(c.keep, err)
		}
		if !slices.Equal(m.runs, c.want) {
			t.Errorf("%v: %q", c.keep, m.runs)
		}
		if got := m.all(t, state); !slices.Equal(got, c.stays) {
			t.Errorf("%v: %q", c.keep, got)
		}
		if got := m.all(t, "/usr/local"); len(got) > 0 {
			t.Error(got)
		}
		if m.work() != (Work{}) {
			t.Error("the page of the parts shows something: ", m.work())
		}
	}
}

// Whatever stops it, nothing that he keeps is gone, and the same once more ends it.
func TestAStopInTheMiddle(t *testing.T) {
	t.Parallel()
	keep := []string{"iphone", "android", "models", "settings"}
	for step, want := range map[string]string{"remove-service": "What you keep has to be safe first.", "/bin/sh": "The network is not as it was yet."} {
		m := withKept(t)
		m.laysAll(t)
		m.removes(func(command string) (string, error) {
			if strings.Contains(command, step) {
				said := "Error: what you keep has to be safe first"
				if step == "/bin/sh" {
					said = "iogrid-vpn: the network is not as it was yet"
				}
				return said, errors.New("exit status 1")
			}
			return "", nil
		})
		before := m.all(t, state)
		err := m.Remove(t.Context(), keep, false)
		if no := Refusal(err); no.Code != earn.Broken || no.Words != want {
			t.Errorf("%s: %+v", step, no)
		}
		if step == "remove-service" && (len(m.runs) != 1 || !m.isInstalled()) {
			t.Error("it went on: ", m.runs)
		}
		if got := m.all(t, state); !slices.Equal(got, before) {
			t.Errorf("%s: %q", step, got)
		}
		m.removes(never)
		if err := m.Remove(t.Context(), keep, false); err != nil {
			t.Error(step, err)
		}
		if got := m.all(t, state); !slices.Equal(got, before) || m.isThere(programs) {
			t.Errorf("%s: %q", step, got)
		}
	}
}

// One that cannot keep anything is never asked a second time without that word: it would delete everything.
func TestAnOldDaemonDeletesNothing(t *testing.T) {
	t.Parallel()
	m := withKept(t)
	m.laysAll(t)
	m.removes(func(string) (string, error) {
		return "error: unexpected argument '--keep' found", errors.New("exit status 2")
	})
	no := Refusal(m.Remove(t.Context(), []string{"iphone"}, false))
	if !strings.Contains(no.Words, "older than this app") || len(m.runs) != 1 || !m.isInstalled() || !m.isThere(images) {
		t.Errorf("%+v %q", no, m.runs)
	}
	_ = os.RemoveAll(m.at(programs))
	if no := Refusal(m.Remove(t.Context(), nil, true)); !strings.Contains(no.Words, "Install ioGrid again") || len(m.runs) != 1 {
		t.Errorf("nobody can take the service away: %+v %q", no, m.runs)
	}
}

// The whole ioGrid is gone since a while, and now he keeps less of what it has left.
func TestLessIsKept(t *testing.T) {
	t.Parallel()
	m := withKept(t)
	m.removes(never)
	// A link in it leads to something of his.
	m.lay(t, "/elsewhere/mine", "mine")
	if err := errors.Join(os.MkdirAll(m.at(state+"/ai-marks"), 0o700), os.Symlink(m.at("/elsewhere"), m.at(state+"/ai-marks/away"))); err != nil {
		t.Fatal(err)
	}
	if err := m.Remove(t.Context(), []string{"iphone"}, false); err != nil {
		t.Fatal(err)
	}
	if got := m.all(t, state); !slices.Equal(got, []string{marks, state + note, images}) {
		t.Errorf("%q", got)
	}
	if !m.isThere("/elsewhere/mine") || len(m.runs) != 1 {
		t.Error("it went out of the folder, or asked a program that is not there: ", m.runs)
	}
	for folder, mode := range map[string]fs.FileMode{state: 0o600, public: 0o644} {
		kept, err := m.noted(folder)
		is, other := os.Stat(m.at(folder + note))
		if err != nil || other != nil || len(kept) != 1 || kept[0].ID != "iphone" || !kept[0].Whole || len(kept[0].Places) != 2 || is.Mode().Perm() != mode {
			t.Errorf("%s: %+v %v %v", folder, kept, err, other)
		}
	}
	// And now nothing any more.
	if err := m.Remove(t.Context(), nil, true); err != nil {
		t.Fatal(err)
	}
	if m.isThere(state) || m.isThere(public) {
		t.Error("something is still here")
	}
}

func TestANoteThatNobodyCanRead(t *testing.T) {
	t.Parallel()
	for _, text := range []string{"", `{"kept":[{"id":"iphone"`} {
		m := withKept(t)
		m.removes(never)
		m.lay(t, state+note, text)
		before := m.all(t, state)
		if err := m.Remove(t.Context(), []string{"iphone"}, false); err == nil || len(m.runs) > 0 || !slices.Equal(m.all(t, state), before) {
			t.Error(text, err, m.runs)
		}
	}
	// Somebody has deleted it by hand. The VPN goes all the same, and what is left stays.
	m := withKept(t)
	m.removes(never)
	_ = os.Remove(m.at(state + note))
	if err := m.Remove(t.Context(), []string{"iphone"}, false); err != nil || len(m.runs) != 1 || !m.isThere(images) || !m.isThere(models) {
		t.Error(err, m.runs)
	}
	// And one that leads elsewhere.
	m = withKept(t)
	m.removes(never)
	m.lay(t, "/elsewhere/mine", "mine")
	m.lay(t, state+note, `{"kept":[{"id":"models","places":["../../../elsewhere/mine"]},{"id":"iphone","places":["tart"]}]}`)
	if err := m.Remove(t.Context(), []string{"iphone"}, false); err == nil || !m.isThere("/elsewhere/mine") || !m.isThere(images) {
		t.Error("it follows: ", err)
	}
}
