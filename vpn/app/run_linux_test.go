package app

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/iogrid/iogrid/vpn/computer"
)

// service is one that is played. It does at once what it is told.
type service struct {
	mu      sync.Mutex
	status  computer.Status
	isGone  bool
	refuses computer.Problem
	fails   computer.Problem // the next "on"
	lines   []string
}

func (s *service) computer() Computer {
	return Computer{Here: pretend().Here, Ask: func(_ context.Context, line []byte) ([]byte, error) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.lines = append(s.lines, string(line))
		if s.isGone {
			return nil, errors.New("nobody is there")
		}
		if s.refuses != "" {
			return json.Marshal(trouble{s.refuses})
		}
		var o struct{ Do, Place string }
		_ = json.Unmarshal(line, &o)
		switch o.Do {
		case "on":
			s.status = computer.Status{State: computer.On, Place: o.Place, Since: "2027-01-01T12:00:00Z"}
			if o.Place == "" {
				s.status.Place = "gb-london"
			}
			if s.fails != "" {
				s.status.State, s.status.Since, s.status.Reason, s.fails = computer.Failed, "", s.fails, ""
			}
		case "off":
			s.status = computer.Status{State: computer.Off, Place: s.status.Place}
		}
		return json.Marshal(s.status)
	}}
}

func (s *service) set(change func(*service)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	change(s)
}

func (s *service) heard(line string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(slices.DeleteFunc(slices.Clone(s.lines), func(l string) bool { return l != line }))
}

// newBus is a bus of its own for one test, and gives connections to it.
func newBus(t *testing.T) func() *dbus.Conn {
	t.Helper()
	folder := t.TempDir()
	rules := filepath.Join(folder, "bus.conf")
	if err := os.WriteFile(rules, []byte(`<!DOCTYPE busconfig PUBLIC "-//freedesktop//DTD D-Bus Bus Configuration 1.0//EN" "http://www.freedesktop.org/standards/dbus/1.0/busconfig.dtd">
<busconfig><type>session</type><listen>unix:path=`+filepath.Join(folder, "bus")+`</listen>
<policy context="default"><allow send_destination="*" eavesdrop="true"/><allow eavesdrop="true"/><allow own="*"/></policy></busconfig>`), 0o600); err != nil {
		t.Fatal(err)
	}
	c := exec.Command("dbus-daemon", "--config-file="+rules, "--nofork", "--print-address")
	out, err := c.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Start(); err != nil {
		t.Skip("there is no dbus-daemon here: ", err)
	}
	t.Cleanup(func() { _, _ = c.Process.Kill(), c.Wait() })
	address, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	return func() *dbus.Conn {
		bus, err := dbus.Connect(strings.TrimSpace(address))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = bus.Close() })
		return bus
	}
}

// bar plays the one that shows the signs, and the one that shows the notes.
type bar struct {
	bus   *dbus.Conn
	signs chan string
	notes chan string
}

func (b bar) RegisterStatusNotifierItem(sign string, from dbus.Sender) *dbus.Error {
	if sign != string(from) {
		return dbus.MakeFailedError(errors.New("another name than that of the sender: " + sign))
	}
	b.signs <- sign
	return nil
}

func (b bar) Notify(_ string, _ uint32, _, title, words string, _ []string, _ map[string]dbus.Variant, _ int32) (uint32, *dbus.Error) {
	b.notes <- title + " | " + words
	return 1, nil
}

func newBar(t *testing.T, bus *dbus.Conn) bar {
	t.Helper()
	b := bar{bus, make(chan string, 9), make(chan string, 9)}
	for path, name := range map[dbus.ObjectPath]string{"/StatusNotifierWatcher": watcher, "/org/freedesktop/Notifications": "org.freedesktop.Notifications"} {
		if err := bus.Export(b, path, name); err != nil {
			t.Fatal(err)
		}
		if _, err := bus.RequestName(name, dbus.NameFlagDoNotQueue); err != nil {
			t.Fatal(err)
		}
	}
	return b
}

func next(t *testing.T, from chan string) string {
	t.Helper()
	select {
	case s := <-from:
		return s
	case <-time.After(5 * time.Second):
		t.Fatal("nothing comes")
		return ""
	}
}

func until(t *testing.T, what string, is func() bool) {
	t.Helper()
	for range 500 {
		if is() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("it never comes: ", what)
}

// lines is the menu as the bar sees it: the words, and the number of each.
func (b bar) lines(t *testing.T, sign string) (words []string, numbers map[string]int32) {
	t.Helper()
	var revision uint32
	var root layout
	if err := b.bus.Object(sign, menuPath).Call(menuName+".GetLayout", 0, int32(0), int32(-1), []string{}).Store(&revision, &root); err != nil {
		t.Fatal(err)
	}
	numbers = map[string]int32{}
	for _, v := range root.Kids {
		var one layout
		if err := dbus.Store([]any{v.Value()}, &one); err != nil {
			t.Fatal(err)
		}
		line, _ := one.Props["label"].Value().(string)
		numbers[line] = one.ID
		if on, _ := one.Props["enabled"].Value().(bool); !on {
			line = "(" + line + ")"
		}
		if mark, _ := one.Props["toggle-state"].Value().(int32); mark == 1 {
			line = "* " + line
		}
		words = append(words, line)
	}
	return words, numbers
}

func (b bar) click(t *testing.T, sign string, number int32) {
	t.Helper()
	if err := b.bus.Object(sign, menuPath).Call(menuName+".Event", 0, number, "clicked", dbus.MakeVariant(0), uint32(0)).Err; err != nil {
		t.Fatal(err)
	}
}

func (b bar) property(t *testing.T, sign, name string) dbus.Variant {
	t.Helper()
	v, err := b.bus.Object(sign, signPath).GetProperty(signName + "." + name)
	if err != nil {
		t.Fatal(name, err)
	}
	return v
}

// begun is an agent on that bus, as Run starts it.
func begun(t *testing.T, s *service, bus *dbus.Conn, shown chan string) *agent {
	t.Helper()
	a := newAgent(s.computer(), filepath.Join(t.TempDir(), "state", "places"))
	a.show = func(address string) error { shown <- address; return nil }
	ctx, stop := context.WithCancel(context.Background())
	t.Cleanup(stop)
	if isFirst, err := a.begin(bus, true); err != nil || !isFirst {
		t.Fatal(isFirst, err)
	}
	go a.run(ctx)
	t.Cleanup(func() {
		if d := a.door; d.isOpen() {
			_ = d.server.Close()
		}
	})
	return a
}

func TestSignBesideTheClock(t *testing.T) {
	connect, s := newBus(t), &service{status: computer.Status{State: computer.Off}}
	shown := make(chan string, 9)
	a := begun(t, s, connect(), shown)

	// Nobody shows signs, so nobody asks the service all day long for nothing.
	time.Sleep(100 * time.Millisecond)
	if n := s.heard(`{"do":"status"}`); n != 0 {
		t.Error("it asks, and nobody looks: ", n)
	}

	b := newBar(t, connect())
	sign := next(t, b.signs)
	for name, want := range map[string]struct{ signature, value string }{
		"Id":         {"s", `"iogrid-vpn"`},
		"Category":   {"s", `"SystemServices"`},
		"Status":     {"s", `"Active"`},
		"Title":      {"s", `"ioGrid VPN"`},
		"Menu":       {"o", `"/StatusNotifierItem/Menu"`},
		"ItemIsMenu": {"b", `false`},
		"IconPixmap": {"a(iiay)", ""},
		"ToolTip":    {"(sa(iiay)ss)", `["", [], "ioGrid VPN: off", ""]`},
		"WindowId":   {"i", ""},
		"IconName":   {"s", `""`},
	} {
		if want.signature == "" {
			continue
		}
		v := b.property(t, sign, name)
		if v.Signature().String() != want.signature || want.value != "" && v.Value() != nil && !strings.Contains(v.String(), want.value) {
			t.Errorf("%s: %s %.80s", name, v.Signature(), v.String())
		}
	}
	var pictures []pixels
	if err := b.property(t, sign, "IconPixmap").Store(&pictures); err != nil {
		t.Fatal(err)
	}
	for _, p := range pictures {
		if p.Width != p.Height || len(p.Data) != int(4*p.Width*p.Height) {
			t.Error(p.Width, p.Height, len(p.Data))
		}
	}

	off := []string{"(The VPN is off)", "Switch on", "()", "Choose a place…", "()", "Show ioGrid VPN", "Earn with this computer", "Quit"}
	until(t, "the menu", func() bool { all, _ := b.lines(t, sign); return slices.Equal(all, off) })
	_, numbers := b.lines(t, sign)
	on := numbers["Switch on"]

	if err := b.bus.AddMatchSignal(dbus.WithMatchSender(sign)); err != nil {
		t.Fatal(err)
	}
	signals := make(chan *dbus.Signal, 99)
	b.bus.Signal(signals)
	b.click(t, sign, on)
	until(t, "on", func() bool { all, _ := b.lines(t, sign); return all[0] == "(You are in London, GB)" })
	all, numbers := b.lines(t, sign)
	if want := []string{"(You are in London, GB)", "Switch off", "()", "* London, GB", "Choose a place…", "()", "Show ioGrid VPN", "Earn with this computer", "Switch off and quit"}; !slices.Equal(all, want) {
		t.Errorf("%q", all)
	}
	until(t, "the words of the sign", func() bool {
		return strings.Contains(b.property(t, sign, "ToolTip").String(), "ioGrid VPN: on")
	})
	heard := map[string]bool{}
	until(t, "the signals", func() bool {
		for len(signals) > 0 {
			heard[(<-signals).Name] = true
		}
		return heard[menuName+".LayoutUpdated"] && heard[signName+".NewIcon"] && heard[signName+".NewToolTip"]
	})

	// The menu has changed under the pointer. The old line still does what it said.
	b.click(t, sign, on)
	until(t, "the second on", func() bool { return s.heard(`{"do":"on"}`) == 2 })
	if s.heard(`{"do":"off"}`) != 0 {
		t.Error("a click on “Switch on” has switched it off")
	}

	b.click(t, sign, numbers["Switch off"])
	until(t, "off", func() bool { all, _ := b.lines(t, sign); return all[0] == "(The VPN is off)" })
	b.click(t, sign, numbers["London, GB"])
	until(t, "the last place", func() bool { return s.heard(`{"do":"on","place":"gb-london"}`) == 1 })

	// Other ways into the panel.
	b.click(t, sign, numbers["Choose a place…"])
	if address := next(t, shown); !strings.HasPrefix(address, "http://127.0.0.1:") || !strings.HasSuffix(address, "#places") {
		t.Error(address)
	}
	if err := b.bus.Object(sign, signPath).Call(signName+".Activate", 0, int32(1), int32(1)).Err; err != nil {
		t.Fatal(err)
	}
	address := next(t, shown)

	// What somebody does in the page is at the sign at once.
	c := browser()
	get(t, c, address)
	r, err := c.Post("http://"+a.door.host+"/ask", "application/json", strings.NewReader(`{"do":"off"}`))
	if err == nil {
		t.Cleanup(func() { _ = r.Body.Close() })
	}
	if err != nil || r.StatusCode != 403 { // without an origin: not our page
		t.Error(r, err)
	}

	// The bar starts again, as after a crash.
	if _, err := b.bus.ReleaseName(watcher); err != nil {
		t.Fatal(err)
	}
	until(t, "nobody shows it", func() bool { return !a.tray.isThere() })
	if _, err := b.bus.RequestName(watcher, dbus.NameFlagDoNotQueue); err != nil {
		t.Fatal(err)
	}
	if again := next(t, b.signs); again != sign {
		t.Error(again)
	}
}

// ioGrid's own program on this computer: what it does for others stands in the menu, and a change is said. With strangers on
// the line of this home it must not say "nothing".
func TestForOthers(t *testing.T) {
	connect, s := newBus(t), &service{status: computer.Status{State: computer.Off}}
	b := newBar(t, connect())
	a := begun(t, s, connect(), make(chan string, 9))
	var mu sync.Mutex
	answer := ""
	says := func(text string) {
		mu.Lock()
		answer = text
		mu.Unlock()
		a.others.poke <- struct{}{}
	}
	program := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if answer == "" {
			w.WriteHeader(http.StatusNotFound)
		}
		_, _ = w.Write([]byte(answer))
	}))
	t.Cleanup(program.Close)
	a.others.at, a.others.toRead = program.URL+"/does", 300*time.Millisecond
	sign := next(t, b.signs)
	ctx, stop := context.WithCancel(context.Background())
	t.Cleanup(stop)
	go a.watchOthers(ctx)
	lines := func(want ...string) {
		t.Helper()
		until(t, strings.Join(want, ", "), func() bool {
			all, _ := b.lines(t, sign)
			return slices.Equal(slices.DeleteFunc(all, func(l string) bool { return !strings.Contains(l, "others") && !strings.Contains(l, "Changed") }), want)
		})
	}

	// An older program does not know the question. The first answer has nothing to be compared with.
	lines()
	says(`{"programs":true,"share_internet":false}`)
	lines("(For others: voice and other AI)")
	if len(b.notes) != 0 {
		t.Error("it warns of what was always so: ", <-b.notes)
	}

	says(`{"programs":true,"share_internet":true,"own_devices":false}`)
	const shares = "For others: your internet for people at our VPN, voice and other AI"
	lines("(Changed since you last looked here:)", "("+shares+")")
	if note := next(t, b.notes); note != "What this computer does for others has changed | "+shares+". Was it not you? Look at iogrid.org/macs" {
		t.Error(note)
	}
	// The same once more is nothing new, also when the program has started again.
	says("")
	lines()
	says(`{"programs":true,"share_internet":true}`)
	lines("(Changed since you last looked here:)", "("+shares+")")
	// Who starts the sign again has still not looked.
	if again := newAgent(s.computer(), a.memory); !slices.Equal(again.others.seen, []string{"programs"}) {
		t.Error(again.others.seen)
	}

	// Somebody opens the menu, and has read it.
	if err := b.bus.Object(sign, menuPath).Call(menuName+".AboutToShow", 0, int32(0)).Err; err != nil {
		t.Fatal(err)
	}
	lines("(" + shares + ")")
	if again := newAgent(s.computer(), a.memory); !slices.Equal(again.others.seen, []string{"programs", "share_internet"}) {
		t.Error(again.others.seen)
	}
	if len(b.notes) != 0 {
		t.Error("it says it twice: ", <-b.notes)
	}

	// A service that this sign has no word for yet is a change too.
	says(`{"programs":true,"share_internet":true,"cinema":true}`)
	lines("(Changed since you last looked here:)", "("+shares+", something new)")
}

// What goes wrong after a click in the menu would otherwise be seen by nobody.
func TestMenuSaysWhatWentWrong(t *testing.T) {
	connect, s := newBus(t), &service{status: computer.Status{State: computer.Off}, fails: computer.NobodyThere}
	b := newBar(t, connect())
	begun(t, s, connect(), make(chan string, 9))
	sign := next(t, b.signs)
	until(t, "the menu", func() bool { all, _ := b.lines(t, sign); return all[0] == "(The VPN is off)" })
	_, numbers := b.lines(t, sign)
	b.click(t, sign, numbers["Switch on"])
	if note := next(t, b.notes); note != "The VPN is off | "+computer.NobodyThere.Error() {
		t.Error(note)
	}
	until(t, "the reason in the menu", func() bool { all, _ := b.lines(t, sign); return all[1] == "(Nobody is there right now)" })
	s.set(func(s *service) { s.refuses = computer.NotAllowed })
	b.click(t, sign, numbers["Switch on"])
	if note := next(t, b.notes); note != "ioGrid VPN | "+computer.NotAllowed.Error() {
		t.Error(note)
	}
	until(t, "the refusal in the menu", func() bool {
		all, _ := b.lines(t, sign)
		return all[0] == "("+computer.NotAllowed.Error()+")" && all[1] == "(Switch on)"
	})
	if len(b.notes) != 0 {
		t.Error("it says more than it was asked: ", <-b.notes)
	}
}

func TestQuitSwitchesOffFirst(t *testing.T) {
	for _, isGone := range []bool{false, true} {
		connect, s := newBus(t), &service{status: computer.Status{State: computer.On, Place: "gb-london"}}
		b := newBar(t, connect())
		a := begun(t, s, connect(), make(chan string, 9))
		ended := make(chan string, 1)
		a.stop = func() { ended <- "" }
		sign := next(t, b.signs)
		until(t, "on", func() bool { all, _ := b.lines(t, sign); return all[0] == "(You are in London, GB)" })
		_, numbers := b.lines(t, sign)
		s.set(func(s *service) { s.isGone = isGone })
		b.click(t, sign, numbers["Switch off and quit"])
		if isGone {
			if note := next(t, b.notes); !strings.HasPrefix(note, "The VPN did not go off") || len(ended) != 0 {
				t.Error(note, len(ended))
			}
			continue
		}
		next(t, ended)
		if s.heard(`{"do":"off"}`) != 1 {
			t.Error("it has quit and left the VPN on")
		}
	}
}

func TestOnlyOneRuns(t *testing.T) {
	connect, s, shown := newBus(t), &service{}, make(chan string, 9)
	begun(t, s, connect(), shown)
	for _, onlySign := range []bool{true, false} {
		second := newAgent(s.computer(), filepath.Join(t.TempDir(), "places"))
		if isFirst, err := second.begin(connect(), onlySign); err != nil || isFirst {
			t.Error(isFirst, err)
		}
	}
	if address := next(t, shown); !strings.Contains(address, "/open/") || len(shown) != 0 {
		t.Error(address, len(shown))
	}
}

func TestAnswersInTheWrongOrder(t *testing.T) {
	a := newAgent(pretend(), filepath.Join(t.TempDir(), "places"))
	early, late := a.number(), a.number()
	a.take(late, &computer.Status{State: computer.On, Place: "gb-london"}, "")
	a.take(early, &computer.Status{State: computer.Off}, "")
	if !a.isOn {
		t.Error("an old answer has won")
	}
	a.take(a.number(), nil, Silent)
	if !a.isOn || SignOf(a.status) != SignOf(nil) {
		t.Error("nobody answers: it may still be on, and the sign must not say so")
	}
}

func TestLastPlaces(t *testing.T) {
	file := filepath.Join(t.TempDir(), "state", "iogrid-vpn", "places")
	a := newAgent(pretend(), file)
	for _, p := range []string{"gb-london", "us-new-york", "gb-london", "de-berlin", "fr-paris", "../x", "it-rome", "es-madrid"} {
		a.take(a.number(), &computer.Status{State: computer.On, Place: p}, "")
	}
	a.take(a.number(), &computer.Status{State: computer.Off, Place: "jp-tokyo"}, "")
	want := []string{"es-madrid", "it-rome", "fr-paris", "de-berlin", "gb-london"}
	if got := recall(file); !slices.Equal(got, want) || !slices.Equal(a.last, want) {
		t.Error(got, a.last)
	}
	for path, mode := range map[string]os.FileMode{file: 0o600, filepath.Dir(file): 0o700} {
		if i, err := os.Stat(path); err != nil || i.Mode().Perm() != mode {
			t.Error(path, i.Mode(), err)
		}
	}
	if err := os.WriteFile(file, []byte("gb-london <b>x</b>\n\x00\nA-B fr-paris"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := recall(file); !slices.Equal(got, []string{"gb-london", "fr-paris"}) {
		t.Error(got)
	}
}

func TestBrowserWithAWindowOfItsOwn(t *testing.T) {
	folder := t.TempDir()
	for name, text := range map[string]string{
		"google-chrome.desktop":  "[Desktop Entry]\nName=Chrome\nExec=/usr/bin/google-chrome-stable %U\n[Desktop Action new]\nExec=/usr/bin/other\n",
		"org.chromium.desktop":   "# a word\n[Desktop Entry]\nExec=/usr/bin/flatpak run --branch=stable --file-forwarding org.chromium.Chromium @@u %U @@\n",
		"brave-browser.desktop":  "[Desktop Entry]\nExec=\"/opt/with space/brave\" --some=100%% \"a \\\\\"b\\\\\"\" %u",
		"microsoft-edge.desktop": "[Desktop Entry]\nName=without\n[Desktop Action new]\nExec=/usr/bin/other\n",
		"firefox.desktop":        "[Desktop Entry]\nExec=firefox %u\n",
	} {
		if err := os.WriteFile(filepath.Join(folder, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for name, want := range map[string][]string{
		"google-chrome.desktop":  {"/usr/bin/google-chrome-stable"},
		"org.chromium.desktop":   {"/usr/bin/flatpak", "run", "--branch=stable", "--file-forwarding", "org.chromium.Chromium"},
		"brave-browser.desktop":  {"/opt/with space/brave", "--some=100%", `a "b"`},
		"microsoft-edge.desktop": nil, "firefox.desktop": nil, "vivaldi.desktop": nil, "": nil, "../chrome.desktop": nil,
	} {
		if got := windowed(name, []string{"/does/not/exist", folder}); !slices.Equal(got, want) {
			t.Errorf("%s: %q", name, got)
		}
	}
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("HOME", "/h/somebody")
	t.Setenv("XDG_DATA_DIRS", "/a:/b")
	if got := applications(); !slices.Equal(got, []string{"/h/somebody/.local/share/applications", "/a/applications", "/b/applications"}) {
		t.Error(got)
	}
	if start([]string{"/does/not/exist"}) == nil || start([]string{"false"}) == nil || start([]string{"true"}) != nil {
		t.Error("it does not notice whether a browser has started")
	}
}

func TestReplaced(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if isNew, isGone := replaced(self); isNew || isGone {
		t.Error("nothing has changed: ", isNew, isGone)
	}
	other := filepath.Join(t.TempDir(), "other")
	if err := os.WriteFile(other, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if isNew, isGone := replaced(other); !isNew || isGone {
		t.Error("another program: ", isNew, isGone)
	}
}
