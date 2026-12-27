//go:build linux

package main

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/iogrid/iogrid/demo-device/internal/command"
)

// WHOLE=1 SHORT=rights: what the owner of a phone allows his app and chooses in the settings, one of each kind that Android writes to its disk at
// another time. He closes his phone at once after it. The next opening has to have all of it, and nothing of what he has taken back.

// choice is one of them, and the words with which the trial's app says at each start whether it has it.
type choice struct {
	what  string
	words []string
	does  func(*visit) error
}

// unwanted is a program of Android that he switches off.
const unwanted = "com.android.gallery3d"

func (g *green) choices(o *owned) error {
	app, _ := g.names()
	const page = "am start -a android.settings."
	files := func(to bool) func(*visit) error {
		return g.turns("all-files", page+"MANAGE_APP_ALL_FILES_ACCESS_PERMISSION -d package:"+app, to)
	}
	orders := func(all ...string) func(*visit) error {
		return func(*visit) error {
			for _, one := range all {
				if said, err := inRoot(one); err != nil {
					return fmt.Errorf("%s: %.300q %w", one, said, err)
				}
			}
			return nil
		}
	}
	// Those that wait longest come first, and those that Android writes within seconds are the last before the end.
	gives := []choice{
		{"access to all files", []string{"files"}, files(true)},
		{"to install unknown apps", []string{"installs"}, g.turns("unknown-apps", page+"MANAGE_UNKNOWN_APP_SOURCES -d package:"+app, true)},
		{"to be over other apps", []string{"over"}, g.turns("over-other-apps", "am start -n 'com.android.settings/.Settings$AppDrawOverlaySettingsActivity' -d package:"+app, true)},
		{"camera, notifications and location, which the app asks for", []string{"camera", "notices", "place"}, g.answers(app)},
		{"to be the browser of the phone", []string{"browser"}, orders("cmd role add-role-holder --user 0 android.app.role.BROWSER " + app)},
		{"to be its keyboard", []string{"keys"}, orders("ime enable "+app+"/.Keys", "ime set "+app+"/.Keys")},
		{"to go on without regard to the battery", []string{"battery"}, g.sparesNot(app)},
		{"and a program of Android is switched off", nil, orders("pm disable-user --user 0 " + unwanted)},
	}
	takes := []choice{
		{"access to all files", []string{"files"}, files(false)},
		{"the camera", []string{"camera"}, orders("pm revoke " + app + " android.permission.CAMERA")},
		{"to go on without regard to the battery", []string{"battery"}, orders("dumpsys deviceidle whitelist -" + app)},
		{"and the program of Android is on again", nil, orders("pm enable --user 0 " + unwanted)},
	}
	does := func(v *visit, all []choice) {
		for _, one := range all {
			err := one.does(v)
			g.t.verdict(err == nil, "he chooses: %s %s", one.what, because(err))
		}
		last := time.Now()
		v.goesHome(g)
		v.say("he closes his phone %.1f s after the last choice", time.Since(last).Seconds())
		g.t.verdict(v.close() == nil, "his phone is closed and saved")
		g.ended()
	}
	is := func(when string, said map[string]string, all []choice, want string, but ...string) {
		for _, one := range all {
			for _, word := range one.words {
				if !slices.Contains(but, word) {
					g.t.verdict(said[word] == want, "%s: %s (%s): %q", when, one.what, word, said[word])
				}
			}
		}
	}
	isOff := func() bool {
		said, _ := adb("shell", "cmd package list packages -d")
		return slices.Contains(strings.Fields(said), "package:"+unwanted)
	}

	fmt.Println("--- 1. a new phone: he allows his app all that it can have, and closes his phone at once")
	v, err := o.opens(o.first, o.second)
	if err != nil {
		return err
	}
	said := o.finds(v, "a new phone is empty", "sign-in", "NEW", "touches", "0", "shared", "NEW")
	is("a new app may do nothing", said, gives, "no")
	does(v, gives)

	fmt.Println("--- 2. in a machine that is new, with the next version of his app")
	next := o.first
	next.File = g.app("keeper-2")
	if v, err = o.opens(next, o.second); err != nil {
		return err
	}
	said = o.finds(v, "the app finds all again", "version", "2")
	is("it still has", said, gives, "yes")
	g.t.verdict(isOff(), "the program that he has switched off is off")
	fmt.Println("--- he takes some of it back, and closes his phone at once")
	does(v, takes)

	fmt.Println("--- 3. what he has taken back stays so")
	if v, err = o.opens(next, o.second); err != nil {
		return err
	}
	said = o.finds(v, "the app finds all again")
	is("it does not get back", said, takes, "no")
	is("it still has", said, gives, "yes", "files", "camera", "battery")
	g.t.verdict(!isOff(), "the program that he has switched on again is on")
	fmt.Println("--- he allows it all files again, and the Mac vanishes after a save in between")
	err = files(true)(v)
	g.t.verdict(err == nil, "he chooses: access to all files %s", because(err))
	for range 2 { // the first may have begun before that
		v.goesHome(g)
		g.t.verdict(v.saves(2*time.Minute), "it is saved while he has it")
	}
	v.vanish()

	fmt.Println("--- 4. and in another machine")
	if v, err = o.opens(next, o.second); err != nil {
		return err
	}
	is("it has", o.finds(v, "the app finds all again"), gives[:1], "yes")
	g.t.verdict(v.close() == nil, "his phone is closed and saved")
	return g.t.newest("phone.data")
}

func because(err error) string {
	if err == nil {
		return ""
	}
	return "(" + err.Error() + ")"
}

// theSwitch is the only thing on such a page that can be on or off.
var theSwitch = regexp.MustCompile(`checkable="true" checked="(true|false)"`)

// turns opens a page of the settings with one switch, and puts a finger on it.
func (g *green) turns(name, page string, to bool) func(*visit) error {
	return func(v *visit) error {
		if said, err := inRoot(page); err != nil {
			return fmt.Errorf("the page does not open: %.300q %w", said, err)
		}
		var said string
		is := func(state string) func() bool {
			return func() bool {
				said, _ = onGlass()
				m := theSwitch.FindStringSubmatch(said)
				return m != nil && (state == "" || m[1] == state)
			}
		}
		if !soon(15*time.Second, is(fmt.Sprint(!to))) {
			g.shot(name + "-not-there")
			return fmt.Errorf("no switch that is %v: %.1500s", !to, said)
		}
		x, y, _ := g.middle(said, theSwitch.FindString(said))
		v.press(x, y)
		there := soon(10*time.Second, is(fmt.Sprint(to)))
		g.shot(name)
		if !there {
			return fmt.Errorf("the finger does not turn it: %.1500s", said)
		}
		return nil
	}
}

var allows = regexp.MustCompile(`resource-id="com.android.permissioncontroller:id/permission_allow_(?:foreground_only_)?button"`)

// answers lets the app ask for all that Android asks its user, and he says yes each time.
func (g *green) answers(app string) func(*visit) error {
	return func(v *visit) error {
		if said, err := inRoot("am start -n " + app + "/.Main --es asks yes"); err != nil {
			return fmt.Errorf("the app does not ask: %.300q %w", said, err)
		}
		for i := range 3 {
			var said, button string
			if !soon(15*time.Second, func() bool { said, _ = onGlass(); button = allows.FindString(said); return button != "" }) {
				g.shot("no-question")
				return fmt.Errorf("question %d of 3 is not on the glass: %.1500s", i+1, said)
			}
			g.shot(fmt.Sprintf("question-%d", i+1))
			x, y, _ := g.middle(said, button)
			v.press(x, y)
			time.Sleep(2 * time.Second) // until the next one is there: its button may be at the same place
		}
		return nil
	}
}

// sparesNot is the question of Android whether an app may go on in the background for ever.
func (g *green) sparesNot(app string) func(*visit) error {
	return func(v *visit) error {
		if said, err := inRoot("am start -a android.settings.REQUEST_IGNORE_BATTERY_OPTIMIZATIONS -d package:" + app); err != nil {
			return fmt.Errorf("the question does not come: %.300q %w", said, err)
		}
		var said string
		var x, y float64
		if !soon(15*time.Second, func() (is bool) {
			said, _ = onGlass()
			x, y, is = g.middle(said, `resource-id="android:id/button1"`)
			return is
		}) {
			g.shot("no-battery")
			return fmt.Errorf("the question is not on the glass: %.1500s", said)
		}
		g.shot("battery")
		v.press(x, y)
		if !soon(5*time.Second, func() bool { said, _ = inRoot("dumpsys deviceidle whitelist"); return strings.Contains(said, app) }) {
			return errors.New("Android has not taken it")
		}
		return nil
	}
}

// ended says how the machine has ended the phone: a signal, and what came of it.
func (g *green) ended() {
	said, err := command.Run(context.Background(), 20*time.Second, "", "docker", "events", "--since", "1m", "--until", "0s", "--filter", "container=iogrid-phone",
		"--filter", "event=kill", "--filter", "event=die", "--format", "{{.TimeNano}} {{.Action}} signal={{.Actor.Attributes.signal}} exit={{.Actor.Attributes.exitCode}}")
	g.t.say("how the phone has ended: %q %v", strings.TrimSpace(said), err)
}
