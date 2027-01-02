package computer

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// shop is the place of the versions, and a computer that takes them. Its pkgutil and codesign say what a test wants, and
// its packages are tar files.
type shop struct {
	*updates
	dir   string
	key   ed25519.PrivateKey
	mu    sync.Mutex
	files map[string][]byte // by their path; "/latest/..." too
	asked []string
	shown int // how often the app was started again
}

const shopTeam = "ABCDE12345"

func newShop(t *testing.T) *shop {
	if runtime.GOOS == "windows" {
		t.Skip("only a Mac takes its versions by itself")
	}
	public, private := newKey(t)
	dir, err := os.MkdirTemp("", "") // a socket has no room for the name of a test
	if err == nil {
		t.Cleanup(func() { _ = os.RemoveAll(dir) })
		dir, err = filepath.EvalSymlinks(dir)
	}
	if err != nil {
		t.Fatal(err)
	}
	s := &shop{dir: dir, key: private, files: map[string][]byte{}}
	web := httptest.NewServer(s)
	t.Cleanup(web.Close)
	s.updates = updatesIn(dir, web.URL, public)
	s.showApp = func() { s.shown++ }
	for name, text := range map[string]string{
		"kit/pkgutil": `#!/bin/sh
here=$(dirname "$0")
case $1 in
--check-signature) cat "$here/said"; exit "$(cat "$here/code")" ;;
--expand-full) mkdir "$3" && tar -xf "$2" -C "$3" ;;
*) exit 9 ;;
esac
`,
		"kit/codesign": `#!/bin/sh
here=$(dirname "$0")
echo "$*" >>"$here/asked"
case "$4" in *"$(cat "$here/strange")") exit 3 ;; esac
`,
		"kit/spctl": `#!/bin/sh
here=$(dirname "$0")
echo "spctl $*" >>"$here/asked"
cat "$here/accepts"
exit "$(cat "$here/accepted")"
`,
		"kit/accepts":  "iogrid.pkg: accepted\nsource=Notarized Developer ID\norigin=Developer ID Installer: Somebody (ABCDE12345)\n",
		"kit/accepted": "0",
		"kit/plutil":   "#!/bin/sh\ncat \"$4\"\n",
		"kit/said":     saidOurs,
		"kit/code":     "0",
		"kit/strange":  "nobody",
	} {
		s.put(t, name, text)
	}
	return s
}

// updatesIn are those of a computer that is only a folder.
func updatesIn(dir, from, key string) *updates {
	in := func(name string) string { return filepath.Join(dir, name) }
	return &updates{keys: []string{key}, team: shopTeam, from: from, pace: time.Hour, web: newWeb(), folder: in("service/update"),
		free: func(string) (uint64, error) { return needed, nil }, kit: in("kit"), showApp: func() {},
		places: spots{program: in("program"), plist: in("plist"), describes: "what 0.1.23 wants", uninstall: in("uninstall"), removes: "how it goes", app: in("iogridd.app"), whole: in("whole"), daemon: in("d")}}
}

func (s *shop) put(t *testing.T, name, text string) {
	t.Helper()
	file := filepath.Join(s.dir, name)
	if err := errors.Join(os.MkdirAll(filepath.Dir(file), 0o755), os.WriteFile(file, []byte(text), 0o755)); err != nil {
		t.Fatal(err)
	}
}

func (s *shop) has(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(s.dir, name))
	if err != nil {
		return ""
	}
	return string(b)
}

func (s *shop) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.asked = append(s.asked, r.URL.Path)
	if b, isThere := s.files[r.URL.Path]; isThere {
		w.Header().Set("Content-Length", strconv.Itoa(len(b))) // as the real place does, also for a long one
		_, _ = w.Write(b)
		return
	}
	w.WriteHeader(http.StatusNotFound)
}

// paths are what it was asked for.
func (s *shop) paths() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.asked)
}

// offer is a version as we publish it.
func (s *shop) offer(version string, inside map[string]string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sell(version, inside)
}

// sell needs mu.
func (s *shop) sell(version string, inside map[string]string) {
	list := fmt.Sprintf(`{"version":%q,"files":[{"system":"linux-amd64","name":"iogridd-linux-amd64","size":1,"sha256":"00"}]}`, version)
	s.files["/latest/"+listName] = fmt.Appendf(nil, `{"version":%q}`, version)
	s.files["/v"+version+"/"+listName] = []byte(list)
	s.files["/v"+version+"/"+listName+".sig"] = []byte(signed(s.key, list))
	s.files["/v"+version+"/"+packageName] = packed(inside)
}

// says is what stands in a package: a program that says this version, the app, and a script that nobody has signed.
func says(version string) map[string]string {
	return map[string]string{nextOne: "#!/bin/sh\necho " + version + "\n", nextApp + "/Contents/Info.plist": version,
		payload + "/Library/Application Support/iogrid-vpn/uninstall": "a script of somebody"}
}

func packed(files map[string]string) []byte {
	var b bytes.Buffer
	w := tar.NewWriter(&b)
	for _, name := range slices.Sorted(maps.Keys(files)) {
		_ = w.WriteHeader(&tar.Header{Name: strings.TrimPrefix(name, "new/"), Mode: 0o755, Size: int64(len(files[name]))})
		_, _ = io.WriteString(w, files[name])
	}
	_ = w.Close()
	return b.Bytes()
}

func number3(text string) release {
	r, _ := releaseOf(text)
	return r
}

func TestANewVersionComesByItself(t *testing.T) {
	t.Parallel()
	s := newShop(t)
	s.offer("0.1.23", says("0.1.23"))
	n, err := s.look(t.Context(), number3("0.1.22"))
	if err != nil || n == nil || n.version != number3("0.1.23") || n.program != filepath.Join(s.folder, nextOne) {
		t.Fatal(n, err)
	}
	is, err := os.Stat(n.program)
	if err != nil || is.Mode().Perm() != 0o755 {
		t.Error(is, err)
	}
	if _, err := os.Stat(filepath.Join(s.folder, packageName)); err == nil {
		t.Error("the package is still there, and takes its room twice")
	}
	// What is asked of codesign is our name and our team, for the program and for the app.
	asked := s.has(t, "kit/asked")
	for _, name := range []string{"io.iogrid.vpn", "org.iogrid.statusbar"} {
		if !strings.Contains(asked, "-R="+onlyOurs(name, shopTeam)) {
			t.Errorf("nobody has asked for %s: %s", name, asked)
		}
	}
	// What belongs to it.
	s.put(t, "iogridd.app/Contents/Info.plist", "0.1.22\n")
	if err := s.settle(n.version); err != nil {
		t.Error(err)
	}
	if got := s.has(t, "plist") + ", " + s.has(t, "uninstall") + ", " + s.has(t, "iogridd.app/Contents/Info.plist"); got != "what 0.1.23 wants, how it goes, 0.1.23" || s.shown != 1 {
		t.Error(got, s.shown)
	}
	// The power may have gone before the end: once more changes nothing.
	if err := s.settle(n.version); err != nil || s.shown != 1 || s.has(t, "iogridd.app/Contents/Info.plist") != "0.1.23" {
		t.Error(err, s.shown)
	}
}

// The package brings this script first, and a new version the one that it has in it.
func TestOneScriptTakesItAway(t *testing.T) {
	its, err := os.ReadFile("../../installer/macos/vpn/uninstall")
	ours, other := os.ReadFile("uninstall")
	if err != nil || other != nil || !bytes.Equal(its, ours) {
		t.Error("vpn/computer/uninstall is not the one of the package, installer/macos/vpn/uninstall: copy it.", err, other)
	}
}

// codesign says yes to a program that everybody can change, or that runs as the system whoever starts it.
func TestOnlyTheSystemChangesWhatHasCome(t *testing.T) {
	t.Parallel()
	s := newShop(t)
	s.put(t, "came/app/program", "")
	s.put(t, "came/app/text", "")
	s.put(t, "far", "")
	came, far := filepath.Join(s.dir, "came"), filepath.Join(s.dir, "far")
	for file, mode := range map[string]os.FileMode{came + "/app/program": 0o777 | os.ModeSetuid, came + "/app/text": 0o666, came + "/app": 0o777 | os.ModeSticky, far: 0o777} {
		if err := os.Chmod(file, mode); err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(os.Symlink(far, came+"/app/link"), belongs(came)); err != nil {
		t.Fatal(err)
	}
	for file, want := range map[string]os.FileMode{came + "/app/program": 0o755, came + "/app/text": 0o644, came + "/app": 0o755 | os.ModeDir, far: 0o777} {
		if is, err := os.Stat(file); err != nil || is.Mode() != want {
			t.Errorf("%s is %v: %v", file, is.Mode(), err)
		}
	}
}

func TestNeverAnOlderOne(t *testing.T) {
	t.Parallel()
	s := newShop(t)
	s.offer("0.1.23", says("0.1.23"))
	for _, own := range []string{"0.1.23", "0.1.24", "1.0.0"} {
		if n, err := s.look(t.Context(), number3(own)); n != nil || err != nil {
			t.Error(own, n, err)
		}
	}
	if slices.ContainsFunc(s.paths(), func(path string) bool { return !strings.HasPrefix(path, "/latest/") }) {
		t.Error("it has asked for more:", s.paths())
	}
}

// Each of these ends with nothing changed. What can be different in an hour is asked again soon, and what we would have to
// repair first is not.
func TestWhatIsNotOursIsRefused(t *testing.T) {
	t.Parallel()
	const own, want = "0.1.22", "0.1.23"
	for name, one := range map[string]struct {
		do     func(t *testing.T, s *shop)
		no     string
		isLong bool // the next try is in a day
	}{
		"a byte is another one": {func(t *testing.T, s *shop) {
			s.put(t, "kit/said", saidChanged)
			s.put(t, "kit/code", "1")
		}, "macOS says: Status: package is invalid (checksum did not verify)", true},
		"a package without an end": {func(_ *testing.T, s *shop) { s.files["/v"+want+"/"+packageName] = make([]byte, mostPackage+1) }, "its package is too long", true},
		// Apple has not seen it yet, or we have taken it back.
		"no package yet": {func(_ *testing.T, s *shop) { delete(s.files, "/v"+want+"/"+packageName) }, "answers 404 for /v0.1.23/iogrid-vpn.pkg", false},
		"another signature": {func(t *testing.T, s *shop) {
			_, other := newKey(t)
			s.files["/v"+want+"/"+listName+".sig"] = []byte(signed(other, string(s.files["/v"+want+"/"+listName])))
		}, "its list is not signed by us", true},
		"not signed yet": {func(_ *testing.T, s *shop) { delete(s.files, "/v"+want+"/"+listName+".sig") }, "answers 404 for /v0.1.23/iogridd.json.sig", false},
		"an older version under a newer name": {func(_ *testing.T, s *shop) {
			s.sell("0.1.21", says("0.1.21"))
			for _, file := range []string{listName, listName + ".sig", packageName} {
				s.files["/v"+want+"/"+file] = s.files["/v0.1.21/"+file]
			}
			s.files["/latest/"+listName] = []byte(`{"version":"0.1.23"}`)
		}, "its list is that of 0.1.21", true},
		"an older program in our package": {func(_ *testing.T, s *shop) { s.sell(want, says("0.1.21")) }, "there is another version in it: 0.1.21", true},
		"it does not run": {func(_ *testing.T, s *shop) {
			its := says(want)
			its[nextOne] = "#!/bin/sh\necho no such processor >&2\nexit 1\n"
			s.sell(want, its)
		}, "it does not run on this computer: no such processor", true},
		"a list without an end": {func(_ *testing.T, s *shop) { s.files["/v"+want+"/"+listName] = make([]byte, mostList+1) }, "its list is too long", true},
		"no number":             {func(_ *testing.T, s *shop) { s.files["/latest/"+listName] = []byte(`{"version":"new"}`) }, "the newest version has no number", false},
		"no list":               {func(_ *testing.T, s *shop) { s.files = nil }, "answers 404 for /latest/iogridd.json", false},
		"a package of another team": {func(t *testing.T, s *shop) {
			s.put(t, "kit/said", strings.ReplaceAll(saidOurs, shopTeam, "ZZZZZ99999"))
		}, "the package is not signed by us. macOS says: Status: signed by", true},
		"without a ticket": {func(t *testing.T, s *shop) { s.put(t, "kit/said", saidUnseen) }, "the package is not signed by us", true},
		"without a signature": {func(t *testing.T, s *shop) {
			s.put(t, "kit/said", saidNone)
			s.put(t, "kit/code", "1")
		}, "the package is not signed by us. macOS says: Status: no signature", true},
		// The words alone are not enough.
		"macOS says no with the right words": {func(t *testing.T, s *shop) { s.put(t, "kit/code", "1") }, "the package is not signed by us", true},
		"the program of somebody else":       {func(t *testing.T, s *shop) { s.put(t, "kit/strange", "io.iogrid.vpn") }, "io.iogrid.vpn in it is not signed by us", true},
		"the app of somebody else":           {func(t *testing.T, s *shop) { s.put(t, "kit/strange", "iogridd.app") }, "org.iogrid.statusbar in it is not signed by us", true},
		"no pkgutil":                         {func(t *testing.T, s *shop) { s.put(t, "kit/pkgutil", "#!/no/such/shell\n") }, "macOS did not say whose the package is", false},
		"it does not unpack":                 {func(t *testing.T, s *shop) { s.kitFails(t) }, "it was not unpacked: no room", false},
		"a full disk": {func(_ *testing.T, s *shop) {
			s.free = func(string) (uint64, error) { return needed - 1, nil }
		}, "the disk is full", false},
		"no keys": {func(_ *testing.T, s *shop) { s.keys = nil }, "its list is not signed by us", true},
		"no team": {func(_ *testing.T, s *shop) { s.team = "" }, "the package is not signed by us", true},
	} {
		t.Run(name, func(t *testing.T) {
			s := newShop(t)
			s.offer(want, says(want))
			s.mu.Lock()
			one.do(t, s)
			s.mu.Unlock()
			n, err := s.look(t.Context(), number3(own))
			if n != nil || err == nil || !strings.Contains(err.Error(), one.no) {
				t.Fatalf("%v: %v", n, err)
			}
			if no := notOurs(""); errors.As(err, &no) != one.isLong {
				t.Error("when it asks again:", err)
			}
			if strings.Contains(err.Error(), "127.0.0.1") {
				t.Error("there is an address in the log:", err)
			}
		})
	}
}

func (s *shop) kitFails(t *testing.T) {
	s.put(t, "kit/pkgutil", "#!/bin/sh\n[ \"$1\" != --expand-full ] || { echo no room >&2; exit 1; }\ncat \"$(dirname \"$0\")/said\"\n")
}

func TestNoInternet(t *testing.T) {
	t.Parallel()
	s := newShop(t)
	s.from = "http://127.0.0.1:1"
	if n, err := s.look(t.Context(), number3("0.1.22")); n != nil || !errors.Is(err, errNoVersions) {
		t.Error(n, err)
	}
}

// From https nobody can lead it to somewhere that has no lock.
func TestItIsNotLedAway(t *testing.T) {
	t.Parallel()
	plain := newShop(t)
	plain.offer("0.1.23", says("0.1.23"))
	locked := httptest.NewTLSServer(http.RedirectHandler(plain.from+"/latest/"+listName, http.StatusFound))
	t.Cleanup(locked.Close)
	s := newShop(t)
	s.from = locked.URL
	s.web.Transport = locked.Client().Transport
	if n, err := s.look(t.Context(), number3("0.1.22")); n != nil || !errors.Is(err, errNoVersions) {
		t.Error(n, err)
	}
	if there := plain.paths(); len(there) > 0 {
		t.Error("it has asked there:", there)
	}
}

// Where the whole ioGrid is too, its updater decides, and the VPN follows it.
func TestBesideTheWholeIoGrid(t *testing.T) {
	t.Parallel()
	for name, one := range map[string]struct {
		said, no, want string
	}{
		"it has the next one":  {`{"say":"a line before"}` + "\n" + `{"ok":true,"machine":{"version":"0.1.23","reached":true,"up":900,"new":1}}`, "", "0.1.23"},
		"it has this one":      {`{"ok":true,"machine":{"version":"0.1.22","reached":true,"up":90000}}`, "", ""},
		"it has only begun":    {`{"ok":true,"machine":{"version":"0.1.23","reached":true,"up":899}}`, "the whole ioGrid has only begun", ""},
		"it reaches nobody":    {`{"ok":true,"machine":{"version":"0.1.23","reached":false,"up":900}}`, "the whole ioGrid has only begun", ""},
		"it refuses":           {`{"ok":false,"why":"no"}`, "the whole ioGrid does not say which version it has", ""},
		"it says nothing":      {"", "the whole ioGrid does not say which version it has", ""},
		"it is in no account":  {`{"ok":true,"code":4,"machine":{"version":"0.1.22","reached":false,"up":90000}}`, "", "0.1.24"},
		"it is cut off":        {`{"ok":true,"code":3,"machine":{"version":"0.1.23","reached":false,"up":90000}}`, "the whole ioGrid has only begun", ""},
		"it says another name": {`{"ok":true,"machine":{"version":"new","reached":true,"up":900}}`, "the whole ioGrid does not say which version it has", ""},
	} {
		t.Run(name, func(t *testing.T) {
			s := newShop(t)
			s.offer("0.1.23", says("0.1.23"))
			s.offer("0.1.24", says("0.1.24")) // the newest, and nobody asks for it
			s.put(t, "whole", "")
			l, err := net.Listen("unix", s.places.daemon)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = l.Close() }()
			go func() {
				c, err := l.Accept()
				if err != nil {
					return
				}
				b := make([]byte, 100)
				n, _ := c.Read(b)
				if string(b[:n]) == `{"cmd":"status"}`+"\n" {
					_, _ = io.WriteString(c, one.said+"\n")
				}
				_ = c.Close()
			}()
			n, err := s.look(t.Context(), number3("0.1.22"))
			if one.no != "" && (err == nil || err.Error() != one.no) || one.no == "" && err != nil {
				t.Error(err)
			}
			if (n != nil) != (one.want != "") || n != nil && n.version.String() != one.want {
				t.Error(n)
			}
			if slices.Contains(s.paths(), "/latest/"+listName) != (one.want == "0.1.24") {
				t.Error("it has looked for itself")
			}
		})
	}
	t.Run("it does not run", func(t *testing.T) {
		s := newShop(t)
		s.offer("0.1.23", says("0.1.23"))
		s.put(t, "whole", "")
		if n, err := s.look(t.Context(), number3("0.1.22")); n != nil || err == nil {
			t.Error(n, err)
		}
	})
}

func TestTheAppBesideTheProgram(t *testing.T) {
	t.Parallel()
	const info = "/Contents/Info.plist"
	own := number3("0.1.23")
	ready := func(t *testing.T) *shop {
		s := newShop(t)
		s.put(t, "service/update/"+nextApp+info, "0.1.23")
		return s
	}
	t.Run("thrown away", func(t *testing.T) {
		s := ready(t)
		if err := s.putApp(own); err != nil || s.has(t, "iogridd.app"+info) != "" || s.shown != 0 {
			t.Error("it is back:", err)
		}
	})
	for _, is := range []string{"0.1.23", "0.2.0"} {
		t.Run("the whole ioGrid has brought "+is, func(t *testing.T) {
			s := ready(t)
			s.put(t, "iogridd.app"+info, is)
			if err := s.putApp(own); err != nil || s.has(t, "iogridd.app"+info) != is || s.shown != 0 {
				t.Error("it was replaced:", err)
			}
		})
	}
	t.Run("cut off in the middle", func(t *testing.T) {
		s := ready(t)
		s.put(t, "service/update/"+lastApp+info, "0.1.22")
		if err := s.putApp(own); err != nil || s.has(t, "iogridd.app"+info) != "0.1.23" {
			t.Error("no app:", err)
		}
	})
	t.Run("the new one cannot come", func(t *testing.T) {
		s := newShop(t)
		s.put(t, "iogridd.app"+info, "0.1.22")
		if err := s.putApp(own); err == nil || s.has(t, "iogridd.app"+info) != "0.1.22" || s.shown != 0 {
			t.Error("the old one is not back:", err)
		}
	})
	t.Run("a link of somebody", func(t *testing.T) {
		s := ready(t)
		s.put(t, "far"+info, "0.1.1")
		if err := os.Symlink(filepath.Join(s.dir, "far"), s.places.app); err != nil {
			t.Fatal(err)
		}
		if err := s.putApp(own); err != nil || s.has(t, "iogridd.app"+info) != "0.1.23" || s.has(t, "far"+info) != "0.1.1" {
			t.Error("it has followed the link:", err)
		}
	})
}

// What macOS lets nobody remove, is here what nobody can write into.
func TestALockedFileInTheAppStopsNothing(t *testing.T) {
	t.Parallel()
	s := newShop(t)
	s.put(t, "kit/chflags", "#!/bin/sh\n[ \"$1\" = -R ] && chmod -R u+w \"$3\"\n")
	s.put(t, "iogridd.app/Contents/Info.plist", "0.1.22")
	for _, version := range []string{"0.1.23", "0.1.24"} {
		s.put(t, "iogridd.app/Contents/locked/file", "")
		if err := os.Chmod(filepath.Join(s.dir, "iogridd.app/Contents/locked"), 0o555); err != nil {
			t.Fatal(err)
		}
		s.offer(version, says(version))
		n, err := s.look(t.Context(), number3("0.1.22"))
		if err != nil || n == nil {
			t.Fatal(version, n, err)
		}
		if err := s.settle(n.version); err != nil || s.has(t, "iogridd.app/Contents/Info.plist") != version {
			t.Error(version, "is not there:", err)
		}
		// For the second one it still lies there: the service was ended before it could clear up.
		if version == "0.1.24" {
			s.clear()
			if _, err := os.Stat(s.folder); err == nil {
				t.Error("the app of before lies around")
			}
		}
	}
}

// Not everybody asks at once, and nobody asks without an end.
func TestWhenItLooks(t *testing.T) {
	t.Parallel()
	const often = 4 * time.Hour
	m, err := remember(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	e := &Engine{memory: m}
	if e.isTime(often) {
		t.Error("it looks when it has only begun")
	}
	first := e.memory.Look
	if in := time.Until(first); in < -time.Second || in > often {
		t.Error("the first look is in", in)
	}
	if e.isTime(often); !e.memory.Look.Equal(first) {
		t.Error("it puts it off each time")
	}
	e.memory.Look = wall().Add(-time.Second)
	if !e.isTime(often) {
		t.Error("it does not look")
	}
	if in := time.Until(e.memory.Look); in < often/2-time.Second || in > often*3/2 {
		t.Error("the next look is in", in)
	}
	if kept, err := remember(m.file); err != nil || !kept.Look.Equal(m.Look) {
		t.Error("after a restart it would look at once", err)
	}
	e.lookIn(day)
	if e.isTime(often) {
		t.Error("a day is not over")
	}
	// The clock of the computer was wrong.
	e.memory.Look = wall().Add(1000 * day)
	if e.isTime(often) || time.Until(e.memory.Look) > often {
		t.Error("it waits for", e.memory.Look)
	}
}

func TestHearKnowsNoExitCode(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if _, code := hear(ctx, "/bin/sleep", "5"); code != -1 {
		t.Error(code)
	}
	if _, code := hear(t.Context(), "/no/such/program"); code != -1 {
		t.Error(code)
	}
}
