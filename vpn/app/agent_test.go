//go:build linux || windows

package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/iogrid/iogrid/vpn/computer"
)

// service is one that is played. It does at once what it is told.
type service struct {
	mu      sync.Mutex
	status  computer.Status
	isGone  bool
	refuses computer.Problem
	soon    computer.Problem // it refuses from the next order on
	fails   computer.Problem // the next "on"
	asks    bool             // for an account (account_test.go)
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
		if s.soon != "" && !strings.Contains(string(line), "\"status\"") {
			s.refuses, s.soon = s.soon, ""
		}
		if s.refuses != "" {
			return json.Marshal(trouble{s.refuses})
		}
		var o struct{ Do, Place string }
		_ = json.Unmarshal(line, &o)
		was := s.status
		now := func(state computer.State, place string) computer.Status {
			return computer.Status{State: state, Place: place, SignedIn: was.SignedIn, Device: was.Device, Available: was.Available}
		}
		switch o.Do {
		case "places":
			return []byte(`{"places":[{"id":"gb-london","computers":1},{"id":"jp-tokyo","computers":1}]}`), nil
		case "on":
			if was.Other == computer.Uses {
				break // it changes nothing
			}
			if s.asks && !was.SignedIn {
				return json.Marshal(trouble{computer.SignedOut})
			}
			s.status = now(computer.On, o.Place)
			s.status.Since = "2027-01-01T12:00:00Z"
			if o.Place == "" {
				s.status.Place = "gb-london"
			}
			if s.fails != "" {
				s.status.State, s.status.Since, s.status.Reason, s.fails = computer.Failed, "", s.fails, ""
			}
		case "off":
			s.status = now(computer.Off, was.Place)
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

// What the system says of the network reaches the page through the agent too.
func TestAgentHandsOnWhatIsBeside(t *testing.T) {
	s, opened := &service{}, 0
	c := s.computer()
	c.IsClosed, c.Settings = func() bool { return true }, func() error { opened++; return nil }
	panel := newAgent(c, filepath.Join(t.TempDir(), "places")).door.panel
	if w := request(panel, "GET", "/beside", ""); strings.TrimSpace(w.Body.String()) != `{"closed":true}` {
		t.Error("closed: ", w.Body)
	}
	if request(panel, "POST", "/settings", ""); opened != 1 {
		t.Error("the button: ", opened)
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
		if i, err := os.Stat(path); err != nil || i.Mode().Perm() != mode && runtime.GOOS != "windows" {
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
