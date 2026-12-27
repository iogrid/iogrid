//go:build linux

package main

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"time"

	"github.com/iogrid/iogrid/demo-device/internal/android"
)

// WHOLE=1 SHORT=sizes, on an Android: a phone from before the sizes and the look, where its owner has moved an icon, and then the same phone in each
// size with the look. The page hears the new form, his apps are on the first page of the home screen, a finger finds them there, what they saved is
// there, and so is the icon where he has put it. The look is whole in each size, with the four icons of its lowest row. At last a new phone of the
// size that a customer gets when he says none, and a new large one. There are pictures of all of it.

func (g *green) sizes(its *owned) error {
	t, look := g.t, filepath.Join(g.t.apps, "demo", "look")
	defer func() { t.env, g.form = nil, android.Form{} }()
	keeper, second := g.names()
	isEmpty := []string{"sign-in", "NEW", "touches", "0", "shared", "NEW"}
	row := map[string]string{"org.chromium.webview_shell": "-101|0|0|0", "com.android.gallery3d": "-101|1|1|0", "com.android.documentsui": "-101|2|2|0", "com.android.settings": "-101|3|3|0"}
	ofTablet := map[string]string{"org.chromium.webview_shell": "-101|1|1|0", "com.android.gallery3d": "-101|2|2|0", "com.android.documentsui": "-101|3|3|0", "com.android.settings": "-101|4|4|0"}

	listed := map[string]bool{}
	// one opens the phone in a size, and says what is there.
	one := func(name, size, his string, more ...string) error {
		fmt.Printf("--- %s, as %q\n", name, size)
		g.form = android.Sized(size)
		t.env = []string{"DEMO_SIZE=" + size}
		v, err := its.opens(its.first, its.second)
		if err != nil {
			return err
		}
		var hello struct {
			Width, Height int
			Scale         float64
		}
		v.mu.Lock()
		err = json.Unmarshal(v.hello, &hello)
		v.mu.Unlock()
		t.verdict(err == nil && hello.Width == g.form.Width && hello.Height == g.form.Height && hello.Scale == float64(g.form.DPI)/160, "the page hears of the form: %+v", hello)
		division, _ := root("docker", "exec", "iogrid-phone", "/system/bin/sed", "-n", "/idp_grid_name/p", "/data/data/com.android.launcher3/shared_prefs/com.android.launcher3.prefs.xml")
		t.say("the launcher divides its pages: %s", division)
		want := maps.Clone(row)
		if size == "tablet" {
			want = maps.Clone(ofTablet)
		}
		want[keeper], want[second] = his, "-100|0|1|1"
		has := g.icons()
		t.verdict(maps.Equal(has, want), "each icon is in its place: %v", has)
		if _, err := os.Stat(look); err == nil {
			g.isLaid(gestures)
		}
		its.finds(v, "his first app opens", more...)
		g.shot("his-app-as-" + size)
		v.goesHome(g)
		time.Sleep(2 * time.Second)
		g.shot("home-as-" + size)
		if size == "tablet" { // its home screen turns, and that of a phone does not
			v.send(`{"t":"rotate","to":"landscape"}`)
			time.Sleep(5 * time.Second)
			g.shot("home-as-" + size + "-on-its-side")
			v.send(`{"t":"rotate","to":"portrait"}`)
			time.Sleep(3 * time.Second)
		}
		if !listed[size] { // once is enough
			listed[size] = true
			v.swipes(0.5, 0.75, 0.2)
			time.Sleep(2500 * time.Millisecond)
			g.shot("all-apps-as-" + size)
			v.goesHome(g)
		}
		if name == "as they all were" {
			_, err := inRoot(moved)
			t.verdict(err == nil, "he moves an icon: %v", err)
			t.verdict(soon(15*time.Second, g.atHome), "the home screen is back")
		}
		t.verdict(v.close() == nil && t.service.Done() == `{"last_save":1}`, "it is saved at the end: %s", t.service.Done())
		return nil
	}

	if err := os.Rename(look, look+"-later"); err != nil {
		return err
	}
	const first, his = "-100|0|0|1", "-100|0|3|2"
	if err := one("as they all were", "small", first, isEmpty...); err != nil {
		return err
	}
	if err := os.Rename(look+"-later", look); err != nil {
		return err
	}
	for _, size := range []string{"tablet", "normal", "large", "small", "tablet"} {
		at := his
		if size == "tablet" { // it has a list of its own
			at = first
		}
		if err := one("the same phone", size, at); err != nil {
			return err
		}
	}
	for _, size := range []string{"normal", "large"} {
		t.fresh()
		if err := one("a new phone", size, first, isEmpty...); err != nil {
			return err
		}
	}
	return nil
}
