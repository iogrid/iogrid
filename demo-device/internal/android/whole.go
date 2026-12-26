package android

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"
)

// A phone of its owner is a whole one: nothing of it is closed. What Rest has closed in an earlier opening, while the phone was locked to one
// app, lies in its data and is opened again here.

// waits is a home screen that Android has for itself, until the real one can be opened.
const waits = "com.android.settings/"

// Whole gives the owner the rest of his phone: its home screen, settings, browser and all else that came with Android.
func (p *Phone) Whole(ctx context.Context) error {
	from := time.Now()
	apps, err := p.installed(ctx)
	if err != nil {
		return err
	}
	// Only a phone that was locked has our sign, and in no other we know better than its owner what shall be off.
	if slices.Contains(apps, ours) {
		if err := p.unlock(ctx); err != nil {
			return err
		}
	}
	// Else each text that he types says that it was pasted.
	if _, err := adb(ctx, time.Minute, "shell", "settings put secure clipboard_show_access_notifications 0"); err != nil {
		return err
	}
	// "Erase all data" would erase nothing and not say so: Android leaves that to its recovery program, and here is none (measured). With this
	// the page has no button, and says that it is not possible. Who wants to be rid of everything deletes the phone.
	if _, err := p.Root(ctx, time.Minute, "pm set-user-restriction no_factory_reset 1"); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		p.Log("the settings still offer to erase all data: %v", err)
	}
	all, err := p.who(ctx, homes)
	if err != nil {
		return err
	}
	all = slices.DeleteFunc(all, func(one string) bool { return strings.HasPrefix(one, waits) })
	if len(all) == 0 {
		return errors.New("this phone has no home screen")
	}
	p.home = all[0]
	p.Log("the phone is whole, its home screen is %s: %.1f s", p.home, time.Since(from).Seconds())
	return nil
}

// disabledByUs is how Android writes down what "pm disable-user" has switched off. Others are off since Android was built.
var disabledByUs = regexp.MustCompile(`(?m)^\s*User 0:.*\benabled=3\b`)

func (p *Phone) unlock(ctx context.Context) error {
	said, err := adb(ctx, time.Minute, "shell", "cmd package list packages -s -d")
	if err != nil {
		return err
	}
	script := ""
	for _, one := range packages(said) {
		about, err := adb(ctx, time.Minute, "shell", "dumpsys package "+one)
		if err != nil {
			return err
		}
		if disabledByUs.MatchString(about) {
			script += "pm default-state --user 0 " + one + "\n"
		}
	}
	script += "settings delete global hide_error_dialogs\n"
	if _, err := p.Root(ctx, 2*time.Minute, script); err != nil {
		return err
	}
	// It goes last: as long as it is there the phone was locked, also when this was cut short. With it our empty home screen goes.
	_, err = adb(ctx, time.Minute, "uninstall", ours)
	return err
}

// Shut says whether the owner has set a screen lock and has not opened it since Android has started. Until then nothing of his begins, his home
// screen neither: he sees the lock, as on any phone, and opens it himself.
func (p *Phone) Shut(ctx context.Context) (bool, error) {
	for from := time.Now(); ; wait(ctx, 200*time.Millisecond) {
		said, err := adb(ctx, time.Minute, "shell", "am get-started-user-state 0")
		if err != nil {
			return false, err
		}
		switch is := strings.TrimSpace(said); {
		case is == "RUNNING_UNLOCKED":
			return false, nil
		case is == "RUNNING_LOCKED":
			return true, nil
		case ctx.Err() != nil:
			return false, ctx.Err()
		case time.Since(from) > 20*time.Second:
			return false, fmt.Errorf("Android does not say whether its lock is open: %.200q", said)
		}
	}
}

// Home brings the home screen to the front.
func (p *Phone) Home(ctx context.Context) error {
	said, err := adb(ctx, 2*time.Minute, "shell", "am start -W -n '"+p.home+"'")
	if err == nil && !strings.Contains(said, "Status: ok") && !strings.Contains(said, "Status: timeout") {
		err = fmt.Errorf("the home screen does not open: %.300q", said)
	}
	return err
}

// All are the names of all that is in the phone, Android's own programs too. Whoever is not in it was removed, so a list that is cut short
// is an error and no list.
func (p *Phone) All(ctx context.Context) ([]string, error) {
	said, err := adb(ctx, time.Minute, "shell", "cmd package list packages")
	if err != nil {
		return nil, err
	}
	all := packages(said)
	if !slices.Contains(all, "android") {
		return nil, fmt.Errorf("Android does not say which apps it has: %.200q", said)
	}
	return all, nil
}

// Remove takes an app out of the phone, with its data.
func (p *Phone) Remove(ctx context.Context, app string) error {
	if !packageName.MatchString(app) {
		return fmt.Errorf("%.80q is no name of an app", app)
	}
	_, err := adb(ctx, time.Minute, "uninstall", app)
	return err
}

// Bring puts an app into the phone that shall have this name. When the phone has just this file already, nothing happens.
func (p *Phone) Bring(ctx context.Context, name, apk, work string) error {
	before, err := p.places(ctx)
	if err != nil {
		return err
	}
	if at := before[name]; at != "" && p.same(ctx, at, apk) {
		return nil
	}
	app, err := p.Install(ctx, apk, work)
	if err != nil {
		return err
	}
	if app.Package == name {
		return nil
	}
	if before[app.Package] == "" { // else it was there under its own name, and still is
		if err := p.Remove(ctx, app.Package); err != nil {
			return err
		}
	}
	return fmt.Errorf("the file has the app %s", app.Package)
}

// inPhone is where Android puts an app. It goes into a command in single quotes.
var inPhone = regexp.MustCompile(`^/data/app/[A-Za-z0-9_=~./-]+/base\.apk$`)

// same says whether the phone has this very file. An app that nobody has signed has our signature there, so it is never the same.
func (p *Phone) same(ctx context.Context, at, apk string) bool {
	if !inPhone.MatchString(at) || strings.Contains(at, "..") {
		return false
	}
	said, err := p.Root(ctx, time.Minute, "sha256sum '"+at+"'")
	if err != nil {
		return false
	}
	f, err := os.Open(apk)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	sum := sha256.New()
	if _, err := io.Copy(sum, f); err != nil {
		return false
	}
	its, _, _ := strings.Cut(strings.TrimSpace(said), " ")
	return its == hex.EncodeToString(sum.Sum(nil))
}
