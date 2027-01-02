//go:build unix

package grow

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/iogrid/iogrid/vpn/computer"
	"github.com/iogrid/iogrid/vpn/earn"
)

// made is a Mac that is only a folder, with an iogridd that is only a socket.
type made struct {
	*Mac
	mu    sync.Mutex
	is    earn.Modules
	heard []string
	// say stands in the place of its answer.
	say     string
	answer2 map[string]string // the same for one question
	goes    int               // so often it starts again instead of an answer to a change
	runs    []string          // the commands of macOS
	steps   []Work
	open    []string
	fetch   error
	fails   string // what postinstall says when the installer fails
	forgot  int
	socket  net.Listener
}

func aMac(t *testing.T) *made {
	t.Helper()
	dir, err := os.MkdirTemp("", "g") // a socket has no room for the name of a test
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	m := &made{open: []string{"iphone", "internet"}, is: earn.Modules{Version: "0.1.25", Mine: true, Connected: true, Account: "a@example.org"}}
	for _, k := range kinds {
		m.is.Parts = append(m.is.Parts, earn.Part{ID: k.id, State: earn.StateOff, Means: []string{"What " + k.id + " means."}})
	}
	m.Mac = &Mac{
		Root: dir, Own: "0.1.25", Daemon: earn.Daemon{Socket: filepath.Join(dir, "s")}, Whole: m, Pause: time.Millisecond, Starts: 200 * time.Millisecond,
		Looks: func() Looks { return Looks{IsApple: true, MemoryGB: 16, MacOS: 26} },
		Open:  func(context.Context) []string { return m.open },
		Run:   m.command,
	}
	m.lay(t, filepath.Dir(works)+"/.keep", "")
	return m
}

func (m *made) lay(t *testing.T, name, text string) {
	t.Helper()
	file := m.at(name)
	if err := errors.Join(os.MkdirAll(filepath.Dir(file), 0o755), os.WriteFile(file, []byte(text), 0o600)); err != nil {
		t.Fatal(err)
	}
}

// installs is what the package does, and then iogridd answers.
func (m *made) installs(t *testing.T) {
	t.Helper()
	m.lay(t, label, "")
	m.lay(t, program, "")
	m.answers(t)
}

func (m *made) answers(t *testing.T) {
	t.Helper()
	l, err := net.Listen("unix", m.Daemon.Socket)
	if err != nil {
		t.Fatal(err)
	}
	m.socket = l
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			line, _ := bufio.NewReader(c).ReadString('\n')
			_, _ = io.WriteString(c, m.answers1(line))
			_ = c.Close()
		}
	}()
}

func (m *made) answers1(line string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var q struct {
		Cmd, Module string
		On, Agreed  bool
	}
	_ = json.Unmarshal([]byte(line), &q)
	if m.say != "" {
		return m.say
	}
	if its := m.answer2[q.Cmd]; its != "" {
		return its
	}
	if q.Cmd != "modules" && m.goes > 0 {
		m.goes--
		return ""
	}
	if q.Cmd == "join" {
		m.heard = append(m.heard, strings.TrimSpace(line))
		m.is.Connected, m.is.Account = true, "new@example.org"
	}
	if q.Cmd == "switch" {
		m.heard = append(m.heard, strings.TrimSpace(line))
		for i := range m.is.Parts {
			if p := &m.is.Parts[i]; p.ID == q.Module {
				p.State = map[bool]string{true: earn.StateStarting, false: earn.StateOff}[q.On]
			}
		}
	}
	text, _ := json.Marshal(map[string]any{"ok": true, "modules": m.is})
	for i := range m.is.Parts { // the next time it is up
		if p := &m.is.Parts[i]; p.State == earn.StateStarting {
			p.State = "on"
		}
	}
	return string(text) + "\n"
}

func (m *made) Fetch(_ context.Context, tell func(float64)) (string, error) {
	tell(0.5)
	m.notes()
	tell(1)
	m.notes()
	if m.fetch != nil {
		return "", m.fetch
	}
	return "/proven/iogrid.pkg", nil
}

func (m *made) Forget() error { m.forgot++; return nil }

// notes keeps what the app could read at this moment.
func (m *made) notes() {
	if w := m.work(); len(m.steps) == 0 || m.steps[len(m.steps)-1] != w {
		m.steps = append(m.steps, w)
	}
}

func (m *made) command(_ context.Context, heard func(string), command ...string) error {
	m.runs = append(m.runs, strings.Join(command, " "))
	m.notes()
	if command[0] != "/usr/sbin/installer" {
		heard("iogridd 0.1.25 (abc1234)")
		return nil
	}
	for _, line := range []string{"installer:PHASE:Preparing for installation…", "installer:%42.5", "installer:%41.0", "installer: Package name is ioGrid"} {
		heard(line)
		m.notes()
	}
	if m.fails != "" {
		_ = os.WriteFile(m.at(why), []byte(m.fails+"\n"), 0o600)
		return errors.New("exit status 1")
	}
	return nil
}

func (a Answer) part(id string) Part {
	return a.Parts[slices.IndexFunc(a.Parts, func(p Part) bool { return p.ID == id })]
}

// The app reads these names (docs/contracts/earn-computer-v1.md), and nothing of them may be null.
func TestTheAnswerHasItsNames(t *testing.T) {
	t.Parallel()
	m := aMac(t)
	text, err := json.Marshal(m.Parts(t.Context()))
	if err != nil {
		t.Fatal(err)
	}
	var is map[string]any
	_ = json.Unmarshal(text, &is)
	if got := slices.Sorted(maps.Keys(is)); !slices.Equal(got, []string{"account", "parts", "whole", "work"}) {
		t.Error(got)
	}
	first := is["parts"].([]any)[0].(map[string]any)
	if got := slices.Sorted(maps.Keys(first)); !slices.Equal(got, []string{"cannot", "disk_bytes", "download_bytes", "id", "means", "on", "open", "state", "there", "words"}) {
		t.Error(got)
	}
	if strings.Contains(string(text), "null") {
		t.Error(string(text))
	}
}

func TestAMacWithTheVPNAlone(t *testing.T) {
	t.Parallel()
	m := aMac(t)
	a := m.Parts(t.Context())
	if len(a.Parts) != 5 || a.Whole != (Whole{DownloadBytes: PackageBytes}) || a.Work != (Work{}) || a.Account != "" {
		t.Errorf("%+v", a)
	}
	p := a.part("iphone")
	if p.There || p.On || !p.Open || p.Cannot != "" || p.DownloadBytes != 69_000_000_000 || p.DiskBytes != 85_000_000_000 {
		t.Errorf("%+v", p)
	}
	if a.part("models").Open {
		t.Error("nobody can use it today")
	}
	m.Mac.Looks = func() Looks { return Looks{IsApple: true, MemoryGB: 8, MacOS: 15} }
	a = m.Parts(t.Context())
	for id, want := range map[string]string{"internet": "", "models": "", "android": "", "iphone": "It needs an Apple chip, 16 GB of memory and macOS 15.",
		"programs": "It needs an Apple chip, 8 GB of memory and macOS 26."} {
		if got := a.part(id).Cannot; got != want {
			t.Errorf("%s: %q", id, got)
		}
	}
	m.Mac.Looks = func() Looks { return Looks{MemoryGB: 64, MacOS: 26} } // of Intel
	if a = m.Parts(t.Context()); a.part("models").Cannot == "" || a.part("internet").Cannot != "" {
		t.Errorf("%+v", a)
	}
}

// What the daemon says in sentences before the yes, and what the app says before the daemon is here, is the same.
func TestTheSizesAreThoseOfTheDaemon(t *testing.T) {
	t.Parallel()
	text, err := os.ReadFile("../../web/src/content/products.ts")
	if err != nil {
		t.Fatal(err)
	}
	k := kinds[slices.IndexFunc(kinds, func(k kind) bool { return k.id == "iphone" })]
	if want := fmt.Sprintf("withoutXcode: { free: 125, taken: %d, loaded: %d }", k.disk, k.download); !strings.Contains(string(text), want) {
		t.Errorf("the website does not say %q", want)
	}
	k = kinds[slices.IndexFunc(kinds, func(k kind) bool { return k.id == "android" })]
	if want := fmt.Sprintf("android: { free: 45, taken: %d }", k.disk); !strings.Contains(string(text), want) {
		t.Errorf("the website does not say %q", want)
	}
}

func TestWhatTheDaemonSaysCounts(t *testing.T) {
	t.Parallel()
	m := aMac(t)
	m.installs(t)
	m.is.Connected, m.is.Account = false, ""
	m.is.Parts[0].Cannot = "Connect this Mac with your account first."
	m.is.Parts[1].State, m.is.Parts[1].Words = "broken", "The disk is full."
	m.is.Parts[3].Cannot = "This Mac has 8 GB of memory."
	a := m.Parts(t.Context())
	if a.Whole != (Whole{There: true, Version: "0.1.25", Mine: true, DownloadBytes: PackageBytes}) {
		t.Errorf("%+v", a.Whole)
	}
	if p := a.part("internet"); p.Cannot != "" { // the app joins it by itself
		t.Error(p.Cannot)
	}
	if p := a.part("iphone"); p.Cannot != "This Mac has 8 GB of memory." || !slices.Equal(p.Means, []string{"What iphone means."}) || !p.There {
		t.Errorf("%+v", p)
	}
	// What is on stays in sight when the part closes, so that it can be switched off.
	if p := a.part("models"); !p.On || !p.Open || p.State != "broken" || p.Words != "The disk is full." {
		t.Errorf("%+v", p)
	}
	_ = m.socket.Close()
	if a = m.Parts(t.Context()); !a.Whole.There || !a.Whole.Awaited || a.part("models").State != earn.StateStarting || a.part("models").On {
		t.Errorf("it starts again: %+v", a)
	}
}

// An iogridd from before the parts cannot be asked. The next one comes over it.
func TestAnOldDaemonIsAsGoodAsNone(t *testing.T) {
	t.Parallel()
	m := aMac(t)
	m.installs(t)
	m.say = `{"ok":false,"error":"this iogridd does not know that"}` + "\n"
	if a := m.Parts(t.Context()); a.Whole.There || a.Whole.Awaited {
		t.Errorf("%+v", a.Whole)
	}
	if err := m.Add(t.Context()); err == nil || len(m.runs) != 2 {
		t.Error(err, m.runs) // this one stays as old as it is, so at the end it says that it did not work
	}
}

func TestSwitching(t *testing.T) {
	t.Parallel()
	m := aMac(t)
	if _, err := m.Switch(t.Context(), "iphone", true, true); Refusal(err).Code != earn.Broken {
		t.Error("nothing is there, and", err)
	}
	if a, err := m.Switch(t.Context(), "iphone", false, false); err != nil || a.part("iphone").On {
		t.Error(err)
	}
	m.installs(t)
	for name, one := range map[string]struct {
		id          string
		on, agreed  bool
		change      func()
		code        earn.Problem
		words       string
		afterwards  string
		whatItHeard string
	}{
		"without reading":     {"iphone", true, false, nil, earn.ReadFirst, "", "", ""},
		"on":                  {"iphone", true, true, nil, "", "", "on", `{"agreed":true,"cmd":"switch","module":"iphone","on":true}`},
		"not open":            {"android", true, true, nil, earn.Coming, "", "", ""},
		"not known":           {"/etc", true, true, nil, earn.NotHere, "", "", ""},
		"off, and it was off": {"models", false, false, nil, "", "", "off", ""},
		"off after it closed": {"android", false, false, func() { m.is.Parts[4].State = "on" }, "", "", "off", `{"cmd":"switch","module":"android","on":false}`},
		"on once more, closed": {"android", true, true, func() { m.is.Parts[4].State = "broken" }, "", "", "on",
			`{"agreed":true,"cmd":"switch","module":"android","on":true}`},
		"this Mac cannot":  {"iphone", true, true, func() { m.is.Parts[3].Cannot = "It is too small." }, earn.NotHere, "It is too small.", "", ""},
		"of somebody else": {"iphone", true, true, func() { m.is.Mine = false }, earn.NotAllowed, "", "", ""},
		"a sentence of the daemon": {"iphone", true, true, func() { m.say = `{"ok":false,"error":"The settings cannot be written."}` + "\n" }, earn.Broken,
			"The settings cannot be written.", "", ""},
	} {
		m.mu.Lock()
		m.heard, m.say, m.is.Mine = nil, "", true
		for i := range m.is.Parts {
			m.is.Parts[i].State, m.is.Parts[i].Cannot = earn.StateOff, ""
		}
		if one.change != nil {
			one.change()
		}
		m.mu.Unlock()
		a, err := m.Switch(t.Context(), one.id, one.on, one.agreed)
		if one.code != "" {
			if no := Refusal(err); err == nil || no.Code != one.code || no.Words != one.words {
				t.Errorf("%s: %+v", name, no)
			}
		} else if err != nil || a.part(one.id).State != one.afterwards {
			t.Errorf("%s: %v %+v", name, err, a)
		}
		if got := strings.Join(m.heard, "\n"); got != one.whatItHeard {
			t.Errorf("%s: it heard %q", name, got)
		}
	}
}

func TestJoining(t *testing.T) {
	t.Parallel()
	m := aMac(t)
	if _, err := m.Join(t.Context(), "a.b"); Refusal(err).Code != earn.Broken {
		t.Error("nothing is there, and", err)
	}
	m.is.Connected, m.is.Account = false, ""
	m.installs(t)
	a, err := m.Join(t.Context(), "a.b")
	if err != nil || !a.Whole.Connected || a.Account != "new@example.org" || strings.Join(m.heard, "\n") != `{"cmd":"join","token":"a.b"}` {
		t.Error(err, a.Whole, m.heard)
	}
	for say, want := range map[string]No{
		`{"ok":false,"error":"ioGrid did not answer.","why":"offline"}`: {Code: earn.Offline},
		`{"ok":false,"error":"ioGrid refused: it is used."}`:            {Code: earn.Broken, Words: "ioGrid refused: it is used."},
	} {
		now, _ := json.Marshal(map[string]any{"ok": true, "modules": m.is})
		m.answer2 = map[string]string{"modules": string(now) + "\n", "join": say + "\n"}
		if _, err := m.Join(t.Context(), "a.b"); err == nil || Refusal(err) != want {
			t.Errorf("%+v", Refusal(err))
		}
	}
	m.answer2, m.is.Mine = nil, false
	if _, err := m.Join(t.Context(), "a.b"); Refusal(err).Code != earn.NotAllowed {
		t.Error(err)
	}
}

// Some seconds after each change it starts again, and the next change can meet just that.
func TestAChangeWhileItStartsAgain(t *testing.T) {
	t.Parallel()
	m := aMac(t)
	m.installs(t)
	m.goes = 1
	if a, err := m.Switch(t.Context(), "iphone", true, true); err != nil || !a.part("iphone").On {
		t.Error(err)
	}
	m.goes = 1
	if _, err := m.Join(t.Context(), "a.b"); err != nil {
		t.Error(err)
	}
	m.goes = 9
	if _, err := m.Switch(t.Context(), "iphone", false, false); Refusal(err).Code != earn.Broken {
		t.Error("it never answers, and", err)
	}
}

func TestTheWholeIoGridIsAdded(t *testing.T) {
	t.Parallel()
	m := aMac(t)
	m.Run = func(ctx context.Context, heard func(string), command ...string) error {
		err := m.command(ctx, heard, command...)
		m.installs(t)
		return err
	}
	if err := m.Add(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(m.runs, []string{"/usr/sbin/installer -verboseR -pkg /proven/iogrid.pkg -target /"}) || m.forgot != 1 {
		t.Error(m.runs, m.forgot)
	}
	m.notes()
	want := []Work{{Step: "fetch", Done: 7_500_000, Of: PackageBytes}, {Step: "fetch", Done: PackageBytes, Of: PackageBytes}, {Step: "install", Of: 100},
		{Step: "install", Done: 42, Of: 100}, {Step: "done"}}
	if !slices.Equal(m.steps, want) {
		t.Errorf("%+v", m.steps)
	}
	if len(m.heard) != 0 {
		t.Error("it has switched something on:", m.heard)
	}
	if is, err := os.Stat(m.at(works)); err != nil || is.Mode().Perm() != 0o644 {
		t.Error("the app cannot read it:", is, err)
	}
	if is, err := os.Stat(m.at(Folder)); err != nil || is.Mode().Perm() != 0o700 {
		t.Error("others can look into it:", is, err)
	}
	// Once more changes nothing.
	m.runs = nil
	if err := m.Add(t.Context()); err != nil || m.runs != nil || m.forgot != 1 {
		t.Error(err, m.runs, m.forgot)
	}
}

func TestWhatStopsTheAdding(t *testing.T) {
	t.Parallel()
	for name, one := range map[string]struct {
		change func(t *testing.T, m *made)
		code   earn.Problem
		words  string
		runs   int
	}{
		"not ours":   {func(_ *testing.T, m *made) { m.fetch = fmt.Errorf("x: %w", computer.ErrNotSigned) }, earn.NotSigned, "", 0},
		"no room":    {func(_ *testing.T, m *made) { m.fetch = fmt.Errorf("x: %w", computer.ErrNoRoom) }, earn.NoRoom, "", 0},
		"no network": {func(_ *testing.T, m *made) { m.fetch = fmt.Errorf("x: %w", computer.ErrOffline) }, earn.Offline, "", 0},
		"something":  {func(_ *testing.T, m *made) { m.fetch = errors.New("x") }, earn.Broken, "", 0},
		"the installer fails": {func(t *testing.T, m *made) {
			m.lay(t, why, "of the last time")
			m.fails = "ioGrid does not start."
		}, earn.Broken, "ioGrid does not start.", 1},
		"it brings nothing": {func(*testing.T, *made) {}, earn.Broken, "", 1},
		"a newer one is there, and silent": {func(t *testing.T, m *made) {
			m.Own = "0.1.24"
			m.lay(t, program, "")
		}, earn.Broken, "", 1},
	} {
		t.Run(name, func(t *testing.T) {
			m := aMac(t)
			one.change(t, m)
			err := m.Add(t.Context())
			if no := Refusal(err); err == nil || no.Code != one.code || no.Words != one.words || len(m.runs) != one.runs {
				t.Fatalf("%+v %v %q", no, err, m.runs)
			}
			if w := m.work(); w.Error != one.code || w.Words != one.words {
				t.Errorf("the app reads %+v", w)
			}
			if b, err := os.ReadFile(m.at(notes)); err != nil || !strings.Contains(string(b), "it ends: ") {
				t.Error("nobody can find out why:", string(b), err)
			}
		})
	}
}

func TestOneAtATime(t *testing.T) {
	t.Parallel()
	m := aMac(t)
	open, err := m.alone()
	if err != nil {
		t.Fatal(err)
	}
	m.tell(Work{Step: earn.Installing})
	other := *m.Mac
	if err := other.Add(t.Context()); Refusal(err).Code != earn.Busy || m.work().Step != earn.Installing {
		t.Error(err, m.work())
	}
	open()
	if open, err = other.alone(); err != nil {
		t.Fatal(err)
	}
	open()
}

func TestHowFarItIs(t *testing.T) {
	t.Parallel()
	m := aMac(t)
	at := func(process int) string {
		return `{"step":"install","done":5,"of":100,"process":` + strconv.Itoa(process) + `}`
	}
	for _, one := range []struct {
		name, text string
		old        time.Duration
		want       Work
	}{
		{"it goes on", at(os.Getpid()), time.Hour, Work{Step: "install", Done: 5, Of: 100}},
		{"somebody else's process", at(1), 0, Work{Step: "install", Done: 5, Of: 100}},
		{"the power was gone", at(1 << 30), 0, Work{Step: "install", Done: 5, Of: 100, Error: earn.Broken}},
		{"no process", at(0), 0, Work{Step: "install", Done: 5, Of: 100, Error: earn.Broken}},
		{"it has just ended", `{"step":"done","process":1}`, 0, Work{Step: "done"}},
		{"it has ended before", `{"step":"done","process":1}`, 2 * time.Minute, Work{}},
		{"it has failed before", `{"error":"offline","process":1}`, 2 * time.Minute, Work{}},
		{"half a file", `{"step":`, 0, Work{}},
	} {
		m.lay(t, works, one.text)
		then := time.Now().Add(-one.old)
		if err := os.Chtimes(m.at(works), then, then); err != nil {
			t.Fatal(err)
		}
		if got := m.work(); got != one.want {
			t.Errorf("%s: %+v", one.name, got)
		}
	}
}

func TestACommandOfTheSystem(t *testing.T) {
	t.Setenv("IOGRID_SECRET", "of who has called us")
	var said []string
	err := Order(t.Context(), func(line string) { said = append(said, line) }, "/bin/sh", "-c", "echo one; echo two >&2; echo \"$IOGRID_SECRET$HOME\"; exit 3")
	if err == nil || !slices.Equal(said, []string{"one", "two", "/var/root"}) {
		t.Errorf("%q %v", said, err)
	}
}

// A line that is too long to be read. Its command would wait for somebody who reads on.
func TestACommandWithALongLine(t *testing.T) {
	ctx, stop := context.WithTimeout(t.Context(), 10*time.Second)
	defer stop()
	if err := Order(ctx, nil, "/bin/sh", "-c", "head -c 300000 /dev/zero; echo; echo more"); err != nil {
		t.Error(err)
	}
}
