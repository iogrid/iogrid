//go:build linux

package main

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/iogrid/iogrid/demo-device/internal/android"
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

// ofSize says the size of the next phone, as its order does.
var ofSize string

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
	for _, call := range []string{"pm disable-user", "send-disable-flag", "adb install -r -t /", "org.iogrid.phone/", "the app: ", "set-home-activity", "am force-stop com.example"} {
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
	if has(first.phone, "am force-stop com.example") {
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

// A phone without any app has its home screen and what Android brings. What he does there is saved. His first app comes later, and when he takes
// the last one away it goes with its data, and the phone stays.
func TestPhoneWithoutAnApp(t *testing.T) {
	service := newPhones(t)
	first := home(t, service, apps())
	if buttons, _ := first.hello["buttons"].([]any); !slices.Equal(buttons, []any{"back", "home"}) {
		t.Errorf("the buttons are %v", first.hello["buttons"])
	}
	if has(first.phone, "adb install") || has(first.phone, "am start -W -n 'com.example") || first.phone.Asks("apps") != "" {
		t.Errorf("something was put into it: %q", first.phone.Asks("apps"))
	}
	first.phone.Say("link", "there")
	first.send(linkMessage(1, "https://example.org/"))
	first.until("the browser has it", isLinked(1, wire.Opened))
	first.send(`{"t":"restart"}`)
	first.until("the answer to restart", isState(running))
	first.ends(`{"last_save":1}`)

	second := home(t, service, apps())
	if len(service.Versions()) != 1 || second.phone.Asks("apps") != "" {
		t.Errorf("%d versions, apps %q", len(service.Versions()), second.phone.Asks("apps"))
	}
	second.ends(`{"last_save":1}`)

	third := home(t, service, apps(theApp))
	if is := third.phone.Asks("apps"); is != "com.example.shop" {
		t.Errorf("the phone has %q", is)
	}
	third.phone.Say("under the finger", theApp.Package+"/.Main")
	third.send(`{"t":"touch","phase":"down","x":0.2,"y":0.3,"id":0}`, `{"t":"touch","phase":"up","x":0.2,"y":0.3,"id":0}`)
	third.phone.Has("the app: sign-in NEW")
	third.ends(`{"last_save":1}`)

	fourth := home(t, service, apps())
	if is := fourth.phone.Asks("apps"); is != "" {
		t.Errorf("the phone has %q", is)
	}
	fourth.phone.Has("adb uninstall com.example.shop")
	fourth.ends(`{"last_save":1}`)
}

// He pauses his phone while the last of his apps is still on its way into it. He has removed none, whatever is not there yet, and the next
// opening has them all.
func TestPausedWhileAppsCome(t *testing.T) {
	for name, all := range map[string][]madeup.APK{"one app": {theApp}, "several": {theApp, films, notes}} {
		t.Run(name, func(t *testing.T) {
			service := newPhones(t)
			first := opens(t, service, theApp, func(p *madeup.Phone) { p.Say("slow install", "700ms"); ofOwner = apps(all...)(p) })
			first.inJPEG()
			first.phone.Has(slices.Repeat([]string{"adb install"}, len(all))...)
			first.ends(`{"last_save":1}`)
			if strings.Contains(first.log.String(), "the phone has its apps") {
				t.Fatal("it had all of them before he paused it")
			}

			second := home(t, service, apps(all...))
			for _, one := range all {
				if !slices.Contains(strings.Fields(second.phone.Asks("apps")), one.Package) {
					t.Errorf("the phone has %q", second.phone.Asks("apps"))
				}
			}
			second.ends(`{"last_save":1}`)
		})
	}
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

// The owner has taken the app off a phone that was locked to it. It opens whole, with nothing in it: also the data of the app has gone.
func TestWithoutItsLockedApp(t *testing.T) {
	service := newPhones(t)
	saved(t, service, theApp)
	bare := home(t, service, apps())
	if buttons, _ := bare.hello["buttons"].([]any); !slices.Equal(buttons, []any{"back", "home"}) {
		t.Errorf("the buttons are %v", bare.hello["buttons"])
	}
	if off := bare.phone.Asks("off"); off != "" {
		t.Errorf("still off: %s", off)
	}
	if is := bare.phone.Asks("apps"); is != "" {
		t.Errorf("the phone has %q", is)
	}
	bare.phone.Has("adb uninstall com.example.shop")
	bare.ends(`{"last_save":1}`)

	again := home(t, service, apps(theApp))
	again.phone.Say("under the finger", theApp.Package+"/.Main")
	again.send(`{"t":"touch","phase":"down","x":0.2,"y":0.3,"id":0}`, `{"t":"touch","phase":"up","x":0.2,"y":0.3,"id":0}`)
	if sign, _, _ := again.app(); sign != "NEW" {
		t.Errorf("the app has found its sign-in: %s", sign)
	}
	again.ends(`{"last_save":1}`)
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
	// The service has heard it before the phone was there.
	want := map[string]string{"org.example.films": "this phone has a later version of the app, and Android does not go back to an earlier one. Give the app at least that versionCode, or open it on a new phone (INSTALL_FAILED_VERSION_DOWNGRADE: and why)"}
	if is := service.Refused(); !maps.Equal(is, want) {
		t.Errorf("the service has heard %q", is)
	}
	o.ends(`{"last_save":1,"apps":{"org.example.films":"not_installed"}}`)
	bad.Refused = "INSTALL_FAILED_INVALID_APK" // one that we have no words for
	home(t, service, apps(theApp, bad)).ends(`{"last_save":1,"apps":{"org.example.films":"not_installed"}}`)
	if is := service.Refused()["org.example.films"]; is != "the phone does not take this app (INSTALL_FAILED_INVALID_APK: and why)" {
		t.Errorf("the service has heard %q", is)
	}
	// A service from before has no such call, and one that does not answer keeps nobody waiting.
	was := toSay
	toSay = 200 * time.Millisecond
	t.Cleanup(func() { toSay = was })
	for _, fault := range []depot.Fault{{Status: 404}, {After: time.Minute}} {
		service.Fails("POST /apps", fault)
		o = home(t, service, apps(theApp, bad))
		if !strings.Contains(o.log.String(), "the service hears only at the end which apps are not on the phone") {
			t.Error("the log does not say that nobody has heard of the app")
		}
		o.ends(`{"last_save":1,"apps":{"org.example.films":"not_installed"}}`)
	}
	home(t, service, apps(theApp, films)).ends(`{"last_save":1}`)
	if is := service.Refused(); is == nil || len(is) != 0 {
		t.Errorf("the service has heard %q of a phone that has all its apps", is)
	}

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

// What a program says when it fails can have the folders of this computer in it, and in them the name of its user. The service gets only the names of the files.
func TestReasonHasNoFolders(t *testing.T) {
	t.Setenv("HOME", "/Drive/owner.folder")
	t.Setenv("TMPDIR", "/var/folders/x1/T/")
	one := wanted{ID: "org.example.films", Name: "Films", File: "/Drive/owner.folder/Library/Application Support/apps/app-2.apk"}
	for said, want := range map[string]string{
		"exit status 1: adb: failed to install /Drive/owner.folder/Library/Application Support/apps/app-2.apk: Failure [not enough space]": "exit status 1: adb: failed to install app-2.apk: Failure [not enough space]",
		"failed to install /var/folders/x1/T/demo-12/signed.apk: closed":                                                                   "failed to install signed.apk: closed",
		`open "/private/var/folders/x1/T/demo-12/a b.app": no such file`:                                                                   `open "a b.app": no such file`,
		"fork/exec /Drive/owner.folder/Library/tools/adb: no such file":                                                                    "fork/exec adb: no such file",
		"/Drive/owner.folder is no folder":                                                                                                 "is no folder",
		"(INSTALL_PARSE_FAILED: Failed to parse /data/app/vmdl12.tmp/base.apk)":                                                            "(INSTALL_PARSE_FAILED: Failed to parse /data/app/vmdl12.tmp/base.apk)",
		"org.example.films/.Main in /data/local/tmp/app.apk, /varied and /system/lib":                                                      "org.example.films/.Main in /data/local/tmp/app.apk, /varied and /system/lib",
	} {
		w := &whole{said: map[string]string{}}
		logged := ""
		w.refused(one, func(format string, args ...any) { logged = fmt.Sprintf(format, args...) }, errors.New(said))
		if w.why[one.ID] != want || w.said[one.ID] != notInstalled || !strings.HasSuffix(logged, "is not on the phone: "+want) {
			t.Errorf("%q: the service hears %q, want %q, and the log has %q", said, w.why[one.ID], want, logged)
		}
	}
}

// His apps are on the first page of the home screen, where nothing is yet, and what he does with an icon stays as it is.
func TestIconsOfHis(t *testing.T) {
	service := newPhones(t)
	saved(t, service, theApp) // a phone that was locked until now has no icon of its app
	first := home(t, service, apps(theApp, films, notes))
	shop, film, note := "com.example.shop/.Main 0 0 1\n", "org.example.films/.Main 0 1 1\n", "org.example.notes/.Main 0 2 1\n"
	if is := first.phone.Asks("icon list"); is != shop+film+note {
		t.Errorf("the icons are\n%s", is)
	}
	first.phone.Has("docker exec iogrid-phone /system/bin/sh -c export PATH=/system/bin; while read -r what name value; do [ \"$what\" = export ] && export \"$name=$value\"; done < /init.environ.rc; sqlite3 -cmd '.timeout 5000' ", "adb shell am start -W -n '"+launcher+"'")
	// He has one app without an icon, and another one where he likes it.
	first.phone.Say("icon list", "org.example.films/.Main 0 3 2\n"+shop)
	first.ends(`{"last_save":1}`)

	later, another, bad := films, films, films
	later.Version, another.Package, bad.Package, bad.Refused = 2, "org.example.another", "org.example.bad", "INSTALL_FAILED_OLDER_SDK"
	second := home(t, service, apps(theApp, later, notes, bad, another))
	want := "org.example.films/.Main 0 3 2\n" + shop + "org.example.another/.Main 0 1 1\n"
	if is := second.phone.Asks("icon list"); is != want {
		t.Errorf("the icons are\n%s", is)
	}
	second.ends(`{"last_save":1,"apps":{"org.example.bad":"not_installed"}}`)
	third := home(t, service, apps(theApp, later, notes, another))
	if is := third.phone.Asks("icon list"); is != want || has(third.phone, "force-stop com.android.launcher3") {
		t.Errorf("the icons are\n%s", is)
	}
	third.ends(`{"last_save":1}`)
	// Locked for a while, and whole again: what has an icon gets no second one, and what he has taken away does not come back.
	opens(t, service, theApp).opened().ends(`{"last_save":1}`)
	fourth := home(t, service, apps(theApp, later, another))
	if is := fourth.phone.Asks("icon list"); is != want {
		t.Errorf("the icons are\n%s", is)
	}
	fourth.ends(`{"last_save":1}`)
}

// The first page has room for twelve: the time and the date are there already. The others are on the next one.
func TestManyIcons(t *testing.T) {
	service := newPhones(t)
	all := []madeup.APK{theApp}
	for n := range mostApps - 1 {
		one := films
		one.Package = fmt.Sprintf("org.example.n%d", n)
		all = append(all, one)
	}
	o := home(t, service, apps(all...))
	at := map[string]bool{}
	pages := map[string]int{}
	for line := range strings.Lines(o.phone.Asks("icon list")) {
		_, place, _ := strings.Cut(strings.TrimSpace(line), " ")
		if at[place] || strings.HasSuffix(place, " 0") && strings.HasPrefix(place, "0 ") {
			t.Errorf("two are at %s", place)
		}
		at[place] = true
		pages[place[:1]]++
	}
	if pages["0"] != 12 || pages["1"] != mostApps-12 {
		t.Errorf("the pages have %v", pages)
	}
	o.ends(`{"last_save":1}`)
}

// The phone of its owner has the whole look, a visitor's only clean signs at the top. A kit without it shows the phone as Android comes.
func TestLook(t *testing.T) {
	service := newPhones(t)
	const gestures = "androidboot.vendor.overlay.theme=com.android.internal.systemui.navbar.gestural"
	look := func(o *opening) (files []string, ways bool) {
		calls := o.phone.Calls()
		run := calls[slices.IndexFunc(calls, func(one string) bool { return strings.HasPrefix(one, "docker run ") })]
		for _, word := range strings.Fields(run) {
			if from, to, is := strings.Cut(word, ":/system/product/overlay/iogrid-"); is {
				if to != filepath.Base(from)+":ro" || filepath.Base(filepath.Dir(from)) != "look" {
					t.Errorf("it is laid there as %s", word)
				}
				files = append(files, filepath.Base(from))
			}
		}
		before, after, _ := strings.Cut(run, " begin ")
		if strings.Contains(before, "androidboot.") || strings.Contains(after, "/look/") {
			t.Errorf("not in its place: %s", run)
		}
		return files, strings.Contains(after, gestures)
	}
	whole := home(t, service, apps(theApp))
	if files, ways := look(whole); !slices.Equal(files, madeup.Looks) || !ways {
		t.Errorf("the phone of its owner has %q, gestures: %v", files, ways)
	}
	whole.ends(`{"last_save":1}`)
	locked := opens(t, service, theApp).opened()
	if files, ways := look(locked); !slices.Equal(files, madeup.Looks[:1]) || ways {
		t.Errorf("a visitor's phone has %q, gestures: %v", files, ways)
	}
	locked.ends(`{"last_save":1}`)

	had := madeup.Looks
	madeup.Looks = nil
	defer func() { madeup.Looks = had }()
	plain := home(t, service, apps(theApp))
	if files, ways := look(plain); len(files) != 0 || ways || !strings.Contains(plain.log.String(), "this kit has no look for the phone") {
		t.Errorf("without the files it has %q, gestures: %v", files, ways)
	}
	plain.ends(`{"last_save":1}`)
}

// A phone that is older than its look has what a new one has. But what its owner has put anywhere stays there.
func TestOlderPhone(t *testing.T) {
	old := strings.SplitAfter(madeup.OldIcons, "\n")
	const (
		shop     = "com.example.shop/.Main 0 0 1\n"
		settings = "#Intent;component=com.android.settings/.Settings;end\n"
	)
	now := []string{"0 org.chromium.webview_shell", "1 com.android.gallery3d", "2 com.android.documentsui", "3 com.android.settings"}
	for name, one := range map[string]struct {
		had    string
		has    []string // the row that stays
		others string   // what else there is of Android
	}{
		"as Android made it":            {had: madeup.OldIcons, has: now},
		"he has the pictures elsewhere": {had: old[0] + old[1] + old[2] + "-100|0|2|3|1|1|#Intent;component=com.android.gallery3d/.app.GalleryActivity;end\n", has: now, others: "-100|0|2|3 com.android.gallery3d"},
		"he has changed the row": {had: old[0] + old[2] + old[3], has: []string{"0 com.android.contacts", "3 com.android.settings"},
			others: "-100|0|1|3 com.android.gallery3d"},
		"he has the settings, and the camera twice": {had: old[1] + old[2] + "-101|0|0|0|1|1|" + settings + "-100|1|0|0|1|1|#Intent;component=com.android.camera2/com.android.camera.CameraLauncher;end\n",
			has: []string{"0 com.android.settings", "2 org.chromium.webview_shell"}},
		"he has taken the camera away": {had: old[0] + old[1], has: []string{"0 com.android.contacts", "2 org.chromium.webview_shell"}},
	} {
		t.Run(name, func(t *testing.T) {
			// His app has its icon already, so that is no reason to write anything.
			o := home(t, newPhones(t), apps(theApp), func(p *madeup.Phone) { p.Say("own icons", one.had); p.Say("icon list", shop) })
			var row, others []string
			for line := range strings.Lines(o.phone.Asks("own icons")) {
				words := strings.SplitN(line, "|", 7)
				_, app, _ := strings.Cut(words[6], ";component=")
				app, _, _ = strings.Cut(app, "/")
				if words[0] == "-101" {
					row = append(row, words[1]+" "+app)
				} else {
					others = append(others, strings.Join(words[:4], "|")+" "+app)
				}
			}
			slices.Sort(row)
			if !slices.Equal(row, one.has) || strings.Join(others, " ") != one.others {
				t.Errorf("it has %q and %q", row, others)
			}
			if is := o.phone.Asks("icon list"); is != shop {
				t.Errorf("the icons of his are\n%s", is)
			}
			if wrote, camera := has(o.phone, "force-stop com.android.launcher3"), strings.Contains(one.had, "camera2"); wrote != camera {
				t.Errorf("the list is written: %v", wrote)
			}
			o.ends(`{"last_save":1}`)
		})
	}
	// It goes the same way when he has brought no app yet.
	o := home(t, newPhones(t), apps(), func(p *madeup.Phone) { p.Say("own icons", madeup.OldIcons) })
	if is := o.phone.Asks("own icons"); strings.Contains(is, "camera") {
		t.Errorf("without an app it has\n%s", is)
	}
	o.ends(`{"last_save":1}`)
}

// He has removed an app on the phone, and it is on the list still, or again: it is a new one, with an icon.
func TestIconOfAnAppThatComesBack(t *testing.T) {
	service := newPhones(t)
	first := home(t, service, apps(theApp, films))
	first.phone.Say("apps", "com.example.shop")
	first.phone.Say("icon list", "com.example.shop/.Main 0 0 1\n")
	first.ends(`{"last_save":1,"apps":{"org.example.films":"removed"}}`)
	second := home(t, service, apps(theApp, films))
	if is := second.phone.Asks("icon list"); is != "com.example.shop/.Main 0 0 1\norg.example.films/.Main 0 1 1\n" {
		t.Errorf("the icons are\n%s", is)
	}
	second.ends(`{"last_save":1}`)
}

// An icon can be there although nobody has noted it: the launcher did not begin anew after it, for one.
func TestIconThatIsThere(t *testing.T) {
	service := newPhones(t)
	first := home(t, service, apps(theApp), func(p *madeup.Phone) { p.Say("icon list", "broken") })
	const his = "com.example.shop/.Main 0 2 2\n"
	first.phone.Say("icon list", his)
	first.ends(`{"last_save":1}`)
	second := home(t, service, apps(theApp))
	if is := second.phone.Asks("icon list"); is != his {
		t.Errorf("the icons are\n%s", is)
	}
	second.ends(`{"last_save":1}`)
}

// The settings do not offer to erase all data. When that button does not go, the phone opens all the same.
func TestNoEraseButton(t *testing.T) {
	first := home(t, newPhones(t), apps(theApp))
	if first.phone.Asks("no erasing") != "yes" {
		t.Error("the settings have a button that erases nothing")
	}
	first.ends(`{"last_save":1}`)
	other := home(t, newPhones(t), apps(theApp), func(p *madeup.Phone) { p.Say("no erasing", "fails") })
	if !strings.Contains(other.log.String(), "the settings still offer to erase all data") {
		t.Error("the log does not say so")
	}
	other.ends(`{"last_save":1}`)
}

// A launcher that has begun and never draws, as it was seen on a real Mac. It begins once more, before its owner has the phone.
func TestBlackHomeScreen(t *testing.T) {
	service := newPhones(t)
	home(t, service, apps(theApp)).ends(`{"last_save":1}`)
	const ends = "am force-stop com.android.launcher3"
	good := home(t, service, apps(theApp))
	if has(good.phone, ends) || !strings.Contains(good.log.String(), "the home screen has its picture") {
		t.Error("the launcher begins anew without need")
	}
	good.ends(`{"last_save":1}`)
	black := home(t, service, apps(theApp), func(p *madeup.Phone) { p.Say("undrawn", "once") })
	if said := black.log.String(); black.phone.Asks("undrawn") != "" || !strings.Contains(said, "its launcher begins anew") || !strings.Contains(said, "the home screen has its picture") {
		t.Errorf("its owner has a black phone:\n%s", said)
	}
	black.ends(`{"last_save":1}`)
	stays := home(t, service, apps(theApp), func(p *madeup.Phone) { p.Say("undrawn", "always") })
	if said := stays.log.String(); strings.Count(said, "its launcher begins anew") != 1 || !strings.Contains(said, "the home screen may be black") {
		t.Errorf("the log does not say so, or it is tried again and again:\n%s", said)
	}
	stays.ends(`{"last_save":1}`)
}

// Its owner has set a screen lock. His phone opens at that lock, with all that it had, and he opens it with his numbers.
func TestScreenLock(t *testing.T) {
	service := newPhones(t)
	first := home(t, service, apps(theApp))
	first.phone.Say("lock", "1234")
	first.phone.Say("lock is open", "yes")
	first.ends(`{"last_save":1}`)
	next := theApp
	next.Version = 2
	second := home(t, service, apps(next, films))
	if !strings.Contains(second.log.String(), "its owner has set a screen lock") || has(second.phone, "am start") {
		t.Error("the program tries to get past the lock")
	}
	if is, icons := second.phone.Asks("apps"), second.phone.Asks("icon list"); is != "com.example.shop org.example.films" || !strings.Contains(icons, "org.example.films/") {
		t.Errorf("behind the lock the phone has %q, and the icons\n%s", is, icons)
	}
	if is := second.phone.Asks("version of com.example.shop"); is != "2" {
		t.Errorf("behind the lock its next version does not come: it has %q", is)
	}
	second.send(linkMessage(1, badLink))
	second.until("a link has to wait for him", isLinked(1, wire.Failed))
	if asked := views(second.phone); len(asked) > 0 {
		t.Errorf("Android was asked for %q", asked)
	}
	second.ends(`{"last_save":1}`) // he has not opened it at all
	if said := second.log.String(); strings.Contains(said, "may not be in this save") {
		t.Error("nothing of his has begun, so nothing is missing in the save")
	}
	third := home(t, service, apps(next, films), func(p *madeup.Phone) { p.Say("undrawn", "once") })
	third.phone.Say("lock is open", "yes")
	third.send(`{"t":"button","name":"home"}`)
	third.phone.Has("docker exec iogrid-phone /system/bin/sh -c export PATH=/system/bin; am force-stop com.android.launcher3") // the one behind the lock can be black as well
	third.ends(`{"last_save":1}`)
	if !strings.Contains(third.log.String(), "the app has stopped") {
		t.Error("his apps are not told to write what they have")
	}
}

// Without icons his apps are in the list of all apps, so nothing else changes.
func TestNoListOfIcons(t *testing.T) {
	service := newPhones(t)
	o := home(t, service, apps(theApp), func(p *madeup.Phone) { p.Say("icon list", "broken") })
	if !strings.Contains(o.log.String(), "his apps are not on the home screen: the launcher has no list of its icons") {
		t.Error("the log does not say so")
	}
	o.phone.Say("icon list", "")
	o.ends(`{"last_save":1}`)
	// The next time it is tried again, although the app is no new one any more.
	next := home(t, service, apps(theApp))
	if is := next.phone.Asks("icon list"); is != "com.example.shop/.Main 0 0 1\n" {
		t.Errorf("the icons are\n%s", is)
	}
	next.ends(`{"last_save":1}`)
}

// What is refused only after it was put in is not in the phone, nor in its data. One that was there before stays, with what it had.
func TestRefusedAppGoesAgain(t *testing.T) {
	service := newPhones(t)
	ofAndroid, noIcon := films, films
	ofAndroid.Package, ofAndroid.Keys = "org.example.system", "signatures:[a11ad401], past signatures:[]"
	noIcon.Package, noIcon.Start = "org.example.hidden", ""
	first := home(t, service, apps(theApp, films, ofAndroid, noIcon))
	if is := first.phone.Asks("apps"); is != "com.example.shop org.example.films" {
		t.Errorf("the phone has %q", is)
	}
	first.ends(`{"last_save":1,"apps":{"org.example.hidden":"not_installed","org.example.system":"not_installed"}}`)

	later := films
	later.Start, later.Version = "", 2
	second := home(t, service, apps(theApp, later))
	if is := second.phone.Asks("apps"); is != "com.example.shop org.example.films" {
		t.Errorf("the phone has %q", is)
	}
	second.ends(`{"last_save":1,"apps":{"org.example.films":"not_installed"}}`)
}

// An app that Android keeps, as one that administers the phone, shuts nothing. It goes as soon as Android lets it.
func TestAppThatDoesNotGo(t *testing.T) {
	service := newPhones(t)
	home(t, service, apps(theApp, films)).ends(`{"last_save":1}`)
	stays := func(p *madeup.Phone) { p.Say("administrators", films.Package) }
	for range 2 {
		o := home(t, service, apps(theApp), stays)
		if is := o.phone.Asks("apps"); is != "com.example.shop org.example.films" {
			t.Errorf("the phone has %q", is)
		}
		if !strings.Contains(o.log.String(), "org.example.films does not go") {
			t.Error("the log does not say so")
		}
		o.ends(`{"last_save":1}`)
	}
	o := home(t, service, apps(theApp))
	if is := o.phone.Asks("apps"); is != "com.example.shop" {
		t.Errorf("the phone has %q", is)
	}
	o.ends(`{"last_save":1}`)
}

// Its owner has switched "USB debugging" off in the settings, and Android keeps that.
func TestDebuggingIsOff(t *testing.T) {
	before := android.ToBeReached
	android.ToBeReached = 50 * time.Millisecond
	defer func() { android.ToBeReached = before }()
	service := newPhones(t)
	o := home(t, service, apps(theApp), func(p *madeup.Phone) { p.Say("adb is off", "yes") })
	o.phone.Has("docker exec iogrid-phone /system/bin/sh -c export PATH=/system/bin; settings put global adb_enabled 1; setprop ctl.start adbd")
	o.ends(`{"last_save":1}`)
	next := home(t, service, apps(theApp))
	if has(next.phone, "adb_enabled") {
		t.Error("adb is switched on where it answers")
	}
	// In the middle of a visit: his apps are told to write what they have all the same.
	next.phone.Say("adb is off", "yes")
	next.ends(`{"last_save":1}`)
	if said := next.log.String(); strings.Contains(said, "may not be in this save") || strings.Contains(said, "is not known") || !strings.Contains(said, "the app has stopped") {
		t.Error("the last save does not reach the apps")
	}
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
		"without any app":      {"1", "[]", "app/9.apk", true},
		"of no kind of phone":  {"1", "[]", "app/9", false},
		"no list of apps":      {"1", "null", "app/1.apk", false},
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

// A link reaches the app of the owner that has declared it, and Android is asked for no other program. Only the address of a web page is
// for whatever Android opens it with.
func TestWholePhoneLink(t *testing.T) {
	service := newPhones(t)
	o := home(t, service, apps(theApp, films))
	o.phone.Say("link", "only "+films.Package)
	o.send(linkMessage(1, badLink))
	o.until("the second app has it", isLinked(1, wire.Opened))
	o.phone.Say("link", "nobody")
	o.send(linkMessage(2, badLink))
	o.until("no app has it", isLinked(2, wire.NotOfThisApp))
	o.phone.Say("link", "there")
	o.send(linkMessage(3, "https://example.org/a?b='$(id)'"))
	o.until("the browser has it", isLinked(3, wire.Opened))
	o.send(linkMessage(4, "content://example.org"))
	o.until("nobody gets it", isLinked(4, wire.NotOfThisApp))
	var to []string
	all := views(o.phone)
	if got := all[len(all)-1]; got != `adb shell am start -a android.intent.action.VIEW -d 'https://example.org/a?b='\''$(id)'\'''` {
		t.Errorf("the page: %s", got)
	}
	for _, one := range all[:len(all)-1] {
		_, app, _ := strings.Cut(one, " -p ")
		to = append(to, app)
	}
	if want := []string{"'" + theApp.Package + "'", "'" + films.Package + "'", "'" + theApp.Package + "'", "'" + films.Package + "'"}; !slices.Equal(to, want) {
		t.Errorf("Android was asked for %q", to)
	}
	o.ends(`{"last_save":1}`)
}
