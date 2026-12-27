//go:build linux

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/iogrid/iogrid/demo-device/internal/keep"
)

// ofIPhones is what the contract says of them.
func ofIPhones(t *testing.T) (all []struct {
	Size string
	Wide int `json:"points_wide"`
	High int `json:"points_high"`
}) {
	t.Helper()
	raw, err := os.ReadFile("../docs/contracts/demo-v1/sizes.json")
	must(t, err)
	of := map[string]json.RawMessage{}
	must(t, errors.Join(json.Unmarshal(raw, &of), json.Unmarshal(of["ios"], &all)))
	if len(all) != 4 {
		t.Fatalf("the contract has %v", all)
	}
	return all
}

// ofPicture is what the page hears with the first picture. Before that it has heard which form the phone will have.
func (o *visitOnMac) ofPicture() map[string]any {
	o.t.Helper()
	all := o.until("what the first picture is of", func(g got) bool { return g.message["t"] == "hello" })
	return all[len(all)-1].message
}

// Each word of the contract is a simulated iPhone with these points: the page hears them before there is a picture, the picture is what the screen
// program makes of that glass, and it has its form. An order without a word, or with one of a later day, gets the usual one.
func TestIPhoneSizes(t *testing.T) {
	all := ofIPhones(t)
	for _, word := range []string{"", "watch"} {
		usual := all[1]
		usual.Size = word
		all = append(all, usual)
	}
	for _, f := range all {
		t.Run("size "+f.Size, func(t *testing.T) {
			ofSize = f.Size
			o := homeOn(t, newIPhones(t), zips(t, theShop))
			m := modelOf(f.Size, true)
			if m.points != [2]int{f.Wide, f.High} {
				t.Errorf("the points are %v", m.points)
			}
			width, height := whatIsShown(o.udid, fmt.Sprint(m.picture[1]))
			if m.picture != [2]int{width, height} {
				t.Errorf("the screen program makes %d by %d of it, and not %v", width, height, m.picture)
			}
			real := o.ofPicture()
			for _, hello := range []map[string]any{o.hello, real} {
				scale, _ := hello["scale"].(float64)
				if hello["width"] != float64(width) || hello["height"] != float64(height) || math.Abs(float64(width)/scale-float64(f.Wide)) > 3 || math.Abs(float64(height)/scale-float64(f.High)) > 3 {
					t.Errorf("the page hears %v", hello)
				}
			}
			if is, want := float64(width)/float64(height), float64(f.Wide)/float64(f.High); math.Abs(is/want-1) > 0.005 {
				t.Errorf("the picture has the form %.4f, and the glass %.4f", is, want)
			}
			if name, _ := real["device"].(string); m.name != "" && name != m.name || m.name == "" && name != "iPhone 17" {
				t.Errorf("the page hears of an %q", name)
			}
			o.has("xcrun simctl boot "+o.udid, fmt.Sprintf("screen %s %d 30 ", o.udid, height))
			if n := o.times("xcrun simctl boot " + o.udid); n != 1 {
				t.Errorf("its owner waits for %d starts", n)
			}
			o.ends(`{"last_save":1}`)
		})
	}
}

// On an iPad an app may lie in a window, and the first way home only moves that aside. When its owner pauses the phone with such an app in front, it
// leaves the glass all the same and has the time to write that it needs then. No iPhone has windows, so there nobody asks a second time.
func TestAppInAWindowLeaves(t *testing.T) {
	again, rest := toHomeAgain, toRest
	toHomeAgain, toRest = 300*time.Millisecond, 3*time.Second
	t.Cleanup(func() { toHomeAgain, toRest = again, rest })
	for _, size := range []string{"tablet", "large"} {
		t.Run(size, func(t *testing.T) {
			ofSize = size
			if size == "tablet" {
				t.Setenv("STAND_IN_WINDOWS", "yes")
			}
			t.Setenv("STAND_IN_LEAVES", "700ms") // longer than toHomeAgain
			service := newIPhones(t)
			o := homeOn(t, service, zips(t, theShop))
			o.opensApp(theShop)
			home := "xcrun simctl launch " + o.udid + " " + homeScreen
			before := o.times(home)
			o.ends(`{"last_save":1}`)
			if said := o.log.String(); !strings.Contains(said, "all apps are at rest after ") || strings.Contains(said, "may not be in this save") {
				t.Errorf("the app was not put to rest: %s", said)
			}
			if n := o.times(home) - before; (n > 1) != (size == "tablet") || n < 1 {
				t.Errorf("the home screen was asked for %d times", n)
			}
			t.Setenv("STAND_IN_WINDOWS", "")
			next := homeOn(t, service, zips(t, theShop))
			if is := next.opensApp(theShop); is.left != "in-order" {
				t.Errorf("the app has found %v", is)
			}
			next.goesHomeNow()
			next.ends(`{"last_save":1}`)
		})
	}
}

// An iPhone comes back in another size, with all its apps and what they have saved. Its home screen is the one that its owner has arranged. That of
// a tablet is another one: there they get their places, and the one of the phone waits until it is a phone again.
func TestIPhoneInAnotherSize(t *testing.T) {
	const later = "com.example.later"
	service := newIPhones(t)
	ofIOS := []any{"com.apple.Preferences", "com.apple.mobileslideshow", "com.apple.DocumentsApp", "com.apple.mobilecal"}
	var shop, film has5
	as := func(size string, want []any, ids ...string) *visitOnMac {
		t.Helper()
		ofSize = size
		o := homeOn(t, service, zips(t, ids...))
		if _, page, _ := o.icons(); !slices.Equal(page, want) {
			t.Errorf("as %q the first page has %v, want %v", size, page, want)
		}
		if is := o.installed(); len(is) != len(ids) {
			t.Errorf("as %q it has the apps %q", size, is)
		}
		is := o.opensApp(theShop)
		o.goesHomeNow()
		its := o.opensApp(theFilms)
		if shop.id != "" && (is.sign != "SAME" || is.id != shop.id || is.keys != shop.keys || its.sign != "SAME" || its.id != film.id) {
			t.Errorf("as %q the apps have found %v and %v, and it was %v and %v", size, is, its, shop, film)
		}
		shop, film = is, its
		o.goesHomeNow()
		return o
	}
	his := func(o *visitOnMac, icons ...any) {
		raw, err := json.Marshal(map[string]any{"buttonBar": []any{safari}, "iconLists": []any{icons}})
		must(t, errors.Join(err, os.WriteFile(o.ofPhoneItself(iconList), raw, 0o600)))
	}
	first := as("normal", slices.Concat([]any{theShop, theFilms}, ofIOS), theShop, theFilms)
	his(first, theFilms, "com.apple.Preferences", theShop)
	must(t, os.WriteFile(first.ofPhoneItself("Media/DCIM/1.jpg"), []byte("a photo"), 0o600))
	first.ends(`{"last_save":1}`)

	tablet := as("tablet", slices.Concat([]any{theShop, theFilms, later}, ofIOS), theShop, theFilms, later)
	if raw, _ := os.ReadFile(tablet.ofPhoneItself("Media/DCIM/1.jpg")); string(raw) != "a photo" {
		t.Errorf("the tablet has the photo %q", raw)
	}
	his(tablet, later, theShop) // the films have none by his own doing
	tablet.ends(`{"last_save":1}`)
	as("tablet", []any{later, theShop}, theShop, theFilms, later).ends(`{"last_save":1}`)

	as("small", []any{theFilms, "com.apple.Preferences", theShop, later}, theShop, theFilms, later).ends(`{"last_save":1}`)
	as("large", []any{theFilms, "com.apple.Preferences", theShop, later}, theShop, theFilms, later).ends(`{"last_save":1}`)

	// Locked to one app it has no home screen, and carries both along.
	t.Setenv("STAND_IN_OWNER", "")
	opensIPhone(t, service).opened().ends(`{"last_save":1}`)
	as("tablet", []any{later, theShop, theFilms}, theShop, theFilms, later).ends(`{"last_save":1}`)
	as("normal", []any{theFilms, "com.apple.Preferences", theShop, later}, theShop, theFilms, later).ends(`{"last_save":1}`)
}

// A Mac whose Xcode knows no such model opens the usual one, with all that is on it, and the page hears which one it is.
func TestIPhoneOfNoSuchSize(t *testing.T) {
	service := newIPhones(t)
	first := homeOn(t, service, zips(t, theShop))
	was := first.opensApp(theShop)
	first.ends(`{"last_save":1}`)

	t.Setenv("STAND_IN_CREATE", "no")
	ofSize = "small"
	second := homeOn(t, service, zips(t, theShop), func(o *visitOnMac) {
		o.udid = "SEVENTEEN"
		o.device = device{strings.Replace(o.data, "SMALL", o.udid, 1)}
		must(t, os.MkdirAll(o.data, 0o700))
		t.Setenv("STAND_IN_DATA", o.data)
	})
	if real := second.ofPicture(); real["device"] != "iPhone 17" || real["scale"] != models[usualSize].scale() || real["width"] != 800.0 {
		t.Errorf("the page hears %v", real)
	}
	if !strings.Contains(second.log.String(), "this Mac has no iPhone SE (3rd generation), so it is the iPhone 17") {
		t.Error("the log does not say it")
	}
	if is := second.opensApp(theShop); is.sign != "SAME" || is.id != was.id {
		t.Errorf("the shop has found %v, and it was %v", is, was)
	}
	second.ends(`{"last_save":1}`)
}

// A phone that is locked to its app is the usual one, whatever its order says: which parts of its glass are closed is measured for that alone.
func TestLockedIPhoneHasOneSize(t *testing.T) {
	ofSize = "tablet"
	o := opensIPhone(t, newIPhones(t), func(o *visitOnMac) {
		o.udid = "SEVENTEEN"
		o.device = device{strings.Replace(o.data, "IPAD", o.udid, 1)}
		must(t, os.MkdirAll(o.data, 0o700))
		t.Setenv("STAND_IN_DATA", o.data)
	}).opened()
	if real := o.ofPicture(); o.hello["width"] != 800.0 || real["device"] != "iPhone 17" || real["width"] != 800.0 {
		t.Errorf("the page hears %v and then %v", o.hello, real)
	}
	o.ends(`{"last_save":1}`)
}

// The program from before the sizes knows one home screen. It lays that into the phone and carries the other one along, so both are there afterwards.
func TestHomeScreensGoAlong(t *testing.T) {
	known := func(name string) bool {
		return slices.ContainsFunc(keep.Own, func(one keep.Named) bool { return one.Name == name })
	}
	if !known(homeOf[false]) || known(homeOf[true]) {
		t.Errorf("the names of the home screens are %v, and the program from before knows %v", homeOf, keep.Own)
	}
	f, err := keep.FoldersOf(keep.Head{Recipe: keep.RecipeWholeIPhone, Own: []string{homeOf[false], homeOf[true]}, Grid: ofTablet}, "at")
	if err != nil || len(f.Own) != 2 {
		t.Errorf("%v, %v", f, err)
	}
}
