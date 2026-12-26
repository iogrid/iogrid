//go:build linux

package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/iogrid/iogrid/demo-device/internal/android/madeup"
	depot "github.com/iogrid/iogrid/demo-device/internal/keep/madeup"
	"github.com/iogrid/iogrid/demo-device/internal/wire"
)

const launcher = "com.android.launcher3/.Launcher"

var (
	films = madeup.APK{Package: "org.example.films", Start: ".Main", Signed: true}
	notes = madeup.APK{Package: "org.example.notes", Start: ".Main"} // nobody has signed it
)

// ofOwner makes the next phone one of an owner.
var ofOwner *whole

// apps is an owner's list. An app comes under its own name, but for those in under.
func apps(all ...madeup.APK) func(*madeup.Phone) *whole {
	return func(phone *madeup.Phone) *whole {
		w := &whole{said: map[string]string{}}
		for _, one := range all {
			w.apps = append(w.apps, wanted{File: phone.File(one), ID: one.Package, Name: "The app"})
		}
		return w
	}
}

// home opens the phone of its owner in a new machine, up to its home screen.
func home(t *testing.T, service *depot.Service, list func(*madeup.Phone) *whole, before ...func(*madeup.Phone)) *opening {
	t.Helper()
	o := opens(t, service, theApp, append(before, func(p *madeup.Phone) { ofOwner = list(p) })...)
	return o.opened()
}

func has(phone *madeup.Phone, call string) bool {
	return slices.ContainsFunc(phone.Calls(), func(one string) bool { return strings.Contains(one, call) })
}

// The owner sees his home screen with all apps, opens one, goes home, and finds all of it in the next machine.
func TestWholePhone(t *testing.T) {
	service := newPhones(t)
	first := home(t, service, apps(theApp, films, notes))
	if buttons, _ := first.hello["buttons"].([]any); !slices.Equal(buttons, []any{"back", "home"}) {
		t.Errorf("the buttons are %v", first.hello["buttons"])
	}
	for _, call := range []string{"pm disable-user", "send-disable-flag", "adb install -r -t /", "org.iogrid.phone/", "the app: ", "set-home-activity", "am force-stop"} {
		if has(first.phone, call) {
			t.Errorf("the phone is not whole: %s", call)
		}
	}
	if is := first.phone.Asks("apps"); is != "com.example.shop org.example.films org.example.notes" {
		t.Errorf("the phone has %q", is)
	}
	first.send(`{"t":"button","name":"back"}`, `{"t":"button","name":"home"}`)
	first.phone.Has("eye: key 4", "eye: key 3")
	first.phone.Say("under the finger", theApp.Package+"/.Main")
	first.send(`{"t":"touch","phase":"down","x":0.2,"y":0.3,"id":0}`, `{"t":"touch","phase":"up","x":0.2,"y":0.3,"id":0}`)
	first.phone.Has("the app: sign-in NEW")
	first.send(`{"t":"text","text":"typed at last"}`)
	first.phone.Has("eye: text typed at last")
	_, signedIn, _ := first.app()
	first.send(`{"t":"restart"}`)
	first.until("the answer to restart", isState(running))
	if has(first.phone, "am force-stop") {
		t.Error("an app was started again")
	}
	// An app that ends shows the home screen, and that is no end of anything.
	first.phone.Say("runs", "")
	first.send(`{"t":"button","name":"home"}`)
	first.phone.Has("eye: key 3", "eye: key 3")
	time.Sleep(300 * time.Millisecond)
	first.send(`{"t":"restart"}`)
	for _, g := range first.until("the next answer", isState(running)) {
		if g.message["state"] == appStopped {
			t.Error("the page hears that an app has stopped")
		}
	}
	first.phone.Say("runs", theApp.Package)
	first.ends(`{"last_save":1}`)
	first.phone.Has("adb shell am start -W -n '"+launcher+"'", "docker stop")

	second := home(t, service, apps(theApp, films, notes))
	if n := count(second.phone, "adb install"); n != 2 { // the one without a signature: refused, and with ours
		t.Errorf("%d files went into a phone that has them", n)
	}
	second.phone.Say("under the finger", theApp.Package+"/.Main")
	second.send(`{"t":"touch","phase":"down","x":0.2,"y":0.3,"id":0}`, `{"t":"touch","phase":"up","x":0.2,"y":0.3,"id":0}`)
	if sign, is, typed := second.app(); sign != "SAME" || is != signedIn || typed != "typed at last" {
		t.Errorf("the next time: sign-in %s %s, typed %q", sign, is, typed)
	}
	// He removes one on the phone itself.
	second.phone.Say("apps", "org.example.notes com.example.shop")
	second.ends(`{"last_save":1,"apps":{"org.example.films":"removed"}}`)

	// On its card another one was taken away, and one that he has put on the phone himself stays.
	third := home(t, service, apps(theApp))
	if is := strings.Fields(third.phone.Asks("apps")); !slices.Equal(is, []string{"com.example.shop"}) {
		t.Errorf("the phone has %q", is)
	}
	third.phone.Has("adb uninstall org.example.notes")
	third.phone.Say("apps", "com.example.shop org.example.his.own")
	third.ends(`{"last_save":1}`)
	fourth := home(t, service, apps(theApp))
	if is := fourth.phone.Asks("apps"); is != "com.example.shop org.example.his.own" {
		t.Errorf("the phone has %q", is)
	}
	fourth.ends(`{"last_save":1}`)
}

// A phone that was locked until now becomes a whole one with all that it had, and a locked one again is as closed as ever.
func TestWholeAfterLocked(t *testing.T) {
	service := newPhones(t)
	signedIn := saved(t, service, theApp)
	o := home(t, service, apps(theApp, films))
	o.phone.Has("adb shell cmd package list packages -s -d", "docker exec iogrid-phone /system/bin/sh -c export PATH=/system/bin; pm default-state --user 0 com.android.settings; pm default-state --user 0 ", "adb uninstall org.iogrid.phone")
	if off := o.phone.Asks("off"); off != "" {
		t.Errorf("still off: %s", off)
	}
	if has(o.phone, "com.android.off.since.it.was.built;") {
		t.Error("what is off since Android was built is on")
	}
	o.phone.Say("under the finger", theApp.Package+"/.Main")
	o.send(`{"t":"touch","phase":"down","x":0.2,"y":0.3,"id":0}`, `{"t":"touch","phase":"up","x":0.2,"y":0.3,"id":0}`)
	if sign, is, _ := o.app(); sign != "SAME" || is != signedIn {
		t.Errorf("the app is not as it was: %s %s", sign, is)
	}
	// What the owner switches off in his settings stays off.
	o.phone.Say("off", "com.android.dialer")
	o.ends(`{"last_save":1}`)
	next := home(t, service, apps(theApp, films))
	if off := next.phone.Asks("off"); off != "com.android.dialer" || has(next.phone, "pm default-state") {
		t.Errorf("off: %q", off)
	}
	next.ends(`{"last_save":1}`)

	locked := opens(t, service, theApp).opened()
	if buttons := locked.hello["buttons"]; buttons != nil {
		t.Errorf("a locked phone has the buttons %v", buttons)
	}
	for _, one := range []string{"com.android.launcher3", "com.android.settings", "org.chromium.webview_shell", "com.android.dialer"} {
		if !slices.Contains(strings.Fields(locked.phone.Asks("off")), one) {
			t.Errorf("%s is open for a visitor", one)
		}
	}
	locked.send(`{"t":"button","name":"home"}`, `{"t":"text","text":"-"}`)
	locked.phone.Has("eye: text -")
	if has(locked.phone, "eye: key 3") {
		t.Error("a visitor gets home")
	}
	locked.ends(`{"last_save":1}`)
}

// An app that the phone does not take leaves the others alone, and what it had stays.
func TestAppThatIsNotTaken(t *testing.T) {
	service := newPhones(t)
	home(t, service, apps(theApp, films)).ends(`{"last_save":1}`)
	bad, other := films, films
	bad.Refused, other.Package = "INSTALL_FAILED_VERSION_DOWNGRADE", "org.example.another"
	bad.Version = 2
	o := home(t, service, apps(theApp, bad))
	if !slices.Contains(strings.Fields(o.phone.Asks("apps")), films.Package) {
		t.Error("the app is gone")
	}
	if !strings.Contains(o.log.String(), `"The app" (org.example.films) is not on the phone: this phone has a later version`) {
		t.Error("the log does not say which app, and why")
	}
	o.ends(`{"last_save":1,"apps":{"org.example.films":"not_installed"}}`)

	// The file has another app than the list says.
	wrong := func(p *madeup.Phone) *whole {
		w := apps(theApp, other)(p)
		w.apps[1].ID = "org.example.films"
		return w
	}
	o = home(t, service, wrong)
	if is := strings.Fields(o.phone.Asks("apps")); slices.Contains(is, "org.example.another") || !slices.Contains(is, films.Package) {
		t.Errorf("the phone has %q", is)
	}
	o.ends(`{"last_save":1,"apps":{"org.example.films":"not_installed"}}`)
}

// Android that does not say which apps it has is no owner who has removed them all.
func TestListIsCut(t *testing.T) {
	service := newPhones(t)
	o := home(t, service, apps(theApp, films))
	o.phone.Say("list", "cut")
	o.ends(`{"last_save":1}`)
	if !strings.Contains(o.log.String(), "which apps he has removed is not known") {
		t.Error("the log does not say so")
	}
}

// A whole phone of which nothing is kept.
func TestWholePhoneForOnce(t *testing.T) {
	phone := madeup.New(t)
	ofOwner = apps(theApp, films)(phone)
	w := greenWith(t, phone, theApp)
	w.inJPEG()
	w.until("the home screen", isState(running))
	if is := strings.Fields(w.phone.Asks("apps")); len(is) != 2 {
		t.Errorf("the phone has %q", is)
	}
	must(t, w.end())
}

func TestNewWhole(t *testing.T) {
	folder := t.TempDir()
	t.Chdir(folder)
	must(t, os.Mkdir("app", 0o700))
	for _, name := range []string{"app/1.apk", "app/2.apk", "app/3.zip", "4.apk"} {
		must(t, os.WriteFile(name, nil, 0o600))
	}
	const one, two = `{"file":"app/1.apk","id":"org.example.shop","name":"Shop"}`, `{"file":"app/2.apk","id":"org.example.films"}`
	for name, o := range map[string]struct {
		home, list, app string
		good            bool
	}{
		"both":                 {"1", "[" + one + "," + two + "]", "app/1.apk", true},
		"another word":         {"yes", "[" + one + "]", "app/1.apk", false},
		"no word":              {"", "[" + one + "]", "app/1.apk", false},
		"no list":              {"1", "", "app/1.apk", false},
		"empty":                {"1", "[]", "app/1.apk", false},
		"no JSON":              {"1", "apps", "app/1.apk", false},
		"another first":        {"1", "[" + two + "," + one + "]", "app/1.apk", false},
		"twice":                {"1", "[" + one + "," + strings.Replace(two, "films", "shop", 1) + "]", "app/1.apk", false},
		"a file outside":       {"1", "[" + one + `,{"file":"4.apk","id":"org.example.films"}]`, "app/1.apk", false},
		"a way out":            {"1", "[" + one + `,{"file":"app/../4.apk","id":"org.example.films"}]`, "app/1.apk", false},
		"another kind":         {"1", "[" + one + `,{"file":"app/3.zip","id":"org.example.films"}]`, "app/1.apk", false},
		"no file":              {"1", "[" + one + `,{"file":"app/9.apk","id":"org.example.films"}]`, "app/1.apk", false},
		"a command":            {"1", "[" + one + `,{"file":"app/2.apk","id":"org.example;reboot"}]`, "app/1.apk", false},
		"a word for a command": {"1", "[" + one + `,{"file":"app/2.apk","id":"-k"}]`, "app/1.apk", false},
		"too many":             {"1", "[" + one + strings.Repeat(","+two, 20) + "]", "app/1.apk", false},
	} {
		list := ""
		if o.list != "" {
			list = filepath.Join("app", "apps.json")
			must(t, os.WriteFile(list, []byte(o.list), 0o600))
		}
		w, err := newWhole(o.home, list, o.app)
		if (err == nil) != o.good || (w != nil) != o.good {
			t.Errorf("%s: %v %v", name, w, err)
		}
	}
	if w, err := newWhole("", "", "app/1.apk"); w != nil || err != nil {
		t.Errorf("a locked phone: %v %v", w, err)
	}
}

// A link reaches the app of the owner that has declared it. Android itself is never asked for any other program.
func TestWholePhoneLink(t *testing.T) {
	service := newPhones(t)
	o := home(t, service, apps(theApp, films))
	o.phone.Say("link", "only "+films.Package)
	o.send(linkMessage(1, badLink))
	o.until("the second app has it", isLinked(1, wire.Opened))
	o.phone.Say("link", "nobody")
	o.send(linkMessage(2, badLink))
	o.until("no app has it", isLinked(2, wire.NotOfThisApp))
	var to []string
	for _, one := range views(o.phone) {
		_, app, _ := strings.Cut(one, " -p ")
		to = append(to, app)
	}
	if want := []string{"'" + theApp.Package + "'", "'" + films.Package + "'", "'" + theApp.Package + "'", "'" + films.Package + "'"}; !slices.Equal(to, want) {
		t.Errorf("Android was asked for %q", to)
	}
	o.ends(`{"last_save":1}`)
}
