//go:build linux

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// WHOLE=1 SHORT=look, on an Android: how the phone of its owner looks, in pictures, and that everything can still be used. First a phone without
// the look, as they all were; its owner has moved an icon. The same phone with it, then a new one, the same with the files of another kit after its
// owner has gone back to the three buttons, and at last the phone of a visitor. A phone.data that was brought along comes before all of them.

const (
	lists   = `while read -r what name value; do [ "$what" = export ] && export "$name=$value"; done < /init.environ.rc; sqlite3 /data/data/com.android.launcher3/databases/`
	itsList = lists + "launcher_4_by_4.db "
	places  = `"select container,screen,cellX,cellY,intent from favorites order by container,screen,cellY,cellX"`
	moves   = itsList + `"update favorites set screen=0,cellX=3,cellY=2 where intent like '%;component=org.iogrid.keeper/%'" && am force-stop com.android.launcher3`
)

// The two ways to get home and back, as Android names them.
const (
	gestures = "com.android.internal.systemui.navbar.gestural"
	buttons  = "com.android.internal.systemui.navbar.threebutton"
)

var ofWays = regexp.MustCompile(`\[x\] com\.android\.internal\.systemui\.navbar\.\S+`)

const aPage = "am start -n org.chromium.webview_shell/.WebViewBrowserActivity -a android.intent.action.VIEW -d 'data:text/html,<title>A%20page</title><h1>A%20page</h1>'"

var opensWhat = regexp.MustCompile(`^(\S+?)\|#Intent;.*component=([^/;]+)/`)

// icons is where each program has its icon: container, page, column and row.
func (g *green) icons() map[string]string {
	list := map[string]string{"4_by_4": "launcher_4_by_4.db ", "5_by_5": "launcher.db ", "6_by_5": "launcher_6_by_5.db "}[g.divided()]
	said, err := inRoot(lists + list + places)
	if err != nil || list == "" {
		g.t.verdict(false, "the list of the icons: %v", err)
	}
	all := map[string]string{}
	for line := range strings.Lines(said) {
		if m := opensWhat.FindStringSubmatch(line); m != nil {
			all[m[2]] = m[1]
		}
	}
	return all
}

// divided is what the launcher says of its pages. What is on the glass stands in the list of that division, and in no other.
func (g *green) divided() string {
	said, _ := inRoot(`sed -n 's/.*name="idp_grid_name">\([^<]*\)<.*/\1/p' /data/data/com.android.launcher3/shared_prefs/com.android.launcher3.prefs.xml`)
	return strings.TrimSpace(said)
}

func (g *green) looked(o *owned) error {
	t, look := g.t, filepath.Join(g.t.apps, "demo", "look")
	keeper, second := g.names()
	opens := func(name string) (*visit, error) {
		fmt.Println("---", name)
		return o.opens(o.first, o.second)
	}
	closes := func(v *visit) { t.verdict(v.close() == nil, "it is closed and saved") }
	isEmpty := []string{"sign-in", "NEW", "touches", "0", "shared", "NEW"}

	brought, _ := filepath.Glob(filepath.Join(t.apps, "phone*.data"))
	for _, name := range brought {
		t.fresh()
		if _, err := t.brought(name); err != nil {
			return err
		}
		v, err := opens("a phone that is kept already: " + filepath.Base(name))
		if err != nil {
			return err
		}
		o.finds(v, "the app finds all again")
		g.isLaid(gestures)
		closes(v)
	}

	t.fresh()
	if err := os.Rename(look, look+"-later"); err != nil {
		return err
	}
	v, err := opens("as they all were")
	if err != nil {
		return err
	}
	o.finds(v, "a new phone is empty", isEmpty...)
	g.walks(v, false)
	g.programs(v)
	if _, err := inRoot(moves); err != nil {
		return err
	}
	v.goesHome(g)
	before := g.icons()
	fmt.Println("  the icons:", before)
	closes(v)

	if err := os.Rename(look+"-later", look); err != nil {
		return err
	}
	if v, err = opens("the same phone, with the look"); err != nil {
		return err
	}
	after := g.icons()
	fmt.Println("  the icons:", after)
	t.verdict(after[keeper] == before[keeper] && after[keeper] == "-100|0|3|2" && after[second] == before[second], "his icons are where he has put them")
	o.finds(v, "the app finds all again")
	g.isLaid(gestures)
	g.walks(v, true)
	g.above(v)
	closes(v)

	t.fresh()
	if v, err = opens("a new phone"); err != nil {
		return err
	}
	fmt.Println("  the icons:", g.icons())
	o.finds(v, "a new phone is empty", isEmpty...)
	g.isLaid(gestures)
	g.walks(v, true)
	g.programs(v)
	_, err = inRoot("cmd overlay enable-exclusive --category --user 0 " + buttons) // as the settings do it
	t.verdict(err == nil, "he wants the three buttons again: %v", err)
	time.Sleep(3 * time.Second)
	g.isLaid(buttons)
	closes(v)

	if err := errors.Join(os.Rename(look, look+"-earlier"), os.Rename(look+"-of-the-next-kit", look)); err != nil {
		return err
	}
	if v, err = opens("the same phone with our next kit"); err != nil {
		return err
	}
	o.finds(v, "the app finds all again")
	g.isLaid(buttons)
	g.goes("org.chromium.webview_shell", aPage)
	closes(v)

	fmt.Println("--- and for a visitor who has only the one app")
	if v, err = o.opens(); err != nil {
		return err
	}
	for range 2 {
		v.swipes(0.5, 0.999, 0.4)
		v.pulls(0.002, 0.5, 0.5)
		time.Sleep(4 * time.Second)
	}
	t.verdict(inFront() == keeper, "no finger from an edge leads out of it: %s is in front", inFront())
	g.shot("a-visitor-has-only-the-app")
	closes(v)
	return t.newest("phone.data")
}

// isLaid asks Android whether it has taken all files of the look, and goes in this one way.
func (g *green) isLaid(way string) {
	files, _ := filepath.Glob(filepath.Join(g.t.apps, "demo", "look", "*.apk"))
	said, err := inRoot("cmd overlay list")
	has, ways := strings.Count(said, "[x] org.iogrid.look."), ofWays.FindAllString(said, -1)
	g.t.verdict(has == len(files) && has > 0 && slices.Equal(ways, []string{"[x] " + way}), "Android has %d of the %d files of the look, and goes with %q, %v", has, len(files), ways, err)
}

// on does something in the phone and gives it the time to be seen.
func on(order string) (string, error) {
	said, err := adb("shell", order)
	time.Sleep(2500 * time.Millisecond)
	return said, err
}

func (g *green) goes(what, order string) {
	said, err := on(order)
	is := inFront()
	g.t.verdict(err == nil && is == what, "%s is in front, %v %.200q", is, err, said)
	if is != what {
		fell, _ := adb("shell", "logcat -d -b crash | tail -40")
		fmt.Println(fell)
	}
}

// walks goes through the phone as its owner would, from the app that is open, and takes pictures.
func (g *green) walks(v *visit, modern bool) {
	t := g.t
	v.send(`{"t":"rotate","to":"landscape"}`)
	time.Sleep(4 * time.Second)
	g.shot("the-app-on-its-side")
	v.send(`{"t":"rotate","to":"portrait"}`)
	time.Sleep(3 * time.Second)
	v.goesHome(g)
	time.Sleep(time.Second)
	g.shot("home")

	v.swipes(0.5, 0.75, 0.2)
	time.Sleep(2500 * time.Millisecond)
	g.shot("all-apps")
	said, _ := onGlass()
	for _, name := range []string{"Camera", "Search", "WebView Browser Tester"} {
		if has := strings.Contains(said, `text="`+name+`"`); modern {
			t.verdict(!has, "%s is not in the list of all apps", name)
		}
	}
	v.goesHome(g)

	const settings, page = "com.android.settings", "am start -a android.settings.SETTINGS"
	g.goes(settings, page)
	g.shot("settings")
	v.send(`{"t":"button","name":"back"}`)
	t.verdict(soon(10*time.Second, g.atHome), "Back leads out of the settings")
	if modern {
		g.goes(settings, page)
		v.pulls(0.002, 0.5, 0.5)
		t.verdict(soon(10*time.Second, g.atHome), "and so does a finger from the edge")
		g.goes(settings, page)
		v.swipes(0.5, 0.999, 0.4)
		t.verdict(soon(10*time.Second, g.atHome), "a finger from below leads home")
	}
}

// programs has a picture of each one that Android brings along.
func (g *green) programs(v *visit) {
	g.goes("org.chromium.webview_shell", aPage)
	g.shot("browser")
	for _, one := range []string{"com.android.gallery3d/.app.GalleryActivity", "com.android.documentsui/.LauncherActivity", "com.android.deskclock/.DeskClock",
		"com.android.calendar/.AllInOneActivity", "com.android.contacts/.activities.PeopleActivity"} {
		name, _, _ := strings.Cut(one, "/")
		_, _ = on("am start -n " + one)
		g.shot(name)
	}
	v.goesHome(g)
}

// above is what lies over the apps, and the phone when it is dark.
func (g *green) above(v *visit) {
	_, _ = on("input keyevent APP_SWITCH")
	g.shot("the-apps-that-are-open")
	v.goesHome(g)
	_, _ = on("cmd statusbar expand-settings")
	g.shot("from-above")
	_, _ = on("cmd statusbar collapse")
	_, _ = on("cmd uimode night yes")
	g.shot("home-when-dark")
	_, _ = on("am start -a android.settings.SETTINGS")
	g.shot("settings-when-dark")
	_, _ = on("cmd uimode night no")
	v.goesHome(g)
}
