package computer

import (
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestWhoMayAsk(t *testing.T) {
	person := sitting{uid: 1000, seat: "seat0", class: "user", kind: "wayland", isActive: true}
	with := func(change func(*sitting)) sitting {
		s := person
		change(&s)
		return s
	}
	greeter := sitting{uid: 120, seat: "seat0", class: "greeter", kind: "wayland", isActive: true}
	remote := sitting{uid: 1000, class: "user", kind: "tty", isActive: true, isAway: true}
	for _, c := range []struct {
		what         string
		all          []sitting
		sits, screen bool
	}{
		{"at the screen", []sitting{person}, true, true},
		{"in a text console", []sitting{with(func(s *sitting) { s.kind = "tty" })}, true, false},
		{"somebody else has taken the screen", []sitting{with(func(s *sitting) { s.isActive = false }), with(func(s *sitting) { s.uid = 1001 })}, false, true},
		{"from afar", []sitting{remote}, false, false},
		{"from afar, with windows", []sitting{with(func(s *sitting) { s.isAway = true; s.seat = "" })}, false, false},
		{"from afar, and the screen waits for a password", []sitting{remote, greeter}, false, true},
		{"a service of the person", []sitting{{uid: 1000, class: "manager", isActive: true}}, false, false},
		{"nobody", nil, false, false},
	} {
		if got := sits(c.all, 1000); got != c.sits {
			t.Errorf("%s: may ask: %v", c.what, got)
		}
		if got := hasScreen(c.all); got != c.screen {
			t.Errorf("%s: a computer with a screen: %v", c.what, got)
		}
	}
	if sits([]sitting{greeter}, greeter.uid) {
		t.Error("the program that asks for the password may ask")
	}
}

func TestTheOneAtTheScreen(t *testing.T) {
	one := sitting{uid: 1000, seat: "seat0", class: "user", kind: "wayland", isActive: true}
	two := sitting{uid: 1001, seat: "seat1", class: "user", kind: "x11", isActive: true}
	away := sitting{uid: 1001, seat: "seat0", class: "user", kind: "wayland"}
	text := sitting{uid: 0, seat: "seat0", class: "user", kind: "tty", isActive: true}
	greeter := sitting{uid: 120, seat: "seat0", class: "greeter", kind: "wayland", isActive: true}
	for what, c := range map[string]struct {
		all  []sitting
		want string
	}{
		"one":                         {[]sitting{one}, "1000"},
		"one, twice":                  {[]sitting{one, one}, "1000"},
		"another one is signed in":    {[]sitting{away, one}, "1000"},
		"two screens":                 {[]sitting{one, two}, ""},
		"somebody is just signing in": {[]sitting{away, greeter}, ""},
		"a server with a keyboard":    {[]sitting{text}, ""},
		"nobody":                      {nil, ""},
	} {
		if got := theOne(c.all); got != c.want {
			t.Errorf("%s: %q", what, got)
		}
	}
}

// The system itself says in which groups the one at the other end is.
func TestTheGroupsOfTheOther(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s")
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	one, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: path})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = one.Close() }()
	c, err := l.AcceptUnix()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	raw, err := c.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	var got []uint32
	if out := raw.Control(func(fd uintptr) { got, err = peerGroups(fd) }); out != nil || err != nil {
		t.Fatal(out, err)
	}
	mine, err := os.Getgroups()
	if err != nil {
		t.Fatal(err)
	}
	var want []uint32
	for _, g := range mine {
		want = append(want, uint32(g))
	}
	slices.Sort(want)
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Errorf("%v, and they are %v", got, want)
	}
}

// What starts the service names the places that the contract names, and the program where it lies.
func TestTheService(t *testing.T) {
	for what, text := range map[string]string{"systemd": unitText, "OpenRC": scriptText} {
		for _, want := range []string{packaged, filepath.Base(filepath.Dir(Socket)), filepath.Base(Folder), "put-back"} {
			if !strings.Contains(text, want) {
				t.Errorf("%s: no %s", what, want)
			}
		}
		if got := strings.ReplaceAll(text, packaged, program); strings.Contains(got, "/usr/bin/") {
			t.Errorf("%s: %s", what, got)
		}
	}
	if !strings.Contains(scriptText, journal) {
		t.Error("the log is elsewhere")
	}
}

func TestTheServicesOfIoGridsProgram(t *testing.T) {
	dir := t.TempDir() + "/"
	for _, folder := range []string{"system.slice/iogridd.service", "user.slice/user-1000.slice/user@1000.service/app.slice/iogridd.service",
		"user.slice/user-1000.slice/user@1000.service/app.slice/another.service", "system.slice/ssh.service"} {
		if err := os.MkdirAll(dir+folder, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	got := groups(dir)
	if len(got) != 2 || got[0].level != 2 || got[1].level != 5 || got[0].id == 0 || got[0].id == got[1].id {
		t.Errorf("%+v", got)
	}
}
