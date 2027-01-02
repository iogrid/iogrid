package computer

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// inContainer starts the service as the container does whose command names that place.
func (w *world) inContainer(t *testing.T, place string) {
	t.Helper()
	w.end()
	w.run += "+" // and the computer has started anew as well
	w.command = &place
	w.start(t)
}

func TestInAContainer(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	// Nobody asks it to begin, and a country is enough.
	w.inContainer(t, "de")
	if s := w.until(t, On, "de-frankfurt", 20*time.Second); !s.Closed || !s.IsAt("de") || s.IsAt("ch") || !s.IsAt("") {
		t.Errorf("%+v", s)
	}
	// The same command again changes nothing that somebody has said since.
	if _, err := w.client.Off(t.Context()); err != nil {
		t.Fatal(err)
	}
	w.until(t, Off, "de-frankfurt", 5*time.Second)
	w.inContainer(t, "de")
	time.Sleep(200 * time.Millisecond)
	w.until(t, Off, "de", time.Second)
	// Another command counts.
	w.inContainer(t, "ch-zurich")
	w.until(t, On, "ch-zurich", 20*time.Second)
	w.on(t, "de")
	w.until(t, On, "de-frankfurt", 20*time.Second)
	w.inContainer(t, "ch-zurich")
	w.until(t, On, "de-frankfurt", 20*time.Second)
	w.on(t, "ch-zurich")
	w.until(t, On, "ch-zurich", 20*time.Second)
	w.inContainer(t, "") // the nearest
	w.until(t, On, "de-frankfurt", 20*time.Second)
}

// The first process there brings the next versions. They lie in the folder that the updater of a Mac empties at its start.
func TestAContainerLeavesItsVersionsAlone(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	next := filepath.Join(w.folder, "update", "1.2.4", "iogrid-vpn")
	if err := errors.Join(os.MkdirAll(filepath.Dir(next), 0o700), os.WriteFile(next, []byte("the next one"), 0o700)); err != nil {
		t.Fatal(err)
	}
	w.inContainer(t, "de")
	w.until(t, On, "de-frankfurt", 20*time.Second)
	if w.engine.updates != nil {
		t.Error("the service looks for new versions as well")
	}
	if _, err := os.Stat(next); err != nil {
		t.Error("the version that was brought is gone: ", err)
	}
}

// Nobody sits there who could try once more, so it goes on by itself from the first try on, whatever the reason was.
func TestAContainerGoesOnTrying(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.ours.mu.Lock()
	w.status = 500
	w.ours.mu.Unlock()
	w.inContainer(t, "de")
	for begun := time.Now(); ; time.Sleep(20 * time.Millisecond) {
		s, err := w.client.Status(t.Context())
		if err != nil || s.State != Connecting || time.Since(begun) > 10*time.Second {
			t.Fatalf("%+v %v", s, err)
		}
		if s.Reason == ServiceDown {
			break
		}
	}
	w.ours.mu.Lock()
	w.status = 0
	w.ours.mu.Unlock()
	w.until(t, On, "de-frankfurt", 30*time.Second)
}

func TestTheMonthOfAFile(t *testing.T) {
	t.Parallel()
	one, two := &paid{isClosed: true}, &paid{on: []string{"1", "2", "3", "4", "5"}}
	w := monthWorld(t, map[string]*paid{codeOne: one, codeTwo: two})
	closes := func(m *paid, is bool) {
		w.ours.mu.Lock()
		defer w.ours.mu.Unlock()
		m.isClosed, m.on = is, nil
	}
	w.inContainer(t, "de")
	use := func(code string, why Problem, devices int) {
		t.Helper()
		w.engine.MonthOfFile(t.Context(), code+"\n")
		if s, err := w.client.Status(t.Context()); err != nil || s.MonthReason != why || s.Devices != devices {
			t.Errorf("%+v %v", s, err)
		}
	}
	use("no code", NoMonth, 0)
	use(codeTwo, MonthFull, 0)
	// The next month is paid with the code of the one that is over, and the file stays as it is.
	use(codeOne, MonthOver, 0)
	closes(one, false)
	if s := w.again(t); s.MonthReason != "" || s.Devices != 1 {
		t.Errorf("%+v", s)
	}
	// A wrong file does not take away what is paid, and it counts when it is right.
	use(codeTwo, "", 1)
	closes(two, true)
	use(codeTwo, "", 1)
	closes(two, false)
	use(codeTwo, "", 1)
	if code, _ := w.kept(t); code != codeTwo {
		t.Error("the code of the file does not count")
	}
	use(codeOne, "", 1)
	// Somebody takes the container off. The same file does not bring it back, and somebody who types the code does.
	if _, err := w.engine.leaveMonth(t.Context(), ""); err != nil {
		t.Fatal(err)
	}
	w.inContainer(t, "de")
	use(codeOne, "", 0)
	if s, err := w.engine.useMonth(t.Context(), codeOne); err != nil || s.Devices != 1 {
		t.Errorf("%+v %v", s, err)
	}
}

func TestACountry(t *testing.T) {
	there := map[string]int{"de-frankfurt": 1, "de-berlin": 2, "dk-copenhagen": 1, "us-east-de": 1}
	got := in(there, "de")
	if len(got) != 2 || got["de-frankfurt"] != 1 || got["de-berlin"] != 2 {
		t.Error(got)
	}
	for place, want := range map[string]bool{"de": true, "de-frankfurt": true, "Germany": false, "de-frankfurt; ls": false, "../de": false} {
		if IsPlace(place) != want {
			t.Error(place)
		}
	}
	if !slices.Equal([]bool{isCountry("de"), isCountry("de-frankfurt"), isCountry("")}, []bool{true, false, false}) {
		t.Error("what is a country?")
	}
}
