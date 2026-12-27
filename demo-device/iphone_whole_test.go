//go:build linux

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/iogrid/iogrid/demo-device/internal/keep"
	depot "github.com/iogrid/iogrid/demo-device/internal/keep/madeup"
	"github.com/iogrid/iogrid/demo-device/internal/wire"
)

const (
	theShop   = "com.example.shop"
	theFilms  = "com.example.films"
	fromAbove = `{"t":"touch","phase":"down","x":0.5,"y":0.01,"id":0}`
)

// zips is an owner's list, with a file for each app.
func zips(t *testing.T, ids ...string) *whole {
	t.Helper()
	folder, w := t.TempDir(), &whole{said: map[string]string{}}
	for i, id := range ids {
		file := filepath.Join(folder, fmt.Sprintf("%d.zip", i+1))
		must(t, os.WriteFile(file, []byte(id), 0o600))
		w.apps = append(w.apps, wanted{File: file, ID: id, Name: "The app"})
	}
	return w
}

// homeOn opens the iPhone of its owner on a new Mac, up to its home screen.
func homeOn(t *testing.T, service *depot.Service, list *whole, before ...func(*visitOnMac)) *visitOnMac {
	t.Helper()
	t.Setenv("STAND_IN_OWNER", "yes")
	ofOwner = list
	return opensIPhone(t, service, before...).opened()
}

// taps is his finger on the icon of an app.
func (o *visitOnMac) taps(id string) {
	o.t.Helper()
	must(o.t, os.WriteFile(o.beside("under the finger"), []byte(id), 0o600))
	o.send(fromAbove, strings.Replace(fromAbove, "down", "up", 1))
}

var hasFound = regexp.MustCompile(`: sign-in (NEW|SAME) (\S+), (\S+), left (.*), shared (.*)$`)

type has5 struct{ sign, id, keys, left, shared string }

// opensApp opens it and says what it has found.
func (o *visitOnMac) opensApp(id string) has5 {
	o.t.Helper()
	o.taps(id)
	o.has(id + ": sign-in")
	for _, call := range o.calls() {
		if m := hasFound.FindStringSubmatch(call); m != nil && strings.HasPrefix(call, id+": ") {
			return has5{m[1], m[2], m[3], m[4], m[5]}
		}
	}
	o.t.Fatalf("%s says nothing", id)
	return has5{}
}

func (o *visitOnMac) goesHomeNow() {
	o.t.Helper()
	o.send(`{"t":"button","name":"home"}`)
	o.until2("the home screen", func() bool { id, _ := o.front(); return id == "" })
}

func (o *visitOnMac) until2(what string, is func() bool) {
	o.t.Helper()
	for end := time.Now().Add(10 * time.Second); !is(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			o.t.Fatalf("not there: %s", what)
		}
	}
}

func (o *visitOnMac) never(what ...string) {
	o.t.Helper()
	for _, call := range o.calls() {
		for _, one := range what {
			if strings.Contains(call, one) {
				o.t.Errorf("this should not be: %s", call)
			}
		}
	}
}

func (o *visitOnMac) ofPhoneItself(name string) string { return filepath.Join(o.data, name) }

// The owner sees his home screen with all apps, opens them, goes home, and finds all of it on the next Mac.
func TestWholeIPhone(t *testing.T) {
	service := newIPhones(t)
	first := homeOn(t, service, zips(t, theShop, theFilms))
	if buttons, _ := first.hello["buttons"].([]any); !slices.Equal(buttons, []any{"home"}) {
		t.Errorf("the buttons are %v", first.hello["buttons"])
	}
	if first.hello["browser"] != true {
		t.Error("the page does not hear that this phone opens pages of the web")
	}
	first.has("screen: connect", "screen: whole", "screen: show")
	if is := first.installed(); len(is) != 2 {
		t.Errorf("the phone has %q", is)
	}
	if id, _ := first.front(); id != "" {
		t.Errorf("%s is open, and nobody has opened it", id)
	}
	shop := first.opensApp(theShop)
	first.has("screen: touch down 0 0.50000 0.01000", "screen: touch up 0 0.50000 0.01000") // iOS's own edge is his, and waits for nothing
	first.goesHomeNow()
	first.has("screen: home")
	film := first.opensApp(theFilms)
	if shop.sign != "NEW" || film.sign != "NEW" || shop.id == film.id || film.shared != "of "+theShop {
		t.Errorf("the apps have found %v and %v", shop, film)
	}
	first.send(`{"t":"restart"}`)
	first.until("the answer to restart", isState(running))
	// An app that ends shows the home screen, and that is no end of anything.
	_, pid := first.front()
	must(t, errors.Join(kills(pid), os.Remove(first.beside("in front"))))
	time.Sleep(700 * time.Millisecond)
	first.send(`{"t":"restart"}`)
	for _, g := range first.until("the next answer", isState(running)) {
		if g.message["state"] == appStopped {
			t.Error("the page hears that an app has stopped")
		}
	}
	// What belongs to the phone and to iOS's own apps.
	must(t, errors.Join(os.WriteFile(first.ofPhoneItself(iconList), []byte("his own order"), 0o600), os.WriteFile(first.ofPhoneItself("Media/DCIM/1.jpg"), []byte("a photo"), 0o600),
		os.WriteFile(first.ofPhoneItself("Library/Preferences/look.plist"), []byte("dark"), 0o600),
		os.WriteFile(filepath.Join(first.folderOf("Data/Application", safari), "Library/cookies"), []byte("signed in"), 0o600)))
	first.ends(`{"last_save":1}`)
	if strings.Contains(first.log.String(), "does not say any more") {
		t.Error("that iOS says nothing more when it goes off is no fault")
	}
	first.never("sudo ", "launch SEVENTEEN "+safari, "launch SEVENTEEN com.example", "terminate", "uninstall")
	first.has("xcrun simctl launch SEVENTEEN "+homeScreen, "xcrun simctl listapps", "xcrun simctl launch SEVENTEEN "+homeScreen, "xcrun simctl shutdown")
	if v := service.Versions()[0]; v.Recipe != "iphone-2" || v.System != "26.5" {
		t.Errorf("the version: %s %s", v.Recipe, v.System)
	}

	second := homeOn(t, service, zips(t, theShop, theFilms))
	for name, want := range map[string]string{iconList: "his own order", "Media/DCIM/1.jpg": "a photo", "Library/Preferences/look.plist": "dark"} {
		if is, _ := os.ReadFile(second.ofPhoneItself(name)); string(is) != want {
			t.Errorf("%s: %q", name, is)
		}
	}
	if is, _ := os.ReadFile(filepath.Join(second.folderOf("Data/Application", safari), "Library/cookies")); string(is) != "signed in" {
		t.Errorf("the browser has %q", is)
	}
	if is := second.opensApp(theFilms); is.sign != "SAME" || is.id != film.id || is.keys != film.keys || is.shared != "of "+theFilms {
		t.Errorf("the films have found %v, and it was %v", is, film)
	}
	second.goesHomeNow()
	if is := second.opensApp(theShop); is.sign != "SAME" || is.id != shop.id || is.left != "in-order" {
		t.Errorf("the shop has found %v, and it was %v", is, shop)
	}
	if n := second.times("xcrun simctl boot SEVENTEEN"); n != 1 {
		t.Errorf("the phone was started %d times", n)
	}
	// He removes one on the phone itself, and closes it with the other one open.
	must(t, second.removes(theFilms))
	second.ends(`{"last_save":1,"apps":{"com.example.films":"removed"}}`)

	// On its card it was taken away, too.
	third := homeOn(t, service, zips(t, theShop))
	if is := third.opensApp(theShop); is.sign != "SAME" || is.id != shop.id || is.left != "in-order" {
		t.Errorf("the shop has found %v, and it was %v", is, shop)
	}
	third.ends(`{"last_save":1}`)
	// It comes back as a new one.
	fourth := homeOn(t, service, zips(t, theShop, theFilms))
	if is := fourth.opensApp(theFilms); is.sign != "NEW" {
		t.Errorf("an app that he has removed has found %v", is)
	}
	fourth.ends(`{"last_save":1}`)
}

// icons is what iOS has read when it started.
// Somebody asks iOS for the settings of an app, of a shared folder and of the browser before the data is there. Its keeper of settings must not
// go on with these: at the end it is asked for all, also for an app that nobody has opened.
func TestSettingsOfAnAppThatNobodyOpens(t *testing.T) {
	service := newIPhones(t)
	files := func(o *visitOnMac) map[string]string {
		all := map[string]string{}
		for name, kind := range map[string]string{theShop: "Data/Application", theFilms: "Data/Application", safari: "Data/Application", "group.shop": "Shared/AppGroup"} {
			all[name] = filepath.Join(o.folderOf(kind, name), "Library/Preferences", name+".plist")
		}
		return all
	}
	first := homeOn(t, service, zips(t, theShop, theFilms))
	shop := first.opensApp(theShop)
	for name, file := range files(first) {
		must(t, errors.Join(os.MkdirAll(filepath.Dir(file), 0o755), os.WriteFile(file, []byte("the saved ones of "+name), 0o600)))
	}
	first.ends(`{"last_save":1}`)
	t.Setenv("STAND_IN_ASKED", strings.Join([]string{theShop, theFilms, "group.shop", safari}, " "))
	second := homeOn(t, service, zips(t, theShop, theFilms))
	if is := second.opensApp(theShop); is.id != shop.id {
		t.Errorf("the shop has found %v, and it was %v", is, shop)
	}
	second.ends(`{"last_save":1}`)
	if n := second.asksForSettings(); n != 4 {
		t.Errorf("iOS is asked for %d", n)
	}
	if strings.Contains(second.log.String(), "they are put in") {
		t.Error("settings of a new phone go over the saved ones")
	}
	t.Setenv("STAND_IN_ASKED", "")
	third := homeOn(t, service, zips(t, theShop, theFilms))
	for name, file := range files(third) {
		if is, _ := os.ReadFile(file); string(is) != "the saved ones of "+name {
			t.Errorf("%s has %q", name, is)
		}
	}
	third.ends(`{"last_save":1}`)
}

// The iPhone before has gone off by itself on this Mac, and its programs live on. None of them writes into what comes now.
func TestWhatAPhoneBeforeHasLeft(t *testing.T) {
	service := newIPhones(t)
	first := homeOn(t, service, zips(t, theShop))
	look := "Library/Preferences/look.plist"
	must(t, os.WriteFile(first.ofPhoneItself(look), []byte("dark"), 0o600))
	first.ends(`{"last_save":1}`)
	var old, another int
	next := homeOn(t, service, zips(t, theShop), func(o *visitOnMac) {
		root := runtimeRoot(o.folder)
		over, err := o.program(1, "/iOS/launchd_sim /Devices/SIXTEEN/data/var/run/launchd_bootstrap.plist")
		must(t, err)
		another, err = o.program(over, root+"/usr/sbin/cfprefsd agent")
		must(t, err)
		old, err = o.hasLeft()
		must(t, err)
		o.until2("what the phone before writes", func() bool { _, err := os.Stat(o.ofPhoneItself(look)); return err == nil })
	})
	if is, err := os.ReadFile(next.ofPhoneItself(look)); string(is) != "dark" {
		t.Errorf("the phone looks %q: %v", is, err)
	}
	if s := stateOf(old); s != "" && s != "Z" {
		t.Error("a program of the phone before still runs")
	}
	if s := stateOf(another); s == "" || s == "Z" {
		t.Error("a program of another phone was ended")
	}
	if !strings.Contains(next.log.String(), "1 programs of a phone before still run here, and are ended: cfprefsd") {
		t.Error("the log does not say it")
	}
	next.ends(`{"last_save":1}`)
}

// One that nobody can end is the end of this opening: else it would write into the data of somebody else.
func TestWhatDoesNotEnd(t *testing.T) {
	folder, long := standInsFor(t), toBeGone
	t.Cleanup(func() { toBeGone = long })
	toBeGone = 200 * time.Millisecond
	p := &phone{udid: "SEVENTEEN", root: runtimeRoot(folder), data: filepath.Join(folder, "data"), keeps: &belongings{log: t.Logf}}
	t.Setenv("STAND_IN_PS", "    1     0 /sbin/launchd\n999999999 1 "+p.root+"/usr/libexec/backboardd")
	if err := p.alone(t.Context()); err == nil || !strings.Contains(err.Error(), "do not end: backboardd") {
		t.Errorf("%v", err)
	}
	t.Setenv("STAND_IN_PS", "    1     0 /sbin/launchd\n999999999 1 /usr/bin/update --for "+p.root+"/usr/lib")
	if err := p.alone(t.Context()); err != nil {
		t.Errorf("a program of the Mac that only speaks of iOS: %v", err)
	}
}

// Whoever writes there meanwhile does not hinder it for long, and what was there before is not in it.
func TestInstead(t *testing.T) {
	work, home := t.TempDir(), t.TempDir()
	of := filepath.Join(home, "Library/Preferences")
	comes := func() string {
		folder := filepath.Join(work, "comes")
		must(t, errors.Join(os.Mkdir(folder, 0o700), os.WriteFile(filepath.Join(folder, "new"), []byte("new"), 0o600)))
		return folder
	}
	is := func(when string) {
		t.Helper()
		if raw, err := os.ReadFile(filepath.Join(of, "new")); string(raw) != "new" {
			t.Errorf("%s: %q, %v", when, raw, err)
		}
	}
	must(t, instead(of, comes(), work))
	is("where nothing was")
	must(t, errors.Join(os.WriteFile(filepath.Join(of, "old"), nil, 0o600), os.Chmod(of, 0o500)))
	must(t, instead(of, comes(), work))
	is("where nobody may write")
	if _, err := os.Stat(filepath.Join(of, "old")); err == nil {
		t.Error("what was there before is still there")
	}
	// Somebody has a folder of his own ready, and gives it that name as soon as there is none.
	stop, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		for his := filepath.Join(home, "his"); ; {
			_ = errors.Join(os.MkdirAll(his, 0o700), os.WriteFile(filepath.Join(his, "old"), nil, 0o600))
			for os.Rename(his, of) != nil {
				select {
				case <-stop:
					return
				default:
				}
			}
		}
	}()
	aside := func() int { all, _ := filepath.Glob(filepath.Join(work, "phone.before-*")); return len(all) }
	calls, before := 0, aside()
	for end := time.Now().Add(20 * time.Second); aside()-before <= calls && time.Now().Before(end); calls++ {
		must(t, instead(of, comes(), work))
		is("while somebody writes")
	}
	if aside()-before <= calls {
		t.Errorf("in %d times he was never faster", calls)
	}
	close(stop)
	<-stopped
}

func (o *visitOnMac) icons() (dock, first, others []any) {
	o.t.Helper()
	var is struct {
		Dock  []any   `json:"buttonBar"`
		Pages [][]any `json:"iconLists"`
	}
	raw, err := os.ReadFile(o.ofPhoneItself(iconList))
	must(o.t, errors.Join(err, json.Unmarshal(raw, &is)))
	return is.Dock, is.Pages[0], slices.Concat(is.Pages[1:]...)
}

// His apps are on the first page of the home screen, and what he does with an icon stays as it is.
func TestIconsOnIPhone(t *testing.T) {
	const theOther = "com.example.other"
	service := newIPhones(t)
	first := homeOn(t, service, zips(t, theShop, theFilms))
	dock, page, _ := first.icons()
	if !slices.Equal(dock, []any{safari, "com.apple.MobileSMS"}) || !slices.Equal(page, []any{theShop, theFilms, "com.apple.Preferences", "com.apple.mobileslideshow", "com.apple.DocumentsApp", "com.apple.mobilecal"}) {
		t.Errorf("a new phone has %v and %v", dock, page)
	}
	if b, l := slices.Index(first.calls(), "xcrun simctl boot SEVENTEEN"), slices.Index(first.calls(), "plutil -convert binary1 "+first.ofPhoneItself(iconList)); l < 0 || b < l {
		t.Errorf("iOS starts at %d, and its list is there at %d", b, l)
	}
	// One app is in the dock now, and the other one has no icon any more.
	must(t, os.WriteFile(first.ofPhoneItself(iconList), []byte(`{"buttonBar":["`+theFilms+`"],"iconLists":[[{"gridSize":"medium"},{"gridSize":"small"},"a","b","c","d","e","f","g","h","i","j",{"listType":"folder"}],["k"]]}`), 0o600))
	first.ends(`{"last_save":1}`)

	second := homeOn(t, service, zips(t, theShop, theFilms, theOther, "com.example.last")) // there is room for one
	dock, page, others := second.icons()
	if !slices.Equal(dock, []any{theFilms}) || len(page) != 14 || page[13] != theOther || !slices.Equal(others, []any{"k"}) {
		t.Errorf("the phone has %v, %v and %v", dock, page, others)
	}
	if is := second.installed(); len(is) != 4 {
		t.Errorf("the phone has %q", is)
	}
	second.ends(`{"last_save":1}`)
	third := homeOn(t, service, zips(t, theShop, theFilms, theOther, "com.example.last"))
	if _, page, _ := third.icons(); len(page) != 14 {
		t.Errorf("the first page has %v", page)
	}
	third.ends(`{"last_save":1}`)

	t.Setenv("STAND_IN_OWNER", "")
	locked := opensIPhone(t, service).opened()
	if raw, err := os.ReadFile(locked.ofPhoneItself(iconList)); err == nil {
		t.Errorf("a locked phone has a list of icons from us: %s", raw)
	}
	locked.ends(`{"last_save":1}`)
}

// Without a list that we can read iOS places the icons itself, and all else goes on.
func TestStrangeListOfIcons(t *testing.T) {
	service := newIPhones(t)
	first := homeOn(t, service, zips(t, theShop))
	must(t, os.WriteFile(first.ofPhoneItself(iconList), []byte("something new"), 0o600))
	first.ends(`{"last_save":1}`)
	second := homeOn(t, service, zips(t, theShop, theFilms))
	if !strings.Contains(second.log.String(), "his apps are not on the first page") {
		t.Error("the log does not say so")
	}
	if raw, _ := os.ReadFile(second.ofPhoneItself(iconList)); string(raw) != "something new" || len(second.installed()) != 2 {
		t.Errorf("the list is %s", raw)
	}
	second.ends(`{"last_save":1}`)
}

// An app that he has taken off the card, and not removed on the phone, goes with its data. When it comes back it is a new one.
func TestWholeIPhoneShorterList(t *testing.T) {
	service := newIPhones(t)
	first := homeOn(t, service, zips(t, theShop, theFilms))
	first.opensApp(theFilms)
	first.ends(`{"last_save":1}`)
	second := homeOn(t, service, zips(t, theShop))
	second.ends(`{"last_save":1}`)
	third := homeOn(t, service, zips(t, theShop, theFilms))
	if is := third.opensApp(theFilms); is.sign != "NEW" {
		t.Errorf("an app that was taken away has found %v", is)
	}
	third.ends(`{"last_save":1}`)
}

// An iPhone without any app, as TestPhoneWithoutAnApp.
func TestIPhoneWithoutAnApp(t *testing.T) {
	service := newIPhones(t)
	first := homeOn(t, service, zips(t))
	if buttons, _ := first.hello["buttons"].([]any); !slices.Equal(buttons, []any{"home"}) {
		t.Errorf("the buttons are %v", first.hello["buttons"])
	}
	if id, _ := first.front(); id != "" || len(first.installed()) != 0 {
		t.Errorf("%q is open, and the phone has %q", id, first.installed())
	}
	first.never("simctl install ")
	must(t, errors.Join(os.WriteFile(filepath.Join(first.folderOf("Data/Application", safari), "Library/cookies"), []byte("signed in"), 0o600),
		os.WriteFile(first.ofPhoneItself("Library/Preferences/look.plist"), []byte("dark"), 0o600)))
	first.ends(`{"last_save":1}`)

	second := homeOn(t, service, zips(t))
	second.browserHas("signed in")
	if is, _ := os.ReadFile(second.ofPhoneItself("Library/Preferences/look.plist")); string(is) != "dark" {
		t.Errorf("the setting is %q", is)
	}
	second.ends(`{"last_save":1}`)

	third := homeOn(t, service, zips(t, theShop))
	if is := third.opensApp(theShop); is.sign != "NEW" {
		t.Errorf("his first app has found %v", is)
	}
	third.browserHas("signed in")
	third.ends(`{"last_save":1}`)

	fourth := homeOn(t, service, zips(t))
	if is := fourth.installed(); len(is) != 0 {
		t.Errorf("the phone has %q", is)
	}
	fourth.browserHas("signed in")
	fourth.ends(`{"last_save":1}`)

	fifth := homeOn(t, service, zips(t, theShop))
	if is := fifth.opensApp(theShop); is.sign != "NEW" {
		t.Errorf("the app that he had taken off has found %v", is)
	}
	fifth.ends(`{"last_save":1}`)
}

func (o *visitOnMac) browserHas(want string) {
	o.t.Helper()
	if is, _ := os.ReadFile(filepath.Join(o.folderOf("Data/Application", safari), "Library/cookies")); string(is) != want {
		o.t.Errorf("the browser has %q", is)
	}
}

// withoutItsName saves the last version once more, as one that does not say whose folder it has.
func withoutItsName(t *testing.T, service *depot.Service) {
	t.Helper()
	all, folder := service.Versions(), t.TempDir()
	file := filepath.Join(folder, "package")
	must(t, os.WriteFile(file, all[len(all)-1].Package, 0o600))
	p, err := keep.Open(file)
	must(t, err)
	defer func() { _ = p.Close() }()
	f, err := keep.FoldersOf(p.Head, folder)
	must(t, errors.Join(err, p.Unpack(t.Context(), f.Parts(p.Recipe))))
	var to bytes.Buffer
	_, err = keep.Pack(t.Context(), &to, keep.MostBytes, keep.Head{Recipe: p.Recipe, System: p.System, Groups: p.Groups}, f.Parts(p.Recipe))
	must(t, err)
	service.Keep(depot.Version{Recipe: p.Recipe, System: p.System, Package: to.Bytes()})
}

// He takes off the only app of a phone that was locked until now. What that has saved goes, also when the package is so old that it does not
// name it: it is nothing for the browser.
func TestIPhoneWithoutItsLockedApp(t *testing.T) {
	for _, named := range []bool{true, false} {
		service := newIPhones(t)
		t.Setenv("STAND_IN_OWNER", "")
		before := opensIPhone(t, service).opened()
		before.app()
		before.ends(`{"last_save":1}`)
		if !named {
			withoutItsName(t, service)
		}
		o := homeOn(t, service, zips(t))
		if is, _ := os.ReadDir(filepath.Join(o.folderOf("Data/Application", safari), "Documents")); len(is) != 0 {
			t.Errorf("named %v: the browser has the files of the app: %v", named, is)
		}
		o.ends(`{"last_save":1}`)
		again := homeOn(t, service, zips(t, theShop))
		if is := again.opensApp(theShop); is.sign != "NEW" {
			t.Errorf("named %v: it has found %v", named, is)
		}
		again.ends(`{"last_save":1}`)
	}
}

// An iPhone that was locked until now becomes a whole one with all that it had. Locked again it is as closed as ever, and what has no place in it
// is there the next time.
func TestWholeIPhoneAfterLocked(t *testing.T) {
	service := newIPhones(t)
	before := opensIPhone(t, service).opened()
	before.never("plutil -convert binary1") // a visitor's iPhone has iOS's own home screen, and he never sees it
	was := before.app()
	before.ends(`{"last_save":1}`)
	if recipe := service.Versions()[0].Recipe; recipe != "iphone-1" {
		t.Errorf("a locked phone is kept as %s", recipe)
	}

	o := homeOn(t, service, zips(t, theShop, theFilms))
	if is := o.opensApp(theShop); is.sign != "SAME" || is.id != was.id || is.keys != was.keys {
		t.Errorf("the app has found %v, and it was %s", is, was.all)
	}
	o.goesHomeNow()
	film := o.opensApp(theFilms)
	must(t, os.WriteFile(o.ofPhoneItself(iconList), []byte("his own order"), 0o600))
	o.ends(`{"last_save":1}`)

	t.Setenv("STAND_IN_OWNER", "")
	locked := opensIPhone(t, service).opened()
	locked.same(was)
	if locked.hello["buttons"] != nil {
		t.Errorf("a locked phone has the buttons %v", locked.hello["buttons"])
	}
	if locked.times("sudo -n /sbin/mount_tmpfs") == 0 || locked.times("screen: whole") != 0 {
		t.Error("the phone is not closed")
	}
	if is, _ := os.ReadFile(locked.ofPhoneItself(iconList)); len(is) != 0 {
		t.Errorf("a locked phone has the owner's home screen: %q", is)
	}
	locked.send(`{"t":"button","name":"home"}`, `{"t":"text","text":"-"}`)
	locked.has("letters: -")
	locked.never("screen: home")
	locked.ends(`{"last_save":1}`)
	if recipe := service.Versions()[2].Recipe; recipe != "iphone-2" {
		t.Errorf("the whole phone is kept as %s, and the rest of it is lost", recipe)
	}

	again := homeOn(t, service, zips(t, theShop, theFilms))
	if is, _ := os.ReadFile(again.ofPhoneItself(iconList)); string(is) != "his own order" {
		t.Errorf("the order of the home screen: %q", is)
	}
	if is := again.opensApp(theFilms); is.sign != "SAME" || is.id != film.id {
		t.Errorf("the app that was not in the locked phone has found %v, and it was %v", is, film)
	}
	again.goesHomeNow()
	if is := again.opensApp(theShop); is.id != was.id {
		t.Errorf("the app has found %v, and it was %s", is, was.all)
	}
	again.ends(`{"last_save":1}`)
}

// An app that iOS does not take leaves the others alone, and what it had comes back with it.
func TestAppThatIOSDoesNotTake(t *testing.T) {
	service := newIPhones(t)
	first := homeOn(t, service, zips(t, theShop, theFilms))
	film := first.opensApp(theFilms)
	first.ends(`{"last_save":1}`)

	t.Setenv("STAND_IN_REFUSES", theFilms)
	o := homeOn(t, service, zips(t, theShop, theFilms))
	o.opensApp(theShop)
	if !strings.Contains(o.log.String(), `"The app" (com.example.films) is not on the phone: `) {
		t.Error("the log does not say which app, and why")
	}
	if is := service.Refused(); len(is) != 1 || is[theFilms] == "" {
		t.Errorf("the service has heard %q", is)
	}
	o.ends(`{"last_save":1,"apps":{"com.example.films":"not_installed"}}`)
	t.Setenv("STAND_IN_REFUSES", "")

	// The file has another app than the list says.
	wrong := zips(t, theShop, "com.example.another")
	wrong.apps[1].ID = theFilms
	o = homeOn(t, service, wrong)
	if is := o.installed(); !slices.Equal(is, []string{theShop}) {
		t.Errorf("the phone has %q", is)
	}
	o.ends(`{"last_save":1,"apps":{"com.example.films":"not_installed"}}`)

	o = homeOn(t, service, zips(t, theShop, theFilms))
	if is := o.opensApp(theFilms); is.sign != "SAME" || is.id != film.id {
		t.Errorf("the app has found %v, and it was %v", is, film)
	}
	o.ends(`{"last_save":1}`)
}

// All apps get the time to write that they need when they leave the glass, also one that he has left a moment before; and iOS that does not say
// which apps it has is no owner who has removed them all.
func TestWholeIPhoneLeaves(t *testing.T) {
	service := newIPhones(t)
	t.Setenv("STAND_IN_LEAVES", "1s")
	t.Setenv("STAND_IN_HOMESCREEN", "")
	o := homeOn(t, service, zips(t, theShop, theFilms))
	o.opensApp(theFilms)
	o.goesHomeNow()
	o.opensApp(theShop)
	t.Setenv("STAND_IN_LIST", "nothing of the kind")
	o.ends(`{"last_save":1}`)
	if said := o.log.String(); !strings.Contains(said, "all apps are at rest after 1.") || !strings.Contains(said, "which apps he has removed is not known") {
		t.Error("the log does not say so")
	}
	t.Setenv("STAND_IN_LIST", "")
	t.Setenv("STAND_IN_LEAVES", "")
	next := homeOn(t, service, zips(t, theShop, theFilms))
	for _, id := range []string{theShop, theFilms} {
		if is := next.opensApp(id); is.left != "in-order" {
			t.Errorf("%s has found %v", id, is)
		}
		next.goesHomeNow()
	}
	next.ends(`{"last_save":1}`)
}

// While he uses it all of it is saved; and when somebody ends the program, at once and then in order.
func TestWholeIPhoneInUse(t *testing.T) {
	service := newIPhones(t)
	service.Every = 1
	o := homeOn(t, service, zips(t, theShop))
	shop := o.opensApp(theShop)
	if !arrives(func() bool { return len(service.Versions()) > 0 }) {
		t.Fatal("no save")
	}
	o.stop()
	if err := o.wait(); err == nil {
		t.Error("somebody has ended it, and it says that all was in order")
	}
	last := service.Versions()
	if len(last) < 3 {
		t.Errorf("%d versions", len(last))
	}
	next := homeOn(t, service, zips(t, theShop))
	if is := next.opensApp(theShop); is.id != shop.id || is.left != "in-order" {
		t.Errorf("the app has found %v, and it was %v", is, shop)
	}
	next.end()
}

// Control Center has a switch for the phone itself: then the visit is over, in order.
func TestOwnerSwitchesOff(t *testing.T) {
	service := newIPhones(t)
	o := homeOn(t, service, zips(t, theShop))
	shop := o.opensApp(theShop)
	must(t, o.shutdown())
	if err := o.wait(); err != nil {
		t.Errorf("it ends with %v", err)
	}
	o.last(`{"last_save":1}`)
	if !strings.Contains(o.log.String(), "the phone is off already") {
		t.Error("the log does not say so")
	}
	next := homeOn(t, service, zips(t, theShop))
	if is := next.opensApp(theShop); is.id != shop.id {
		t.Errorf("the app has found %v, and it was %v", is, shop)
	}
	next.end()
}

// iOS starts the program of its home screen again when it has ended, and the visit goes on.
func TestHomeScreenEnds(t *testing.T) {
	short := toUncover
	toUncover = 200 * time.Millisecond
	t.Cleanup(func() { toUncover = short })
	service := newIPhones(t)
	o := homeOn(t, service, zips(t, theShop))
	board, first := o.board()
	must(t, kills(board))
	time.Sleep(600 * time.Millisecond)
	_, err := o.program(first, runtimeRoot(o.folder)+"/System/Library/CoreServices/SpringBoard.app/SpringBoard")
	must(t, err)
	o.until2("the new one", func() bool { is, _ := o.board(); return is != 0 && o.demo.process() == is })
	o.opensApp(theShop)
	o.ends(`{"last_save":1}`)
}

// A whole iPhone of which nothing is kept.
func TestWholeIPhoneForOnce(t *testing.T) {
	list := zips(t, theShop, theFilms)
	w := newWorld(t, func(s *settings) { s.whole, s.app = list, list.apps[0].File })
	w.connected()
	w.until("the home screen", isState(running))
	n := 0
	for _, call := range w.calls() {
		if strings.HasPrefix(call, "xcrun simctl install") {
			n++
		}
	}
	if n != 2 {
		t.Errorf("%d apps", n)
	}
	must(t, w.end())
}

// The log of iOS, as it was read on a real Mac.
func TestAwake(t *testing.T) {
	self := os.Getpid()
	front := fmt.Sprintf("Application process state changed for io.iogrid.keeper: <SBApplicationProcessState: 0x600000c5e1c0; pid: %d; taskState: Running; visibility: Foreground>", self)
	rest := fmt.Sprintf("[app<io.iogrid.keeper((null))>:%d] Suspending task.", self)
	left := strings.Replace(front, "Foreground", "Background", 1)
	of := func(message, app string) string { return strings.Replace(message, "io.iogrid.keeper", app, 1) }
	for name, one := range map[string]struct { // what it is, what iOS says, and how many are awake
		said []string
		want int
	}{
		"nothing":                  {nil, 0},
		"it listens":               {[]string{""}, 0},
		"in front":                 {[]string{front}, 1},
		"twice":                    {[]string{front, front}, 1},
		"left":                     {[]string{front, left}, 1},
		"its beginning was missed": {[]string{left}, 1},
		"iOS says it otherwise":    {[]string{front, left, strings.Replace(left, "Running", "Suspended", 1)}, 0},
		"it has ended":             {[]string{front, "Application process state changed for io.iogrid.keeper: (null)"}, 1}, // the process says so
		"a widget of iOS":          {[]string{of(left, "com.apple.chrono.WidgetRenderer-Default")}, 0},
		"the calendar":             {[]string{of(front, "com.apple.mobilecal"), of(left, "com.apple.mobilecal")}, 1},
		"at rest":                  {[]string{front, rest}, 0},
		"and in front again":       {[]string{front, rest, front}, 1},
		"another one at rest":      {[]string{front, strings.Replace(rest, fmt.Sprint(self), "1", 1)}, 1},
		"one that has ended":       {[]string{strings.Replace(front, fmt.Sprint(self), "999999999", 1)}, 0},
		"the home screen":          {[]string{of(front, homeScreen)}, 0},
		"a program of iOS":         {[]string{strings.Replace(front, "io.iogrid.keeper", safari, 1)}, 1},
	} {
		a := newAwake()
		for _, message := range one.said {
			a.hears(message)
		}
		if n := len(a.names(func(string) bool { return true })); n != one.want {
			t.Errorf("%s: %d", name, n)
		}
	}
	a := newAwake()
	a.hears(strings.Replace(front, "io.iogrid.keeper", safari, 1))
	if left := a.names(func(string) bool { return false }); len(left) > 0 {
		t.Errorf("we wait for %q", left)
	}
	a.hears(front) // an app of his counts, whatever is said of those of iOS
	if left := a.names(func(string) bool { return false }); !slices.Equal(left, []string{"io.iogrid.keeper"}) {
		t.Errorf("we wait for %q", left)
	}
}

// On a real Mac, in the image with macOS 15, iOS named its drawer of widgets three times as what is in the foreground, each time another
// process, and nothing but the home screen was on the glass. Two of these phones were closed only after 10.0 s.
func TestWhatIOSNeverShows(t *testing.T) {
	const widgets = "com.apple.chrono.WidgetRenderer-Default"
	folder := func(info string) map[string]any {
		at := t.TempDir()
		must(t, os.WriteFile(filepath.Join(at, "Info.plist"), []byte("<plist><dict>"+info+"</dict></plist>"), 0o600))
		return map[string]any{"Path": at}
	}
	standInsFor(t)
	tag := "<key>SBAppTags</key><array><string>hidden</string></array>"
	apps := map[string]any{
		safari: folder(""), preferences: folder("<key>SBAppTags</key><array><string>other</string></array>"),
		widgets: folder(tag), "com.apple.family": map[string]any{"SBAppTags": []any{"hidden"}}, "com.apple.unread": map[string]any{"Path": t.TempDir()},
	}
	for name, want := range map[string]bool{safari: true, preferences: true, widgets: false, "com.apple.family": false, "com.apple.nowhere": false, "com.apple.unread": true} {
		if is := shows(t.Context(), apps, name); is != want {
			t.Errorf("%s: %v", name, is)
		}
	}
	if !shows(t.Context(), nil, widgets) {
		t.Error("without a list of iOS nobody knows that it is hidden")
	}
	a := newAwake()
	a.hears(fmt.Sprintf("Application process state changed for %s: <SBApplicationProcessState: 0x600000c5e1c0; pid: %d; taskState: Running; visibility: Foreground>", widgets, os.Getpid()))
	if left := a.names(func(name string) bool { return shows(t.Context(), apps, name) }); len(left) > 0 {
		t.Errorf("we wait for %q", left)
	}
}

// Nobody waits at the end for a program that iOS never shows. For one that it shows we do, but not for ever, and the log has its name.
func TestWholeIPhoneWaitsOnlyForWhatWasSeen(t *testing.T) {
	service, own := newIPhones(t), forItsOwn
	forItsOwn = time.Second
	t.Cleanup(func() { forItsOwn = own })
	for name, want := range map[string]string{"com.apple.family": "all apps are at rest after 0.", preferences: "all apps are at rest after 1."} {
		o := homeOn(t, service, zips(t, theShop, theFilms))
		o.opensApp(theShop)
		must(t, saysIOS("Application process state changed for %s: <SBApplicationProcessState: 0x600000c0; pid: %d; taskState: Running; visibility: Foreground>", name, os.Getpid()))
		time.Sleep(300 * time.Millisecond) // until the device has read it
		o.ends(`{"last_save":1}`)
		said, named := o.log.String(), "iOS has not put its own com.apple.Preferences to rest"
		if !strings.Contains(said, want) || strings.Contains(said, named) != (name == preferences) {
			t.Errorf("%s: %s", name, said)
		}
	}
}

// A link reaches each app of the owner that has declared it, and none that only a program of iOS takes. When both do, iOS chooses: all of
// the phone is his. So the address of a web page is for iOS, too.
func TestWholeIPhoneLink(t *testing.T) {
	service := newIPhones(t)
	o := homeOn(t, service, zips(t, theShop, theFilms))
	info := "<plist><dict>" + strings.ReplaceAll(appLinks, "Shop-App", "films") + "</dict></plist>"
	must(t, os.WriteFile(filepath.Join(o.programOf(theFilms), "Info.plist"), []byte(info), 0o600))
	must(t, os.WriteFile(filepath.Join(o.programOf(theShop), "Info.plist"), []byte("<plist><dict></dict></plist>"), 0o600))
	o.send(linkMessage(1, "films://one?of=them"))
	o.until("the second app has it", isLinked(1, wire.Opened))
	for i, link := range []string{"shop-app://nobody", "maps://of-iOS", "https://", "file:///etc/hosts", "x-apple.systempreferences:a"} {
		o.send(linkMessage(i+2, link))
		o.until("nobody gets it", isLinked(i+2, wire.NotOfThisApp))
	}
	const page = "https://example.org/a?secret=b&c=$(id)#d"
	o.send(linkMessage(11, page))
	o.until("the browser has it", isLinked(11, wire.Opened))
	o.send(linkMessage(12, "HTTP://example.org"))
	o.until("the browser has it, too", isLinked(12, wire.Opened))
	if got := opened(o.calls()); !slices.Equal(got, []string{"films://one?of=them", page, "HTTP://example.org"}) {
		t.Errorf("iOS got %q", got)
	}
	if strings.Contains(o.log.String(), "secret") {
		t.Errorf("the log: %s", o.log.String())
	}
	o.ends(`{"last_save":1}`)
}
