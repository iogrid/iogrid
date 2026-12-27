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
			o.ends(`{"last_save":1}`)
		})
	}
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
