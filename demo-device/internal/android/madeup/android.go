package madeup

import (
	"bufio"
	"cmp"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// What Android 14 brings along: its programs, and what each one opens.
var theirs = []struct {
	name, icon, home, settings, page, dial string
}{
	{name: "com.android.launcher3", home: ".Launcher"},
	{name: "com.android.settings", icon: ".Settings", home: ".FallbackHome", settings: ".Settings"},
	{name: "org.chromium.webview_shell", icon: ".WebViewBrowserActivity", page: ".WebViewBrowserActivity"},
	{name: "com.android.dialer", icon: ".main.impl.MainActivity", dial: ".main.impl.MainActivity"},
	{name: "com.android.documentsui", icon: ".LauncherActivity"},
	{name: "com.android.systemui"},
}

func adb(args []string) error {
	if args[0] != "-s" {
		if asks("container") != "" && asks("adb is off") == "" && args[0] == "connect" {
			if err := say("cable", "in"); err != nil {
				return err
			}
		}
		return note("adb %s", strings.Join(args, " "))
	}
	args = args[2:]
	if asks("container") == "" || asks("cable") == "" || asks("stands still") != "" || asks("adb is off") != "" {
		return errors.New("adb: device '127.0.0.1:5555' not found")
	}
	if !strings.Contains(strings.Join(args, " "), "app_process") {
		if err := note("adb %s", strings.Join(args, " ")); err != nil {
			return err
		}
	}
	switch args[0] {
	case "get-state":
		fmt.Println("device")
	case "install":
		return install(args[len(args)-1])
	case "uninstall":
		if slices.Contains(strings.Fields(asks("administrators")), args[1]) {
			return errors.New("Failure [DELETE_FAILED_DEVICE_POLICY_MANAGER]")
		}
		apps := slices.DeleteFunc(strings.Fields(asks("apps")), func(one string) bool { return one == args[1] })
		for grid := range lists {
			is, _ := iconsOf(grid)
			var list string
			for line := range strings.Lines(asks(is)) {
				if !strings.HasPrefix(line, args[1]+"/") {
					list += line
				}
			}
			if err := say(is, list); err != nil {
				return err
			}
		}
		// With all that it had, in its own folder and in the one that it has on the shared storage.
		gone := os.RemoveAll(at(os.Getenv(folderName), "files of "+args[1]))
		if args[1] == keeper {
			gone = errors.Join(gone, say("files of shared.txt", ""))
		}
		return errors.Join(gone, say("apps", strings.Join(apps, " ")), say("keys of "+args[1], ""))
	case "logcat":
		if args[len(args)-1] == "KEEPER:I" {
			fmt.Print(asks("keeper"))
			return nil
		}
		fmt.Print(asks("probe") + "\n")
	case "exec-out":
		fmt.Print("\x89PNG and the rest")
	case "shell":
		if args[1] == "-T" {
			return eye()
		}
		return shell(args[1], false)
	}
	return nil
}

func install(file string) error {
	if long, err := time.ParseDuration(asks("slow install")); err == nil {
		time.Sleep(long)
	}
	a, err := apk(file)
	switch {
	case err != nil:
		return err
	case a.Refused != "":
		return fmt.Errorf("adb: failed to install %s: Failure [%s: and why]", file, a.Refused)
	case !a.Signed:
		return fmt.Errorf("adb: failed to install %s: Failure [INSTALL_PARSE_FAILED_NO_CERTIFICATES: Failed to collect certificates]", file)
	}
	keys := cmp.Or(a.Keys, "signatures:[5e1ec7ed], past signatures:[]")
	if its := asks("keys of " + a.Package); its != "" && its != keys {
		return fmt.Errorf("adb: failed to install %s: Failure [INSTALL_FAILED_UPDATE_INCOMPATIBLE: Existing package %s signatures do not match newer version; ignoring!]", file, a.Package)
	}
	fmt.Println("Performing Streamed Install\nSuccess")
	raw, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	return errors.Join(say("sum of "+a.Package, fmt.Sprintf("%x", sha256.Sum256(raw))), add("apps", a.Package), say("icon of "+a.Package, a.Start), say("version of "+a.Package, strconv.Itoa(max(a.Version, 1))), say("keys of "+a.Package, keys),
		say("path of "+a.Package, fmt.Sprintf("/data/app/~~%s==/%s-%s==/base.apk", rand.Text(), a.Package, rand.Text())))
}

// opens is what an app does with its files. At its first start it makes a sign-in, and later it finds it. What the visitor has typed it
// writes down when it leaves the glass, as many do.
func opens(app string) error {
	if app == "org.iogrid.phone" && asks("runs") == keeper {
		return say("files of "+keeper+"/files/left", asks("files of "+keeper+"/files/touches"))
	}
	if app == keeper {
		return keeperFinds()
	}
	if app == "org.iogrid.phone" {
		if typed := asks("typed"); typed != "" {
			return errors.Join(say("files of "+asks("runs")+"/files/typed", typed), say("typed", ""))
		}
		return nil
	}
	signIn, says := "files of "+app+"/files/sign-in", "SAME"
	if asks(signIn) == "" {
		says = "NEW"
		if err := say(signIn, rand.Text()); err != nil {
			return err
		}
	}
	return errors.Join(note("the app: sign-in %s %s, typed %q", says, asks(signIn), asks("files of "+app+"/files/typed")), say("files of "+app+"/cache/picture", "made again"))
}

// leaves: an app that is not on the glass any more writes down what it has a moment later, and then Android says that it has stopped.
func leaves() (stopped bool) {
	at, err := strconv.ParseInt(asks("left at"), 10, 64)
	if err != nil {
		return true
	}
	if long, _ := time.ParseDuration(cmp.Or(asks("leaves"), "50ms")); time.Since(time.UnixMilli(at)) < long {
		return false
	}
	_ = errors.Join(opens("org.iogrid.phone"), say("left at", ""))
	return true
}

// shut: the owner has set a screen lock, and has not opened it since the start.
func shut() bool { return asks("lock") != "" && asks("lock is open") == "" }

// number is a finger on the pad of the lock.
func number(x, y float64) {
	row, column := int(math.Round((y-0.349)/0.145)), int(math.Round((x-0.22)/0.28))
	if row < 0 || row > 3 || column < 0 || column > 2 {
		return
	}
	switch is := []string{"123", "456", "789", "<0>"}[row][column]; is {
	case '>':
		unlock()
	default:
		_ = say("numbers", asks("numbers")+string(is))
	}
}

// unlock is the last key of the lock: the arrow on its pad, or Enter.
func unlock() {
	if asks("numbers") == asks("lock") {
		_ = errors.Join(say("lock is open", "yes"), say("front", homeOf()))
	}
	_ = say("numbers", "")
}

// homeOf is what is in front when no app is.
func homeOf() string {
	if slices.Contains(strings.Fields(asks("off")), theirs[0].name) {
		return "org.iogrid.phone/org.iogrid.phone.Home"
	}
	return theirs[0].name + "/" + theirs[0].home
}

// launcherEnds: one that would never have drawn does so when it has begun anew, but not one that has "always" as its "undrawn".
func launcherEnds(app string) error {
	if app == theirs[0].name && asks("undrawn") == "once" {
		return say("undrawn", "")
	}
	return nil
}

// itsActivities is Android's list of what is open, as grep leaves it. pictures: also whether each has been drawn.
func itsActivities(pictures bool) {
	home, app, screen := "STOPPED", "RESUMED", "org.iogrid.phone/.Home"
	if strings.HasPrefix(asks("front"), theirs[0].name) {
		screen = theirs[0].name + "/.Launcher"
	}
	if asks("front") == "org.iogrid.phone/org.iogrid.phone.Home" || screen != "org.iogrid.phone/.Home" {
		home, app = "RESUMED", "PAUSED"
		if leaves() {
			app = "STOPPED"
		}
	}
	const one = "    * Hist  #0: ActivityRecord{4c077b8 u0 %s t11}\n      state=%s delayedResume=false finishing=false\n"
	const drawn = "        mVisibleRequested=true mVisible=true mClientVisible=true reportedDrawn=%t reportedVisible=true\n"
	put := func(name, state string, is bool) {
		fmt.Printf(one, name, state)
		if pictures {
			fmt.Printf(drawn, is)
		}
	}
	if front := asks("front"); strings.HasPrefix(front, "com.android.settings") {
		put(front, "RESUMED", true)
		return
	}
	put(screen, home, asks("undrawn") == "")
	if runs := asks("runs"); runs != "" {
		put(runs+"/.Main", app, true)
	}
}

// shell does the few things that this program asks of Android's shell. root: they come from docker exec.
func shell(script string, root bool) error {
	if strings.HasPrefix(script, "am start -a android.intent.action.VIEW ") {
		return view(script)
	}
	if is, err := choosing(strings.TrimPrefix(script, "export PATH=/system/bin\n"), root); is {
		return err
	}
	if strings.HasPrefix(script, "am start -a android.settings.") {
		return say("front", "com.android.settings/.Page")
	}
	if root && strings.Contains(script, "sqlite3 ") {
		// As on a real Android 14: docker exec does not have what the first process gives to all that it starts.
		if !strings.Contains(script, "export \"$name=$value\"; done < /init.environ.rc\n") {
			fmt.Fprintln(os.Stderr, "Aborted (core dumped)")
			os.Exit(134)
		}
		return itsIcons(script)
	}
	if root && strings.Contains(script, "idp_grid_name") {
		fmt.Println(divided())
		return errors.Join(begins(divided()), say("grid", divided()))
	}
	if root && asks("off") == "" && asks("rest") == "stays" {
		return nil // Android has taken it, and nothing has changed
	}
	for _, line := range strings.FieldsFunc(strings.ReplaceAll(script, " && ", "\n"), func(r rune) bool { return r == '\n' || r == ';' }) {
		words := strings.Fields(line)
		last := words[len(words)-1]
		var err error
		if words[0] == "export" {
			continue
		}
		if is, err := choosing(strings.TrimSpace(line), root); err != nil {
			return err
		} else if is {
			continue
		}
		if words[0] == "/iogrid-inside" { // what comes from the first process
			fmt.Println("works")
			openOrShut(asks("first process") != "begin" || asks("kernel") == "open", "the way from machine to machine")
			continue
		}
		switch what := strings.Join(words[:min(3, len(words))], " "); {
		case strings.HasPrefix(what, "am force-stop"):
			err = errors.Join(say("runs", ""), launcherEnds(last))
		case line == "am start -n 'com.android.settings/.Settings$FactoryResetActivity'":
			err = say("page of the lock", "erase")
		case line == "am start -n com.android.settings/.password.ChooseLockGeneric":
			err = errors.Join(say("page of the lock", "numbers"), say("numbers", ""))
		case what == "am start -n":
			_, way, _ := strings.Cut(line, "--es way ")
			err = probeDoes(strings.Fields(way)[0], line)
		case strings.HasPrefix(what, "am start"):
			err = start(strings.Trim(last, "'"))
		case strings.HasPrefix(line, "dumpsys window | grep ' StatusBar}'"), what == "true":
		case what == "pidof com.android.systemui":
			fmt.Println(face(time.Now()))
		case what == "dumpsys window |":
			fmt.Printf("  mCurrentFocus=Window{1 u0 %s}\n", asks("front"))
		case what == "ip route show":
			fmt.Println("default via 192.0.2.1")
		case what == "ip -o -4":
			fmt.Println("inet 192.0.2.7")
		case what == "cmd package list" && last == "-f":
			for _, name := range names("-3") {
				fmt.Printf("package:%s=%s\n", asks("path of "+name), name)
			}
		case what == "cmd package list" && last == "-d":
			for _, name := range append(strings.Fields(asks("off")+" "+chosen(os.Getenv(folderName), "shut")), "com.android.off.since.it.was.built") {
				fmt.Println("package:" + name)
			}
		case what == "cmd package list" && last == "packages":
			if asks("list") == "cut" {
				continue
			}
			for _, name := range slices.Concat([]string{"android"}, names("-3"), names("-s"), strings.Fields(asks("off"))) {
				fmt.Println("package:" + name)
			}
		case line == "pm set-user-restriction no_factory_reset 1":
			if !root || asks("no erasing") == "fails" {
				return errors.New("java.lang.SecurityException: You need MANAGE_USERS permission")
			}
			err = say("no erasing", "yes")
		case what == "cmd alarm set-timezone":
			if !root {
				return errors.New("java.lang.SecurityException: SET_TIME_ZONE")
			}
			err = say("zone", asks("zone")+strings.Trim(last, "'")+" ")
			if said := asks("keeper"); said != "" { // Android tells the apps that run
				err = errors.Join(err, say("keeper", said+"zone "+itsZone()+"\n"))
			}
		case strings.HasPrefix(what, "pm default-state"):
			err = say("off", strings.Join(slices.DeleteFunc(strings.Fields(asks("off")), func(one string) bool { return one == last }), " "))
		case words[0] == "sha256sum":
			for _, name := range names("-3") {
				if strings.Trim(last, "'") == asks("path of "+name) {
					fmt.Println(asks("sum of "+name) + "  " + strings.Trim(last, "'"))
				}
			}
		case what == "cmd package list":
			for _, name := range names(last) {
				fmt.Println("package:" + name)
			}
		case what == "cmd package query-activities":
			activities(line)
		case what == "cmd package set-home-activity":
			if !root {
				return errors.New("java.lang.SecurityException")
			}
			err = say("home", last)
		case strings.HasPrefix(what, "pm disable-user"):
			err = add("off", last)
			if last == theirs[0].name && asks("face") != "stays" {
				err = errors.Join(err, say("face", strconv.FormatInt(time.Now().Add(faceEnds).UnixMilli(), 10)))
			}
		case what == "cmd statusbar send-disable-flag":
			err = bar(words[3:])
		case what == "dumpsys package android":
			fmt.Println("    signatures=PackageSignatures{8d1c0ae version:3, signatures:[a11ad401], past signatures:[]}")
		case strings.HasPrefix(what, "dumpsys package "):
			state := 2
			if slices.Contains(strings.Fields(asks("off")), words[2]) {
				state = 3
			}
			fmt.Printf("    signatures=PackageSignatures{1f2e3d4 version:2, %s}\n    User 0: ceDataInode=655 installed=true hidden=false stopped=false notLaunched=false enabled=%d instant=false\n",
				asks("keys of "+words[2]), state)
		case what == "dumpsys activity activities":
			if asks("activities") != "no" {
				itsActivities(strings.Contains(line, "reportedDrawn="))
			}
		case what == "dumpsys statusbar":
			fmt.Printf("  mDisplayId=0\n    mDisabled1=0x%s\n    mDisabled2=0x0\n", asks("bar"))
		case strings.HasPrefix(what, "wm user-rotation"):
			err = say("wide", map[string]string{"0": "", "1": "yes"}[last])
		case what == "settings put system" && len(words) == 5:
			err = say("setting of "+words[3], words[4])
		case what == "settings get system":
			fmt.Println(asks("setting of " + last))
		case words[0] == "uiautomator":
		case line == " cat /data/local/tmp/glass.xml": // where everything is on the glass: here the icons of the trial's apps on the first page
			for app, name := range map[string]string{keeper: "Keeper", "org.iogrid.probe": "Probe"} {
				if strings.Contains(asks("icon list"), app+"/.Main 0 ") {
					fmt.Printf("<node index=\"0\" text=\"%s\" resource-id=\"\" bounds=\"[80,300][240,460]\" />\n", name)
				}
			}
			theChoice()
			switch asks("page of the lock") {
			case "":
				err = say("under the finger", keeper+"/.Main")
			case "list":
				fmt.Println(`<node index="0" text="None" resource-id="android:id/title" bounds="[32,300][240,380]" />`)
			case "erase":
				fmt.Println(map[bool]string{true: `<node text="Factory reset is not available for this user" />`, false: `<node text="Erase all data" />`}[asks("no erasing") == "yes"])
			case "sure":
				fmt.Println(`<node index="0" text="Delete" resource-id="android:id/button1" bounds="[400,700][640,780]" />`)
			}
		case words[0] == "ls": // nothing is there
		case words[0] == "echo":
			fmt.Println(last)
		case line == "settings put global adb_enabled 1":
			err = say("adb is off", "")
		case line == "settings put global adb_enabled 0":
			err = say("adb is off", "yes")
		case line == "input keyevent HOME":
			err = errors.Join(say("page of the lock", ""), start(homeOf()))
		case strings.HasPrefix(line, "am get-started-user-state 0"):
			fmt.Println(map[bool]string{true: "RUNNING_LOCKED", false: "RUNNING_UNLOCKED"}[shut()])
		case strings.HasPrefix(line, "locksettings set-pin "), strings.HasPrefix(line, "locksettings set-password "):
			if asks("lock") != "" {
				return errors.New("Old password provided incorrectly")
			}
			fmt.Printf("Lock set to '%s'\n", last)
			err = errors.Join(say("lock", last), say("lock is open", "yes"))
		case strings.HasPrefix(line, "dumpsys lock_settings "):
			fmt.Printf("    CredentialType: %q\n", asks("lock"))
		case what == "cmd connectivity airplane-mode", words[0] == "screencap", what == "am broadcast -a":
		case words[0] == "setprop", words[0] == "settings", words[0] == "svc", words[0] == "locksettings", words[0] == "wm":
		default:
			return fmt.Errorf("sh: %s: not found", line)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// What the launcher has by itself since the phone has a look of its own: the four in the row that stays.
const ownIcons = `-101|0|0|0|1|1|#Intent;component=org.chromium.webview_shell/.WebViewBrowserActivity;end
-101|1|1|0|1|1|#Intent;component=com.android.gallery3d/.app.GalleryActivity;end
-101|2|2|0|1|1|#Intent;component=com.android.documentsui/.LauncherActivity;end
-101|3|3|0|1|1|#Intent;component=com.android.settings/.Settings;end
`

// On a tablet they stand in the middle of six places.
const ofTablet = `-101|1|1|0|1|1|#Intent;component=org.chromium.webview_shell/.WebViewBrowserActivity;end
-101|2|2|0|1|1|#Intent;component=com.android.gallery3d/.app.GalleryActivity;end
-101|3|3|0|1|1|#Intent;component=com.android.documentsui/.LauncherActivity;end
-101|4|4|0|1|1|#Intent;component=com.android.settings/.Settings;end
`

// OldIcons is what it had before that, as measured: three in that row, and one on the first page. It is for "own icons".
const OldIcons = `-101|0|0|0|1|1|#Intent;component=com.android.contacts/.activities.PeopleActivity;end
-101|2|2|0|1|1|#Intent;component=org.chromium.webview_shell/.WebViewBrowserActivity;end
-101|3|3|0|1|1|#Intent;component=com.android.camera2/com.android.camera.CameraLauncher;end
-100|0|1|3|1|1|#Intent;component=com.android.gallery3d/.app.GalleryActivity;end
`

// The orders that the launcher's list knows here. A longer one with the same words would do something else on a phone, so all of it is asked for.
var (
	adds    = regexp.MustCompile(`^insert into favorites \(_id,title,intent,container,screen,cellX,cellY,spanX,spanY,itemType\) select coalesce\(max\(_id\),0\)\+1,'','(#Intent;\S*;component=(\S+?);end)',(-\d+),(\d+),(\d+),(\d+),1,1,0 from favorites$`)
	deletes = regexp.MustCompile(`^delete from favorites where (?:container=(-\d+))?(?: and screen=(\d+) and cellX=(\d+) and cellY=(\d+) and )?(?:intent like '%(\S+)%')?$`)
	changes = regexp.MustCompile(`^update favorites set title='',intent='(\S+)' where _id=\(select min\(_id\) from favorites where intent like '%(\S+)%'\)$`)
)

// orders cuts a script for sqlite3 into its orders. A semicolon between quotes ends none.
func orders(script string) (all []string) {
	quoted, from := false, 0
	for i, is := range script {
		switch {
		case is == '\'':
			quoted = !quoted
		case is == ';' && !quoted:
			all, from = append(all, script[from:i]), i+1
		}
	}
	return all
}

// itsTexts is what the glass has for a trial: the icons of its apps on the home screen, the field of the second app, and a title for each other one.
func itsTexts(written string) string {
	var keys string
	var cursor bool
	front, all := asks("front"), []string{`{"p":-1,"c":"android.widget.FrameLayout","i":"","b":[0,0,720,1280]}`}
	switch {
	case strings.HasPrefix(front, theirs[0].name+"/"):
		for i, name := range []string{"Keeper", "Probe"} {
			all = append(all, fmt.Sprintf(`{"p":0,"c":"android.widget.TextView","i":"p","b":[%d,300,%d,460],"t":%q}`, 80+200*i, 240+200*i, name))
		}
	case strings.HasPrefix(front, probe+"/"):
		is := "pe"
		if cursor = asks("cursor") != ""; cursor {
			is += "f"
			keys = `{"k":true,"at":[[0,700,720,1184]]},`
		}
		all = append(all, fmt.Sprintf(`{"p":0,"c":"android.widget.EditText","i":%q,"b":[0,50,720,210],"h":"Write here","t":%q}`, is, written))
	default:
		all = append(all, `{"p":0,"c":"android.widget.TextView","i":"","b":[0,50,720,210],"t":"A title"}`)
	}
	return fmt.Sprintf(`{"w":720,"h":1280,"cursor":%t,"windows":[%s{"at":[[0,0,720,1280]],"all":[%s]}]}`, cursor, keys, strings.Join(all, ","))
}

// divided is how the launcher divides its pages: a phone as it began, which a test can say in "grid", and a tablet in its own way. The word of a
// tablet is not for a phone, and then it takes what fits the glass best, as the real one did on a Mac.
func divided() string {
	width, height, density := form()
	switch was := asks("grid"); {
	case min(width, height)*160/density >= 600:
		return "6_by_5"
	case was != "" && was != "6_by_5":
		return was
	case was != "" && min(width, height)*160/density > 400:
		return "5_by_5"
	}
	return "4_by_4"
}

// lists are the names of the files. Each division has its own.
var lists = map[string]string{"4_by_4": "launcher_4_by_4.db", "5_by_5": "launcher.db", "6_by_5": "launcher_6_by_5.db"}

// iconsOf is what a test calls the two parts of a list.
func iconsOf(grid string) (ofApps, ofAndroid string) {
	if grid == "4_by_4" {
		return "icon list", "own icons"
	}
	return "icon list of " + grid, "own icons of " + grid
}

// begins is the launcher that hears late that the phone is unlocked. When its last list was another one it empties this one, and says it nowhere but
// in Android's log.
func begins(grid string) error {
	if last := asks("last list"); last != "" && last != lists[grid] {
		list, itsOwn := iconsOf(grid)
		if err := errors.Join(note("the launcher: resetting launcher database"), say(list, ""), say(itsOwn, "")); err != nil {
			return err
		}
	}
	return say("last list", lists[grid])
}

// itsIcons is the launcher's list. Those of the apps stand in "icon list", each as "component page x y", and those of Android in "own icons".
func itsIcons(script string) error {
	grid := divided()
	list, itsOwn := iconsOf(grid)
	file := "/databases/" + lists[grid]
	if !strings.Contains(script, file+" ") {
		return errors.New("exit 1")
	}
	if asks(list) == "broken" {
		return errors.New("Error: file is not a database")
	}
	first := ownIcons
	if grid == "6_by_5" {
		first = ofTablet
	}
	own := cmp.Or(asks(itsOwn), first)
	if strings.Contains(script, "select container") {
		fmt.Print(strings.TrimPrefix(own, "\n")) // one that is only this has none
		for line := range strings.Lines(asks(list)) {
			words := strings.Fields(line)
			fmt.Printf("-100|%s|%s|%s|1|1|#Intent;package=its;component=%s;end\n", words[1], words[2], words[3], words[0])
		}
		return nil
	}
	if !strings.HasSuffix(script, " && am force-stop com.android.launcher3") {
		return errors.New("the launcher does not see it")
	}
	_, script, _ = strings.Cut(strings.ReplaceAll(script, `'\''`, `'`), file+" '")
	all, ofOwner := orders(script), asks(list)
	if len(all) < 3 || all[0] != "begin immediate" || all[len(all)-1] != "commit" {
		return fmt.Errorf("not in one piece: %q", all)
	}
	for _, order := range all[1 : len(all)-1] {
		if is := adds.FindStringSubmatch(order); is != nil && is[3] == "-100" {
			ofOwner += fmt.Sprintf("%s %s %s %s\n", is[2], is[4], is[5], is[6])
		} else if is != nil {
			own += fmt.Sprintf("%s|%s|%s|%s|1|1|%s\n", is[3], is[4], is[5], is[6], is[1])
		} else if is := deletes.FindStringSubmatch(order); is != nil {
			place := is[1]
			if is[2] != "" {
				place = strings.Join(is[1:5], "|") + "|"
			}
			var left string
			for line := range strings.Lines(own) {
				if !strings.HasPrefix(line, place) || !strings.Contains(line, is[5]) {
					left += line
				}
			}
			own = left
		} else if is := changes.FindStringSubmatch(order); is != nil {
			lines := slices.Collect(strings.Lines(own))
			if i := slices.IndexFunc(lines, func(line string) bool { return strings.Contains(line, is[2]) }); i >= 0 {
				lines[i] = lines[i][:strings.LastIndex(lines[i], "|")+1] + is[1] + "\n"
			}
			own = strings.Join(lines, "")
		} else {
			return fmt.Errorf("Error: near %q: syntax error", order)
		}
	}
	return errors.Join(say(list, ofOwner), say(itsOwn, own), launcherEnds(theirs[0].name))
}

// When the home app is off the interface of the real one ends too, a moment later, and is back after another one.
const faceEnds, faceBack = 300 * time.Millisecond, 200 * time.Millisecond

// face is the process of the interface at this time.
func face(at time.Time) string {
	ends, err := strconv.ParseInt(asks("face"), 10, 64)
	switch since := at.Sub(time.UnixMilli(ends)); {
	case err != nil || since < 0:
		return "688"
	case since < faceBack:
		return ""
	}
	return "2186"
}

// view is what Android does with a link. It repeats the link in all that it says.
func view(script string) error {
	_, link, _ := strings.Cut(script, " -d ")
	fmt.Printf("Starting: Intent { act=android.intent.action.VIEW dat=%s }\n", link)
	if shut() {
		return fmt.Errorf("Error: Activity not started, unable to resolve Intent { act=android.intent.action.VIEW dat=%s flg=0x10000000 }", link)
	}
	if one, is := strings.CutPrefix(asks("link"), "only "); is { // this app has declared it
		if strings.HasSuffix(link, " -p '"+one+"'") {
			return errors.Join(say("runs", one), say("front", one+"/.Link"))
		}
		return fmt.Errorf("Error: Activity not started, unable to resolve Intent { act=android.intent.action.VIEW dat=%s flg=0x10000000 }", link)
	}
	switch asks("link") {
	case "nobody":
		return fmt.Errorf("Error: Activity not started, unable to resolve Intent { act=android.intent.action.VIEW dat=%s flg=0x10000000 }", link)
	case "refused":
		return fmt.Errorf("\nException occurred while executing 'start':\njava.lang.SecurityException: Permission Denial: %s", link)
	case "":
		if strings.HasSuffix(link, " -p '"+probe+"'") {
			return probeOpens(link)
		}
	case "there":
		fmt.Println("Warning: Activity not started, intent has been delivered to currently running top-most instance.")
	}
	return say("front", asks("runs")+"/.Link")
}

func start(activity string) error {
	if long, err := time.ParseDuration(asks("slow start")); err == nil {
		time.Sleep(long)
	}
	if shut() {
		return fmt.Errorf("Error type 3\nError: Activity class {%s} does not exist.", activity)
	}
	if asks("start") == "fails" {
		fmt.Println("Error: Activity class {" + activity + "} does not exist.")
		return errors.New("exit 1")
	}
	fmt.Printf("Starting: Intent { cmp=%s }\nStatus: ok\nLaunchState: COLD\nComplete\n", activity)
	if err := errors.Join(say("page of a choice", ""), say("cursor", "")); err != nil {
		return err
	}
	if asks("start") == "crashes" {
		return nil
	}
	name, class, _ := strings.Cut(activity, "/")
	if strings.HasPrefix(class, ".") {
		class = name + class
	}
	if name == probe && asks("runs") != name { // else it goes on as it was
		if err := errors.Join(probeSays("begins"), probeSays("field 0.5 0.1"), say("moves", "")); err != nil {
			return err
		}
	}
	front := say("front", name+"/"+class)
	leaves() // the one before, if it had the time
	if name == "org.iogrid.phone" || name == theirs[0].name {
		return errors.Join(front, say("left at", strconv.FormatInt(time.Now().UnixMilli(), 10))) // over the app, which runs on
	}
	return errors.Join(front, say("left at", ""), opens(name), say("runs", name))
}

func names(which string) (all []string) {
	if which == "-3" {
		return strings.Fields(asks("apps"))
	}
	for _, one := range theirs {
		if !slices.Contains(strings.Fields(asks("off")), one.name) {
			all = append(all, one.name)
		}
	}
	return all
}

// activities says who would open this.
func activities(question string) {
	if shut() && !strings.Contains(question, " --query-flags 0xC0000 ") { // all wait for the lock
		fmt.Println("No activities found")
		return
	}
	some := false
	_, only, _ := strings.Cut(question, " -p ")
	give := func(name, class string) {
		if class != "" && (only == "" || name == only) {
			some = true
			fmt.Println(name + "/" + class)
		}
	}
	off := strings.Fields(asks("off"))
	for _, one := range theirs {
		if slices.Contains(off, one.name) {
			continue
		}
		switch {
		case strings.Contains(question, "LAUNCHER"):
			give(one.name, one.icon)
		case strings.Contains(question, "HOME"):
			give(one.name, one.home)
		case strings.Contains(question, "SETTINGS"):
			give(one.name, one.settings)
		case strings.Contains(question, "https:"):
			give(one.name, one.page)
		case strings.Contains(question, "DIAL"):
			give(one.name, one.dial)
		}
	}
	for _, name := range strings.Fields(asks("apps")) {
		switch {
		case strings.Contains(question, "LAUNCHER"):
			for _, icon := range strings.Fields(asks("icon of " + name)) {
				give(name, icon)
			}
		case name != "org.iogrid.phone":
		case strings.Contains(question, "HOME"):
			give(name, ".Home")
		default:
			give(name, ".Sign")
		}
	}
	if !some {
		fmt.Println("No activities found")
	}
}

func bar(flags []string) error {
	bits := 0
	for _, flag := range flags {
		bit, ok := map[string]int{"statusbar-expansion": 1 << 16, "notification-alerts": 1 << 18, "home": 1 << 21, "recents": 1 << 24, "search": 1 << 25}[flag]
		if !ok {
			return errors.New("unknown flag " + flag)
		}
		bits |= bit
	}
	return say("bar", fmt.Sprintf("%x", bits))
}

// The picture of the made-up phone: one colour for each program in front, and where a finger is a white square.
const (
	Width, Height = 720, 1280
	room          = 64 // bytes behind each row
)

// form is that of the phone that runs, or of the usual one.
func form() (width, height, density int) {
	var fps int
	if n, _ := fmt.Sscanf(asks("container"), "%dx%dx%dx%d", &width, &height, &density, &fps); n != 4 {
		return Width, Height, 320
	}
	return width, height, density
}

type glass struct {
	wide    bool
	front   string
	fingers [2][2]float64
	number  byte
}

func (g glass) paint() (width, height, stride int, pixels []byte) {
	width, height, _ = form()
	if g.wide {
		width, height = height, width
	}
	stride = 4*width + room
	pixels = make([]byte, stride*height)
	colour := [4]byte{17, 24, 39, 255}
	if !strings.HasPrefix(g.front, "org.iogrid.phone/") {
		colour = [4]byte{0, 160, 80, 255}
	}
	for y := range height {
		for x := range width {
			copy(pixels[y*stride+4*x:], colour[:])
		}
	}
	for _, at := range append(g.fingers[:], [2]float64{0.01 + float64(g.number)/300, 0.01}) {
		if at == [2]float64{} {
			continue
		}
		mark := []byte{255, 255, 255, 255}
		if strings.HasPrefix(g.front, probe) {
			mark = []byte{200, 40, 40, 255}
		}
		for y := range 40 {
			for x := range 40 {
				if row, column := int(at[1]*float64(height))+y, int(at[0]*float64(width))+x; row < height && column < width {
					copy(pixels[row*stride+4*column:], mark)
				}
			}
		}
	}
	return width, height, stride, pixels
}

// eye is our program in the phone.
func eye() error {
	if asks("eye") == "blind" {
		fmt.Println("fault java.lang.SecurityException: no")
		return errors.New("exit 1")
	}
	file, err := os.OpenFile(filepath.Join(os.Getenv(folderName), "share", "glass"), os.O_RDWR, 0)
	if err != nil {
		return err
	}
	var mu sync.Mutex
	now, room, app, written := glass{}, true, "", ""
	all := false // of the field is selected
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		for lines := bufio.NewScanner(os.Stdin); lines.Scan(); {
			words := strings.Fields(lines.Text())
			mu.Lock()
			switch words[0] {
			case "next":
				room = true
			case "app":
				app = words[1]
			case "touch":
				var finger int
				var x, y float64
				_, _ = fmt.Sscan(strings.Join(words[2:], " "), &finger, &x, &y)
				now.fingers[finger] = [2]float64{x, y}
				if words[1] == "up" {
					now.fingers[finger] = [2]float64{}
				}
				_ = note("eye: %s", lines.Text())
				if words[1] == "up" && shut() {
					number(x, y)
				} else if asks("page of a choice") != "" {
					if words[1] == "up" {
						_, _ = chosenBy(x, y)
					}
					mu.Unlock()
					continue // the app does not get it
				} else if page := asks("page of the lock"); page != "" {
					if words[1] == "up" && page == "list" {
						_ = say("page of the lock", "sure")
					} else if words[1] == "up" && page == "sure" {
						_ = errors.Join(say("page of the lock", ""), say("lock", ""))
					}
				} else if icon := asks("under the finger"); icon != "" && words[1] == "up" && strings.HasPrefix(asks("front"), theirs[0].name) {
					_ = errors.Join(say("under the finger", ""), start(icon)) // an icon of the home screen
				}
				if app == probe {
					_ = probeSays("%s %d %v %v", words[1], finger, x, y)
				}
				if words[1] == "up" && strings.HasPrefix(asks("front"), probe+"/") && y*1280 > 50 && y*1280 < 210 {
					_ = say("cursor", "in its field")
				}
				if words[1] == "down" && (app == keeper || strings.HasPrefix(asks("front"), keeper+"/")) {
					name := "files of " + keeper + "/files/touches"
					n, _ := strconv.Atoi(asks(name))
					_ = say(name, strconv.Itoa(n+1))
					_ = say("keeper", fmt.Sprintf("%s\ntouch %d\n", asks("keeper"), n+1))
				}
			case "key":
				now.number++
				_ = note("eye: %s", lines.Text())
				if shut() || asks("page of the lock") != "" {
					switch {
					case words[1] != "66":
					case shut():
						unlock()
					case asks("numbers") == asks("lock"):
						_ = say("page of the lock", "list")
					}
					mu.Unlock()
					continue
				}
				if app == probe {
					switch words[1] {
					case "66":
						written += "<enter>"
					case "67":
						written = written[:len(written)-1]
					}
					_ = errors.Join(probeSays("key %s", words[1]), probeSays("text %s", written))
				}
				if words[1] == "67" && all {
					_ = say("typed", "")
				}
				all = strings.Join(words[1:], " ") == "29 4096" // Ctrl and A
				if words[1] == "3" {
					_ = start(theirs[0].name + "/" + theirs[0].home)
				}
				if words[1] == "4" && asks("deep") == "" {
					_ = say("front", homeOf())
				}
			case "texts":
				is := asks("texts")
				switch is {
				case "":
					is = itsTexts(asks("typed"))
				case "nothing": // an answer, and it is empty
					is = ""
				}
				if is != "never" {
					fmt.Printf("texts %s %s\n", words[1], is)
				}
			case "text":
				now.number++
				text, _ := hex.DecodeString(words[1])
				_ = note("eye: text %s", text)
				if shut() || asks("page of the lock") != "" {
					_ = say("numbers", asks("numbers")+string(text))
					mu.Unlock()
					continue
				}
				_ = say("typed", asks("typed")+string(text))
				if app == probe {
					written += string(text)
					_ = probeSays("text %s", written)
				}
			}
			mu.Unlock()
		}
	}()
	fmt.Println("ready")
	var shown glass
	with := face(time.Now()) // a mirror ends with the interface that was there when it was opened
	front, runs := "", "?"
	for {
		select {
		case <-ended:
			return nil
		case <-time.After(3 * time.Millisecond):
		}
		if asks("eye") == "closes" {
			_ = say("eye", "")
			return errors.New("exit 137")
		}
		mu.Lock()
		probeBack()
		if asks("moves") != "" {
			now.number++
		}
		if is := asks("front"); is != front && is != "" {
			front = is
			fmt.Println("front " + front)
		}
		is := "0"
		if asks("runs") == app {
			is = "1"
		}
		if app != "" && is != runs {
			runs = is
			fmt.Println("alive " + runs)
		}
		now.front, now.wide = front, asks("wide") != ""
		if room && now != shown && face(time.Now()) == with {
			shown, room = now, false
			width, height, stride, pixels := now.paint()
			if _, err := file.WriteAt(pixels, 0); err != nil {
				return err
			}
			fmt.Printf("picture %d %d %d\n", width, height, stride)
		}
		mu.Unlock()
	}
}
