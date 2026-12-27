//go:build linux

package main

import (
	"bytes"
	"context"
	"errors"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/iogrid/iogrid/demo-device/internal/android"
	"github.com/iogrid/iogrid/demo-device/internal/android/madeup"
	"github.com/iogrid/iogrid/demo-device/internal/keep"
	depot "github.com/iogrid/iogrid/demo-device/internal/keep/madeup"
)

// opening is a phone that stays, in a machine that is new.
type opening struct {
	*green
	service *depot.Service
	stop    func()         // somebody ends the program
	hello   map[string]any // what the device says first
}

// newPhones is the service, with short times.
// arrives waits until a save is there. A save has the disk of the machine write all that waits for it, and beside a large build that has
// taken more than 10 s. So nothing here says how fast a save is: the limit is for a program that hangs.
func arrives(is func() bool) bool {
	for end := time.Now().Add(2 * time.Minute); !is(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			return false
		}
	}
	return true
}

func newPhones(t *testing.T) *depot.Service {
	service := depot.New()
	t.Cleanup(service.Close)
	service.Ends = 10
	stop, write, pauses, spare, arrive, rest, order := android.ToStop, android.ToWrite, keep.Pauses, keep.Spare, toArrive, android.AtRest, android.ToOrder
	android.ToWrite, keep.Pauses, keep.Spare, toArrive, android.AtRest = 0, []time.Duration{20 * time.Millisecond}, 0, 0, 0
	t.Cleanup(func() {
		android.ToStop, android.ToWrite, keep.Pauses, keep.Spare, toArrive, android.AtRest, android.ToOrder = stop, write, pauses, spare, arrive, rest, order
	})
	return service
}

// opens the phone in a new machine. before may say something about it.
func opens(t *testing.T, service *depot.Service, app madeup.APK, before ...func(*madeup.Phone)) *opening {
	t.Helper()
	address, phoneKey := service.Open()
	return opensAt(t, service, address, phoneKey, app, before...)
}

func opensAt(t *testing.T, service *depot.Service, address, phoneKey string, app madeup.APK, before ...func(*madeup.Phone)) *opening {
	t.Helper()
	phone := madeup.New(t)
	for _, does := range before {
		does(phone)
	}
	o := &opening{green: &green{&world{t: t, relay: newRelay(t), ended: make(chan error, 1), log: &safe{}}, phone}, service: service}
	log.SetFlags(0)
	log.SetOutput(o.log)
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("log:\n%s\nthe service:\n%s", o.log, strings.Join(service.Calls(), "\n"))
		}
	})
	s := settings{url: "ws" + strings.TrimPrefix(o.relay.URL, "http"), key: key, app: phone.File(app), sources: phone.Programs(),
		work: t.TempDir(), reports: t.TempDir(), first: 2 * time.Second, whole: ofOwner, size: ofSize}
	ofOwner, ofSize = nil, ""
	stopped, stop := context.WithCancel(context.Background())
	var err error
	s.kept, err = newStay(address, phoneKey, s.work, stopped.Done())
	must(t, err)
	o.demo, o.stop = newDemo(s), stop
	must(t, o.demo.forAndroid())
	ctx, cancel := context.WithTimeout(stopped, time.Minute)
	t.Cleanup(cancel)
	go func() { o.ended <- o.demo.run(ctx) }()
	return o
}

// opened waits until the visitor has the app.
func (o *opening) opened() *opening {
	o.t.Helper()
	o.inJPEG()
	o.hello = o.until("the app", isState(running))[0].message
	o.until("a picture", isJPEG)
	return o
}

// ends closes the visit and wants what the service has heard at last.
func (o *opening) ends(want string) {
	o.t.Helper()
	if err := o.end(); err != nil {
		o.t.Errorf("the end: %v", err)
	}
	if said := o.service.Done(); said != want {
		o.t.Errorf("the last word is %s and not %s", said, want)
	}
}

var signIn = regexp.MustCompile(`the app: sign-in (NEW|SAME) (\S+), typed "(.*)"`)

// app is what the app has found when it was opened the first time.
func (o *opening) app() (sign, key, typed string) {
	o.t.Helper()
	o.phone.Has("the app: sign-in")
	for _, call := range o.phone.Calls() {
		if m := signIn.FindStringSubmatch(call); m != nil {
			return m[1], m[2], m[3]
		}
	}
	o.t.Fatal("the app says nothing")
	return
}

func (o *opening) versions(want int) {
	o.t.Helper()
	if n := len(o.service.Versions()); n != want {
		o.t.Errorf("%d versions are there and not %d", n, want)
	}
}

func count(phone *madeup.Phone, call string) (n int) {
	for _, one := range phone.Calls() {
		if strings.HasPrefix(one, call) {
			n++
		}
	}
	return n
}

// The visitor closes his phone and opens it later, in another machine: he is signed in, and what he typed last is there.
func TestPhoneStays(t *testing.T) {
	service := newPhones(t)
	service.Fails("POST /begin", depot.Fault{After: 500 * time.Millisecond})
	first := opens(t, service, theApp)
	first.connected()
	time.Sleep(300 * time.Millisecond)
	if n := count(first.phone, "docker run"); n != 0 {
		t.Error("the phone starts while the key is still good for somebody")
	}
	first.send(`{"t":"codec","want":"jpeg"}`)
	first.until("the app", isState(running))
	first.until("a picture", isJPEG)
	first.send(`{"t":"text","text":"typed at last"}`)
	first.phone.Has("eye: text typed at last")
	sign, signedIn, _ := first.app()
	if sign != "NEW" {
		t.Errorf("a new phone: sign-in %s", sign)
	}
	first.ends(`{"last_save":1}`)
	first.versions(1)
	first.phone.Has("docker run", "adb shell am start -W -n org.iogrid.phone/.Home", "docker stop --time 2 iogrid-phone", "docker rm", "sudo -n "+self(t)+" keep take")
	if v := service.Versions()[0]; v.Recipe != "android-1" || v.System != "34" || bytes.Contains(v.Package, []byte("typed")) {
		t.Errorf("the version: %s %s", v.Recipe, v.System)
	}

	second := opens(t, service, theApp).opened()
	if sign, is, typed := second.app(); sign != "SAME" || is != signedIn || typed != "typed at last" {
		t.Errorf("the next time: sign-in %s %s, typed %q", sign, is, typed)
	}
	second.phone.Has("sudo -n "+self(t)+" keep put", "docker run", "adb install -r -t -d", "adb install -r -t -d")
	if strings.Contains(second.log.String(), "has not begun anew") {
		t.Error("it waits for an end of Android's interface that does not come any more")
	}
	// Opened and not touched: the app may have a new sign-in all the same.
	second.ends(`{"last_save":1}`)
	second.versions(2)
	for _, o := range []*opening{first, second} {
		if left, _ := filepath.Glob(filepath.Join(o.phone.Folder, "data.*")); left != nil {
			t.Errorf("something is left: %v", left)
		}
		if _, err := os.Stat(filepath.Join(o.phone.Folder, "data/system/apps")); err != nil {
			t.Error(err)
		}
		for _, secret := range []string{"THE KEY", "typed at last", signedIn, "openings/"} {
			if strings.Contains(o.log.String(), secret) || secret == "THE KEY" && strings.Contains(o.phone.Asks("calls"), secret) {
				t.Errorf("%q is where it should not be", secret)
			}
		}
	}
	third := opens(t, service, theApp).opened()
	if sign, _, typed := third.app(); sign != "SAME" || typed != "typed at last" {
		t.Errorf("the third time: sign-in %s, typed %q", sign, typed)
	}
	if _, err := os.Stat(filepath.Join(third.phone.Folder, "data/data", shop, "cache")); err != nil {
		t.Errorf("the folder of what is made again: %v", err)
	}
	third.ends(`{"last_save":1}`)
}

// An app that needs its time on leaving gets it. When Android does not say that it has stopped, the log says what may be missing.
func TestPhoneLeaves(t *testing.T) {
	const missing = "what the app writes when it leaves the glass may not be in this save: Android does not say in 1 s that it has stopped"
	for name, one := range map[string]struct {
		say, typed string
	}{
		"slow":    {"leaves 700ms", "typed at last"},
		"never":   {"leaves 1m", ""},
		"no list": {"activities no", ""},
	} {
		t.Run(name, func(t *testing.T) {
			service := newPhones(t)
			if one.typed == "" {
				android.ToStop = time.Second // newPhones takes it back
			}
			o := opens(t, service, theApp).opened()
			what, value, _ := strings.Cut(one.say, " ")
			o.phone.Say(what, value)
			o.send(`{"t":"text","text":"typed at last"}`)
			o.phone.Has("eye: text typed at last")
			o.ends(`{"last_save":1}`)
			if strings.Contains(o.log.String(), missing) != (one.typed == "") {
				t.Error("the log says something else")
			}
			next := opens(t, service, theApp).opened()
			if _, _, typed := next.app(); typed != one.typed && name != "no list" {
				t.Errorf("typed: %q and not %q", typed, one.typed)
			}
			next.ends(`{"last_save":1}`)
		})
	}
}

func self(t *testing.T) string {
	program, err := os.Executable()
	must(t, err)
	return program
}

// Every few minutes the phone is saved, but only when he has touched it. The Mac vanishes, and the next opening has the last of these.
func TestSavesInUse(t *testing.T) {
	service := newPhones(t)
	service.Every = 1
	o := opens(t, service, theApp).opened()
	_, signedIn, _ := o.app()
	time.Sleep(1500 * time.Millisecond)
	o.versions(0)
	o.send(`{"t":"touch","phase":"down","x":0.5,"y":0.25,"id":0}`)
	o.phone.Has("sudo -n "+self(t)+" keep copy", "docker pause iogrid-phone", "docker unpause iogrid-phone", "sudo -n "+self(t)+" keep take", "sudo -n rm -rf --one-file-system")
	arrives(func() bool { return len(service.Versions()) > 0 })
	o.versions(1)
	if n := count(o.phone, "docker stop"); n != 0 || o.phone.Asks("container") == "" {
		t.Error("the phone was ended for it")
	}
	time.Sleep(1500 * time.Millisecond)
	o.versions(1) // nobody has touched it since
	o.send(`{"t":"touch","phase":"up","x":0.5,"y":0.25,"id":0}`)
	o.until("the picture goes on", isJPEG)

	// Nobody hears of this machine any more, and the owner opens his phone in another one.
	address, phoneKey := service.Open()
	o.stop()
	if err := o.wait(); err == nil {
		t.Error("the old one saves late, and does not say that it does not count")
	}
	o.versions(1)
	next := opensAt(t, service, address, phoneKey, theApp).opened()
	if sign, is, _ := next.app(); sign != "SAME" || is != signedIn {
		t.Errorf("the next one: %s %s", sign, is)
	}
	next.ends(`{"last_save":1}`)
}

// A save beside the phone that fails is made again, and does not hurt the visit.
func TestSaveInUseFails(t *testing.T) {
	service := newPhones(t)
	service.Every = 1
	service.Fails("PUT /data", slices.Repeat([]depot.Fault{{Status: 503}}, 200)...)
	o := opens(t, service, theApp, func(p *madeup.Phone) { p.Say("stands", "never") }).opened()
	o.send(`{"t":"touch","phase":"down","x":0.5,"y":0.25,"id":0}`)
	o.phone.Has("docker pause", "docker unpause", "docker pause", "docker unpause")
	o.phone.Say("stands", "")
	o.phone.Has("docker pause", "docker unpause", "sudo -n rm -rf", "docker pause", "docker unpause", "sudo -n rm -rf", "docker pause", "docker unpause", "sudo -n "+self(t)+" keep take")
	arrives(func() bool { return len(service.Versions()) > 0 })
	o.versions(1)
	if o.phone.Asks("container") == "" || o.phone.Asks("stands still") != "" {
		t.Error("the phone does not go on")
	}
	if !strings.Contains(o.log.String(), "the one before does") {
		t.Error("the log does not say that a save has failed")
	}
	o.end()
	o.versions(2)
}

// The visit ends while a save is on its way: nobody waits for that one, and the last one counts.
func TestEndsDuringSave(t *testing.T) {
	service := newPhones(t)
	service.Every = 1
	service.Fails("PUT /data", depot.Fault{After: time.Hour})
	o := opens(t, service, theApp).opened()
	o.send(`{"t":"text","text":"last"}`)
	o.phone.Has("sudo -n " + self(t) + " keep take")
	time.Sleep(300 * time.Millisecond)
	begun := time.Now()
	o.ends(`{"last_save":2}`)
	if long := time.Since(begun); long > 5*time.Second {
		t.Errorf("it waits: %v", long)
	}
	o.versions(1)
	next := opens(t, service, theApp).opened()
	if _, _, typed := next.app(); typed != "last" {
		t.Errorf("the next one has %q", typed)
	}
	next.end()
}

// saved is a phone that was opened once.
func saved(t *testing.T, service *depot.Service, app madeup.APK) (signedIn string) {
	t.Helper()
	o := opens(t, service, app).opened()
	_, signedIn, _ = o.app()
	o.ends(`{"last_save":1}`)
	return signedIn
}

// Data that is no good starts no phone, overwrites nothing, and the owner hears which of the two it is.
func TestBadData(t *testing.T) {
	service := newPhones(t)
	saved(t, service, theApp)
	good := service.Versions()[0]
	other := func(change func(v *depot.Version)) depot.Version {
		v := good
		v.Package = bytes.Clone(v.Package)
		change(&v)
		return v
	}
	for name, one := range map[string]struct {
		version depot.Version
		want    string
	}{
		"another byte":    {other(func(v *depot.Version) { v.Package[len(v.Package)/2] ^= 1 }), "unreadable"},
		"half of it":      {other(func(v *depot.Version) { v.Package = v.Package[:len(v.Package)/2] }), "unreadable"},
		"not ours":        {other(func(v *depot.Version) { v.Package = []byte("PK\x03\x04 and so on, long enough to be something") }), "unreadable"},
		"a later form":    {other(func(v *depot.Version) { v.Package = later(v.Package) }), "other_system"},
		"a later Android": {other(func(v *depot.Version) { v.System = "35" }), "other_system"},
		"another recipe":  {other(func(v *depot.Version) { v.Recipe = "android-2" }), "other_system"},
		"an iPhone":       {other(func(v *depot.Version) { v.Recipe, v.System = "iphone-1", "26.5" }), "other_system"},
	} {
		t.Run(name, func(t *testing.T) {
			service := newPhones(t)
			service.Keep(good)
			service.Keep(one.version)
			o := opens(t, service, theApp)
			o.connected()
			if err := o.wait(); err == nil {
				t.Error("it ends as if all was well")
			}
			if said := service.Done(); said != `{"last_save":0,"why":"`+one.want+`"}` {
				t.Errorf("the last word: %s", said)
			}
			if count(o.phone, "docker run") != 0 {
				t.Error("a phone was started")
			}
			o.versions(2)
			// He opens it with the version before.
			address, phoneKey := service.OpenWith(1)
			again := opensAt(t, service, address, phoneKey, theApp).opened()
			if sign, _, _ := again.app(); sign != "SAME" {
				t.Errorf("the version before: sign-in %s", sign)
			}
			again.ends(`{"last_save":1}`)
		})
	}
}

// later makes a package of a time to come, whose checksum is right.
func later(raw []byte) []byte {
	return depot.Sealed(bytes.Replace(raw[:len(raw)-32], []byte("data 1\n"), []byte("data 2\n"), 1))
}

// Android does not come up with this data: that is unreadable, too, or the owner could never open his phone again.
func TestDataWithoutAndroid(t *testing.T) {
	service := newPhones(t)
	o := opens(t, service, theApp).opened()
	o.phone.Say("broken", "yes") // in its data
	o.ends(`{"last_save":1}`)
	before := android.BootTime
	android.BootTime = 500 * time.Millisecond
	defer func() { android.BootTime = before }()
	o = opens(t, service, theApp)
	o.connected()
	if err := o.wait(); err == nil || !errors.Is(err, android.ErrNoStart) {
		t.Errorf("it ends with %v", err)
	}
	if said := service.Done(); said != `{"last_save":0,"why":"unreadable"}` {
		t.Errorf("the last word: %s", said)
	}
	o.versions(1)
	// The same of a phone without data is a fault of the machine.
	service = newPhones(t)
	o = opens(t, service, theApp, func(p *madeup.Phone) { p.Say("broken", "yes") })
	o.connected()
	if err := o.wait(); err == nil || service.Done() != `{"last_save":0}` {
		t.Errorf("a machine without a phone: %v, %s", err, service.Done())
	}
}

// What does not get to the service at the end is said, and the save before it stays.
func TestLastSaveFails(t *testing.T) {
	for name, one := range map[string]struct {
		does func(*depot.Service, *madeup.Phone)
		want string
	}{
		"the service is away": {func(s *depot.Service, _ *madeup.Phone) {
			s.Fails("PUT /data", slices.Repeat([]depot.Fault{{Status: 503}}, 2000)...)
		}, "not_sent"},
		"its store is full": {func(s *depot.Service, _ *madeup.Phone) {
			s.Fails("PUT /data", slices.Repeat([]depot.Fault{{Status: 507}}, 2000)...)
		}, "not_sent"},
		"it refuses":                {func(s *depot.Service, _ *madeup.Phone) { s.Fails("PUT /data", depot.Fault{Status: 400}) }, "not_sent"},
		"too large for the service": {func(s *depot.Service, _ *madeup.Phone) { s.Fails("PUT /data", depot.Fault{Status: 413}) }, "too_large"},
		"nobody can read it":        {func(_ *depot.Service, p *madeup.Phone) { must(t, os.Mkdir(filepath.Join(p.Folder, "data/shut"), 0)) }, "not_packed"},
	} {
		t.Run(name, func(t *testing.T) {
			service := newPhones(t)
			signedIn := saved(t, service, theApp)
			service.Ends = 3
			o := opens(t, service, theApp).opened()
			one.does(service, o.phone)
			defer func() { _ = os.Chmod(filepath.Join(o.phone.Folder, "data/shut"), 0o700) }() // else nobody could remove it
			begun := time.Now()
			err := o.end()
			if err == nil || !strings.Contains(err.Error(), "is not as it was at the end the next time") {
				t.Errorf("it ends with %v", err)
			}
			if long := time.Since(begun); long > 5*time.Second {
				t.Errorf("it takes %v, and the service waits 3 s", long)
			}
			if said := service.Done(); said != `{"last_save":0,"why":"`+one.want+`"}` {
				t.Errorf("the last word: %s", said)
			}
			o.versions(1)
			next := opens(t, service, theApp).opened()
			if sign, is, _ := next.app(); sign != "SAME" || is != signedIn {
				t.Errorf("the next one: %s %s", sign, is)
			}
			next.end()
		})
	}
}

// The app of the owner's next build finds the data of the one before.
func TestNextVersionOfApp(t *testing.T) {
	unsigned := theApp
	unsigned.Signed = false
	service := newPhones(t)
	signedIn := saved(t, service, unsigned)
	o := opens(t, service, unsigned).opened()
	if sign, is, _ := o.app(); sign != "SAME" || is != signedIn {
		t.Errorf("an app that nobody signs: %s %s", sign, is)
	}
	if count(o.phone, "keytool") != 0 {
		t.Error("it has a new key")
	}
	o.ends(`{"last_save":1}`)
	o.versions(2)
	service.Most = 1 << 20

	// Another signature: Android does not give it the data. That is said, and nothing is lost.
	o = opens(t, service, theApp)
	o.connected()
	if err := o.wait(); err == nil || !strings.Contains(err.Error(), "with another signature") {
		t.Errorf("another signature: %v", err)
	}
	if said := service.Done(); said != `{"last_save":0}` {
		t.Errorf("the last word: %s", said)
	}
	o.versions(2)

	// And a second app beside it.
	second := madeup.APK{Package: "com.example.other", Start: ".Main", Signed: true}
	o = opens(t, service, second).opened()
	if sign, _, _ := o.app(); sign != "NEW" {
		t.Errorf("another app: %s", sign)
	}
	o.phone.Has("adb shell am force-stop com.example.other && am start")
	o.ends(`{"last_save":1}`)
	o = opens(t, service, unsigned).opened()
	if sign, is, _ := o.app(); sign != "SAME" || is != signedIn {
		t.Errorf("the first one again: %s %s", sign, is)
	}
	o.end()
}

// Each build of ours signs our own app with a key of its own.
func TestOurNextBuild(t *testing.T) {
	service := newPhones(t)
	signedIn := saved(t, service, theApp)
	madeup.OurKeys = "signatures:[0ddba11], past signatures:[]"
	defer func() { madeup.OurKeys = "" }()
	o := opens(t, service, theApp).opened()
	if sign, is, _ := o.app(); sign != "SAME" || is != signedIn {
		t.Errorf("the app: %s %s", sign, is)
	}
	o.phone.Has("adb install", "adb uninstall org.iogrid.phone", "adb install", "adb shell cmd package query-activities")
	o.ends(`{"last_save":1}`)
}

// A phone that dies while he uses it is saved as it lies there. One that never showed the app is not.
func TestWhatIsSaved(t *testing.T) {
	service := newPhones(t)
	signedIn := saved(t, service, theApp)
	o := opens(t, service, theApp).opened()
	o.phone.Say("eye", "closes")
	if err := o.wait(); err == nil {
		t.Error("a phone that dies is said")
	}
	if said := service.Done(); said != `{"last_save":1}` {
		t.Errorf("the last word: %s", said)
	}
	o.versions(2)

	for name, does := range map[string]func(*madeup.Phone){
		"the app does not get in": nil,
		"no phone":                func(p *madeup.Phone) { p.Say("image", "no") },
		"the app does not open":   func(p *madeup.Phone) { p.Say("start", "fails") },
		"it cannot be closed":     func(p *madeup.Phone) { p.Say("root", "yes") },
	} {
		t.Run(name, func(t *testing.T) {
			app := theApp
			if does == nil {
				does, app.Refused = func(*madeup.Phone) {}, "INSTALL_FAILED_OLDER_SDK"
			}
			o := opens(t, service, app, does)
			o.connected()
			if err := o.wait(); err == nil {
				t.Error("nobody says what is wrong")
			}
			if said := service.Done(); said != `{"last_save":0}` {
				t.Errorf("the last word: %s", said)
			}
			o.versions(2)
		})
	}
	o = opens(t, service, theApp).opened()
	if sign, is, _ := o.app(); sign != "SAME" || is != signedIn {
		t.Errorf("after all that: %s %s", sign, is)
	}
	o.ends(`{"last_save":1}`)
}

// The service does not know this opening, or is away: no phone, and it says so.
func TestNoBegin(t *testing.T) {
	service := newPhones(t)
	address, _ := service.Open()
	o := opensAt(t, service, address, "another key", theApp)
	o.connected()
	if err := o.wait(); err == nil || !strings.Contains(err.Error(), "401 bad_key") {
		t.Errorf("a wrong key: %v", err)
	}
	before := keep.Beginning
	keep.Beginning = 300 * time.Millisecond
	defer func() { keep.Beginning = before }()
	service.Fails("POST /begin", slices.Repeat([]depot.Fault{{Status: 502}}, 500)...)
	other := opens(t, service, theApp)
	other.connected()
	if err := other.wait(); err == nil {
		t.Error("a service that is away")
	}
	for _, o := range []*opening{o, other} {
		if count(o.phone, "docker run") != 0 || service.Done() != "" {
			t.Errorf("a phone was started, or something was said at the end: %s", service.Done())
		}
	}
}

// The apps in the data begin with Android, and one of them may read what this program was started with. So nothing of the data is asked for,
// and no phone starts, before the relay has taken its key.
func TestKeysFirst(t *testing.T) {
	service := newPhones(t)
	saved(t, service, theApp)
	before := len(service.Calls())
	phone := madeup.New(t)
	address, phoneKey := service.Open()
	s := settings{url: "ws://127.0.0.1:1", key: key, app: phone.File(theApp), sources: phone.Programs(), work: t.TempDir(), reports: t.TempDir(), first: time.Second}
	var err error
	s.kept, err = newStay(address, phoneKey, s.work, nil)
	must(t, err)
	d := newDemo(s)
	must(t, d.forAndroid())
	if err := d.run(t.Context()); err == nil {
		t.Error("without a relay it ends as if all was well")
	}
	if calls := service.Calls()[before:]; len(calls) != 0 || count(phone, "docker run") != 0 {
		t.Errorf("the service has heard %q, and the phone: %q", calls, phone.Calls())
	}
}

// The whole program with the names that the order gives, and somebody ends it: it saves first, and does without what only takes time.
func TestStopSignal(t *testing.T) {
	service := newPhones(t)
	service.Every, service.Ends = 0, 30 // it is a program of its own, with the real pauses, and a build host can stand still for some seconds
	phone := madeup.New(t)
	r := newRelay(t)
	address, phoneKey := service.Open()
	program := func(more ...string) (*exec.Cmd, *safe) {
		cmd := exec.Command(self(t))
		said := &safe{}
		cmd.Stdout, cmd.Stderr = said, said
		cmd.Dir = t.TempDir()
		must(t, os.Mkdir(filepath.Join(cmd.Dir, "build"), 0o700))
		cmd.Env = append(os.Environ(), "AS_DEMO_DEVICE="+phone.Folder, "AS_DEMO_PROGRAMS="+programsOf(phone), "DEMO_URL=ws"+strings.TrimPrefix(r.URL, "http"), "DEMO_DEVICE_KEY="+key,
			"DEMO_APP="+phone.File(theApp), "DEMO_SECONDS=60")
		cmd.Env = append(cmd.Env, more...)
		return cmd, said
	}
	cmd, said := program("PHONE_DATA_URL="+address, "PHONE_KEY="+phoneKey)
	must(t, cmd.Start())
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		if t.Failed() {
			t.Logf("log:\n%s\nthe service:\n%s", said, strings.Join(service.Calls(), "\n"))
		}
	})
	w := &world{t: t, relay: r}
	w.connected()
	w.send(`{"t":"codec","want":"jpeg"}`)
	w.until("the app", isState(running))
	w.until("a picture", isJPEG)
	begun := time.Now()
	must(t, cmd.Process.Signal(syscall.SIGTERM))
	must(t, cmd.Process.Signal(syscall.SIGTERM)) // once more changes nothing
	_ = cmd.Wait()
	t.Logf("saved %v after the signal", time.Since(begun))
	if n := len(service.Versions()); n != 2 || service.Done() != `{"last_save":2}` {
		t.Errorf("%d versions, and at last %s", n, service.Done())
	}
	take := "sudo -n " + self(t) + " keep take"
	phone.Has("docker pause", "docker unpause", take, "adb shell am start -W -n org.iogrid.phone/.Home", "docker stop", take)
	if strings.Contains(phone.Asks("calls"), "THE KEY") || strings.Contains(said.String(), phoneKey) || strings.Contains(said.String(), "openings/") {
		t.Error("a key or the address is where it should not be")
	}

	for _, half := range []string{"PHONE_DATA_URL=" + address, "PHONE_KEY=" + phoneKey} {
		before := count(phone, "docker run")
		cmd, said := program(half)
		if err := cmd.Run(); err == nil || !strings.Contains(said.String(), "belong together") || count(phone, "docker run") != before {
			t.Errorf("only %s: %v, %s", half[:9], err, said)
		}
	}
}

// Without these two names nothing is different.
func TestNoStay(t *testing.T) {
	k, err := newStay("", "", t.TempDir(), nil)
	if k != nil || err != nil {
		t.Fatalf("%v, %v", k, err)
	}
	w := newGreen(t, theApp)
	w.inJPEG()
	w.until("a picture", isJPEG)
	w.send(`{"t":"touch","phase":"down","x":0.5,"y":0.25,"id":0}`)
	w.phone.Has("eye: touch down")
	must(t, w.end())
	for _, call := range w.phone.Calls() {
		if strings.Contains(call, " keep ") || strings.HasPrefix(call, "docker stop") || strings.HasPrefix(call, "docker pause") {
			t.Errorf("a phone for one visit: %s", call)
		}
	}
}

// The trial for a real phone (try/stay), against the made-up one, as TestAndroidTrial.
func TestStayTrial(t *testing.T) {
	if os.Getenv("TRIAL") == "" {
		t.Skip("NOT RUN: TRIAL is not set")
	}
	withVideo(t)
	t.Run("locked", func(t *testing.T) { stayTrial(t, "the first Mac", "another one") })
	t.Run("whole", func(t *testing.T) { stayTrial(t, "the first Mac", "another one", "WHOLE=1") })
	t.Run("zone", func(t *testing.T) { stayTrial(t, "the first Mac", "", "SHORT=zone") })
	t.Run("bare", func(t *testing.T) { stayTrial(t, "the first Mac", "", "WHOLE=1", "SHORT=bare") })
	t.Run("early", func(t *testing.T) { stayTrial(t, "the first Mac", "", "WHOLE=1", "SHORT=early") })
	t.Run("agent", func(t *testing.T) { stayTrial(t, "the first Mac", "", "WHOLE=1", "SHORT=agent") })
	t.Run("short", func(t *testing.T) { stayTrial(t, "the first Mac", "another one", "WHOLE=1", "SHORT=1") })
	t.Run("pauses", func(t *testing.T) { stayTrial(t, "the first Mac", "another one", "WHOLE=1", "SHORT=pauses") })
	t.Run("rights", func(t *testing.T) { stayTrial(t, "the first Mac", "another one", "WHOLE=1", "SHORT=rights") })
}

func stayTrial(t *testing.T, first, another string, more ...string) {
	phone, folder := madeup.New(t), t.TempDir()
	phone.Say("times", "100ms") // a second of Android, and standin_test.go has the same for this program
	if slices.Contains(more, "SHORT=early") {
		phone.Say("slow install", "1s")
	}
	try, out := filepath.Join(folder, "stay"), filepath.Join(folder, "out")
	must(t, os.Mkdir(out, 0o700))
	if said, err := exec.Command("go", "build", "-race", "-o", try, "./try/stay").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, said)
	}
	ourTool(t, folder)
	app := madeup.APK{Package: "org.iogrid.keeper", Start: ".Main", Signed: true}
	next, unsigned := app, app
	next.Version, unsigned.Signed = 2, false
	second := madeup.APK{Package: "org.iogrid.probe", Start: ".Main", Signed: true}
	for name, one := range map[string]madeup.APK{"keeper.apk": app, "keeper-2.apk": next, "keeper-unsigned.apk": unsigned, "second.apk": second} {
		must(t, os.Rename(phone.File(one), filepath.Join(folder, name)))
	}
	// As the image of a machine has it.
	must(t, os.MkdirAll(filepath.Join(phone.Folder, "data", "system"), 0o700))
	must(t, os.WriteFile(filepath.Join(phone.Folder, "data", "system", "prepared"), []byte("yes"), 0o600))
	for _, name := range []string{first, another} {
		cmd := exec.Command(try, ".", "out", self(t)) // in its folder, as stay.sh starts it: so the apps have the names that they have there
		cmd.Dir = folder
		cmd.Env = append(append(os.Environ(), more...), "AS_DEMO_DEVICE="+phone.Folder, "AS_DEMO_PROGRAMS="+programsOf(phone), "STAY_DATA="+filepath.Join(phone.Folder, "data"), "STAY_PROGRAM="+self(t))
		said, err := cmd.CombinedOutput()
		t.Logf("%s: %v\n%s", name, err, said)
		if err != nil {
			t.Fail()
		}
		if another == "" {
			return
		}
		must(t, os.Rename(filepath.Join(out, "phone.data"), filepath.Join(folder, "phone.data")))
	}
}

// ourTool puts "iogrid" beside the trial, as the kit does.
func ourTool(t *testing.T, folder string) {
	t.Helper()
	cmd := exec.Command("go", "build", "-o", filepath.Join(folder, "iogrid"), ".")
	cmd.Dir, cmd.Env = "../cmd/iogrid", append(os.Environ(), "GOWORK=off")
	if said, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, said)
	}
}

func programsOf(p *madeup.Phone) string {
	folder := filepath.Join(p.Folder, "programs")
	if _, err := os.Stat(folder); err != nil {
		return p.Programs()
	}
	return folder
}
