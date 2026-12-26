package android

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// A visitor is a stranger, and the phone uses the internet with the address of the provider's home. So he gets the app and no other
// program of the phone. For a customer's own tests nothing of this is done.
//
//   - Every program of Android that has an icon or is a home screen is switched off. Our sign takes the links that would have opened
//     one (Sign.java), and an empty screen is the home (Home.java).
//   - The bar at the top does not open, so there are no notifications, no switches and no way into the settings. Home, the list of
//     all apps and the search do nothing.
//   - Then Android itself has to say so. Without that there is no demo.

// Ours is the name of what we put into the phone.
const (
	ours   = "org.iogrid.phone"
	home   = ours + "/.Home"
	sign   = ours + "/.Sign"
	ourAPK = "phone.apk"

	// HomeInFront is what Android calls our empty home screen when that is on the glass.
	HomeInFront = ours + "/" + ours + ".Home"
)

// files is the one program with an icon that stays on: an app opens it to let its user choose a file. There is nothing in it.
const files = "com.android.documentsui"

// Questions to Android: who would open?
const (
	icons    = "-a android.intent.action.MAIN -c android.intent.category.LAUNCHER"
	homes    = "-a android.intent.action.MAIN -c android.intent.category.HOME"
	settings = "-a android.settings.SETTINGS"
	page     = "-a android.intent.action.VIEW -c android.intent.category.BROWSABLE -d https://example.org/"
	dials    = "-a android.intent.action.DIAL -d tel:1"
)

// who asks also for those that begin only when the owner has opened his screen lock (the flags): without them Android names none of them before,
// as if they were not in the phone.
func (p *Phone) who(ctx context.Context, question string) ([]string, error) {
	said, err := adb(ctx, time.Minute, "shell", "cmd package query-activities --components --query-flags 0xC0000 "+question)
	if err != nil {
		return nil, err
	}
	var all []string
	for line := range strings.Lines(said) {
		if one := strings.TrimSpace(line); component.MatchString(one) {
			all = append(all, one)
		}
	}
	return all, nil
}

// beside is what Android puts over an app when the app asks for it, and what a visitor may see for that long: a question for a right,
// the choice of a file, a picture or a program, and our sign. Of the program that asks for rights only this: its other screens are
// settings.
var beside = []string{
	ours + "/" + ours + ".Sign",
	"com.android.permissioncontroller/com.android.permissioncontroller.permission.ui.GrantPermissionsActivity",
	"com.android.permissioncontroller/com.android.permissioncontroller.role.ui.RequestRoleActivity",
	files + "/",
	"com.android.providers.media.module/com.android.providers.media.photopicker.",
	"com.android.intentresolver/",
	"android/com.android.internal.app.ChooserActivity",
	"android/com.android.internal.app.ResolverActivity",
}

// Beside says whether an activity that is in front belongs to an app that is open.
func Beside(component string) bool {
	return slices.ContainsFunc(beside, func(one string) bool { return strings.HasPrefix(component, one) })
}

func packageOf(component string) string {
	name, _, _ := strings.Cut(component, "/")
	return name
}

// Rest closes the rest of the phone. Our own app has to be in it.
func (p *Phone) Rest(ctx context.Context) error {
	from := time.Now()
	theirs, err := adb(ctx, time.Minute, "shell", "cmd package list packages -s -e")
	if err != nil {
		return err
	}
	system := packages(theirs)
	var off []string
	for _, question := range []string{icons, homes, settings, page, dials} {
		all, err := p.who(ctx, question)
		if err != nil {
			return err
		}
		for _, one := range all {
			// An app of the visitor may be there already. It is none of Android's.
			if name := packageOf(one); name != files && slices.Contains(system, name) && !slices.Contains(off, name) {
				off = append(off, name)
			}
		}
	}
	before, err := p.face(ctx)
	if err != nil {
		return err
	}
	script := "cmd package set-home-activity " + home + "\n"
	for _, one := range off {
		script += "pm disable-user --user 0 " + one + "\n"
	}
	script += "cmd statusbar send-disable-flag search home recents notification-alerts statusbar-expansion\n" +
		"settings put global hide_error_dialogs 1\n" + // "keeps stopping", with a way to the settings
		"settings put secure clipboard_show_access_notifications 0\n" // else each text of the visitor says that it was pasted
	if _, err := p.Root(ctx, 2*time.Minute, script); err != nil {
		return err
	}
	// In a phone whose data is kept all of them are off since its first day, and its interface began without them.
	if len(off) > 0 {
		if err := p.anew(ctx, before); err != nil {
			return err
		}
	}
	if err := p.closed(ctx); err != nil {
		return fmt.Errorf("the rest of the phone cannot be closed, so there is no demo: %w", err)
	}
	p.Log("the visitor can use the app and nothing else of the phone, %d programs are off: %.1f s", len(off), time.Since(from).Seconds())
	return nil
}

// face is the process of Android's interface: the bars, and how one app goes over into another. It is empty as long as its bar is not
// on the glass.
func (p *Phone) face(ctx context.Context) (string, error) {
	said, err := adb(ctx, time.Minute, "shell", "dumpsys window | grep ' StatusBar}' > /dev/null && pidof com.android.systemui; true")
	return strings.TrimSpace(said), err
}

var faceTime = 5 * time.Second // another one in tests

// anew waits until the interface of Android has begun once more. When it hears that the home app is off it looks for a part of that app,
// finds nothing and ends (OverviewProxyService of Android 14, 0.5 s later); the new one does without. What asks the interface before
// that asks one that is about to go, and a mirror of the glass goes with it. When it does not end there is nothing to wait for.
func (p *Phone) anew(ctx context.Context, before string) error {
	for end := time.Now().Add(faceTime); time.Now().Before(end) && ctx.Err() == nil; wait(ctx, 50*time.Millisecond) {
		now, err := p.face(ctx)
		if err != nil {
			return err
		}
		if now != "" && now != before {
			return nil
		}
	}
	if ctx.Err() == nil {
		p.Log("Android's interface has not begun anew within %v", faceTime)
	}
	return ctx.Err()
}

// The bits of Android 14 for what the bar at the top and the buttons may not do (View.java, STATUS_BAR_DISABLE_*).
const barIsShut = 1<<16 /* open */ | 1<<18 /* alerts */ | 1<<21 /* home */ | 1<<24 /* all apps */ | 1<<25 /* search */

var barSays = regexp.MustCompile(`(?m)^\s*mDisabled1=0x([0-9a-f]+)\s*$`)

// closed asks Android whether the rest is closed.
func (p *Phone) closed(ctx context.Context) error {
	apps, err := p.installed(ctx)
	if err != nil {
		return err
	}
	if !slices.Contains(apps, ours) {
		return errors.New("our sign is not in the phone")
	}
	for _, q := range []struct {
		question, must string
	}{{icons, ""}, {homes, home}, {settings, sign}, {page, sign}, {dials, sign}} {
		all, err := p.who(ctx, q.question)
		if err != nil {
			return err
		}
		for _, one := range all {
			if name := packageOf(one); name != files && !slices.Contains(apps, name) {
				return fmt.Errorf("%s can still be opened", name)
			}
		}
		if q.must != "" && !slices.Contains(all, q.must) {
			return fmt.Errorf("%s is not where Android looks for it", q.must)
		}
	}
	said, err := adb(ctx, time.Minute, "shell", "dumpsys statusbar")
	if err != nil {
		return err
	}
	bar := barSays.FindStringSubmatch(said)
	if bar == nil {
		return errors.New("Android does not say what its bar may do")
	}
	if bits, err := strconv.ParseUint(bar[1], 16, 64); err != nil || bits&barIsShut != barIsShut {
		return fmt.Errorf("the bar at the top still opens (%s)", bar[1])
	}
	return nil
}
