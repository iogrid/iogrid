package earn

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"os/user"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

const person = 4242

// made is a computer that is none: its files lie in a folder, and its commands do what the real ones would.
type made struct {
	*system
	t        *testing.T
	d        *answers
	lines    []string          // what was run
	has      map[string]bool   // packages
	half     map[string]string // and those that a fall of the power has left, with the word of dpkg for it
	isEmpty  bool              // the same with rpm, which says that all is there
	fails    map[string]string // a piece of a command, and what it says then
	isOnce   bool              // it fails only the first time
	accounts bool
	before   func(line string)
}

func prepare(t *testing.T, files ...string) *made {
	m := &made{t: t, has: map[string]bool{}, half: map[string]string{}, fails: map[string]string{}}
	m.system = &system{root: t.TempDir(), pause: time.Millisecond, patience: patience{50 * time.Millisecond, 200 * time.Millisecond}}
	m.run = m.does
	m.daemon = Daemon{short(t)}
	for _, one := range append([]string{"/run/systemd/system/x", "/sys/fs/cgroup/cgroup.controllers", "/usr/bin/apt-get",
		"/var/lib/dpkg/info/iogrid-vpn.list"}, files...) {
		m.lay(one, "")
	}
	m.lay(came+"/iogrid.sources", "Types: deb\nURIs: https://packages.example/latest\nSuites: ./\n")
	return m
}

func prepareDNF(t *testing.T, files ...string) *made {
	m := prepare(t, files...)
	_ = os.RemoveAll(m.at("/var/lib/dpkg"))
	m.lay("/usr/bin/dnf", "")
	m.lay("/usr/bin/rpm", "")
	m.lay(came+"/iogrid.repo", "[iogrid]\nname=ioGrid\nbaseurl=https://packages.example/latest\n")
	m.lay(came+"/iogrid.asc", "the key")
	return m
}

func (m *made) lay(file, text string) {
	m.t.Helper()
	if err := os.MkdirAll(filepath.Dir(m.at(file)), 0o755); err != nil {
		m.t.Fatal(err)
	}
	if err := os.WriteFile(m.at(file), []byte(text), 0o600); err != nil {
		m.t.Fatal(err)
	}
}

var errFailed = errors.New("exit status 1")

func (m *made) does(ctx context.Context, heard func(string), line ...string) (string, error) {
	all := strings.Join(line, " ")
	m.lines = append(m.lines, all)
	if m.before != nil {
		m.before(all)
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	for piece, says := range m.fails {
		if strings.Contains(all, piece) {
			if m.isOnce {
				delete(m.fails, piece)
			}
			return says, errFailed
		}
	}
	if heard == nil {
		heard = func(string) {}
	}
	last := line[len(line)-1]
	switch {
	case line[0] == "dpkg-query":
		if state := m.half[last]; state != "" {
			return state, nil
		}
		if !m.has[last] {
			return "", errFailed
		}
		return "installed", nil
	case line[0] == "apt-get" && slices.Contains(line, "install") && len(m.half) > 0:
		return "E: The package iogrid-programs needs to be reinstalled, but I can't find an archive for it.", errFailed
	case line[0] == "rpm" && line[1] == "-q":
		if !m.has[last] {
			return "", errFailed
		}
	case line[0] == "getent":
		if !m.accounts {
			return "", errFailed
		}
	case line[0] == "useradd":
		m.accounts = true
	case line[0] == "userdel":
		m.accounts = false
	case strings.Contains(all, "--download"):
		heard("dlstatus:1:50.0000:Retrieving file 1 of 2")
	case line[0] != "dpkg" && slices.Contains(line, "install"):
		heard("pmstatus:iogrid:50.0000:Unpacking iogrid")
		if line[0] == "dnf" && m.has["iogrid"] && m.has["iogrid-programs"] {
			return "Nothing to do.", nil
		}
		for _, name := range names {
			m.has[name] = true
		}
		m.lay(units+service, "")
		m.lay(units+place, "")
		m.lay(placeTools, "")
	case strings.Contains(all, "systemctl enable") && m.isEmpty:
		return "", errFailed
	case strings.Contains(all, "systemctl enable"):
		m.lay(wanted+service, "")
		m.lay(wanted+place, "")
		m.lay(placeSocket, "")
		if m.d == nil {
			m.d = listen(m.t, m.daemon.Socket, isOn)
		}
	case line[0] == "dpkg" && slices.Contains(line, "--purge"), line[0] == "rpm" && line[1] == "-e":
		if len(m.half) > 0 && !slices.Contains(line, "--force-remove-reinstreq") {
			return "Package is in a very bad inconsistent state", errFailed
		}
		for _, name := range line[2:] {
			delete(m.has, name)
			delete(m.half, name)
		}
		if !m.has["iogrid"] {
			m.isEmpty = false
			_ = os.Remove(m.at(units + service))
			_ = os.Remove(m.at(units + place))
		}
		if !m.has["iogrid-programs"] {
			_ = os.Remove(m.at(placeTools))
		}
	}
	return "", nil
}

func (m *made) did(piece string) bool {
	return slices.ContainsFunc(m.lines, func(line string) bool { return strings.Contains(line, piece) })
}

func (m *made) noted() (a added) {
	m.t.Helper()
	a, err := m.readNote()
	if err != nil {
		m.t.Fatal(err)
	}
	return a
}

func (m *made) text(file string) string {
	b, _ := os.ReadFile(m.at(file))
	return string(b)
}

func quiet(Step) {}

// What is not noted stays for ever, and nobody knows why it is there. What is noted too early is taken away from somebody who
// has brought it himself.
func TestNotesJustBeforeItAdds(t *testing.T) {
	m := prepare(t)
	entry := added{Files: []string{aptEntry}}
	coming := added{Files: entry.Files, Packages: names, Halfway: true}
	all := added{Files: []string{aptEntry, installedBy}, Packages: names, Folders: keeps, Services: []string{place, service}, Account: true}
	seen := 0
	m.before = func(line string) {
		for piece, want := range map[string]added{" update ": entry, "--download-only": entry, "--no-download": coming, "useradd": all, "systemctl enable": all} {
			if strings.Contains(line, piece) {
				seen++
				if a := m.noted(); !reflect.DeepEqual(a, want) {
					t.Errorf("before %q there is %+v", line, a)
				}
			}
		}
	}
	defer func() {
		if seen != 5 {
			t.Errorf("%d of 5", seen)
		}
	}()
	var steps []Step
	now, err := m.add(t.Context(), Programs, person, forward(func(s Step) { steps = append(steps, s) }))
	if err != nil || now.Part(Programs).State != "on" {
		t.Fatal(now, err)
	}
	if m.text(installedBy) != strconv.Itoa(person)+"\n" {
		t.Errorf("who may switch it: %q", m.text(installedBy))
	}
	if !strings.Contains(m.text(aptEntry), "packages.example") {
		t.Error("no way to our repository")
	}
	if heard := m.d.all(); !slices.Contains(heard, `{"cmd":"switch","module":"programs","on":true}`+"\n") {
		t.Errorf("nobody has switched it on: %q", heard)
	}
	want := []Step{{Listing, 0, ""}, {Fetching, 5, ""}, {Fetching, 37, ""}, {Installing, 70, ""}, {Installing, 82, ""}, {Starting, 95, ""}}
	if !slices.Equal(steps, want) {
		t.Errorf("the bar: %v", steps)
	}
	if info, err := os.Stat(m.at(note)); err != nil || info.Mode().Perm() != 0o600 {
		t.Error(info, err)
	}
}

func TestTakesAwayWhatItHasAdded(t *testing.T) {
	m := prepare(t)
	if _, err := m.add(t.Context(), Programs, person, quiet); err != nil {
		t.Fatal(err)
	}
	m.lay(keeps[0]+"/state", "")
	if err := m.remove(t.Context(), person, quiet); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(m.d.all(), `{"cmd":"switch","module":"programs","on":false}`+"\n") || !m.did("systemctl disable --quiet --now iogridd.service iogrid-programs.service") {
		t.Errorf("it runs still: %q", m.lines)
	}
	for _, one := range []string{aptEntry, installedBy, keeps[0], keeps[1], note} {
		if m.isThere(one) {
			t.Error("there is still ", one)
		}
	}
	if len(m.has) != 0 || m.accounts {
		t.Error(m.has, m.accounts)
	}
	if m.isThere("/etc/apt") == false {
		t.Error("a folder of the system is gone")
	}
	// Twice does no harm.
	m.lines = nil
	if err := m.remove(t.Context(), person, quiet); err != nil || m.lines != nil {
		t.Error(err, m.lines)
	}
}

// Somebody has had the package, its account and its entry before.
func TestLeavesWhatWasThere(t *testing.T) {
	m := prepare(t, wanted+service, keeps[0]+"/state", installedBy)
	m.lay("/etc/apt/sources.list.d/mine.list", "# deb https://old.example/latest ./\ndeb https://packages.example/latest ./\n")
	m.has["iogrid"], m.accounts = true, true
	if _, err := m.add(t.Context(), Programs, person, quiet); err != nil {
		t.Fatal(err)
	}
	if !m.did("Dir::Etc::sourcelist=" + m.at("/etc/apt/sources.list.d/mine.list")) {
		t.Errorf("not by the entry that is there: %q", m.lines)
	}
	if err := m.remove(t.Context(), person, quiet); err != nil {
		t.Fatal(err)
	}
	for _, one := range []string{"/etc/apt/sources.list.d/mine.list", keeps[0] + "/state", installedBy} {
		if !m.isThere(one) {
			t.Error("gone is ", one)
		}
	}
	if !m.has["iogrid"] || m.has["iogrid-programs"] || !m.accounts || m.did("disable --quiet --now iogridd.service") || !m.did("disable --quiet --now iogrid-programs.service") {
		t.Errorf("%v, %v, %q", m.has, m.accounts, m.lines)
	}
}

// Only words that stand here are ever taken away, whatever has got into the note.
func TestTheNoteIsNoOrder(t *testing.T) {
	m := prepare(t, "/etc/passwd")
	text, _ := json.Marshal(added{Packages: []string{"coreutils"}, Folders: []string{"/etc", "/"}, Services: []string{"dbus.service"}})
	m.lay(note, string(text))
	m.has["coreutils"] = true
	if err := m.remove(t.Context(), person, quiet); err != nil || !m.has["coreutils"] || !m.isThere("/etc/passwd") || m.did("dbus") {
		t.Error(err, m.has, m.lines)
	}
}

func TestWhatFailsLeavesNothing(t *testing.T) {
	for fails, want := range map[string]Problem{
		"E: Failed to fetch https://packages.example: Could not resolve":                                                                                     Offline,
		"W: GPG error: The following signatures couldn't be verified because the public key is not available: NO_PUBKEY 1\nE: The repository is not signed.": NotSigned,
		"E: You don't have enough free space in /var/cache/apt/archives/.":                                                                                   NoRoom,
	} {
		m := prepare(t)
		m.fails["apt-get"] = fails
		if _, err := m.add(t.Context(), Programs, person, quiet); !errors.Is(err, want) {
			t.Errorf("%q: %v", fails, err)
		}
		if m.did("--no-download") || m.did("systemctl") || m.accounts {
			t.Errorf("it went on: %q", m.lines)
		}
		if m.isThere(note) || m.isThere(aptEntry) {
			t.Errorf("there is still %q, %q", m.text(note), m.text(aptEntry))
		}
		m.fails = map[string]string{}
		if _, err := m.add(t.Context(), Programs, person, quiet); err != nil {
			t.Fatal(err)
		}
		if a := m.noted(); !slices.Equal(a.Packages, names) || !slices.Contains(a.Files, aptEntry) {
			t.Errorf("the second time: %+v", a)
		}
	}
	// The packages are there, and the rest does not come.
	m := prepare(t)
	m.fails["useradd"] = "no"
	if _, err := m.add(t.Context(), Programs, person, quiet); err == nil {
		t.Fatal("it did not notice")
	}
	if a := m.noted(); !reflect.DeepEqual(a, added{Packages: names, Files: []string{aptEntry}, Folders: []string{}, Services: []string{}}) {
		t.Errorf("%+v", a)
	}
}

// his sets ioGrid up in his own way.
func (m *made) his(more ...string) {
	m.t.Helper()
	m.has["iogrid"], m.accounts = true, true
	for _, one := range append(more, aptEntry, keeps[0]+"/identity.json") {
		m.lay(one, "his")
	}
}

func (m *made) leavesHis() {
	m.t.Helper()
	if !m.has["iogrid"] || !m.accounts || m.text(keeps[0]+"/identity.json") != "his" || m.text(aptEntry) != "his" {
		m.t.Errorf("gone is something of his: %v, %v, %q, %q; %q", m.has, m.accounts, m.text(keeps[0]+"/identity.json"), m.text(aptEntry), m.lines)
	}
}

// The network was away, or he has thought better of it. Then he sets ioGrid up himself.
func TestWhatHeBringsLaterIsHis(t *testing.T) {
	failed := func(t *testing.T) *made {
		m := prepare(t)
		m.fails["--download-only"] = "E: Failed to fetch https://packages.example: Could not resolve"
		if _, err := m.add(t.Context(), Programs, person, quiet); !errors.Is(err, Offline) {
			t.Fatal(err)
		}
		m.fails = map[string]string{}
		return m
	}
	m := failed(t)
	m.his("/etc/systemd/system/" + service)
	if err := m.remove(t.Context(), person, quiet); err != nil {
		t.Error(err)
	}
	m.leavesHis()

	m = failed(t)
	m.his(units + service)
	if _, err := m.add(t.Context(), Programs, person, quiet); err != nil {
		t.Fatal(err)
	}
	if err := m.remove(t.Context(), person, quiet); err != nil || m.has["iogrid-programs"] {
		t.Error(err, m.has)
	}
	m.leavesHis()

	// It is broken off just when it looks at what is there.
	for _, look := range []string{"dpkg-query", "getent"} {
		m = prepare(t)
		m.his(units + service)
		ctx, stop := context.WithCancel(t.Context())
		m.before = func(line string) {
			if strings.HasPrefix(line, look) {
				stop()
			}
		}
		if _, err := m.add(ctx, Programs, person, quiet); !errors.Is(err, context.Canceled) {
			t.Errorf("%v, %q", err, m.lines)
		}
		if err := m.remove(t.Context(), person, quiet); err != nil || m.has["iogrid-programs"] {
			t.Error(err, m.has)
		}
		m.leavesHis()
	}
}

// He has one of his own by now, beside what was added. Both would lose by it.
func TestTakesNothingAwayBesideAnotherIogrid(t *testing.T) {
	m := prepare(t)
	if _, err := m.add(t.Context(), Programs, person, quiet); err != nil {
		t.Fatal(err)
	}
	before := m.noted()
	m.his("/etc/systemd/system/" + service)
	m.lines = nil
	if err := m.remove(t.Context(), person, quiet); !errors.Is(err, OtherIogrid) || m.lines != nil || !reflect.DeepEqual(before, m.noted()) {
		t.Errorf("%v, %q, %+v", err, m.lines, m.noted())
	}
	m.leavesHis()
	if err := os.Remove(m.at("/etc/systemd/system/" + service)); err != nil {
		t.Fatal(err)
	}
	if err := m.remove(t.Context(), person, quiet); err != nil || len(m.has) != 0 {
		t.Error(err, m.has)
	}
}

// falls lets the power go when that command runs, and leaves what it does then.
func (m *made) falls(during string, leaves func()) {
	m.t.Helper()
	defer func() {
		if recover() != during {
			m.t.Error("the power did not go")
		}
		m.before = nil
		_ = os.Remove(m.at(placeSocket))
		if m.d != nil {
			m.d.set("")
			_ = os.Remove(m.daemon.Socket)
			m.d = nil
		}
	}()
	m.before = func(line string) {
		if strings.Contains(line, during) {
			leaves()
			panic(during)
		}
	}
	_, _ = m.add(context.Background(), Programs, person, quiet)
}

func TestThePowerGoesWhileItInstalls(t *testing.T) {
	half := func(m *made) {
		m.half["iogrid"], m.half["iogrid-programs"] = "unpacked", "half-installed"
		m.lay(units+service, "")
		m.lay(units+place, "")
	}
	empty := func(m *made) { // and rpm says that both are installed
		m.has["iogrid"], m.has["iogrid-programs"], m.isEmpty = true, true, true
		for _, file := range []string{units + service, units + place, placeTools} {
			m.lay(file, "")
		}
	}
	for name, one := range map[string]struct {
		system func(*testing.T, ...string) *made
		during string
		leaves func(*made)
	}{
		"apt": {prepare, "--no-download", half},
		"dnf": {prepareDNF, "dnf -y install --setopt=install_weak_deps=0", empty},
	} {
		t.Run(name, func(t *testing.T) {
			m := one.system(t)
			m.falls(one.during, func() { one.leaves(m) })
			if err := m.remove(t.Context(), person, quiet); err != nil || len(m.has)+len(m.half) != 0 || m.isThere(note) || m.isThere(units+service) {
				t.Errorf("taken away: %v; %v, %v, %s", err, m.has, m.half, m.text(note))
			}

			m = one.system(t)
			m.falls(one.during, func() { one.leaves(m) })
			if now, err := m.add(t.Context(), Programs, person, quiet); err != nil || now.Part(Programs).State != "on" || len(m.half) != 0 || m.isEmpty {
				t.Errorf("on again: %v, %v; %v, %q", now, err, m.half, m.lines)
			}
			if a := m.noted(); a.Halfway || !slices.Equal(a.Packages, names) {
				t.Errorf("%+v", a)
			}

			// An update of it: what the computer is for ioGrid stays.
			m.lay(keeps[0]+"/identity.json", "ours")
			m.d.set(`{"ok":false,"error":"this iogridd does not know that"}` + "\n")
			m.falls(one.during, func() { one.leaves(m) })
			if _, err := m.add(t.Context(), Programs, person, quiet); err != nil || m.text(keeps[0]+"/identity.json") != "ours" {
				t.Errorf("after an update: %v, %q", err, m.lines)
			}
			if err := m.remove(t.Context(), person, quiet); err != nil || m.isThere(keeps[0]) || m.accounts || m.isThere(note) {
				t.Errorf("taken away at last: %v, %v, %s", err, m.accounts, m.text(note))
			}
		})
	}
}

// Somebody had the package "iogrid" before, and the power goes while "on" brings its newer version: what is there in half stays that
// person's. The real apt puts it right with the next installation, which the computer of these tests refuses.
func TestThePowerGoesWhileItRenewsWhatWasThere(t *testing.T) {
	for _, state := range []string{"half-installed", "unpacked", "half-configured"} {
		t.Run(state, func(t *testing.T) {
			m := prepare(t, installedBy)
			m.has["iogrid"], m.accounts = true, true
			m.falls("--no-download", func() {
				delete(m.has, "iogrid")
				m.half["iogrid"] = state
			})
			m.run = func(ctx context.Context, heard func(string), line ...string) (string, error) {
				if line[0] != "apt-get" || m.half["iogrid"] == "" {
					return m.does(ctx, heard, line...)
				}
				delete(m.half, "iogrid")
				if !slices.Contains(line, "--no-download") {
					defer func() { m.half["iogrid"] = state }()
				}
				return m.does(ctx, heard, line...)
			}
			if _, err := m.add(t.Context(), Programs, person, quiet); err != nil {
				t.Fatal(err)
			}
			if a := m.noted(); !slices.Equal(a.Packages, []string{"iogrid-programs"}) {
				t.Errorf("noted as ours: %v", a.Packages)
			}
			if err := m.remove(t.Context(), person, quiet); err != nil || !m.has["iogrid"] || m.has["iogrid-programs"] || !m.accounts || !m.isThere(installedBy) {
				t.Errorf("taken away: %v; %v, %v, %q", err, m.has, m.accounts, m.lines)
			}
		})
	}
}

// Nothing runs: then nothing says "on", and it does not try for ever in the background.
func TestDoesNotComeUp(t *testing.T) {
	m := prepare(t)
	m.before = func(line string) {
		if strings.Contains(line, "systemctl enable") {
			_ = os.Remove(m.at(placeTools)) // so that nothing is ready
		}
	}
	now, err := m.add(t.Context(), Programs, person, quiet)
	if !errors.Is(err, Broken) || now.Parts != nil || !m.did("systemctl disable") {
		t.Errorf("%+v, %v, %q", now, err, m.lines)
	}
	if err := m.remove(t.Context(), person, quiet); err != nil || len(m.has) != 0 {
		t.Error(err, m.has)
	}
}

func TestRepairsAnOldProgram(t *testing.T) {
	m := prepare(t, units+service, units+place, placeTools, placeSocket)
	m.has["iogrid"], m.has["iogrid-programs"] = true, true
	m.d = listen(t, m.daemon.Socket, `{"ok":false,"error":"this iogridd does not know that"}`+"\n")
	m.before = func(line string) {
		if strings.Contains(line, "--no-download") {
			m.d.set(isOn)
		}
	}
	if now, err := m.add(t.Context(), Programs, person, quiet); err != nil || now.Part(Programs).State != "on" {
		t.Error(now, err)
	}
	// The next time a switch is enough, and no network.
	m.lines = nil
	if _, err := m.add(t.Context(), Programs, person, quiet); err != nil || m.did("apt-get") {
		t.Error(err, m.lines)
	}
	if a := m.noted(); a.Packages != nil {
		t.Error("it would take away what was there: ", a.Packages)
	}
}

func TestLeavesAnotherIogridAlone(t *testing.T) {
	me, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	id, _ := strconv.Atoi(me.Uid)
	for _, file := range []string{"/etc/systemd/system/iogridd.service", me.HomeDir + "/.config/systemd/user/iogridd.service"} {
		m := prepare(t, file)
		if _, err := m.add(t.Context(), Programs, id, quiet); !errors.Is(err, OtherIogrid) || m.lines != nil || m.isThere(note) {
			t.Errorf("%s: %v, %q", file, err, m.lines)
		}
	}
	m := prepare(t)
	m.lay("/proc/77/comm", "iogridd\n")
	m.lay("/proc/77/cgroup", "0::/user.slice/user-1000.slice/user@1000.service/app.slice/iogridd.service\n")
	if why := m.here(0); why != OtherIogrid {
		t.Error(why)
	}
	m.lay("/proc/77/cgroup", "0::/system.slice/iogridd.service\n")
	if why := m.here(0); why != "" {
		t.Error(why)
	}
}

func TestWhatItDoesNotDo(t *testing.T) {
	m := prepare(t)
	if _, err := m.add(t.Context(), "--purge", person, quiet); !errors.Is(err, NotHere) || m.lines != nil {
		t.Error(err, m.lines)
	}
	open, err := m.alone()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.add(t.Context(), Programs, person, quiet); !errors.Is(err, Busy) || m.lines != nil {
		t.Error("two at once: ", err)
	}
	open()
	for _, gone := range []string{"/run/systemd", "/sys", came} {
		m := prepare(t)
		if err := os.RemoveAll(m.at(gone)); err != nil {
			t.Fatal(err)
		}
		if _, err := m.add(t.Context(), Programs, person, quiet); !errors.Is(err, NotHere) {
			t.Errorf("without %s: %v", gone, err)
		}
	}
	if os.Geteuid() != 0 {
		if _, err := Add(t.Context(), Programs, person, quiet); !errors.Is(err, NotAllowed) {
			t.Error(err)
		}
		if err := Remove(t.Context(), person, quiet); !errors.Is(err, NotAllowed) {
			t.Error(err)
		}
	}
}

func TestWaitsForAnotherInstallation(t *testing.T) {
	const locked = "E: Could not get lock /var/lib/dpkg/lock-frontend. It is held by process 1 (unattended-upgr)"
	m := prepare(t)
	m.fails["--no-download"], m.isOnce = locked, true
	var steps []string
	if _, err := m.add(t.Context(), Programs, person, forward(func(s Step) { steps = append(steps, s.Step) })); err != nil || !slices.Contains(steps, Waiting) {
		t.Error(err, steps)
	}
	m = prepare(t)
	m.fails["apt-get"] = locked
	if _, err := m.add(t.Context(), Programs, person, quiet); !errors.Is(err, Busy) {
		t.Error(err)
	}
	// The power has gone in the middle of an update of the system.
	m = prepare(t)
	m.fails["--no-download"], m.isOnce = "E: dpkg was interrupted, you must manually run 'dpkg --configure -a' to correct the problem.", true
	if _, err := m.add(t.Context(), Programs, person, quiet); err != nil || !m.did("dpkg --configure -a") {
		t.Error(err, m.lines)
	}
}

func TestOffWaitsForOneThatStarts(t *testing.T) {
	m := prepare(t, units+service)
	if now, err := m.off(t.Context(), Programs); err != nil || now.Parts != nil {
		t.Error("nothing runs: ", now, err)
	}
	m.lay(wanted+service, "")
	if _, err := m.off(t.Context(), Programs); !errors.Is(err, ErrNotThere) {
		t.Error("it says that it is off, and nobody has said so: ", err)
	}
	m.starts = time.Minute
	time.AfterFunc(100*time.Millisecond, func() { listen(t, m.daemon.Socket, isOn) })
	if now, err := m.off(t.Context(), Programs); err != nil || now.Parts == nil {
		t.Error(now, err)
	}
}

// Nobody begins what is not open. What somebody has on stays on, and can be put right and connected.
func TestOffered(t *testing.T) {
	const open, closed = `{"open":["programs"]}`, `{"open":[]}`
	in := func(state string) string { return strings.Replace(isOn, `"state":"on"`, `"state":"`+state+`"`, 1) }
	for name, one := range map[string]struct {
		files  []string
		daemon string // what iogridd says; empty: it is not there
		ours   string // what our service says; empty: no answer
		want   error
	}{
		"closed, nothing of it here":   {nil, "", closed, Coming},
		"closed, off":                  {nil, in("off"), closed, Coming},
		"closed, on":                   {nil, isOn, closed, nil},
		"closed, not connected":        {nil, in("needs_account"), closed, nil},
		"closed, awaited and silent":   {[]string{units + service, wanted + service}, "", closed, nil},
		"closed, a program that waits": {[]string{units + service}, "", closed, Coming},
		"open, nothing of it here":     {nil, "", open, nil},
		"open, off":                    {nil, in("off"), open, nil},
		"no answer, nothing here":      {nil, "", "", Coming},
		"no answer, off":               {nil, in("off"), "", Coming},
		"no answer, on":                {nil, isOn, "", nil},
	} {
		t.Run(name, func(t *testing.T) {
			m := prepare(t, one.files...)
			if one.daemon != "" {
				listen(t, m.daemon.Socket, one.daemon)
			}
			number := http.StatusOK
			if one.ours == "" {
				number = 0
			}
			serves(t, number, one.ours)
			if err := m.offered(t.Context(), Programs); !errors.Is(err, one.want) {
				t.Error(err)
			}
			if len(m.lines) > 0 {
				t.Error("it did something: ", m.lines)
			}
		})
	}
	serves(t, http.StatusOK, `{"open":["programs","voice"]}`)
	if err := prepare(t).offered(t.Context(), "voice"); !errors.Is(err, NotHere) {
		t.Error("open, but this program does not know it: ", err)
	}
}

// Between the old one and the new one nobody answers, and that is neither off nor broken.
func TestSettled(t *testing.T) {
	m := prepare(t, units+service, wanted+service)
	if now, err := m.settled(t.Context(), Programs); !errors.Is(err, ErrNotThere) {
		t.Error("it never comes back: ", now, err)
	}
	m.starts = time.Minute
	its := listen(t, m.daemon.Socket, strings.Replace(isOn, `"state":"on"`, `"state":"starting"`, 1))
	time.AfterFunc(50*time.Millisecond, func() { its.set("") })
	time.AfterFunc(150*time.Millisecond, func() { its.set(isOn) })
	if now, err := m.settled(t.Context(), Programs); err != nil || now.Part(Programs).State != "on" {
		t.Error(now, err)
	}
	if now, err := prepare(t, units+service).settled(t.Context(), Programs); !errors.Is(err, ErrNotThere) {
		t.Error("nothing runs, and nobody waits for it: ", now, err)
	}
}

func TestDNF(t *testing.T) {
	m := prepareDNF(t)
	if _, err := m.add(t.Context(), Programs, person, quiet); err != nil {
		t.Fatal(err)
	}
	if m.text(dnfKey) != "the key" || !strings.Contains(m.text(dnfEntry), "baseurl") || !m.did("--enablerepo=iogrid --setopt=iogrid.skip_if_unavailable=0") || m.did("apt-get") {
		t.Errorf("%q", m.lines)
	}
	if err := m.remove(t.Context(), person, quiet); err != nil || !m.did("rpm -e --allmatches iogrid iogrid-programs") || m.isThere(dnfKey) || m.isThere(dnfEntry) {
		t.Errorf("%v, %q", err, m.lines)
	}

	m = prepareDNF(t)
	m.lay("/etc/yum.repos.d/all.repo", "[one]\nbaseurl=https://one.example\n[theirs]\nname=x\nbaseurl=https://packages.example/latest\n[three]\n")
	if _, err := m.add(t.Context(), Programs, person, quiet); err != nil || !m.did("--enablerepo=theirs") || m.isThere(dnfEntry) || m.isThere(dnfKey) {
		t.Errorf("%v, %q", err, m.lines)
	}

	// dnf waits by itself and says so once.
	m = prepareDNF(t)
	m.run = func(ctx context.Context, heard func(string), line ...string) (string, error) {
		if line[0] == "dnf" {
			heard("Waiting for process with pid 12 to finish.")
			<-ctx.Done()
			return "", ctx.Err()
		}
		return m.does(ctx, heard, line...)
	}
	if _, err := m.add(t.Context(), Programs, person, quiet); !errors.Is(err, Busy) {
		t.Error(err)
	}
}

func TestReadsHowFarItIs(t *testing.T) {
	for line, want := range map[string]float64{
		"dlstatus:1:12.5000:Retrieving file 1 of 2":                 12.5,
		"pmstatus:iogrid-programs:40.0000:Unpacking iogrid (arm64)": 40,
		"Get:1 pmstatus:dpkg-exec:0.0000:Running dpkg":              0,
		"pmstatus:x:250.0:y":                                        100,
		"pmstatus:x:y":                                              -1,
		"Reading package lists... 50.5":                             -1,
	} {
		percent, ok := aptPercent(line)
		if ok != (want >= 0) || ok && percent != want {
			t.Errorf("%q: %v %v", line, percent, ok)
		}
	}
	var seen []Step
	tell := forward(func(s Step) { seen = append(seen, s) })
	for _, percent := range []float64{0, 50, 10, 50, 100} {
		bar{tell, Fetching, 5, 65}.at(percent)
	}
	bar{tell, Installing, 70, 25}.waits()
	if !slices.Equal(seen, []Step{{Fetching, 5, ""}, {Fetching, 37, ""}, {Fetching, 70, ""}, {Waiting, 70, ""}}) {
		t.Error(seen)
	}
}

func TestRuns(t *testing.T) {
	t.Setenv("LD_PRELOAD", "/nowhere.so")
	t.Setenv("APT_CONFIG", "/nowhere")
	var heard []string
	said, err := run(t.Context(), func(line string) { heard = append(heard, line) }, "env")
	if err != nil || strings.Contains(said, "nowhere") || !slices.Contains(heard, "LC_ALL=C") {
		t.Error(said, err)
	}
	if _, err := run(t.Context(), nil, "false"); err == nil {
		t.Error("it did not notice")
	}
	if _, err := run(t.Context(), nil, "iogrid-there-is-none"); err == nil {
		t.Error("it did not notice")
	}
	ctx, stop := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer stop()
	began := time.Now()
	if _, err := run(ctx, nil, "sleep", "30"); err == nil || time.Since(began) > 5*time.Second {
		t.Error(err, time.Since(began))
	}
	l := &listener{heard: func(line string) { heard = append(heard, line) }}
	heard = nil
	for _, piece := range []string{"one\ntw", "o\r", "\r\nthr", "ee"} {
		_, _ = l.Write([]byte(piece))
	}
	_, _ = l.Write(make([]byte, 3*mostSaid))
	if !slices.Equal(heard, []string{"one", "two"}) || len(l.all) != mostSaid || len(l.line) != mostSaid {
		t.Error(heard, len(l.all), len(l.line))
	}
}
