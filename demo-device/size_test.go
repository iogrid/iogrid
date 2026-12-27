//go:build linux

package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/iogrid/iogrid/demo-device/internal/android"
	"github.com/iogrid/iogrid/demo-device/internal/android/madeup"
)

func init() { android.LauncherTakes = time.Second }

// The phone has the form of the contract for the word of its order: Android gets it, the page hears it, and the icons lie where the launcher
// of that size has them. An order without a word, or with one of a later day, gets the phone of before.
func TestSizes(t *testing.T) {
	raw, err := os.ReadFile("../docs/contracts/demo-v1/sizes.json")
	must(t, err)
	type form struct {
		Size                   string
		Width, Height, Density int
	}
	var all struct{ Android []form }
	must(t, json.Unmarshal(raw, &all))
	if len(all.Android) != 4 {
		t.Fatalf("the contract has %v", all)
	}
	perRow := map[string]int{"small": 4, "normal": 4, "large": 4, "tablet": 6}
	usual := all.Android[0]
	for _, word := range []string{"", "watch"} {
		usual.Size = word
		all.Android = append(all.Android, usual)
	}
	for _, f := range all.Android {
		t.Run("size "+f.Size, func(t *testing.T) {
			many := []madeup.APK{theApp}
			for n := range max(0, perRow[f.Size]) {
				one := films
				one.Package = fmt.Sprintf("org.example.n%d", n)
				many = append(many, one)
			}
			ofSize = f.Size
			o := home(t, newPhones(t), apps(many...))
			if o.hello["width"] != float64(f.Width) || o.hello["height"] != float64(f.Height) || o.hello["scale"] != float64(f.Density)/160 {
				t.Errorf("the page hears %v", o.hello)
			}
			if !has(o.phone, fmt.Sprintf("androidboot.redroid_width=%d androidboot.redroid_height=%d androidboot.redroid_dpi=%d ", f.Width, f.Height, f.Density)) {
				t.Error("Android has another form")
			}
			row := max(1, perRow[f.Size]) // his app alone, where the size is none
			var first int
			icons := o.phone.Asks("icon list")
			if f.Size == "tablet" {
				icons = o.phone.Asks("icon list of 6_by_5")
			}
			for line := range strings.Lines(icons) {
				if strings.HasSuffix(line, " 1\n") {
					first++
				}
			}
			if first != row {
				t.Errorf("%d icons in the first row, want %d:\n%s", first, row, icons)
			}
			if is := o.phone.Asks("lesson"); (is != "") != (f.Size == "tablet") {
				t.Errorf("the launcher's lesson on the lowest row of a tablet: %q", is)
			}
			o.ends(`{"last_save":1}`)
		})
	}
	ofSize = "tablet"
	bare := home(t, newPhones(t), apps())
	if bare.phone.Asks("lesson") == "" || !has(bare.phone, "force-stop com.android.launcher3") {
		t.Error("without any app the lesson lies over the first page that is opened")
	}
	bare.ends(`{"last_save":1}`)
}

// The launcher decides on the division, so one that takes the third of its table has the icons there.
func TestAnotherDivision(t *testing.T) {
	o := home(t, newPhones(t), apps(theApp, films), func(p *madeup.Phone) { p.Say("grid", "5_by_5") })
	if is := o.phone.Asks("icon list of 5_by_5"); is != "com.example.shop/.Main 0 0 1\norg.example.films/.Main 0 1 1\n" || o.phone.Asks("icon list") != "" {
		t.Errorf("the icons are\n%s", is)
	}
	o.ends(`{"last_save":1}`)
}

// A phone comes back in another size, with all that it had. The launcher keeps the division of its pages, and with it each icon; but that of a
// tablet is another one, where his apps are not yet.
func TestAnotherSize(t *testing.T) {
	service := newPhones(t)
	shop, film := "com.example.shop/.Main 0 0 1\n", "org.example.films/.Main 0 1 1\n"
	const moved = "org.example.films/.Main 0 3 2\n" // he has taken away the other one
	as := func(size, list, want string, places bool) *opening {
		t.Helper()
		ofSize = size
		o := home(t, service, apps(theApp, films))
		if is := o.phone.Asks(list); is != want {
			t.Errorf("as %q the icons in the %s are\n%s", size, list, is)
		}
		if is := o.phone.Asks("apps"); is != "com.example.shop org.example.films" {
			t.Errorf("as %q it has the apps %q", size, is)
		}
		if has(o.phone, "force-stop com.android.launcher3") != places {
			t.Errorf("as %q the launcher begins anew: %v", size, !places)
		}
		return o
	}
	first := as("small", "icon list", shop+film, true)
	first.phone.Say("icon list", moved)
	first.ends(`{"last_save":1}`)
	as("large", "icon list", moved, false).ends(`{"last_save":1}`)
	as("tablet", "icon list of 6_by_5", shop+film, true).ends(`{"last_save":1}`)
	as("tablet", "icon list of 6_by_5", shop+film, false).ends(`{"last_save":1}`)
	as("small", "icon list", moved+shop, true).ends(`{"last_save":1}`)
}

// A phone that is older than its look is a tablet for a while. The row below the pages is right on both, and what its owner has put there stays.
func TestOlderPhoneInAnotherSize(t *testing.T) {
	service := newPhones(t)
	row := func(o *opening, list string) string {
		var all []string
		for line := range strings.Lines(o.phone.Asks(list)) {
			words := strings.SplitN(line, "|", 7)
			_, app, _ := strings.Cut(words[6], ";component=")
			app, _, _ = strings.Cut(app, "/")
			all = append(all, words[0]+" "+words[1]+" "+app)
		}
		return strings.Join(all, ", ")
	}
	const camera = "#Intent;component=com.android.camera2/com.android.camera.CameraLauncher;end\n"
	ofSize = "tablet"
	tablet := home(t, service, apps(theApp), func(p *madeup.Phone) {
		p.Say("own icons", madeup.OldIcons)
		p.Say("own icons of 6_by_5", "-101|1|1|0|1|1|#Intent;component=com.android.calendar/.AllInOneActivity;end\n-101|5|5|0|1|1|"+camera)
	})
	if is := row(tablet, "own icons of 6_by_5"); is != "-101 1 com.android.calendar, -101 5 com.android.settings" {
		t.Errorf("the tablet has %s", is)
	}
	if is := tablet.phone.Asks("own icons"); is != madeup.OldIcons {
		t.Errorf("the other list is touched:\n%s", is)
	}
	tablet.ends(`{"last_save":1}`)
	ofSize = "normal"
	normal := home(t, service, apps(theApp))
	if is := row(normal, "own icons"); is != "-101 0 org.chromium.webview_shell, -101 1 com.android.gallery3d, -101 2 com.android.documentsui, -101 3 com.android.settings" {
		t.Errorf("the phone has %s", is)
	}
	normal.ends(`{"last_save":1}`)
}

// Its owner has taken everything from the home screen. That is no new list, so nobody waits for the launcher to fill it.
func TestEmptyHomeScreen(t *testing.T) {
	service := newPhones(t)
	first := home(t, service, apps(theApp))
	first.phone.Say("icon list", "")
	first.phone.Say("own icons", "\n")
	first.ends(`{"last_save":1}`)
	android.LauncherTakes = time.Minute
	defer func() { android.LauncherTakes = time.Second }()
	home(t, service, apps(theApp)).ends(`{"last_save":1}`)
}
