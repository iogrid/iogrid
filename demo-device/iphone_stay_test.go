//go:build linux

package main

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/iogrid/iogrid/demo-device/internal/keep"
	depot "github.com/iogrid/iogrid/demo-device/internal/keep/madeup"
)

// visitOnMac is an iPhone that stays, on a Mac that is new.
type visitOnMac struct {
	*world
	device
	udid    string
	service *depot.Service
	stop    func() // somebody ends the program
	hello   map[string]any
}

// newIPhones is the service, with short times for iPhones, too.
func newIPhones(t *testing.T) *depot.Service {
	quickly(t)
	rest, listen, short, long, settings, end := toRest, toListen, shortStand, longStand, forSettings, atTheEnd
	toRest, forSettings = 5*time.Second, 0
	t.Cleanup(func() {
		toRest, toListen, shortStand, longStand, forSettings, atTheEnd = rest, listen, short, long, settings, end
	})
	t.Setenv("STAND_IN_GROUPS", "group.shop")
	service := newPhones(t)
	service.Ends = 30 // a build host can stand still for some seconds
	return service
}

func opensIPhone(t *testing.T, service *depot.Service, before ...func(*visitOnMac)) *visitOnMac {
	t.Helper()
	address, phoneKey := service.Open()
	o := &visitOnMac{world: &world{t: t, folder: standInsFor(t), relay: newRelay(t), ended: make(chan error, 1), log: &safe{}}, service: service}
	o.udid = cmp.Or(map[string]string{"small": "SMALL", "large": "PROMAX", "tablet": "IPAD"}[ofSize], "SEVENTEEN")
	o.device = device{filepath.Join(o.folder, "Devices", o.udid, "data")}
	must(t, os.MkdirAll(o.data, 0o700))
	t.Setenv("STAND_IN_DATA", o.data)
	t.Cleanup(o.kills)
	log.SetFlags(0)
	log.SetOutput(o.log)
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("log:\n%s\ncalls:\n%s\nthe service:\n%s", o.log, strings.Join(o.calls(), "\n"), strings.Join(service.Calls(), "\n"))
		}
	})
	for _, does := range before {
		does(o)
	}
	s := settings{url: "ws" + strings.TrimPrefix(o.relay.URL, "http"), key: key, app: "app.zip", sources: "swift",
		work: t.TempDir(), reports: filepath.Join(o.folder, "build"), first: 2 * time.Second, whole: ofOwner, size: ofSize}
	ofOwner, ofSize = nil, ""
	if s.whole != nil && len(s.whole.apps) > 0 {
		s.app = s.whole.apps[0].File
	}
	stopped, stop := context.WithCancel(context.Background())
	var err error
	s.kept, err = newStay(address, phoneKey, s.work, stopped.Done())
	must(t, err)
	o.demo, o.stop = newDemo(s), stop
	ctx, cancel := context.WithTimeout(stopped, time.Minute)
	t.Cleanup(cancel)
	go func() { o.ended <- o.demo.run(ctx) }()
	return o
}

func (o *visitOnMac) opened() *visitOnMac {
	o.t.Helper()
	o.connected()
	for _, g := range o.until("the app", isState(running)) {
		if g.message["t"] == "hello" {
			o.hello = g.message
		}
	}
	return o
}

// ends closes the visit and wants what the service has heard at last.
func (o *visitOnMac) ends(want string) {
	o.t.Helper()
	if err := o.end(); err != nil {
		o.t.Errorf("the end: %v", err)
	}
	o.last(want)
}

func (o *visitOnMac) last(want string) {
	o.t.Helper()
	if said := o.service.Done(); said != want {
		o.t.Errorf("the last word is %s and not %s", said, want)
	}
	if left, _ := filepath.Glob(filepath.Join(o.demo.work, "phone.copy-*")); left != nil {
		o.t.Errorf("a copy is left: %v", left)
	}
}

func (o *visitOnMac) times(call string) (n int) {
	for _, one := range o.calls() {
		if strings.HasPrefix(one, call) {
			n++
		}
	}
	return n
}

var found = regexp.MustCompile(`^the app: sign-in (NEW|SAME) (\S+), (\S+), setting (\S+), typed "(.*)", (.*?)(?:, group.*)?$`)

// app is what the app has found when it was opened the first time.
type finds struct{ sign, id, keys, setting, typed, left, all string }

func (o *visitOnMac) app() (f finds) {
	o.t.Helper()
	o.has("the app: sign-in")
	for _, call := range o.calls() {
		if m := found.FindStringSubmatch(call); m != nil {
			return finds{m[1], m[2], m[3], m[4], m[5], m[6], call}
		}
	}
	o.t.Fatal("the app says nothing")
	return
}

// same wants that the app goes on where the other phone was.
func (o *visitOnMac) same(was finds) finds {
	o.t.Helper()
	is := o.app()
	if is.sign != "SAME" || is.id != was.id || is.keys != was.keys {
		o.t.Errorf("another phone: %s\nand not:       %s", is.all, was.all)
	}
	return is
}

// The visitor closes his iPhone and opens it later, on another Mac. Nobody waits for a second start.
func TestIPhoneStays(t *testing.T) {
	service := newIPhones(t)
	first := opensIPhone(t, service).opened()
	was := first.app()
	if was.sign != "NEW" || !strings.Contains(was.all, "group.shop has NOTHING") {
		t.Errorf("a new phone: %s", was.all)
	}
	first.send(`{"t":"text","text":"typed at last"}`)
	first.has("letters: typed at last")
	first.ends(`{"last_save":1}`)
	first.has("xcrun simctl boot", "xcrun simctl get_app_container SEVENTEEN com.example.shop data", "xcrun simctl launch --terminate-running-process SEVENTEEN com.example.shop",
		"letters: typed", "xcrun simctl launch SEVENTEEN "+safari, "xcrun simctl terminate SEVENTEEN com.example.shop", "xcrun simctl shutdown SEVENTEEN")
	v := service.Versions()[0]
	if v.Recipe != "iphone-1" || v.System != "26.5" || bytes.Contains(v.Package, []byte("typed")) {
		t.Errorf("the version: %s %s", v.Recipe, v.System)
	}
	for _, name := range []string{"half", "a picture", containerList} {
		if parts := inside(t, v.Package, "group.shop"); slices.ContainsFunc(parts, func(one string) bool { return strings.Contains(one, name) }) {
			t.Errorf("%s is in the package: %q", name, parts)
		}
	}

	second := opensIPhone(t, service).opened()
	is := second.same(was)
	if is.typed != "typed at last" || is.setting != "of-"+was.id || is.left != "it has left" || !strings.Contains(is.all, "group.shop has group.shop-of-"+was.id) {
		t.Errorf("the app has found: %s", is.all)
	}
	its, _ := second.ofPhone()
	if slices.ContainsFunc(its, func(one process) bool { return stateOf(one.pid) == "T" }) {
		t.Errorf("the phone does not go on after the data is in: %v", its)
	}
	if n := second.times("xcrun simctl boot SEVENTEEN"); n != 1 || second.times("xcrun simctl install") != 1 {
		t.Errorf("the phone was started %d times", n)
	}
	home, groups := second.containers()
	for _, folder := range []string{home, groups[0][1]} {
		if list, err := os.ReadFile(filepath.Join(folder, containerList)); err != nil || !strings.HasSuffix(string(list), " of "+second.data) {
			t.Errorf("iOS's own list: %q, %v", list, err)
		}
	}
	for _, name := range []string{"Library/Caches", "tmp"} {
		if all, err := os.ReadDir(filepath.Join(home, name)); err != nil || len(all) != 0 {
			t.Errorf("%s: %v, %v", name, all, err)
		}
	}
	second.ends(`{"last_save":1}`)
	if n := len(service.Versions()); n != 2 {
		t.Errorf("%d versions", n)
	}
	for _, o := range []*visitOnMac{first, second} {
		if said := o.log.String(); strings.Contains(said, "may not be in this save") || !strings.Contains(said, "the app is at rest after 0.") {
			t.Error("the end was not in order, or nothing says when the app was at rest")
		}
		for _, secret := range []string{"THE KEY", "typed at last", was.id, was.keys, "openings/"} {
			if strings.Contains(o.log.String(), secret) || secret == "THE KEY" && strings.Contains(strings.Join(o.calls(), "\n"), secret) {
				t.Errorf("%q is where it should not be", secret)
			}
		}
	}
	// He changes a setting and closes the phone at once.
	third := opensIPhone(t, service).opened()
	third.same(was)
	must(t, third.sets("made-at-last"))
	third.ends(`{"last_save":1}`)
	fourth := opensIPhone(t, service).opened()
	if is := fourth.same(was); is.setting != "made-at-last" {
		t.Errorf("the setting that was made before the end is lost: %s", is.all)
	}
	fourth.end()
}

// inside lists what is in a package, each file with what it holds.
func inside(t *testing.T, raw []byte, groups ...string) (all []string) {
	t.Helper()
	folder := t.TempDir()
	file := filepath.Join(folder, "phone.data")
	must(t, os.WriteFile(file, raw, 0o600))
	p, err := keep.Open(file)
	must(t, err)
	defer func() { _ = p.Close() }()
	if p.App != "com.example.shop" {
		t.Errorf("it is the folder of %q", p.App)
	}
	if !slices.Equal(p.Groups, groups) {
		t.Errorf("the shared folders are %q", p.Groups)
	}
	folders := make([]string, len(groups))
	for i := range folders {
		folders[i] = filepath.Join(folder, fmt.Sprintf("group-%d", i+1))
	}
	must(t, p.Unpack(t.Context(), keep.IPhone(filepath.Join(folder, "keychain"), filepath.Join(folder, "home"), folders)))
	must(t, filepath.WalkDir(folder, func(path string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && path != file {
			raw, _ := os.ReadFile(path)
			name, _ := filepath.Rel(folder, path)
			all = append(all, name+" "+string(raw[:min(len(raw), 60)]))
		}
		return err
	}))
	return all
}

// becomes waits for it, on a busy machine also long.
func becomes(t *testing.T, what string, is func() bool) {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); !is(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("never: %s", what)
		}
	}
}

// While he uses it the phone stands still for a moment, with all its programs, and goes on. Then somebody ends the program: what there is, is
// saved at once, and then all of it, in order.
func TestIPhoneInUse(t *testing.T) {
	t.Setenv("STAND_IN_BUSY", "yes")
	service := newIPhones(t)
	service.Every = 1
	forSettings = 1500 * time.Millisecond // the made-up iOS writes them down after 0.9 s
	o := opensIPhone(t, service).opened()
	was := o.app()
	number := func(all []string, name string) int {
		for _, one := range all {
			if n, is := strings.CutPrefix(one, name+" "); is {
				k, _ := strconv.Atoi(n)
				return k
			}
		}
		t.Fatalf("no %s in the package: %q", name, all)
		return 0
	}
	for i := range 3 {
		setting := fmt.Sprintf("made-by-touch-%d", i+1)
		must(t, o.sets(setting))
		before := o.times(goesOn)
		o.send(`{"t":"touch","phase":"down","x":0.5,"y":0.25,"id":0}`)
		arrives(func() bool { return len(service.Versions()) > i })
		if n := len(service.Versions()); n != i+1 {
			t.Fatalf("%d versions after touch %d", n, i+1)
		}
		all := inside(t, service.Versions()[i].Package, "group.shop")
		a, b := number(all, "home/Documents/count"), number(all, "group-1/count")
		if a < 2 || a != b && a != b+1 {
			t.Errorf("the copy is not of one moment: %d in the app's folder and %d in the shared one", a, b)
		}
		// iOS had it in its memory only at first.
		if !slices.Contains(all, "home/Library/Preferences/com.example.shop.plist "+setting) {
			t.Errorf("save %d has not the setting that the app has made: %q", i+1, all)
		}
		becomes(t, "the app notes that it stood still and goes on", func() bool { return o.times(goesOn) > before })
		now, err := os.ReadFile(filepath.Join(o.home(), "Documents/count"))
		must(t, err)
		if n, _ := strconv.Atoi(string(now)); n <= a {
			t.Errorf("the phone does not go on: %d after %d", n, a)
		}
	}
	its, others := o.ofPhone()
	if len(its) < 6 || len(others) != 2 {
		t.Fatalf("the programs: %v and %v", its, others)
	}
	stands := func(one process) bool { return stateOf(one.pid) == "T" }
	if slices.ContainsFunc(its, stands) || slices.ContainsFunc(others, stands) {
		t.Errorf("something stands still after a save: %v and %v", its, others)
	}
	if strings.Contains(o.log.String(), "that keep the settings") || o.asksForSettings() != 0 {
		t.Error("iOS's keeper of settings was ended while the app runs")
	}
	if o.times("xcrun simctl shutdown") != 0 || !strings.Contains(o.log.String(), "the phone stood still for 0.") {
		t.Error("the phone was ended for it, or nothing is said")
	}
	time.Sleep(1500 * time.Millisecond)
	if n := len(service.Versions()); n != 3 {
		t.Errorf("nobody has touched it, and there are %d versions", n)
	}
	// The same without a save: from the moment that it says so all of them stand still, and nothing else does.
	still, err := (&phone{udid: filepath.Base(filepath.Dir(o.data))}).stop(t.Context())
	must(t, err)
	if left, err := moving(still.pids); err != nil || len(left) > 0 || len(still.pids) != len(its) {
		t.Errorf("of %d programs %v stand still, and %v of them do not: %v", len(its), still.pids, left, err)
	}
	if slices.ContainsFunc(its, func(one process) bool { return !stands(one) }) || slices.ContainsFunc(others, stands) {
		t.Errorf("one goes on, or one of another phone stands still: %v and %v", its, others)
	}
	still.goOn()
	becomes(t, "they go on", func() bool { return !slices.ContainsFunc(its, stands) })

	must(t, o.sets("made-at-last"))
	o.stop()
	if err := o.wait(); err != nil && !errors.Is(err, context.Canceled) {
		t.Errorf("it ends with %v", err)
	}
	o.last(`{"last_save":5}`)
	all := inside(t, service.Versions()[3].Package, "group.shop")
	if a, b := number(all, "home/Documents/count"), number(all, "group-1/count"); a != b && a != b+1 {
		t.Errorf("the save at once is not of one moment: %d in the app's folder and %d in the shared one", a, b)
	}
	if slices.ContainsFunc(all, func(one string) bool {
		return strings.HasPrefix(one, "home/Documents/left") || strings.HasPrefix(one, "home/Documents/asked")
	}) {
		t.Error("the save at once has waited for the app")
	}
	t.Setenv("STAND_IN_BUSY", "")
	next := opensIPhone(t, service).opened()
	if is := next.same(was); is.setting != "made-at-last" || is.left != "it has left" {
		t.Errorf("after the stop signal: %s", is.all)
	}
	next.end()
}

// An app that needs its time on leaving gets it, and one that ends then is not waited for.
func TestIPhoneLeaves(t *testing.T) {
	const missing = "what the app writes when it leaves the glass may not be in this save: "
	for name, one := range map[string]struct {
		env  [2]string
		want string // what the app finds the next time
		said string // in the log
	}{
		"slow":         {[2]string{"STAND_IN_LEAVES", "700ms"}, "it has left", "the app is at rest after 1."},
		"ends then":    {[2]string{"STAND_IN_SAFARI", "app ends"}, "it has left", ""},
		"never":        {[2]string{"STAND_IN_LEAVES", "1m"}, "NOTHING", missing + "iOS has not put it to rest in 2 s"},
		"no Safari":    {[2]string{"STAND_IN_SAFARI", "no"}, "NOTHING", missing + "iOS has not put it to rest in 2 s: xcrun simctl launch: "},
		"Safari later": {[2]string{"STAND_IN_SAFARI", "later"}, "it has left", "the app is at rest after 1."},
		"no log":       {[2]string{"STAND_IN_LOG", "no"}, "it has left", "iOS does not say when the app is at rest: "},
	} {
		t.Run(name, func(t *testing.T) {
			service, missed := newIPhones(t), one.want == "NOTHING" || name == "no log"
			if missed {
				toRest = 2 * time.Second
			}
			toListen = 500 * time.Millisecond
			t.Setenv(one.env[0], one.env[1])
			o := opensIPhone(t, service).opened()
			was, from := o.app(), time.Now()
			o.ends(`{"last_save":1}`)
			if long := time.Since(from); long > 4*time.Second {
				t.Errorf("the end needs %v", long)
			}
			if said := o.log.String(); !strings.Contains(said, one.said) || strings.Contains(said, missing) != missed {
				t.Errorf("it does not say %q", one.said)
			}
			t.Setenv(one.env[0], "")
			next := opensIPhone(t, service).opened()
			if is := next.same(was); is.left != one.want {
				t.Errorf("on leaving the app wrote %q and not %q", is.left, one.want)
			}
			next.end()
		})
	}
}

// What he touches and then closes the phone gets a moment to reach the app, and only that.
func TestLastTouchArrives(t *testing.T) {
	service := newIPhones(t)
	toArrive = time.Second // newPhones takes it back
	o := opensIPhone(t, service).opened()
	before := o.times("xcrun simctl launch SEVENTEEN " + safari)
	from := time.Now()
	o.send(`{"t":"touch","phase":"down","x":0.5,"y":0.25,"id":0}`)
	o.has("screen: touch down")
	over := make(chan error, 1)
	go func() { over <- o.end() }()
	for o.times("xcrun simctl launch SEVENTEEN "+safari) == before && time.Since(from) < 10*time.Second {
		time.Sleep(5 * time.Millisecond)
	}
	if long := time.Since(from); long < time.Second {
		t.Errorf("the app is taken off the glass %v after the touch", long)
	}
	must(t, <-over)
	toArrive = time.Hour // nobody has touched the next one
	next := opensIPhone(t, service).opened()
	next.ends(`{"last_save":1}`)
}

// The line to the relay breaks beside the data, which has a way of its own to the service: while a save goes out, after the relay has said that
// the visit is over, and so that the relay can say it only when this side comes back. Each time the phone is saved, and once in order.
func TestIPhoneLineBreaks(t *testing.T) {
	service := newIPhones(t)
	service.Every = 1
	service.Fails("PUT /data", depot.Fault{After: time.Second})
	o := opensIPhone(t, service).opened()
	was := o.app()
	o.send(`{"t":"touch","phase":"down","x":0.5,"y":0.25,"id":0}`)
	const packs = "the phone stood still for "
	arrives(func() bool { return strings.Contains(o.log.String(), packs) })
	time.Sleep(200 * time.Millisecond) // it goes out now, and the service takes a second for it
	_ = o.conn.CloseNow()
	if n := len(service.Versions()); n != 0 || !strings.Contains(o.log.String(), packs) {
		t.Errorf("no save is on its way: %d versions", n)
	}
	o.opened() // it comes back, with the phone as it is
	arrives(func() bool { return len(service.Versions()) > 0 })
	if n := len(service.Versions()); n != 1 || o.times("xcrun simctl shutdown") != 0 || o.times("xcrun simctl boot SEVENTEEN") != 1 {
		t.Errorf("%d versions after a line that broke during a save", n)
	}
	// Now the line breaks and the visitor closes the phone: the relay can say so only when this side asks.
	o.relay.say(http.StatusServiceUnavailable)
	_ = o.conn.CloseNow()
	must(t, o.sets("without-a-line"))
	time.Sleep(700 * time.Millisecond)
	if n := o.times("xcrun simctl shutdown"); n != 0 {
		t.Error("the phone ends because its line has broken")
	}
	o.relay.say(http.StatusGone)
	if err := o.wait(); err != nil {
		t.Errorf("the end: %v", err)
	}
	// The finger that the broken line has lifted is a touch, too, so there may be a save for it.
	if n := len(service.Versions()); n < 2 || n > 3 {
		t.Errorf("%d versions at the end", n)
	}
	o.last(fmt.Sprintf(`{"last_save":%d}`, len(service.Versions())))

	// The relay says that it is over, and is away before the phone is saved.
	service.Every = 0
	next := opensIPhone(t, service).opened()
	if is := next.same(was); is.setting != "without-a-line" || is.left != "it has left" {
		t.Errorf("after the line broke: %s", is.all)
	}
	must(t, next.sets("at-the-end"))
	must(t, next.end())
	next.last(`{"last_save":1}`)
	if n := strings.Count(next.log.String(), "connected"); n != 1 {
		t.Errorf("it connects %d times: nothing is left to say to the relay at the end", n)
	}

	// Somebody ends the program while it has no line.
	last := opensIPhone(t, service).opened()
	if is := last.same(was); is.setting != "at-the-end" {
		t.Errorf("the next time: %s", is.all)
	}
	last.relay.say(http.StatusServiceUnavailable)
	_ = last.conn.CloseNow()
	must(t, last.sets("stopped-without-a-line"))
	time.Sleep(200 * time.Millisecond)
	last.stop()
	if err := last.wait(); err != nil && !errors.Is(err, context.Canceled) {
		t.Errorf("it ends with %v", err)
	}
	last.last(`{"last_save":2}`)
	again := opensIPhone(t, service).opened()
	if is := again.same(was); is.setting != "stopped-without-a-line" {
		t.Errorf("after the stop signal: %s", is.all)
	}
	again.end()
}

// The program has only time for the save at once: that one counts, and the service hears that the end is not in it.
func TestIPhoneStopSignal(t *testing.T) {
	service := newIPhones(t)
	service.Fails("PUT /data", depot.Fault{}, depot.Fault{Status: 413})
	o := opensIPhone(t, service).opened()
	was := o.app()
	o.stop()
	if err := o.wait(); err == nil || !strings.Contains(err.Error(), "is not as it was at the end the next time") {
		t.Errorf("it ends with %v", err)
	}
	o.last(`{"last_save":1,"why":"too_large"}`)
	if n := len(service.Versions()); n != 1 {
		t.Errorf("%d versions", n)
	}
	next := opensIPhone(t, service).opened()
	next.same(was)
	// The other way round: the save at once fails, and the one in order counts.
	service.Fails("PUT /data", depot.Fault{Status: 413})
	next.stop()
	_ = next.wait()
	next.last(`{"last_save":2}`)
	if n := len(service.Versions()); n != 2 || !strings.Contains(next.log.String(), "the save at once does not count") {
		t.Errorf("%d versions", n)
	}
}

// Somebody plays without a pause: the phone is saved all the same, and once more when he lets go, for what may have been missing.
func TestIPhoneNeverRests(t *testing.T) {
	service := newIPhones(t)
	service.Every = 1
	forSettings = 1500 * time.Millisecond
	o := opensIPhone(t, service).opened()
	o.send(`{"t":"touch","phase":"down","x":0.5,"y":0.25,"id":0}`)
	for end := time.Now().Add(15 * time.Second); len(service.Versions()) == 0 && time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
		o.send(`{"t":"touch","phase":"move","x":0.5,"y":0.25,"id":0}`)
	}
	must(t, o.sets("made-while-he-plays"))
	arrives(func() bool { return len(service.Versions()) > 1 })
	time.Sleep(2500 * time.Millisecond)
	if n := len(service.Versions()); n != 2 {
		t.Fatalf("%d versions", n)
	}
	if all := inside(t, service.Versions()[1].Package, "group.shop"); !slices.Contains(all, "home/Library/Preferences/com.example.shop.plist made-while-he-plays") {
		t.Errorf("the setting is missing: %q", all)
	}
	o.ends(`{"last_save":3}`)
}

// He plays without a pause and lets go when the save begins: nothing is touched after it, and the next one has what this one may lack.
func TestLetsGoWhenSaved(t *testing.T) {
	service := newIPhones(t)
	service.Every = 1
	address, phoneKey := service.Open()
	k, err := newStay(address, phoneKey, t.TempDir(), nil)
	must(t, err)
	k.log, k.rest = t.Logf, 300*time.Millisecond
	must(t, k.Begin(t.Context()))
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	var saves atomic.Int32
	plays := make(chan struct{})
	go func() {
		defer close(plays)
		for ; saves.Load() == 0 && ctx.Err() == nil; time.Sleep(10 * time.Millisecond) {
			k.touched()
		}
	}()
	k.inUse(ctx, func(_ context.Context, file string, _ int64) (keep.Head, error) {
		saves.Add(1)
		return keep.Head{Recipe: keep.RecipeIPhone, System: "26.5"}, os.WriteFile(file, []byte("a package"), 0o600)
	})
	<-plays
	if n := saves.Load(); n != 2 {
		t.Errorf("%d saves", n)
	}
}

// A phone that has gone off by itself can leave a program behind that still writes: then the save at the end is made again, but not for ever.
func TestLastSaveAgain(t *testing.T) {
	service := newIPhones(t)
	settle := toCalm
	defer func() { toCalm = settle }()
	ends := func(changes int) error {
		address, phoneKey := service.Open()
		k, err := newStay(address, phoneKey, t.TempDir(), nil)
		must(t, err)
		k.log, k.opened = t.Logf, true
		must(t, k.Begin(t.Context()))
		k.began = true
		n := 0
		return k.end(t.Context(), nil, func(context.Context) error { return nil }, func(_ context.Context, file string, _ int64) (keep.Head, error) {
			if n++; n <= changes {
				return keep.Head{}, fmt.Errorf("a file is away: %w", keep.ErrChanged)
			}
			return keep.Head{Recipe: keep.RecipeIPhone, System: "26.5"}, os.WriteFile(file, []byte("a package"), 0o600)
		})
	}
	if err := ends(2); err != nil || len(service.Versions()) != 1 || service.Done() != `{"last_save":1}` {
		t.Errorf("after two changes: %v, %d versions, %s", err, len(service.Versions()), service.Done())
	}
	toCalm = 1500 * time.Millisecond
	from := time.Now()
	if err := ends(1000); err == nil || len(service.Versions()) != 1 || service.Done() != `{"last_save":0,"why":"not_packed"}` {
		t.Errorf("without an end: %v, %d versions, %s", err, len(service.Versions()), service.Done())
	}
	if took := time.Since(from); took > 10*time.Second {
		t.Errorf("it tries for %v", took)
	}
}

// iOS does not write the settings down in time: the save has all the rest, and the log says what may be missing.
func TestIPhoneSlowSettings(t *testing.T) {
	service := newIPhones(t)
	atTheEnd = 200 * time.Millisecond
	t.Setenv("STAND_IN_SETTINGS", "slow")
	o := opensIPhone(t, service).opened()
	const said = "the settings of the last seconds may not be in this save"
	o.ends(`{"last_save":1}`)
	if strings.Count(o.log.String(), said) != 1 || o.times("xcrun simctl shutdown") != 1 {
		t.Error("nobody says that the end may lack settings, or the phone does not end")
	}
}

func (o *visitOnMac) asksForSettings() (n int) {
	for _, one := range o.calls() {
		if strings.HasPrefix(one, "xcrun simctl spawn") && strings.Contains(one, " defaults export ") {
			n++
		}
	}
	return n
}

// iOS's keeper of settings ends without writing down what it had in its memory. That happened on real Macs, twice.
func TestIPhoneForgottenSettings(t *testing.T) {
	const of, shared, putIn = "home/Library/Preferences/com.example.shop.plist ", "group-1/Library/Preferences/group.shop.plist ", "they are put in"
	dict := func(inside string) string { return `<plist version="1.0"><dict>` + inside + "</dict></plist>" }
	for name, c := range map[string]struct {
		keeper, answer, was, sets, ofGroup string
		want                               []string // in the package
		putIn                              int
	}{
		"it forgets":                      {keeper: "forgets", was: "old", sets: "new", want: []string{of + "new"}, putIn: 1},
		"there was no file":               {keeper: "forgets", sets: "first", want: []string{of + "first"}, putIn: 1},
		"those of a shared folder":        {keeper: "forgets", was: "same", sets: "same", ofGroup: "both", want: []string{of + "same", shared + "both"}, putIn: 1},
		"it forgets nothing":              {was: "old", sets: "new", want: []string{of + "new"}},
		"it writes more than it has said": {keeper: "at its end", answer: "older", was: "old", sets: "newest", want: []string{of + "newest"}},
		"it says that there are none":     {keeper: "forgets", answer: dict(""), was: dict("<key>a</key><true/>"), sets: "-", want: []string{of + dict("<key>a</key><true/>")[:60]}},
		"the same in other words": {keeper: "forgets", answer: dict("<key>b</key><true/><key>a</key><true/>"), was: dict("<key>a</key><true/><key>b</key><true/>"), sets: "-",
			want: []string{of + dict("<key>a</key><true/><key>b</key><true/>")[:60]}},
		"it says nothing in time": {keeper: "forgets", answer: "late", was: "old", sets: "new", want: []string{of + "old"}},
	} {
		t.Run(name, func(t *testing.T) {
			service := newIPhones(t)
			was := toAsk
			t.Cleanup(func() { toAsk = was })
			if c.answer == "late" {
				toAsk = 300 * time.Millisecond
			}
			t.Setenv("STAND_IN_SETTINGS", c.keeper)
			t.Setenv("STAND_IN_ANSWER", c.answer)
			o := opensIPhone(t, service).opened()
			file := filepath.Join(o.home(), "Library/Preferences/com.example.shop.plist")
			if c.was != "" {
				must(t, os.WriteFile(file, []byte(c.was), 0o600))
			}
			if c.ofGroup != "" {
				_, groups := o.containers()
				must(t, os.RemoveAll(filepath.Join(groups[0][1], "Library/Preferences"))) // nobody has written any there
				must(t, os.WriteFile(o.beside("settings of group.shop"), []byte(c.ofGroup), 0o600))
			}
			must(t, o.sets(c.sets))
			from := time.Now()
			o.ends(`{"last_save":1}`)
			if took := time.Since(from); took > 20*time.Second {
				t.Errorf("the end takes %v", took)
			}
			all := inside(t, service.Versions()[0].Package, "group.shop")
			for _, want := range c.want {
				if !slices.Contains(all, want) {
					t.Errorf("%q is not in the save: %q", want, all)
				}
			}
			if n := strings.Count(o.log.String(), putIn); n != c.putIn {
				t.Errorf("it is said %d times that settings are put in", n)
			}
			if n := o.asksForSettings(); n != 2 {
				t.Errorf("iOS is asked %d times", n)
			}
		})
	}
}

// Whoever plays does not wait for a copy that needs too long. The next one gets more time, and at last there is only the save at the end.
func TestIPhoneShortStand(t *testing.T) {
	service := newIPhones(t)
	service.Every = 1
	shortStand, longStand = 2, 5 // so many billionths of a second
	o := opensIPhone(t, service).opened()
	before := o.times("ps ") // what a phone before has left
	said := "this save does not count, the one before does: " + errStandsLong.Error()
	for _, times := range []int{1, 2, 3, 4} { // after 2, after 4, and not any more
		o.send(`{"t":"touch","phase":"down","x":0.5,"y":0.25,"id":0}`)
		for end := time.Now().Add(10 * time.Second); strings.Count(o.log.String(), said) < times && time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		}
	}
	if n, looks := strings.Count(o.log.String(), said), o.times("ps ")-before; n < 4 || looks != 4 {
		t.Errorf("it is said %d times, and the phone was stopped %d times", n, looks/2)
	}
	its, _ := o.ofPhone()
	if slices.ContainsFunc(its, func(one process) bool { return stateOf(one.pid) == "T" }) {
		t.Errorf("the phone does not go on: %v", its)
	}
	if n := len(service.Versions()); n != 0 {
		t.Errorf("%d versions", n)
	}
	o.ends(`{"last_save":1}`)
}

// A phone that never ran, and one that has to be erased, are started more than once: the data is in the last of them.
func TestIPhoneThatNeverRan(t *testing.T) {
	service := newIPhones(t)
	o := opensIPhone(t, service).opened()
	was := o.app()
	o.ends(`{"last_save":1}`)
	for name, starts := range map[string]int{"new": 2, "cut": 3} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("STAND_IN_PHONE", name)
			o := opensIPhone(t, service, func(o *visitOnMac) {
				if name == "cut" {
					o.world.t.Setenv(standInFolder, o.folder)
					must(t, os.WriteFile(theList(), []byte("com.apple.family "+runtimeRoot(o.folder)+"/Applications/Family.app\n"), 0o600))
				}
			}).opened()
			o.same(was)
			if n := o.times("xcrun simctl boot SEVENTEEN"); n != starts {
				t.Errorf("%d starts and not %d", n, starts)
			}
			if left, _ := filepath.Glob(filepath.Join(o.demo.work, "phone.next-*")); len(left) != 1 {
				t.Errorf("what was laid out: %v", left)
			}
			o.ends(`{"last_save":1}`)
		})
	}
}

// iOS asks a widget how it looks as soon as the app is in. It must not go on beside the data that comes, nor what iOS has read for it.
func TestIPhoneWidget(t *testing.T) {
	service := newIPhones(t)
	t.Setenv("STAND_IN_WIDGET", "yes")
	o := opensIPhone(t, service).opened()
	was := o.app()
	runs := func(o *visitOnMac, name string) bool {
		its, _ := o.ofPhone()
		return slices.ContainsFunc(its, func(one process) bool { return strings.Contains(one.command, name) })
	}
	// iOS starts its keeper of settings again when the app asks.
	keepers := func(o *visitOnMac) int {
		raw, _ := os.ReadFile(o.beside("programs"))
		return strings.Count(string(raw), "cfprefsd")
	}
	if !runs(o, "Widget.appex") || keepers(o) != 1 {
		t.Error("a phone without data is not touched")
	}
	o.ends(`{"last_save":1}`)
	o = opensIPhone(t, service).opened()
	o.same(was)
	if runs(o, "Widget.appex") || keepers(o) != 2 || !runs(o, "SpringBoard") {
		its, _ := o.ofPhone()
		t.Errorf("there are %v", its)
	}
	o.ends(`{"last_save":1}`)
	t.Setenv("STAND_IN_WIDGET", "")
	o = opensIPhone(t, service).opened()
	if keepers(o) != 2 {
		t.Error("iOS goes on with the settings that it had read before the data came")
	}
	o.ends(`{"last_save":1}`)
}

// The next version of the app shares other folders.
func TestIPhoneNextVersionOfApp(t *testing.T) {
	service := newIPhones(t)
	t.Setenv("STAND_IN_GROUPS", "group.z group.a group.m")
	o := opensIPhone(t, service).opened()
	was := o.app()
	o.ends(`{"last_save":1}`)
	t.Setenv("STAND_IN_GROUPS", "group.z group.b group.m")
	o = opensIPhone(t, service).opened()
	is := o.same(was)
	for _, want := range []string{"group.z has group.z-of-" + was.id, "group.m has group.m-of-" + was.id, "group.b has NOTHING"} {
		if !strings.Contains(is.all, want) {
			t.Errorf("not %s: %s", want, is.all)
		}
	}
	if !strings.Contains(o.log.String(), "one shared folder less") {
		t.Error("nothing is said of the one that is gone")
	}
	o.ends(`{"last_save":1}`)
	// Without any, simctl says that there is no such file.
	t.Setenv("STAND_IN_GROUPS", "")
	o = opensIPhone(t, service)
	o.connected()
	if err := o.wait(); err == nil || !strings.Contains(err.Error(), "the app does not get what it had") {
		t.Errorf("iOS does not name the folders: %v", err)
	}
	o.last(`{"last_save":0}`)
	if n := len(service.Versions()); n != 2 {
		t.Errorf("%d versions", n)
	}
}

// Data that is no good overwrites nothing, and no phone starts with it.
func TestIPhoneBadData(t *testing.T) {
	service := newIPhones(t)
	o := opensIPhone(t, service).opened()
	was := o.app()
	o.ends(`{"last_save":1}`)
	good := service.Versions()[0]
	for name, one := range map[string]struct {
		change func(v *depot.Version)
		want   string
	}{
		"another byte":     {func(v *depot.Version) { v.Package[len(v.Package)/2] ^= 1 }, "unreadable"},
		"a later iOS":      {func(v *depot.Version) { v.System = "26.6" }, "other_system"},
		"an Android phone": {func(v *depot.Version) { v.Recipe, v.System = "android-1", "34" }, "other_system"},
		// Its checksum is right, and it says of itself that it has a shared folder more than it has.
		"a part is missing": {func(v *depot.Version) {
			v.Package = depot.Sealed(bytes.Replace(v.Package[:len(v.Package)-32], []byte(`["group.shop"]`), []byte(`["group.","g"]`), 1))
		}, "unreadable"},
	} {
		t.Run(name, func(t *testing.T) {
			service := newIPhones(t)
			bad := good
			bad.Package = bytes.Clone(good.Package)
			one.change(&bad)
			service.Keep(bad)
			o := opensIPhone(t, service)
			o.connected()
			if err := o.wait(); err == nil {
				t.Error("it ends as if all was well")
			}
			o.last(`{"last_save":0,"why":"` + one.want + `"}`)
			if o.times("xcrun simctl boot") != 0 || len(service.Versions()) != 1 {
				t.Error("a phone was started, or something was saved")
			}
		})
	}
	// An older iOS than this one is taken.
	older := good
	older.System = "26.4"
	service.Keep(older)
	o = opensIPhone(t, service).opened()
	o.same(was)
	o.ends(`{"last_save":1}`)
}

// What was never opened is not saved. What dies in use, or does not end, is.
func TestIPhoneWhatIsSaved(t *testing.T) {
	service := newIPhones(t)
	o := opensIPhone(t, service).opened()
	was := o.app()
	o.ends(`{"last_save":1}`)
	outside := t.TempDir()
	must(t, os.WriteFile(filepath.Join(outside, "somebody's"), nil, 0o600))
	for name, one := range map[string]struct{ variable, value string }{
		"its folder is another one": {"STAND_IN_HOME", outside},
		"the sign does not come":    {"STAND_IN_SIGN", "no"},
		"ps says something else":    {"STAND_IN_PS", "  PID  PPID COMMAND"},
		"the phone has no programs": {"STAND_IN_PS", "   77     1 /usr/libexec/something"},
		"the place is not taken":    {"STAND_IN_PLACE", "no"},
	} {
		t.Run(name, func(t *testing.T) {
			before := signTime
			signTime = 500 * time.Millisecond
			defer func() { signTime = before }()
			t.Setenv(one.variable, one.value)
			o := opensIPhone(t, service)
			if err := o.wait(); err == nil {
				t.Error("nobody says what is wrong")
			}
			o.last(`{"last_save":0}`)
		})
	}
	if _, err := os.Stat(filepath.Join(outside, "somebody's")); err != nil || len(service.Versions()) != 1 {
		t.Errorf("something outside is gone, or there are %d versions: %v", len(service.Versions()), err)
	}

	t.Run("the phone does not go off", func(t *testing.T) {
		t.Setenv("STAND_IN_SHUTDOWN", "no")
		o := opensIPhone(t, service).opened()
		o.same(was)
		o.ends(`{"last_save":1}`)
		its, _ := o.ofPhone()
		if len(its) == 0 || slices.ContainsFunc(its, func(one process) bool { return stateOf(one.pid) != "T" }) {
			t.Errorf("its data was taken while it goes on: %v", its)
		}
	})
	t.Run("the phone has gone off by itself", func(t *testing.T) {
		o := opensIPhone(t, service).opened()
		o.kills()
		must(t, os.Remove(o.beside("on")))
		o.ends(`{"last_save":1}`)
	})
	t.Run("it has gone off by itself, and one of its programs still writes", func(t *testing.T) {
		o := opensIPhone(t, service).opened()
		o.kills()
		must(t, os.Remove(o.beside("on")))
		from, over := len(service.Versions()), make(chan struct{})
		go func() {
			defer close(over)
			f, err := os.OpenFile(filepath.Join(o.device.home(), "Documents/left"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
			for end := time.Now().Add(1500 * time.Millisecond); err == nil && time.Now().Before(end); time.Sleep(50 * time.Microsecond) {
				_, err = f.WriteString("x")
			}
			if err = errors.Join(err, f.Close()); err != nil {
				t.Error(err)
			}
		}()
		o.ends(`{"last_save":1}`)
		<-over
		if all := service.Versions(); len(all) != from+1 {
			t.Errorf("%d versions more", len(all)-from)
		}
	})
	t.Run("the screen is gone", func(t *testing.T) {
		t.Setenv("STAND_IN_SCREEN", "ends")
		o := opensIPhone(t, service)
		o.connected()
		if err := o.wait(); err == nil {
			t.Error("nobody says what is wrong")
		}
		o.last(`{"last_save":1}`)
	})
	o = opensIPhone(t, service).opened()
	o.same(was)
	o.ends(`{"last_save":1}`)
}

// Nothing of the data is asked for before the relay has taken its key.
func TestIPhoneKeysFirst(t *testing.T) {
	service := newIPhones(t)
	address, phoneKey := service.Open()
	service.Keep(depot.Version{Recipe: "iphone-1", System: "26.5", Package: []byte("something")})
	folder := standInsFor(t)
	t.Setenv("STAND_IN_DATA", filepath.Join(folder, "Devices/SEVENTEEN/data"))
	s := settings{url: "ws://127.0.0.1:1", key: key, app: "app.zip", sources: "swift", work: t.TempDir(), reports: t.TempDir(), first: time.Second}
	var err error
	s.kept, err = newStay(address, phoneKey, s.work, nil)
	must(t, err)
	if err := newDemo(s).run(t.Context()); err == nil {
		t.Error("without a relay it ends as if all was well")
	}
	if calls := service.Calls(); len(calls) != 0 {
		t.Errorf("the service has heard %q", calls)
	}
}

// The trial for a real Mac (try/stay), against the made-up iPhone, as TestStayTrial.
func TestIPhoneStayTrial(t *testing.T) {
	if os.Getenv("TRIAL") == "" {
		t.Skip("NOT RUN: TRIAL is not set")
	}
	quickly(t)
	try, apps := filepath.Join(t.TempDir(), "stay"), t.TempDir()
	if said, err := exec.Command("go", "build", "-race", "-o", try, "./try/stay").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, said)
	}
	for name, id := range map[string]string{"keeper": "io.iogrid.keeper", "keeper-2": "io.iogrid.keeper", "keeper-unsigned": "io.iogrid.keeper", "second": "io.iogrid.second"} {
		must(t, os.WriteFile(filepath.Join(apps, name+".zip"), []byte(id), 0o600))
	}
	ourTool(t, apps)
	t.Setenv("STAND_IN_GROUPS", "group.shop")
	t.Setenv("STAND_IN_KEEPER", "yes")
	t.Run("locked", func(t *testing.T) { iPhoneTrial(t, try, apps) })
	t.Run("zone", func(t *testing.T) { iPhoneTrial(t, try, apps, "SHORT=zone") })
	t.Setenv("STAND_IN_OWNER", "yes")
	t.Run("whole", func(t *testing.T) { iPhoneTrial(t, try, apps, "WHOLE=1") })
	t.Run("bare", func(t *testing.T) { iPhoneTrial(t, try, apps, "WHOLE=1", "SHORT=bare") })
	t.Run("agent", func(t *testing.T) { iPhoneTrial(t, try, apps, "WHOLE=1", "SHORT=agent", "STAND_IN_SCREEN=rests") })
	t.Run("pauses", func(t *testing.T) { iPhoneTrial(t, try, apps, "WHOLE=1", "SHORT=pauses") })
	t.Run("settings", func(t *testing.T) { iPhoneTrial(t, try, apps, "WHOLE=1", "SHORT=settings") })
}

func iPhoneTrial(t *testing.T, try, apps string, more ...string) {
	_ = os.Remove(filepath.Join(apps, "phone.data")) // each begins with a new one
	for _, name := range []string{"the first Mac", "another one"} {
		folder := standInsFor(t)
		d, out := device{filepath.Join(folder, "Devices/SEVENTEEN/data")}, t.TempDir()
		t.Cleanup(d.kills)
		must(t, errors.Join(os.MkdirAll(d.data, 0o700), os.Mkdir(filepath.Join(out, "build"), 0o700)))
		cmd := exec.Command(try, apps, out, self(t))
		cmd.Dir = out
		cmd.Env = append(append(os.Environ(), more...), "STAY_PHONE=darwin", "STAND_IN_DATA="+d.data, "AS_DEMO_IPHONE="+folder)
		if name == "another one" && more == nil { // the first real Mac had its phone after 49 s, and a line on which nobody says anything is given up after 40
			cmd.Env = append(cmd.Env, "STAND_IN_BOOTS=45s", "SHORT=1")
		}
		said, err := cmd.CombinedOutput()
		t.Logf("%s: %v\n%s", name, err, said)
		if err != nil {
			t.Fail()
		}
		if slices.Contains(more, "SHORT=zone") || slices.Contains(more, "SHORT=bare") || slices.Contains(more, "SHORT=agent") { // these take nothing to another Mac
			return
		}
		must(t, os.Rename(filepath.Join(out, "phone.data"), filepath.Join(apps, "phone.data")))
	}
}

// An iPhone for one visit is as it was.
func TestIPhoneNoStay(t *testing.T) {
	w := newWorld(t)
	w.connected()
	w.until("the app", isState(running))
	w.send(`{"t":"touch","phase":"down","x":0.5,"y":0.25,"id":0}`)
	w.has("screen: touch down")
	must(t, w.end())
	for _, call := range w.calls() {
		if strings.HasPrefix(call, "ps ") || strings.Contains(call, "get_app_container") || strings.Contains(call, "simctl shutdown") {
			t.Errorf("a phone for one visit: %s", call)
		}
	}
}

// Whose folder it is stays as it was, also when nobody may write into it.
func TestFill(t *testing.T) {
	folder := t.TempDir()
	from, to := filepath.Join(folder, "from"), filepath.Join(folder, "to")
	for _, name := range []string{"from/shut/inner", "to/old/inner", "to/shut"} {
		must(t, os.MkdirAll(filepath.Join(folder, name), 0o700))
	}
	must(t, errors.Join(os.WriteFile(filepath.Join(from, containerList), []byte("theirs"), 0o600), os.WriteFile(filepath.Join(to, containerList), []byte("ours"), 0o600),
		os.WriteFile(filepath.Join(from, "file"), []byte("new"), 0o640), os.WriteFile(filepath.Join(to, "file"), []byte("old"), 0o600),
		os.Symlink("file", filepath.Join(from, "link")), os.Chmod(filepath.Join(from, "shut"), 0o500)))
	must(t, fill(to, from))
	is := ""
	all, err := os.ReadDir(to)
	must(t, err)
	for _, one := range all {
		info, err := one.Info()
		must(t, err)
		is += fmt.Sprintln(info.Mode(), one.Name())
	}
	list, err := os.ReadFile(filepath.Join(to, containerList))
	must(t, err)
	if want := "-rw------- " + containerList + "\n-rw-r----- file\nLrwxrwxrwx link\ndr-x------ shut\n"; is != want || string(list) != "ours" {
		t.Errorf("there is\n%sand not\n%s; the list is %s", is, want, list)
	}
	must(t, os.Chmod(filepath.Join(to, "shut"), 0o700))
}
