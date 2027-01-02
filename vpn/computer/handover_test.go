package computer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// A copy of this test with one more line at its end is a version of the program. The line says which one, and what is wrong
// with it. So the tests below go from one process to the next as on a computer, with real programs.
const versionLine = "\nthis copy is version "

func TestMain(m *testing.M) {
	if self, err := os.Executable(); err == nil {
		if b, err := os.ReadFile(self); err == nil {
			if i := bytes.LastIndex(b, []byte(versionLine)); i > len(b)-100 {
				version, fault, _ := strings.Cut(string(b[i+len(versionLine):]), " ")
				os.Exit(play(self, version, fault))
			}
		}
	}
	os.Exit(m.Run())
}

// setting is what a version finds in the folder of its computer.
type setting struct{ Server, Versions, Key, Boot string }

// play is that version: it knows the commands that the service and its updates use.
func play(self, version, fault string) int {
	switch os.Args[1] {
	case "version":
		fmt.Println(version)
		return 0
	case "guard":
		parent, _ := strconv.Atoi(os.Args[2])
		dir := filepath.Dir(self)
		if err := watch(os.Stdin, parent, Client{filepath.Join(dir, "s")}, self, 10*time.Second, time.Second, 2*time.Second); err != nil {
			return 1
		}
		return 0
	}
	dir := os.Args[2]
	var is setting
	if b, err := os.ReadFile(filepath.Join(dir, "setting")); err != nil || json.Unmarshal(b, &is) != nil {
		return 2
	}
	switch fault {
	case "ends at once":
		return 3
	case "says nothing":
		time.Sleep(time.Hour)
	case "ends after a moment": // the guard has seen it work by then
		time.AfterFunc(1700*time.Millisecond, func() { os.Exit(3) })
	case "reaches nobody":
		is.Server = "http://127.0.0.1:1"
	}
	out, err := os.OpenFile(filepath.Join(dir, "did"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		return 4
	}
	tell := func(what string) { _, _ = fmt.Fprintln(out, version, what) }
	u := updatesIn(dir, is.Versions, is.Key)
	u.pace = 200 * time.Millisecond
	l, err := NewLog(os.Stderr)
	if err != nil {
		return 5
	}
	p := &pretend{tunnels: map[string]*named{}, index: 1, run: is.Boot, moved: make(chan struct{}, 1), tell: tell}
	e, err := newEngine(p, u, is.Server, filepath.Join(dir, "service"), version, l)
	if err != nil {
		l.Print(err)
		return 6
	}
	if fault == "asks for an account" {
		e.askForAccount(false)
	}
	p.before = func() *way { return e.way }
	e.gate.page = is.Server + "/hotspot-detect.html"
	e.ours.isOut = func(netip.Addr) bool { return true }
	go func() {
		for last := ""; ; time.Sleep(20 * time.Millisecond) {
			if reads := p.reads(context.Background()); reads != last {
				last = reads
				tell("reads " + reads)
			}
		}
	}()
	go func() { _ = e.Serve(context.Background(), filepath.Join(dir, "s")) }()
	e.Run(context.Background())
	return 0
}

// trial is a computer with the version 1.0.0, and a system that starts its service again whenever it ends.
type trial struct {
	*shop
	client Client
	is     setting
	copy   []byte // of this test
}

func newTrial(t *testing.T) *trial {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	o := &ours{askers: map[string]bool{}, homes: map[string]*home{"de-frankfurt": newHome(t, "frankfurt", false)}}
	web := httptest.NewServer(o)
	t.Cleanup(web.Close)
	c := &trial{shop: newShop(t), copy: b}
	c.client = Client{filepath.Join(c.dir, "s")}
	c.is = setting{Server: web.URL, Versions: c.from, Key: c.keys[0], Boot: "one"}
	c.set(t)
	c.put(t, "did", "")
	c.put(t, "program", c.version("1.0.0", ""))
	c.put(t, "iogridd.app/Contents/Info.plist", "1.0.0")
	log, err := os.OpenFile(filepath.Join(c.dir, "log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	ctx, end := context.WithCancel(context.Background())
	var system sync.WaitGroup
	system.Go(func() {
		for ctx.Err() == nil {
			service := exec.CommandContext(ctx, c.places.program, "serve", c.dir)
			service.Stderr = log
			_ = service.Run()
			time.Sleep(50 * time.Millisecond)
		}
	})
	t.Cleanup(func() {
		end()
		system.Wait()
		_ = log.Close()
		said := c.has(t, "log")
		t.Logf("the log:\n%s\nit did:\n%s", said, c.has(t, "did"))
		if strings.Contains(said, "DATA RACE") || strings.Contains(said, "panic") || strings.Contains(said, "127.0.0.1") {
			t.Error("the log")
		}
	})
	return c
}

func (c *trial) set(t *testing.T) {
	b, err := json.Marshal(c.is)
	if err != nil {
		t.Fatal(err)
	}
	c.put(t, "setting", string(b))
}

func (c *trial) version(version, fault string) string {
	return string(c.copy) + versionLine + version + " " + fault
}

// release offers a version.
func (c *trial) release(version, fault string) {
	its := says(version)
	its[nextOne] = c.version(version, fault)
	c.offer(version, its)
}

// until waits for a state of a version.
func (c *trial) until(t *testing.T, version string, state State) Status {
	t.Helper()
	var s Status
	for begun := time.Now(); time.Since(begun) < time.Minute; time.Sleep(20 * time.Millisecond) {
		if s, _ = c.client.Status(t.Context()); s.Version == version && s.State == state {
			return s
		}
	}
	t.Fatalf("%s is not %s: %+v", version, state, s)
	return s
}

// soon waits until something is so.
func soon(t *testing.T, what string, is func() bool) {
	t.Helper()
	for begun := time.Now(); !is(); time.Sleep(20 * time.Millisecond) {
		if time.Since(begun) > time.Minute {
			t.Fatal("not within a minute: ", what)
		}
	}
}

// did is what has been done to the computer since a line.
func (c *trial) did(t *testing.T, since string) string {
	t.Helper()
	_, after, isThere := strings.Cut(c.has(t, "did"), since+"\n")
	if !isThere {
		t.Fatalf("nobody did %q", since)
	}
	return after
}

func (c *trial) isReady() bool {
	_, err := os.Stat(c.folder)
	return errors.Is(err, os.ErrNotExist)
}

func (c *trial) looksIn(t *testing.T) time.Duration {
	t.Helper()
	m, err := remember(filepath.Join(c.dir, "service", "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	return time.Until(m.Look)
}

// From one version to the next with the VPN on: nothing gets past it, and it says so the whole time.
func TestFromOneVersionToTheNext(t *testing.T) {
	t.Parallel()
	c := newTrial(t)
	c.until(t, "1.0.0", Off)
	if _, err := c.client.On(t.Context(), "de-frankfurt"); err != nil {
		t.Fatal(err)
	}
	before := c.until(t, "1.0.0", On)
	soon(t, "a program reads frankfurt", func() bool { return strings.Contains(c.has(t, "did"), "reads frankfurt") })
	c.release("1.1.0", "")
	if s := c.until(t, "1.1.0", On); s.Since != before.Since || s.Reason != "" || s.Place != "de-frankfurt" {
		t.Errorf("before %+v, and now %+v", before, s)
	}
	soon(t, "everything is done", c.isReady)
	if got := c.did(t, "1.0.0 shut"); strings.Contains(got, "open internet") || strings.Contains(got, "release") || !strings.Contains(got, "1.1.0 stay nobody\n") || !strings.Contains(got, "1.1.0 reads frankfurt\n") {
		t.Error("it did:", got)
	}
	if c.has(t, "program") != c.version("1.1.0", "") || c.has(t, "iogridd.app/Contents/Info.plist") != "1.1.0" || c.has(t, "uninstall") != "how it goes" {
		t.Error("not everything has come")
	}
	// And the next one from there, while it is off.
	if _, err := c.client.Off(t.Context()); err != nil {
		t.Fatal(err)
	}
	c.until(t, "1.1.0", Off)
	soon(t, "a program is on the open internet", func() bool { return strings.HasSuffix(c.has(t, "did"), "1.1.0 reads the open internet\n") })
	c.release("1.2.0", "")
	c.until(t, "1.2.0", Off)
	soon(t, "everything is done", func() bool { return c.isReady() && c.has(t, "program") == c.version("1.2.0", "") })
	if got := c.did(t, "1.1.0 reads the open internet"); strings.Contains(got, "shut") || strings.Contains(got, "nothing") {
		t.Error("it was off, and yet it did:", got)
	}
}

// Whatever is wrong with the new one, the old one goes on, nothing gets past it, and it does not try that again at once.
func TestANewVersionThatDoesNotWork(t *testing.T) {
	t.Parallel()
	for _, fault := range []string{"ends at once", "ends after a moment", "says nothing", "reaches nobody"} {
		t.Run(fault, func(t *testing.T) {
			t.Parallel()
			c := newTrial(t)
			c.until(t, "1.0.0", Off)
			if _, err := c.client.On(t.Context(), "de-frankfurt"); err != nil {
				t.Fatal(err)
			}
			before := c.until(t, "1.0.0", On)
			c.release("1.1.0", fault)
			soon(t, "it has tried", func() bool { return strings.Contains(c.has(t, "log"), "1.1.0 did not work here, so 1.0.0 goes on") })
			if s := c.until(t, "1.0.0", On); s.Since != before.Since || s.Reason != "" {
				t.Errorf("before %+v, and now %+v", before, s)
			}
			soon(t, "a program reads frankfurt", func() bool { return strings.HasSuffix(c.has(t, "did"), "1.0.0 reads frankfurt\n") })
			if got := c.did(t, "1.0.0 shut"); strings.Contains(got, "open internet") || strings.Contains(got, "release") {
				t.Error("it did:", got)
			}
			if !c.isReady() || c.has(t, "program") != c.version("1.0.0", "") || c.has(t, "iogridd.app/Contents/Info.plist") != "1.0.0" {
				t.Error("something of it is still here")
			}
			if in := c.looksIn(t); in < 23*time.Hour {
				t.Error("it tries again in", in)
			}
		})
	}
}

// The power goes while the new version is on trial: after that the computer has the old one, and it is off as after any
// restart.
func TestThePowerGoesInTheMiddle(t *testing.T) {
	t.Parallel()
	c := newTrial(t)
	c.until(t, "1.0.0", Off)
	if _, err := c.client.On(t.Context(), "de-frankfurt"); err != nil {
		t.Fatal(err)
	}
	c.until(t, "1.0.0", On)
	c.release("1.1.0", "says nothing")
	var h handover
	soon(t, "the new one is on trial", func() bool {
		_, err := c.client.Status(t.Context())
		b, _ := os.ReadFile(c.note())
		return errors.Is(err, ErrNoService) && json.Unmarshal(b, &h) == nil
	})
	c.is.Boot = "two"
	c.set(t)
	if err := kill(h.Guard); err != nil {
		t.Fatal(err)
	}
	processes, _ := filepath.Glob("/proc/[0-9]*/exe")
	for _, one := range processes {
		if to, _ := os.Readlink(one); to == h.Program {
			pid, _ := strconv.Atoi(strings.Split(one, "/")[2])
			_ = kill(pid)
		}
	}
	if len(processes) == 0 {
		t.Skip("this system does not say which programs run")
	}
	c.until(t, "1.0.0", Off)
	soon(t, "a program is on the open internet", func() bool { return strings.HasSuffix(c.has(t, "did"), "1.0.0 reads the open internet\n") })
	if got := c.did(t, "1.0.0 shut"); strings.Contains(got, "stay") {
		t.Error("it did:", got)
	}
	if !c.isReady() || c.has(t, "program") != c.version("1.0.0", "") {
		t.Error("something of it is still here")
	}
}

// How a run of the service has begun.
func TestBegin(t *testing.T) {
	t.Parallel()
	const program = "/in/its/place"
	for name, one := range map[string]struct {
		note             string
		version, boot    string
		self             string
		isPart, isOpen   bool
		isSomethingThere bool
	}{
		"as always":                    {"", "1.0.0", "one", program, false, false, false},
		"half a note":                  {`{"to":"1.1`, "1.0.0", "one", program, false, false, false},
		"the new one":                  {`{"to":"1.1.0","program":"/new","boot":"one"}`, "1.1.0", "one", "/new", true, true, true},
		"the old one is back":          {`{"to":"1.1.0","program":"/new","boot":"one"}`, "1.0.0", "one", program, true, false, false},
		"the power went before":        {`{"to":"1.1.0","program":"/new","boot":"one"}`, "1.0.0", "two", program, false, false, false},
		"the power went after":         {`{"to":"1.1.0","program":"/new","boot":"one"}`, "1.1.0", "two", program, false, true, true},
		"another one was installed":    {`{"to":"1.1.0","program":"/new","boot":"one"}`, "1.2.0", "two", program, false, false, false},
		"it ended before it was ready": {`{"to":"1.1.0","program":"/new","boot":"one"}`, "1.1.0", "one", program, false, true, true},
	} {
		s := newShop(t)
		s.put(t, "service/update/something", "")
		if one.note != "" {
			s.put(t, "service/update/handover.json", one.note)
		}
		before, isOpen := s.begin(one.version, one.boot, one.self)
		if (before != nil) != one.isPart || isOpen != one.isOpen {
			t.Errorf("%s: %+v %t", name, before, isOpen)
		}
		if _, err := os.Stat(filepath.Join(s.folder, "something")); (err == nil) != one.isSomethingThere {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// back is a world whose service has just been under another version, which did not work.
func back(t *testing.T, change func(*world, *handover)) *world {
	w := newWorld(t)
	w.on(t, "de-frankfurt")
	w.until(t, On, "de-frankfurt", 20*time.Second)
	w.end()
	s := newShop(t)
	s.folder = filepath.Join(w.folder, "update")
	w.new = s.updates
	h := handover{From: "1.2.3", To: "1.2.4", Program: "/new", Boot: "one", At: wall(), On: true, Since: "2026-12-31T10:00:00Z", Rules: "nobody"}
	w.pretend.mu.Lock()
	w.did, w.now = []string{"before"}, routes{}
	w.pretend.mu.Unlock()
	change(w, &h)
	b, err := json.Marshal(h)
	if err != nil {
		t.Fatal(err)
	}
	if err := write(s.note(), b); err != nil {
		t.Fatal(err)
	}
	w.start(t)
	return w
}

// There is no way to our server just then. For as long as a hand-over may take, that opens nothing. Then the person has
// their own internet, as always when no VPN can be had.
func TestItStaysShutForAMomentAlone(t *testing.T) {
	t.Parallel()
	w := back(t, func(w *world, h *handover) {
		h.At = wall().Add(-shutFor + 6*time.Second)
		w.ours.mu.Lock()
		w.status = 500
		w.ours.mu.Unlock()
	})
	begun := time.Now()
	s := w.until(t, Connecting, "de-frankfurt", time.Second)
	if s.Since != "2026-12-31T10:00:00Z" {
		t.Errorf("%+v", s)
	}
	for time.Since(begun) < 4*time.Second {
		if got := w.reads(t.Context()); got != "nothing" {
			t.Fatalf("a program reads %q after %s", got, time.Since(begun))
		}
		time.Sleep(50 * time.Millisecond)
	}
	for begun := time.Now(); w.reads(t.Context()) == "nothing" && time.Since(begun) < 20*time.Second; {
		time.Sleep(50 * time.Millisecond)
	}
	w.expect(t, "the open internet", "before", "stay nobody", "release")
	if s := w.until(t, Connecting, "de-frankfurt", time.Second); s.Since != "" || s.Reason != ServiceDown {
		t.Errorf("%+v", s)
	}
}

// The firewall does not take its rules any more: then everything is open, and it does not say that it is not.
func TestItCannotStayShut(t *testing.T) {
	t.Parallel()
	w := back(t, func(w *world, _ *handover) {
		w.pretend.mu.Lock()
		w.did, w.refuses = nil, true
		w.pretend.mu.Unlock()
	})
	if s, err := w.client.Status(t.Context()); err != nil || s.State != Connecting || s.Since != "" || s.Reason != NoWayBeside {
		t.Errorf("%+v %v", s, err)
	}
	w.soon(t, "the open internet")
}

// A clock that was wrong keeps nobody from the internet.
func TestAWrongClockShutsNobodyOut(t *testing.T) {
	t.Parallel()
	w := back(t, func(_ *world, h *handover) { h.At = wall().Add(1000 * day) })
	if in := time.Until(w.engine.shutUntil); in > shutFor {
		t.Error("it stays shut for", in)
	}
}

// hands gives the loop a version, as renew does.
func (w *world) hands(t *testing.T, program string) error {
	t.Helper()
	n := &successor{version: number3("1.2.4"), program: program, said: make(chan error, 1)}
	select {
	case w.engine.comes <- n:
		return <-n.said
	case <-time.After(30 * time.Second):
		t.Fatal("the loop does not take it")
		return nil
	}
}

func TestWhenItDoesNotHandOver(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.end()
	s := newShop(t)
	s.folder = filepath.Join(w.folder, "update")
	s.put(t, "program", "#!/bin/sh\ncat >/dev/null\n")
	w.new = s.updates
	w.start(t)
	w.on(t, "de-frankfurt")
	before := w.until(t, On, "de-frankfurt", 20*time.Second)

	// Somebody enters the code of a month.
	w.engine.asking.Lock()
	err := w.hands(t, "/no/such/program")
	w.engine.asking.Unlock()
	if !errors.Is(err, errNotNow) || slices.Contains(w.done(), "shut") {
		t.Error(err, w.done())
	}

	// The next version does not start: the VPN goes on as it was, without another way to another computer.
	tries := func() int {
		w.ours.mu.Lock()
		defer w.ours.mu.Unlock()
		return w.count
	}
	had := tries()
	if err := w.hands(t, "/no/such/program"); !errors.Is(err, os.ErrNotExist) {
		t.Error(err)
	}
	if s := w.until(t, On, "de-frankfurt", 5*time.Second); s.Since != before.Since || tries() != had {
		t.Errorf("%+v, asked %d and %d times", s, had, tries())
	}
	w.soon(t, "frankfurt")
	if did := w.done(); !slices.Equal(did[len(did)-2:], []string{"shut", "take utun0 en1 1"}) {
		t.Error(did)
	}
	if _, err := os.Stat(s.note()); err == nil {
		t.Error("the note is still there")
	}
	w.engine.mu.Lock()
	in := time.Until(w.engine.memory.Look)
	w.engine.mu.Unlock()
	if in < 23*time.Hour {
		t.Error("it tries again in", in)
	}
}

// It asks only what the person is doing. The loop is not there, so nothing else happens meanwhile.
func TestWhoeverIsSwitchingItOnGoesFirst(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.end()
	s := newShop(t)
	s.put(t, "program", "#!/bin/sh\ncat >/dev/null\n")
	e := w.engine
	e.updates = s.updates
	try := func() error { return e.handOver(&successor{version: number3("1.2.4"), program: "/no/such/program"}) }
	e.want(true, "de-frankfurt")
	if err := try(); !errors.Is(err, errNotNow) {
		t.Error("before the loop has heard of it:", err)
	}
	e.n, e.status.State = e.wish.n, Connecting
	if err := try(); !errors.Is(err, errNotNow) {
		t.Error("the first try:", err)
	}
	// It goes on trying for ever, and the next version may be what helps.
	e.status.Reason = ServiceDown
	if err := try(); !errors.Is(err, os.ErrNotExist) {
		t.Error("on, and nobody is there:", err)
	}
	// What cannot be written down would be tried again and again.
	e.status.State, e.memory.file = Off, filepath.Join(s.dir, "program", "state.json")
	if err := try(); err == nil || errors.Is(err, os.ErrNotExist) {
		t.Error("the disk is full:", err)
	}
	if did := w.done(); slices.Contains(did, "shut") {
		t.Error("it was not on, and yet:", did)
	}
}

// The service has ended before it could say anything: then there is nothing to guard.
func TestNobodyTellsTheGuard(t *testing.T) {
	t.Parallel()
	if err := watch(strings.NewReader(""), os.Getppid(), Client{"/no/such/socket"}, "/no/such/program", time.Hour, time.Hour, time.Hour); err == nil {
		t.Error("it guards nothing")
	}
}
