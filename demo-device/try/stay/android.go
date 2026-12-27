//go:build linux

package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/iogrid/iogrid/demo-device/internal/android"
	"github.com/iogrid/iogrid/demo-device/internal/command"
	"github.com/iogrid/iogrid/demo-device/internal/keep"
)

func init() {
	// Another folder when the trial itself is tried, with a phone that is none.
	if folder := os.Getenv("STAY_DATA"); folder != "" {
		android.Data = folder
	}
	phones["linux"] = func(t *trial) phone { return &green{t: t} }
}

// green is the Android phone in its container.
type green struct {
	t    *trial
	form android.Form // of the phone, where it is not the usual one
}

func root(args ...string) (string, error) {
	return command.Run(context.Background(), 10*time.Minute, "", "sudo", append([]string{"-n"}, args...)...)
}

func (g *green) app(name string) string { return filepath.Join(g.t.apps, name+".apk") }

// says is the log of the app since Android has started.
func (g *green) says() string {
	said, _ := command.Run(context.Background(), time.Minute, "", "adb", "-s", android.Serial, "logcat", "-d", "-v", "raw", "-s", "KEEPER:I")
	return said
}

func (g *green) wants(string) map[string]string { return nil }

func (g *green) settles(int) {} // Android keeps nothing of this app in the memory of another program

// The phone of its owner.

func (g *green) names() (keeper, second string) { return "org.iogrid.keeper", "org.iogrid.probe" }
func (g *green) buttons() []string              { return []string{"back", "home"} }

func adb(args ...string) (string, error) {
	said, err := command.Run(context.Background(), time.Minute, "", "adb", append([]string{"-s", android.Serial}, args...)...)
	return strings.TrimSpace(said), err
}

var (
	resumed = regexp.MustCompile(`ActivityRecord\{\S+ \S+ (\S+)/\S+ [^}]*\}\s+state=RESUMED`)
	itsIcon = regexp.MustCompile(`text="Keeper"[^>]*bounds="\[(\d+),(\d+)\]\[(\d+),(\d+)\]"`)
	another = regexp.MustCompile(`text="(Probe|Second)"`)
)

// atHome: Android's own home screen has the glass.
func (g *green) atHome() bool {
	said, _ := adb("shell", "dumpsys activity activities | grep -E ' Hist |^ *state='")
	all := resumed.FindAllStringSubmatch(said, -1)
	return len(all) == 1 && strings.Contains(all[0][1], "launcher")
}

// inFront is the program that has the glass.
func inFront() string {
	said, _ := adb("shell", "dumpsys activity activities | grep -E ' Hist |^ *state='")
	if m := resumed.FindStringSubmatch(said); m != nil {
		return m[1]
	}
	return ""
}

func (g *green) reaches(port int) error {
	_, err := adb("reverse", fmt.Sprintf("tcp:%d", port), fmt.Sprintf("tcp:%d", port))
	return err
}

// addressLine empties the line first: unlike Safari this browser does not mark all of it for a finger.
func (g *green) addressLine() (x, y float64) {
	x, y, is := g.middle(func() string { said, _ := onGlass(); return said }(), `class="android.widget.EditText"`)
	if !is {
		return 0.5, 0.06
	}
	_, _ = adb("shell", fmt.Sprintf("input tap %d %d; input keyevent MOVE_END", int(x*float64(android.Usual.Width)), int(y*float64(android.Usual.Height))))
	_, _ = adb("shell", "input keyevent "+strings.Repeat("DEL ", 80))
	return x, y
}

func (g *green) hasBrowser() (string, bool) {
	is := inFront()
	first, second := g.names()
	return is, is != "" && is != first && is != second && !strings.Contains(is, "launcher")
}

func onGlass() (string, error) {
	return adb("shell", "uiautomator dump /data/local/tmp/glass.xml > /dev/null; cat /data/local/tmp/glass.xml")
}

func (g *green) inView() (all []string) {
	first, second := g.names()
	said, err := onGlass()
	if err != nil {
		g.t.say("what is on the glass is not known: %v", err)
	}
	if itsIcon.MatchString(said) {
		all = append(all, first)
	}
	if another.MatchString(said) {
		all = append(all, second)
	}
	return all
}

// shot keeps a picture of the glass.
func (g *green) shot(name string) {
	folder := filepath.Join(g.t.results, "pictures")
	had, _ := os.ReadDir(folder)
	if err := os.MkdirAll(folder, 0o755); err != nil || len(had) >= 40 {
		return
	}
	const there = "/data/local/tmp/glass.png"
	_, err := adb("shell", "screencap -p "+there)
	if err == nil {
		_, err = adb("pull", there, filepath.Join(folder, fmt.Sprintf("%02d-%s.png", len(had)+1, name)))
	}
	if err != nil {
		g.t.say("no picture: %v", err)
	}
}

// icon looks where the app is on the first page of the home screen. When it is not there: in the list of all apps, as a finger that goes up opens it.
func (g *green) icon(v *visit) (x, y float64, err error) {
	said, err := onGlass()
	if err == nil && !itsIcon.MatchString(said) {
		v.swipes(0.5, 0.75, 0.2)
		time.Sleep(2 * time.Second)
		said, err = onGlass()
	}
	if err != nil {
		return 0, 0, err
	}
	x, y, is := g.middle(said, `text="Keeper"`)
	if !is {
		return 0, 0, fmt.Errorf("it is not on the glass: %.1500s", said)
	}
	return x, y, nil
}

// The size of the letters stands for all settings: Android keeps them in one place.
var ofLetters = map[string]string{"changed": "1.15"}

func (g *green) lays(what string) error {
	_, err := adb("shell", "settings put system font_scale "+ofLetters[what])
	return err
}

func (g *green) lies() string {
	is, _ := adb("shell", "settings get system font_scale")
	for what, scale := range ofLetters {
		if is == scale {
			return what
		}
	}
	return is
}

func (g *green) removes(app string) error { _, err := adb("uninstall", app); return err }

func (g *green) has() (all []string) {
	said, _ := adb("shell", "cmd package list packages -3")
	for line := range strings.Lines(said) {
		all = append(all, strings.TrimPrefix(strings.TrimSpace(line), "package:"))
	}
	slices.Sort(all)
	return all
}

// inRoot does something in the phone as its root.
func inRoot(script string) (string, error) {
	return command.Run(context.Background(), time.Minute, "", "docker", "exec", "iogrid-phone", "/system/bin/sh", "-c", "export PATH=/system/bin\n"+script)
}

// opensSetting is a page of the settings that an app sends its user to.
func opensSetting(t *trial, what, order string) {
	said, err := adb("shell", order)
	var in string
	t.verdict(soon(10*time.Second, func() bool {
		all, _ := adb("shell", "dumpsys activity activities | grep -E ' Hist |^ *state='")
		if m := resumed.FindStringSubmatch(all); m != nil {
			in = m[1]
		}
		return strings.HasPrefix(in, "com.android.settings")
	}), "%s opens: %s is in front, %v %.200q", what, in, err, said)
	(&green{t: t}).shot("a-page-of-the-settings")
	_, _ = adb("shell", "input keyevent HOME")
}

// noErase looks at the page of the settings that would erase all data. It would erase nothing, so it may not offer it.
func (g *green) noErase(v *visit) {
	_, err := inRoot("am start -n 'com.android.settings/.Settings$FactoryResetActivity'")
	var said string
	says := soon(15*time.Second, func() bool { said, _ = onGlass(); return strings.Contains(said, "not available for this user") })
	g.shot("the-page-that-would-erase-all")
	button := strings.Contains(strings.ToLower(said), `text="erase all data"`)
	g.t.verdict(err == nil && says && !button, "the settings say that this phone cannot be erased: %v, and have a button for it: %v (%v)", says, button, err)
	if !says {
		v.say("on the glass: %.1500s", said)
	}
	_, _ = adb("shell", "input keyevent HOME")
	time.Sleep(time.Second)
}

// lock is what Android says of it.
func (g *green) lock() string {
	said, err := adb("shell", "dumpsys lock_settings | grep -i 'credential *type'")
	return fmt.Sprintf("%.200q %v", said, err)
}

// takesLockOff goes the way of an owner: the page of the settings, his numbers, "None", and yes.
func (g *green) takesLockOff(v *visit, numbers string) error {
	v.say("the lock before: %s", g.lock())
	if _, err := inRoot("am start -n com.android.settings/.password.ChooseLockGeneric"); err != nil {
		return err
	}
	time.Sleep(3 * time.Second)
	g.shot("the-settings-ask-for-his-numbers")
	v.send(fmt.Sprintf(`{"t":"text","text":%q}`, numbers))
	v.send(`{"t":"key","key":"enter"}`)
	for _, one := range []string{`text="None"`, `resource-id="android:id/button1"`} {
		var x, y float64
		var said string
		if !soon(15*time.Second, func() (is bool) { said, _ = onGlass(); x, y, is = g.middle(said, one); return is }) {
			g.shot("not-there")
			return fmt.Errorf("%s is not on the glass: %.1500s", one, said)
		}
		g.shot("the-settings-of-the-lock")
		v.press(x, y)
		time.Sleep(2 * time.Second)
	}
	g.shot("the-lock-is-off")
	v.say("the lock after: %s", g.lock())
	_, _ = adb("shell", "input keyevent HOME")
	return nil
}

// middle is where a thing is on the glass, from what uiautomator says of it.
func (g *green) middle(said, thing string) (x, y float64, is bool) {
	m := regexp.MustCompile(regexp.QuoteMeta(thing) + `[^>]*bounds="\[(\d+),(\d+)\]\[(\d+),(\d+)\]"`).FindStringSubmatch(said)
	if m == nil {
		return 0, 0, false
	}
	var at [4]float64
	for i := range at {
		at[i], _ = strconv.ParseFloat(m[i+1], 64)
	}
	form := g.form
	if form.Width == 0 {
		form = android.Usual
	}
	return (at[0] + at[2]) / 2 / float64(form.Width), (at[1] + at[3]) / 2 / float64(form.Height), true
}

// unlocks opens the lock at which his phone begins.
func (g *green) unlocks(picture string, opens func(*visit)) func(*visit) {
	state := func() string { said, _ := adb("shell", "am get-started-user-state 0"); return strings.TrimSpace(said) }
	return func(v *visit) {
		v.swipes(0.5, 0.8, 0.2)
		time.Sleep(2 * time.Second)
		g.shot(picture)
		shut := state()
		opens(v)
		open := soon(20*time.Second, func() bool { return state() == "RUNNING_UNLOCKED" && g.atHome() })
		g.t.verdict(shut == "RUNNING_LOCKED" && open, "his phone opens at the lock (%s), and he opens it (%s)", shut, state())
	}
}

func (g *green) switches() []oneSwitch {
	const pin, letters = "1234", "Walk4me"
	shell := func(order string) func(*visit) error {
		return func(*visit) error { _, err := adb("shell", order); return err }
	}
	locks := func(order string) func(*visit) error {
		return func(*visit) error {
			said, err := adb("shell", "locksettings "+order)
			if err == nil && !strings.Contains(said, " set to ") {
				err = fmt.Errorf("there is no lock: %.200q", said)
			}
			return err
		}
	}
	is := func(order string) func() string {
		return func() string { said, err := inRoot(order); return fmt.Sprintf("%.200q %v", said, err) }
	}
	numbers := g.unlocks("with-a-screen-lock", func(v *visit) {
		for _, at := range [][2]float64{{0.22, 0.349}, {0.5, 0.349}, {0.78, 0.349}, {0.22, 0.494}, {0.78, 0.783}} { // 1 2 3 4 and the arrow, measured on a picture
			v.press(at[0], at[1])
			time.Sleep(300 * time.Millisecond)
		}
	})
	return []oneSwitch{
		{what: "he opens \"All files access\", for all apps and for one, and switches aeroplane mode on", does: func(*visit) error {
			first, _ := g.names()
			opensSetting(g.t, "All files access", "am start -a android.settings.MANAGE_ALL_FILES_ACCESS_PERMISSION")
			opensSetting(g.t, "All files access of one app", "am start -a android.settings.MANAGE_APP_ALL_FILES_ACCESS_PERMISSION -d package:"+first)
			_, err := adb("shell", "cmd connectivity airplane-mode enable")
			return err
		}, is: is("cmd connectivity airplane-mode; settings get global airplane_mode_on")},
		{what: "he switches \"USB debugging\" off", does: shell("settings put global adb_enabled 0"), is: is("settings get global adb_enabled")},
		{what: "he sets a screen lock with numbers, and a new app comes while it is locked", fresh: true, more: true, does: locks("set-pin " + pin), first: numbers},
		{what: "he takes the lock off again in the settings", begins: numbers, does: func(v *visit) error { return g.takesLockOff(v, pin) }, is: g.lock},
		{what: "the same with letters, and he types them on his computer", fresh: true, more: true, does: locks("set-password " + letters),
			first: g.unlocks("with-letters", func(v *visit) {
				v.send(fmt.Sprintf(`{"t":"text","text":%q}`, letters))
				time.Sleep(time.Second)
				g.shot("the-letters-are-typed")
				v.send(`{"t":"key","key":"enter"}`)
			})},
		{what: "he wants to erase all data, and the settings say that this phone cannot", fresh: true, first: g.noErase, does: func(v *visit) error {
			g.noErase(v)
			_, err := inRoot("am broadcast -a android.intent.action.FACTORY_RESET -p android --receiver-foreground") // as that button, if there were one
			return err
		}},
	}
}

// The image of a machine has data of a phone that was started once. A copy of it is laid back for each new machine.
func prepared() string { return android.Data + ".prepared" }

func (g *green) prepare() error {
	if _, err := os.Stat(prepared()); err == nil { // a second trial on this machine
		return g.gone()
	}
	if _, err := os.Stat(android.Data); err != nil {
		g.t.say("this machine has no prepared data of a phone")
		return nil
	}
	_, err := root("cp", "-a", android.Data, prepared())
	return err
}

func (g *green) gone() error {
	_, _ = command.Run(context.Background(), time.Minute, "", "docker", "rm", "--force", "iogrid-phone")
	_, err := root("rm", "-rf", "--one-file-system", android.Data, android.Data+".copy", android.Data+".next", android.Data+".before", beside())
	if _, no := os.Stat(prepared()); err == nil && no == nil {
		_, err = root("cp", "-a", prepared(), android.Data)
	}
	return err
}

func (g *green) off() bool {
	left, err := command.Run(context.Background(), time.Minute, "", "docker", "ps", "--all", "--quiet", "--filter", "name=iogrid-phone")
	return err == nil && strings.TrimSpace(left) == ""
}

func beside() string { return android.Data + ".beside" }

func (g *green) both() (was, is []keep.Part, err error) {
	at, err := filepath.Abs(filepath.Join(g.t.results, "phone.data"))
	if err != nil {
		return nil, nil, err
	}
	program := filepath.Join(g.t.apps, "demo", "demo-device")
	if one := os.Getenv("STAY_PROGRAM"); one != "" {
		program = one
	}
	put := exec.Command("sudo", "-n", program, keep.Word, "put", at, beside())
	put.Stderr = os.Stdout
	open, err := put.StdinPipe() // it goes on as long as this is open
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = open.Close() }()
	return []keep.Part{keep.Android(android.Data)}, []keep.Part{keep.Android(beside())}, put.Run()
}

// asRoot has this program list a part, whose files belong to many users of Android.
func init() {
	listed = func(part keep.Part) (string, error) {
		if part.Name != "data" {
			return list(part), nil
		}
		self, err := os.Executable()
		if err != nil {
			return "", err
		}
		return root(self, "list", part.Folder)
	}
}
