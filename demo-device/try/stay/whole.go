package main

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"time"

	"github.com/coder/websocket"
)

// WHOLE=1: the phone of its owner, which begins at its home screen with several apps. With SHORT=pauses only what pauses.go has. With SHORT=1 only the page of Android's settings that would
// erase all data, in the phones that were brought along and in a new one, each opened twice. With SHORT=rights only what the owner of an Android
// phone chooses on it (choices.go), and with SHORT=settings only the settings of an app that nobody opens on an iPhone (iphone_settings.go).
// With SHORT=bare it has no app at first (bare.go), with SHORT=early an Android is paused while its apps come (early.go), and
// with SHORT=look there are pictures of how one looks (look.go).
// With SHORT=agent a program uses it with our tool (agent.go). With WEB=1 only the
// browser of a new phone (page.go).

// ofOwner is what the two kinds of a whole phone have each in their own way.
type ofOwner interface {
	names() (keeper, second string)          // the names of the two apps, for Android or iOS
	atHome() bool                            // the home screen is in front, and nothing else
	icon(v *visit) (x, y float64, err error) // where the first app is on the glass, after what a finger has to do for that
	shot(name string)                        // a picture of the glass, for somebody to look at
	inView() []string                        // his apps that he sees without any touch
	lays(what string) error                  // a setting of the phone itself that the owner changes
	lies() string                            // and what it is now
	removes(app string) error                // as the owner does on the phone
	has() []string                           // his apps
	buttons() []string                       // that the page shall show
}

// owned is what a part of the trial in a file of its own needs of runWhole.
type owned struct {
	opens         func(all ...wanted) (*visit, error)
	finds         func(v *visit, name string, more ...string) map[string]string
	first, second wanted
}

type wanted struct {
	File string `json:"file"`
	ID   string `json:"id"`
	Name string `json:"name"`
}

// order gives the next phones this list, or locks them to one app again.
func (t *trial) order(all ...wanted) error {
	t.list = ""
	if len(all) == 0 {
		return nil
	}
	raw, err := json.Marshal(all)
	if err != nil {
		return err
	}
	t.list = filepath.Join(t.results, "apps.json")
	return os.WriteFile(t.list, raw, 0o644)
}

func (v *visit) send(message string) {
	if err := v.conn.Load().Write(context.Background(), websocket.MessageText, []byte(message)); err != nil {
		v.say("a message does not arrive: %v", err)
	}
}

// press touches one place of the glass for a moment.
func (v *visit) press(x, y float64) {
	for _, phase := range []string{"down", "up"} {
		v.send(fmt.Sprintf(`{"t":"touch","phase":%q,"x":%.4f,"y":%.4f,"id":0}`, phase, x, y))
		time.Sleep(80 * time.Millisecond)
	}
}

// swipes draws a finger over the glass in a quarter of a second, up or down, and pulls does it to the side.
func (v *visit) swipes(x, from, to float64) { v.draws([2]float64{x, from}, [2]float64{x, to}) }
func (v *visit) pulls(from, to, y float64)  { v.draws([2]float64{from, y}, [2]float64{to, y}) }

func (v *visit) draws(from, to [2]float64) {
	const steps = 10
	at := func(phase string, i int) {
		part := float64(i) / steps
		v.send(fmt.Sprintf(`{"t":"touch","phase":%q,"x":%.4f,"y":%.4f,"id":0}`, phase, from[0]+(to[0]-from[0])*part, from[1]+(to[1]-from[1])*part))
	}
	at("down", 0)
	for i := 1; i <= steps; i++ {
		time.Sleep(25 * time.Millisecond)
		at("move", i)
	}
	at("up", steps)
}

// soon waits a while for something.
func soon(most time.Duration, is func() bool) bool {
	for end := time.Now().Add(most); time.Now().Before(end); time.Sleep(200 * time.Millisecond) {
		if is() {
			return true
		}
	}
	return false
}

// entered opens the first app from the home screen, with a finger as its owner does.
func (v *visit) entered(o ofOwner) bool {
	for range 3 {
		x, y, err := o.icon(v)
		if err != nil {
			v.say("the icon: %v", err)
			continue
		}
		v.press(x, y)
		if soon(20*time.Second, func() bool { return len(found(v.says())) > 0 }) {
			o.shot("the-app-in-front") // as he has it: no way back to an app that he has not opened
			return true
		}
	}
	return false
}

// touches is the number of the last touch that the app has got, once it has all of them. What tries to leave the app is a touch for it, too.
func (v *visit) touches() string {
	time.Sleep(time.Second)
	all := regexp.MustCompile(`touch (\d+)\n`).FindAllStringSubmatch(v.says()+"\n", -1)
	if len(all) == 0 {
		return "none"
	}
	return all[len(all)-1][1]
}

// goesHome uses the button of the page.
func (v *visit) goesHome(o ofOwner) {
	v.send(`{"t":"button","name":"home"}`)
	v.verdict(soon(10*time.Second, o.atHome), "Home leads to the home screen")
}

func (t *trial) runWhole(o ofOwner) error {
	if err := t.prepare(); err != nil {
		return err
	}
	defer t.anew()
	first, other := o.names()
	keeper, second := wanted{t.app("keeper"), first, "Keeper"}, wanted{t.app("second"), other, "Second"}
	var unlocks func(*visit) // what he does until he is at his home screen
	// opens is one opening in a machine as new, up to the home screen.
	opens := func(all ...wanted) (*visit, error) {
		t.anew()
		if err := t.order(all...); err != nil {
			return nil, err
		}
		file := keeper.File
		if len(all) > 0 {
			file = all[0].File
		}
		v, err := t.open(file)
		if err != nil {
			return nil, err
		}
		if err := v.ready(); err != nil {
			return nil, err
		}
		if one, ok := o.(interface{ took() error }); ok {
			if err := one.took(); err != nil {
				return nil, err
			}
		}
		if unlocks != nil {
			unlocks(v)
		}
		if len(all) > 0 {
			want := []string{first}
			for _, one := range all[1:] {
				want = append(want, one.ID)
			}
			slices.Sort(want)
			has := o.has()
			t.verdict(slices.Equal(v.buttons(), o.buttons()), "the page hears of the buttons %q", v.buttons())
			home, said := o.atHome(), v.says()
			t.verdict(home && len(found(said)) == 0, "it begins at its home screen, and no app opens by itself")
			if !home || len(found(said)) > 0 {
				t.say("the home screen is in front: %v; the app has said: %.300q", home, said)
				v.looks("not-at-home")
			}
			t.verdict(slices.Equal(has, want), "it has the apps %q", has)
			var sees []string
			t.verdict(soon(15*time.Second, func() bool { sees = o.inView(); return slices.Equal(sees, want) }), "he sees them on the first page of his home screen: %q", sees)
			o.shot("the-first-page")
		}
		return v, nil
	}
	finds := func(v *visit, name string, more ...string) map[string]string {
		want := map[string]string{"sign-in": "SAME", "database": "ok", "shared": "SAME"}
		for i := 0; i < len(more); i += 2 {
			want[more[i]] = more[i+1]
		}
		if touches := want["touches"]; want["sign-in"] == "SAME" {
			maps.Copy(want, t.wants(touches))
		}
		if !v.entered(o) {
			t.verdict(false, "a finger on its icon does not open the app")
			if other, ok := o.(interface{ launches() error }); !ok || other.launches() != nil { // so that the rest is measured all the same
				return nil
			}
		}
		return v.finds(name, want)
	}

	if os.Getenv("SHORT") == "bare" {
		return t.bare(o, &owned{opens: opens, finds: finds, first: keeper, second: second})
	}
	if os.Getenv("WEB") != "" && os.Getenv("SHORT") != "agent" {
		fmt.Println("--- the browser of a new phone")
		v, err := opens(keeper, second)
		if err != nil {
			return err
		}
		if err := v.browses(o); err != nil {
			return err
		}
		return v.close()
	}
	brought, _ := filepath.Glob(filepath.Join(t.apps, "phone*.data")) // phone.data, phone-2.data, ...
	if os.Getenv("SHORT") == "pauses" {
		return t.pauses(o, &owned{opens: opens, finds: finds, first: keeper, second: second})
	}
	if g, ok := o.(interface{ choices(*owned) error }); ok && os.Getenv("SHORT") == "rights" {
		return g.choices(&owned{opens: opens, finds: finds, first: keeper, second: second})
	}
	if os.Getenv("SHORT") == "agent" {
		return t.agent(o, &owned{opens: opens, finds: finds, first: keeper, second: second})
	}
	if g, ok := o.(interface{ sizes(*owned) error }); ok && os.Getenv("SHORT") == "sizes" {
		return g.sizes(&owned{opens: opens, finds: finds, first: keeper, second: second})
	}
	if g, ok := o.(interface{ byTurns(*owned) error }); ok && os.Getenv("SHORT") == "turns" {
		return g.byTurns(&owned{opens: opens, finds: finds, first: keeper, second: second})
	}
	if g, ok := o.(interface{ early(*owned) error }); ok && os.Getenv("SHORT") == "early" {
		return g.early(&owned{opens: opens, finds: finds, first: keeper, second: second})
	}
	if g, ok := o.(interface{ looked(*owned) error }); ok && os.Getenv("SHORT") == "look" {
		return g.looked(&owned{opens: opens, finds: finds, first: keeper, second: second})
	}
	if p, ok := o.(interface{ settings(*owned) error }); ok && os.Getenv("SHORT") == "settings" {
		return p.settings(&owned{opens: opens, finds: finds, first: keeper, second: second})
	}
	if g, ok := o.(interface{ noErase(*visit) }); ok && os.Getenv("SHORT") != "" {
		for _, name := range append(brought, "a new one") {
			fmt.Println("--- the page that would erase all data:", filepath.Base(name))
			t.fresh()
			if _, err := t.brought(name); err != nil {
				return err
			}
			for i := range 2 {
				v, err := opens(keeper, second)
				if err != nil {
					return err
				}
				g.noErase(v)
				if name == "a new one" && i == 0 {
					finds(v, "a new phone is empty", "sign-in", "NEW", "touches", "0", "shared", "NEW")
				} else {
					finds(v, "the app finds all again")
				}
				t.verdict(v.close() == nil, "it is closed and saved")
			}
		}
		return t.newest("phone.data")
	}
	for _, name := range brought {
		if there, err := t.brought(name); err != nil || !there {
			t.verdict(false, "the phone of another machine: %v", err)
			continue
		}
		fmt.Println("--- the phone of another machine goes on in this one:", filepath.Base(name))
		v, err := opens(keeper, second)
		if err != nil {
			return err
		}
		finds(v, "on another machine the app finds all again")
		t.verdict(v.close() == nil, "it is saved here, too")
		t.fresh()
	}

	fmt.Println("--- 1. a new phone with two apps")
	v, err := opens(keeper, second)
	if err != nil {
		return err
	}
	was := finds(v, "a new phone is empty", "sign-in", "NEW", "touches", "0", "shared", "NEW")
	time.Sleep(3 * time.Second)
	v.tap(3)
	v.goesHome(o)
	if err := o.lays("changed"); err != nil {
		t.verdict(false, "the owner changes a setting: %v", err)
	}
	time.Sleep(3 * time.Second)
	t.verdict(v.close() == nil && t.service.Done() == `{"last_save":1}`, "it is saved at the end: %s", t.service.Done())
	if err := t.newest("phone.data"); err != nil {
		return err
	}

	fmt.Println("--- 2. in a machine that is new")
	if v, err = opens(keeper, second); err != nil {
		return err
	}
	t.verdict(o.lies() == "changed", "the setting of the phone itself is as he left it: %q", o.lies())
	finds(v, "the app finds all again", "touches", "3", "left", "3", "phone", was["phone"])
	time.Sleep(5 * time.Second)
	before := v.gap(time.Now().Add(-4 * time.Second))
	v.tap(2)
	v.used(before)
	v.tap(1)
	fmt.Println("--- 3. he removes an app on the phone, and closes it while the other one is in front")
	if err := o.removes(second.ID); err != nil {
		t.verdict(false, "he cannot remove it: %v", err)
	}
	want := fmt.Sprintf(`{"last_save":2,"apps":{%q:"removed"}}`, second.ID)
	t.verdict(v.close() == nil && t.service.Done() == want, "the service hears it: %s", t.service.Done())

	fmt.Println("--- 4. locked to one app, as for a visitor, with the data of the whole phone")
	if v, err = opens(); err != nil {
		return err
	}
	v.finds("the app finds all again", map[string]string{"sign-in": "SAME", "touches": "6", "left": "6"})
	t.verdict(v.buttons() == nil, "the page hears of no buttons: %q", v.buttons())
	v.send(`{"t":"button","name":"home"}`)
	v.swipes(0.5, 0.999, 0.4)
	time.Sleep(5 * time.Second)
	t.verdict(!o.atHome(), "nothing leads to the home screen")
	v.tap(1) // the app has it, so it is in front
	touches := v.touches()
	t.verdict(v.close() == nil, "it is saved")

	fmt.Println("--- 5. and whole again, with an app that comes later")
	if v, err = opens(keeper, second); err != nil {
		return err
	}
	t.verdict(o.lies() == "changed", "the setting of the phone itself is still there: %q", o.lies())
	finds(v, "the app finds all again", "touches", touches, "left", touches)
	fmt.Println("--- 6. the finger from the lower edge, and somebody ends the program")
	time.Sleep(3 * time.Second)
	v.swipes(0.5, 0.999, 0.4)
	home := soon(10*time.Second, o.atHome)
	if touches = v.touches(); touches == "none" {
		touches = found(v.says())["touches"]
	}
	if slices.Contains(o.buttons(), "back") { // the made-up Android has no such finger; look.go tries it on a real one
		v.goesHome(o)
	} else {
		t.verdict(home, "the finger from below leads to the home screen")
	}
	from := time.Now()
	_ = v.term()
	var done struct {
		Save int `json:"last_save"`
	}
	_ = json.Unmarshal([]byte(t.service.Done()), &done)
	t.verdict(done.Save >= 2, "it saves at once, and then in order: %.1f s, %s", time.Since(from).Seconds(), t.service.Done())

	fmt.Println("--- 7. an app that is not on the card any more")
	if v, err = opens(keeper); err != nil {
		return err
	}
	finds(v, "the app finds all again", "touches", touches, "left", touches)
	if err := v.close(); err != nil {
		return err
	}

	// What he can switch in the settings, and then opens his phone again.
	switches, ok := o.(interface{ switches() []oneSwitch })
	if !ok {
		return nil
	}
	list, version := []wanted{keeper}, "1"
	for i, one := range switches.switches() {
		fmt.Printf("--- %d. %s\n", 8+i, one.what)
		if one.fresh {
			t.fresh()
			list, version = []wanted{keeper}, "1"
		}
		unlocks = one.begins
		v, err = opens(list...)
		unlocks = nil
		if err != nil {
			return err
		}
		if one.fresh {
			finds(v, "a new phone is empty", "sign-in", "NEW", "touches", "0", "shared", "NEW")
			time.Sleep(3 * time.Second)
			v.tap(3)
			touches = v.touches()
		}
		if err := one.does(v); err != nil {
			t.verdict(false, "%s: %v", one.what, err)
		}
		time.Sleep(5 * time.Second)
		if err := v.close(); err != nil {
			v.say("the phone has ended by itself: %v", err)
		}
		if one.more {
			list, version = []wanted{{t.app("keeper-2"), first, "Keeper"}, second}, "2"
		}
		unlocks = one.first
		v, err = opens(list...)
		unlocks = nil
		if err != nil {
			t.verdict(false, "his phone opens after that: %v", err)
			if one.fresh {
				continue
			}
			return err
		}
		t.verdict(true, "his phone opens after that")
		if one.is != nil {
			fmt.Println("  the phone says of it now:", one.is())
		}
		finds(v, "the app finds all again", "touches", touches, "left", touches, "version", version)
		if err := v.close(); err != nil {
			return err
		}
	}
	return nil
}

// oneSwitch is one thing in the settings that could shut the phone.
type oneSwitch struct {
	what   string
	fresh  bool         // in a new phone, so that nothing of the one before is in it
	begins func(*visit) // what he has to do before he is at his home screen
	does   func(*visit) error
	more   bool         // in the next opening his list has a new app, and the next version of the other one
	first  func(*visit) // as begins, in the next opening
	is     func() string
}
