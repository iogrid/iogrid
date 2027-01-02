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

	"github.com/iogrid/iogrid/vpn/computer"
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
	m.lay(t, vpn, "")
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
		if command[len(command)-1] == "version" {
			heard("iogridd " + m.is.Version + " (abc1234)")
			return nil
		}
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
	all := []string{"iphone", "android", "models", "settings"}
	keepsAll := []string{program + " remove-service --keep iphone,android,models,settings", "/usr/sbin/pkgutil --forget org.iogrid.daemon", last}
	lies := []string{models, marks, state + note, key, robot, images}
	for _, c := range []struct {
		keep   []string
		forget bool
		want   []string
		stays  []string
		kept   []string
	}{
		{nil, true, []string{program + " remove-service", "/usr/sbin/pkgutil --forget org.iogrid.daemon", last + " --forget"}, []string{}, []string{}},
		{all, false, keepsAll, lies, all},
		// Nobody has said that the downloads go.
		{nil, false, keepsAll, lies, all},
	} {
		m := withKept(t)
		m.laysAll(t)
		m.removes(never)
		gone, err := m.Remove(t.Context(), c.keep, c.forget)
		if err != nil || gone.Words != "" || !slices.Equal(gone.Kept, c.kept) {
			t.Fatal(c.keep, gone, err)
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
		_, err := m.Remove(t.Context(), keep, false)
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
		if _, err := m.Remove(t.Context(), keep, false); err != nil {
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
	_, err := m.Remove(t.Context(), []string{"iphone"}, false)
	no := Refusal(err)
	if !strings.Contains(no.Words, "older than this app") || len(m.runs) != 1 || !m.isInstalled() || !m.isThere(images) {
		t.Errorf("%+v %q", no, m.runs)
	}
	_ = os.RemoveAll(m.at(programs))
	_, err = m.Remove(t.Context(), nil, true)
	if no := Refusal(err); !strings.Contains(no.Words, "Install ioGrid again") || len(m.runs) != 1 {
		t.Errorf("nobody can take the service away: %+v %q", no, m.runs)
	}
}

// The one before 0.1.25 cannot keep anything. The one of this version comes over it first, and nothing is lost on the way.
func TestAnOlderOneIsBroughtUpFirst(t *testing.T) {
	t.Parallel()
	const comes = "/usr/sbin/installer -verboseR -pkg /proven/iogrid.pkg -target /"
	old := func() *made {
		m := withKept(t)
		m.laysAll(t)
		m.answers(t)
		m.is.Version = "0.1.24"
		m.removes(func(command string) (string, error) {
			if command == comes {
				m.is.Version = "0.1.25"
			} else if strings.Contains(command, "--keep") && m.is.Version != "0.1.25" {
				return "error: unexpected argument '--keep' found", errors.New("exit status 2")
			}
			return "", nil
		})
		return m
	}
	m := old()
	before := m.all(t, state)
	gone, err := m.Remove(t.Context(), []string{"iphone", "android", "models", "settings"}, false)
	if err != nil || len(gone.Kept) != 4 || len(m.runs) != 4 || m.runs[0] != comes || !strings.Contains(m.runs[1], " remove-service --keep iphone,") {
		t.Errorf("%+v %v %q", gone, err, m.runs)
	}
	if got := m.all(t, state); !slices.Equal(got, before) || m.isThere(programs) || m.forgot != 1 {
		t.Errorf("%q", got)
	}
	if m.work() != (Work{}) {
		t.Error("the page of the parts shows something: ", m.work())
	}

	// Without the network he can keep nothing, and hears why.
	m = old()
	m.fetch = computer.ErrOffline
	if _, err := m.Remove(t.Context(), []string{"models"}, false); Refusal(err).Code != earn.Offline || len(m.runs) > 0 || !m.isInstalled() {
		t.Errorf("%v %q", err, m.runs)
	}
	if got := m.all(t, state); !slices.Equal(got, before) || m.work() != (Work{}) {
		t.Errorf("%q %+v", got, m.work())
	}
	// Where nothing is kept the older one is good enough.
	if _, err := m.Remove(t.Context(), nil, true); err != nil || len(m.runs) != 3 || strings.Contains(m.runs[0], "--keep") {
		t.Errorf("%v %q", err, m.runs)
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
	if gone, err := m.Remove(t.Context(), []string{"iphone"}, false); err != nil || !slices.Equal(gone.Kept, []string{"iphone"}) {
		t.Fatal(gone, err)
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
	if _, err := m.Remove(t.Context(), nil, true); err != nil {
		t.Fatal(err)
	}
	if m.isThere(state) || m.isThere(public) {
		t.Error("something is still here")
	}
}

func (m *made) spoil(t *testing.T, folder, text string) {
	t.Helper()
	m.lay(t, folder+note, text)
	if text == "" {
		_ = os.Remove(m.at(folder + note))
	}
}

func (k Sizes) ids() (ids []string) {
	for _, one := range k.Kept {
		ids = append(ids, one.ID)
	}
	return ids
}

// The note for everybody has gone, or is broken. Nobody may hear then that nothing is here: the next click would delete a day of
// downloads.
func TestDownloadsWithoutANote(t *testing.T) {
	t.Parallel()
	all := []string{"iphone", "android", "models", "settings"}
	lies := []string{models, marks, state + note, key, robot, images}
	for _, text := range []string{"", `{"kept":[{"id":"iphone"`} {
		for _, root := range []string{keptNote, text} {
			m := withKept(t)
			m.removes(never)
			m.spoil(t, public, text)
			m.spoil(t, state, root)
			if got := m.Sizes(t.Context()).ids(); !slices.Equal(got, all) {
				t.Errorf("%q: nobody is asked about %q", text, got)
			}
			// Without a word nothing of it goes, and there is a note again, which the next ioGrid reads too.
			gone, err := m.Remove(t.Context(), nil, false)
			if err != nil || !slices.Equal(gone.Kept, all) || !slices.Equal(m.runs, []string{"/bin/sh -c the script uninstall --app-ends-itself"}) {
				t.Errorf("%q: %v %v %q", text, gone, err, m.runs)
			}
			if got := m.all(t, state); !slices.Equal(got, lies) {
				t.Errorf("%q: %q", text, got)
			}
			for _, folder := range []string{state, public} {
				if kept, err := m.noted(folder); err != nil || len(kept) != 4 || len(kept[0].Places) < 2 {
					t.Errorf("%q: %s: %v %v", text, folder, kept, err)
				}
			}
		}
		// He keeps one of the two kinds of images. Without the note nobody can tell them apart, so both stay.
		m := withKept(t)
		m.removes(never)
		m.spoil(t, state, text)
		if gone, err := m.Remove(t.Context(), []string{"iphone"}, false); err != nil || !slices.Equal(gone.Kept, []string{"iphone"}) {
			t.Errorf("%q: %v %v", text, gone, err)
		}
		if got := m.all(t, state); !slices.Equal(got, []string{marks, state + note, robot, images}) {
			t.Errorf("%q: %q", text, got)
		}
		// And he can get rid of what nobody has written down.
		m = withKept(t)
		m.removes(never)
		m.spoil(t, state, text)
		m.spoil(t, public, text)
		if gone, err := m.Remove(t.Context(), nil, true); err != nil || len(gone.Kept) > 0 || m.isThere(state) || m.isThere(public) {
			t.Errorf("%q: %v %v %q", text, gone, err, m.all(t, state))
		}
	}
	// One that leads elsewhere.
	m := withKept(t)
	m.removes(never)
	m.lay(t, "/elsewhere/mine", "mine")
	m.lay(t, state+note, `{"kept":[{"id":"models","places":["../../../elsewhere/mine"]},{"id":"iphone","places":["tart"]}]}`)
	if _, err := m.Remove(t.Context(), []string{"iphone"}, false); err == nil || !m.isThere("/elsewhere/mine") || !m.isThere(images) {
		t.Error("it follows: ", err)
	}
}

// A place that is the folder itself. Nobody goes by such a note: it would take all or nothing, and stop each removal.
func TestANoteWithTheWholeFolder(t *testing.T) {
	t.Parallel()
	for _, place := range []string{"", ".", "tart/.."} {
		m := withKept(t)
		m.removes(never)
		m.lay(t, state+note, `{"kept":[{"id":"settings","places":["`+place+`"]},{"id":"iphone","places":["tart"]}]}`)
		if gone, err := m.Remove(t.Context(), []string{"iphone"}, false); err != nil || !slices.Equal(gone.Kept, []string{"iphone"}) {
			t.Errorf("%q: %v %v", place, gone, err)
		}
		if got := m.all(t, state); !slices.Equal(got, []string{marks, state + note, robot, images}) {
			t.Errorf("%q: %q", place, got)
		}
	}
}

// Only root looks into the folder with the downloads.
func TestAFolderThatNobodyMayOpen(t *testing.T) {
	t.Parallel()
	m := aMac(t)
	if m.mayHold() {
		t.Error("it is not there")
	}
	m.lay(t, models, "")
	if err := os.Chmod(m.at(state), 0); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chmod(m.at(state), 0o700) }() //nolint:gosec // a folder of this test
	if got := m.Sizes(t.Context()).ids(); len(got) != 4 {
		t.Error("it may hold everything: ", got)
	}
}

// With nothing that took long to come, all of it goes without a word, and the number of the VPN too.
func TestNothingToKeep(t *testing.T) {
	t.Parallel()
	const last = "/bin/sh -c the script uninstall --app-ends-itself"
	for what, lay := range map[string]func(m *made){
		"the VPN alone": func(*made) {},
		"ioGrid": func(m *made) {
			m.laysAll(t)
			m.lay(t, state+"/config.toml", "")
			was := m.Run
			m.Run = func(ctx context.Context, heard func(string), command ...string) error {
				if slices.Contains(command, "remove-service") {
					_ = os.RemoveAll(m.at(state))
				}
				return was(ctx, heard, command...)
			}
		},
		"a note of what is gone": func(m *made) { m.lay(t, public+note, keptNote) },
	} {
		m := aMac(t)
		m.Removes = "the script"
		m.removes(never)
		lay(m)
		gone, err := m.Remove(t.Context(), nil, false)
		if err != nil || gone.Kept == nil || len(gone.Kept) > 0 || m.runs[len(m.runs)-1] != last+" --forget" || m.isThere(public) {
			t.Errorf("%s: %v %v %q", what, gone, err, m.runs)
		}
		// With a word that keeps something the number stays as ever.
		if _, err := m.Remove(t.Context(), []string{"iphone"}, false); err != nil || m.runs[len(m.runs)-1] != last {
			t.Errorf("%s: %v %q", what, err, m.runs)
		}
	}
}

func TestWhatSomebodyElseHasThereStays(t *testing.T) {
	t.Parallel()
	const photo = state + "/photos/one.jpg"
	for _, text := range []string{keptNote, ""} {
		m := withKept(t)
		m.removes(never)
		m.spoil(t, state, text)
		m.lay(t, photo, "mine")
		for _, name := range []string{"/config.toml.back", "/key.pem.tmp.42", "/Library/Caches/x"} {
			m.lay(t, state+name, "")
		}
		if _, err := m.Remove(t.Context(), nil, true); err != nil {
			t.Fatal(err)
		}
		if got := m.all(t, state); !slices.Equal(got, []string{photo}) {
			t.Errorf("%q", got)
		}
		if is, err := os.Stat(m.at(state)); err != nil || is.Mode().Perm() != 0o755 {
			t.Error("he cannot get at it: ", is.Mode(), err)
		}
		if got := m.Sizes(t.Context()).Kept; len(got) > 0 {
			t.Error("none of it is ours: ", got)
		}
	}
}

func TestTheNamesAreThoseOfTheOthers(t *testing.T) {
	t.Parallel()
	installer, err := os.ReadFile("../../installer/install.sh")
	daemon, other := os.ReadFile("../../daemon/crates/core/src/kept.rs")
	if err != nil || other != nil {
		t.Fatal(err, other)
	}
	if !strings.Contains(string(installer), "\nSTATE_NAMES='"+ours+"'\n") {
		t.Error("the installer knows other names")
	}
	_, list, _ := strings.Cut(string(daemon), "const SETTINGS: [&str; 8] = [")
	list, _, _ = strings.Cut(list, "];")
	settings := slices.Sorted(slices.Values(canStay[3].Places))
	its := strings.Fields(strings.NewReplacer(`"`, "", ",", "").Replace(list))
	slices.Sort(its)
	if !slices.Equal(settings, its) {
		t.Errorf("iogridd keeps %q", its)
	}
	for _, k := range canStay {
		for _, place := range k.Places {
			if !isOurs(place) {
				t.Error(place)
			}
		}
	}
}

// Somebody may own /usr/local. What he puts there is never started as root.
func TestRootStartsNothingOfAStranger(t *testing.T) {
	t.Parallel()
	opens := func(folder string) func(m *made) error {
		return func(m *made) error { return os.Chmod(m.at(folder), 0o777) } //nolint:gosec // that is the fault
	}
	for what, c := range map[string]struct {
		spoil func(m *made) error
		words string
	}{
		"the folder above": {opens("/usr/local"), "others than root can change where its program lies. Repair that in the Terminal, then try again: sudo chown root '/usr/local'; sudo chmod go-w '/usr/local'"},
		"its folder":       {opens(programs), "sudo chown root '/usr/local/iogrid'; sudo chmod go-w '/usr/local/iogrid'"},
		"the program":      {opens(program), "others than root can change /usr/local/iogrid/iogridd. Install ioGrid again, then remove it here."},
		"a link": {func(m *made) error {
			return errors.Join(os.Rename(m.at(programs), m.at("/his")), os.Symlink(m.at("/his"), m.at(programs)))
		}, "/usr/local/iogrid is a link. Install ioGrid again, then remove it here."},
	} {
		m := withKept(t)
		m.laysAll(t)
		if m.isNewer(t.Context()); len(m.runs) != 1 {
			t.Fatal("it asks its own program: ", m.runs)
		}
		m.runs = nil
		if err := c.spoil(m); err != nil {
			t.Fatal(err)
		}
		if m.isNewer(t.Context()) || len(m.runs) > 0 {
			t.Errorf("%s: adding starts it: %q", what, m.runs)
		}
		m.removes(never)
		_, err := m.Remove(t.Context(), nil, false)
		if no := Refusal(err); no.Code != earn.Broken || !strings.HasPrefix(no.Words, "Nothing was removed, because ") || !strings.HasSuffix(no.Words, c.words) {
			t.Errorf("%s: %+v", what, no)
		}
		if len(m.runs) > 0 || !m.isInstalled() || !m.isThere(images) {
			t.Errorf("%s: %q", what, m.runs)
		}
		// Without a service nothing has to be started, so it ends all the same.
		_ = os.Remove(m.at(label))
		if gone, err := m.Remove(t.Context(), nil, false); err != nil || len(m.runs) != 1 || len(gone.Kept) != 4 || !m.isThere(images) {
			t.Errorf("%s: %v %v %q", what, gone, err, m.runs)
		}
	}
}

// The script goes on when the VPN has gone and left a file, and so nobody can be asked a second time.
func TestTheVPNIsGoneAndAFileIsLeft(t *testing.T) {
	t.Parallel()
	for said, want := range map[string]string{
		"iogrid-vpn: remove /usr/local/bin/iogrid-vpn: directory not empty": "Remove /usr/local/bin/iogrid-vpn: directory not empty.",
		"rm: fts_read: Operation not permitted":                             "Something of the VPN or of this app could not be removed.",
	} {
		m := withKept(t)
		m.removes(func(string) (string, error) {
			_ = os.Remove(m.at(vpn))
			return said, errors.New("exit status 1")
		})
		if gone, err := m.Remove(t.Context(), nil, false); err != nil || gone.Words != want || len(gone.Kept) != 4 {
			t.Errorf("%+v %v", gone, err)
		}
	}
}

// ended is a program that has ended with this number.
type ended int

func (e ended) Error() string { return "exit status" }
func (e ended) ExitCode() int { return int(e) }

// macOS may let nobody delete the account from here. All else goes, and the person gets the line for it.
func TestTheAccountHoldsUpNothing(t *testing.T) {
	t.Parallel()
	const line = ": sudo dscl . -delete /Users/_iogrid; sudo dscl . -delete /Groups/_iogrid"
	for said, c := range map[string]struct {
		number ended
		ends   bool
	}{
		"Error: macOS lets nobody delete the account _iogrid from here. To delete it, type in the Terminal of this Mac" + line: {4, true},
		// What 0.1.24 says.
		"Error: this could not be removed: the account _iogrid, which macOS lets nobody delete from here. To delete it, type" + line:                           {1, true},
		"Error: this could not be removed: /private/var/iogrid/tart, the account _iogrid, which macOS lets nobody delete from here. To delete it, type" + line: {1, false},
	} {
		m := withKept(t)
		m.laysAll(t)
		m.removes(func(command string) (string, error) {
			if strings.Contains(command, "remove-service") {
				return said, c.number
			}
			return "", nil
		})
		gone, err := m.Remove(t.Context(), nil, false)
		if !c.ends {
			if err == nil || len(m.runs) != 1 {
				t.Errorf("%s: %v %q", said, err, m.runs)
			}
			continue
		}
		if err != nil || !strings.HasSuffix(gone.Words, line) || len(gone.Kept) != 4 {
			t.Errorf("%s: %+v %v", said, gone, err)
		}
		if len(m.runs) != 3 || m.isThere(programs) {
			t.Errorf("%s: %q", said, m.runs)
		}
	}
}
