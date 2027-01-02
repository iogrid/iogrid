package earn

import (
	"bufio"
	"errors"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

// answers is an iogridd that gives the answer of that moment, and keeps what it was asked.
type answers struct {
	socket string
	mu     sync.Mutex
	say    string
	heard  []string
}

func (a *answers) set(say string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.say = say
}

func (a *answers) all() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string{}, a.heard...)
}

// short is a name for a socket. It has to be, and those of t.TempDir are not.
func short(t *testing.T) string {
	t.Helper()
	folder, err := os.MkdirTemp("", "e")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(folder) })
	return filepath.Join(folder, "s")
}

func listen(t *testing.T, socket, say string) *answers {
	t.Helper()
	l, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	a := &answers{socket: socket, say: say}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			line, _ := bufio.NewReader(c).ReadString('\n')
			a.mu.Lock()
			a.heard = append(a.heard, line)
			_, _ = c.Write([]byte(a.say))
			a.mu.Unlock()
			_ = c.Close()
		}
	}()
	return a
}

const isOn = `{"ok":true,"modules":{"version":"0.1.23","mine":true,"connected":true,"account":"a@example.org","parts":[{"id":"programs","state":"on","words":""}]}}` + "\n"

func TestAsksTheProgram(t *testing.T) {
	a := listen(t, short(t), isOn)
	d := Daemon{a.socket}
	m, err := d.Switch(t.Context(), Programs, true)
	if err != nil || !m.Mine || m.Part(Programs).State != "on" || m.Part("models").State != StateOff {
		t.Errorf("%+v, %v", m, err)
	}
	if heard := a.all(); len(heard) != 1 || heard[0] != `{"cmd":"switch","module":"programs","on":true}`+"\n" {
		t.Errorf("it heard %q", heard)
	}
	for _, c := range []struct {
		say string
		is  error
	}{
		{`{"ok":false,"error":"no","why":"not_allowed"}` + "\n", NotAllowed},
		{`{"ok":false,"error":"this iogridd does not know that"}` + "\n", ErrTooOld},
		{`{"ok":true}` + "\n", ErrTooOld},
		{`{"say":"one moment"}` + "\n", ErrNotThere}, // it starts again in the middle
		{"", ErrNotThere},
		{"<html>\n", Broken},
	} {
		a.set(c.say)
		if _, err := d.Modules(t.Context()); !errors.Is(err, c.is) {
			t.Errorf("%q: %v", c.say, err)
		}
	}
	if _, err := (Daemon{a.socket + "x"}).Modules(t.Context()); !errors.Is(err, ErrNotThere) {
		t.Error(err)
	}
}

func TestTheBrowserGetsAnAddressOfTheWeb(t *testing.T) {
	a := listen(t, short(t), `{"say":"https://iogrid.example/connect#v=1&s=x"}`+"\n"+`{"ok":true}`+"\n")
	if at, err := (Daemon{a.socket}).Connect(t.Context()); err != nil || at != "https://iogrid.example/connect#v=1&s=x" {
		t.Error(at, err)
	}
	a.set(`{"say":"file:///etc/passwd"}` + "\n" + `{"ok":true}` + "\n")
	if at, err := (Daemon{a.socket}).Connect(t.Context()); err == nil {
		t.Error(at)
	}
}

func TestEveryCodeHasWords(t *testing.T) {
	seen := map[string]bool{}
	for _, p := range []Problem{Offline, Busy, NoRoom, NotHere, OtherIogrid, NotAllowed, NotSigned, NoDialog, Broken} {
		if seen[p.Error()] || p.Error() == "" {
			t.Errorf("%s: %q", p, p.Error())
		}
		seen[p.Error()] = true
		if Of(errors.Join(errors.New("and"), p)) != p {
			t.Error(p)
		}
	}
	if Of(errors.New("else")) != Broken {
		t.Error("something else has another code")
	}
}
