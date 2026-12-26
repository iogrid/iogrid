package madeup

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
)

// What the owner of a phone chooses in its settings Android has in its memory first, and on the disk some time after the first change. A
// phone that ends before that has lost it. These are the times of Android 14, as read in its source.
var toDisk = map[string]time.Duration{
	"modes":   30 * time.Minute, // what he allows an app in the settings
	"used":    20 * time.Minute, // when an app was used
	"battery": 5 * time.Second,  // an app that may go on without him
	"rights":  2 * time.Second,  // what an app has asked for
	"shut":    10 * time.Second, // a program that he has switched off
}

// second is one of this phone. "times" makes it shorter.
func second(folder string) time.Duration {
	long, _ := time.ParseDuration(cmp.Or(read(folder, "times"), "1s"))
	return long
}

// chooses changes something in the memory.
func chooses(folder, what, value string) error {
	if _, is := toDisk[what]; !is {
		return errors.New("no such choice: " + what)
	}
	var err error
	if read(folder, "changed "+what) == "" { // a change after that does not make it later
		err = write(folder, "changed "+what, strconv.FormatInt(time.Now().UnixMilli(), 10))
	}
	return errors.Join(err, write(folder, "memory of "+what, "="+value))
}

func chosen(folder, what string) string {
	if value, is := strings.CutPrefix(read(folder, "memory of "+what), "="); is {
		return value
	}
	return read(folder, what)
}

func onDisk(folder, what string) error {
	return errors.Join(write(folder, what, chosen(folder, what)), write(folder, "changed "+what, ""))
}

// passes writes what has waited long enough.
func passes(folder string) error {
	for _, what := range slices.Sorted(maps.Keys(toDisk)) {
		at, err := strconv.ParseInt(read(folder, "changed "+what), 10, 64)
		if err != nil || time.Since(time.UnixMilli(at)) < time.Duration(float64(toDisk[what])*second(folder).Seconds()) {
			continue
		}
		if err := onDisk(folder, what); err != nil {
			return err
		}
	}
	return nil
}

// forgets is the end of a phone.
func forgets(folder string) (err error) {
	for what := range toDisk {
		err = errors.Join(err, write(folder, "memory of "+what, ""), write(folder, "changed "+what, ""))
	}
	return err
}

// Chooses is the owner in the settings, and Chosen what Android would answer now.
func (p *Phone) Chooses(what, value string) { p.t.Helper(); must(p.t, chooses(p.Folder, what, value)) }
func (p *Phone) Chosen(what string) string  { return chosen(p.Folder, what) }

// turns adds a word to such a choice, or takes it away.
func turns(what, one string, on bool) error {
	folder := os.Getenv(folderName)
	all := slices.DeleteFunc(strings.Fields(chosen(folder, what)), func(is string) bool { return is == one })
	if on {
		all = append(all, one)
	}
	return chooses(folder, what, strings.Join(all, " "))
}

func isOn(what, one string) bool {
	return slices.Contains(strings.Fields(chosen(os.Getenv(folderName), what)), one)
}

// The pages of the settings with one switch for one app, and what each is for in the trial.
var switches = map[string]string{
	"am start -a android.settings.MANAGE_APP_ALL_FILES_ACCESS_PERMISSION -d package:" + keeper:         "files",
	"am start -a android.settings.MANAGE_UNKNOWN_APP_SOURCES -d package:" + keeper:                     "installs",
	"am start -n 'com.android.settings/.Settings$AppDrawOverlaySettingsActivity' -d package:" + keeper: "over",
	"am start -a android.settings.REQUEST_IGNORE_BATTERY_OPTIMIZATIONS -d package:" + keeper:           "battery",
	"am start -n org.iogrid.keeper/.Main --es asks yes":                                                "asks",
}

// choosing are the orders and pages with which something is chosen. is says whether this was one.
func choosing(line string, root bool) (is bool, err error) {
	folder := os.Getenv(folderName)
	if page := switches[line]; page != "" {
		if strings.HasPrefix(line, "am start -n") && !root {
			return true, errors.New("java.lang.SecurityException: Permission Denial: starting Intent")
		}
		if page == "asks" {
			err = start(keeper + "/.Main")
		} else {
			err = say("front", "com.android.settings/.Page")
		}
		return true, errors.Join(err, say("page of a choice", page), say("asked", ""))
	}
	words := strings.Fields(line)
	switch {
	case line == "cmd appops write-settings":
		if asks("writes") == "hangs" {
			time.Sleep(time.Hour)
		}
		if asks("writes") == "no" {
			return true, errors.New("cmd: Can't find service: appops")
		}
		if asks("writes") == "says nothing" {
			return true, nil
		}
		fmt.Println("Current settings written.")
		return true, onDisk(folder, "modes")
	case line == "dumpsys usagestats flush":
		fmt.Println("Flushed stats to disk")
		return true, onDisk(folder, "used")
	case line == "dumpsys deviceidle whitelist":
		if isOn("battery", "battery") {
			fmt.Println("user," + keeper + ",10123")
		}
		return true, nil
	case strings.HasPrefix(line, "dumpsys deviceidle whitelist -"):
		return true, turns("battery", "battery", false)
	case strings.HasPrefix(line, "pm revoke "+keeper+" android.permission.CAMERA"):
		return true, turns("rights", "camera", false)
	case line == "pm disable-user --user 0 "+unwanted, line == "pm enable --user 0 "+unwanted:
		return true, turns("shut", unwanted, words[1] == "disable-user")
	case line == "cmd role add-role-holder --user 0 android.app.role.BROWSER "+keeper:
		return true, say("browser", keeper)
	case line == "ime enable "+keeper+"/.Keys", line == "ime set "+keeper+"/.Keys":
		return true, say("keys of the phone", keeper)
	}
	return false, nil
}

// unwanted is the program of Android that the trial switches off.
const unwanted = "com.android.gallery3d"

// theChoice is what uiautomator sees of such a page.
func theChoice() {
	switch page := asks("page of a choice"); page {
	case "":
	case "asks":
		if n := len(strings.Fields(asks("asked"))); n < 3 {
			fmt.Printf("<node index=\"0\" text=\"%s\" resource-id=\"com.android.permissioncontroller:id/permission_allow_%sbutton\" bounds=\"[100,700][620,780]\" />\n",
				[]string{"While using the app", "Allow", "While using the app"}[n], []string{"foreground_only_", "", "foreground_only_"}[n])
		}
	case "battery":
		fmt.Println(`<node index="1" text="Allow" resource-id="android:id/button1" bounds="[400,700][640,780]" />`)
	default:
		fmt.Printf("<node index=\"0\" text=\"\" resource-id=\"android:id/switch_widget\" class=\"android.widget.Switch\" checkable=\"true\" checked=\"%v\" bounds=\"[600,860][690,940]\" />\n", isOn("modes", page))
	}
}

// chosenBy is a finger on such a page. is says whether there was one.
func chosenBy(x, y float64) (is bool, err error) {
	page := asks("page of a choice")
	in := func(left, top, right, bottom float64) bool {
		return x*Width >= left && x*Width <= right && y*Height >= top && y*Height <= bottom
	}
	switch {
	case page == "":
		return false, nil
	case page == "asks" && in(100, 700, 620, 780):
		n := len(strings.Fields(asks("asked")))
		if n == 2 {
			err = say("page of a choice", "")
		}
		one := []string{"camera", "notices", "place"}[min(n, 2)]
		return true, errors.Join(err, add("asked", one), turns("rights", one, true))
	case page == "battery" && in(400, 700, 640, 780):
		return true, errors.Join(turns("battery", "battery", true), say("page of a choice", ""))
	case page != "asks" && page != "battery" && in(600, 860, 690, 940):
		return true, turns("modes", page, !isOn("modes", page))
	}
	return true, nil
}
