package main

import (
	"cmp"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"time"
)

// WHOLE=1 SHORT=sizes, on a Mac: an iPhone whose owner has moved an icon and chosen the dark look, and then the same phone in each size and back.
// The page hears the new form, the owner's apps are on the first page of the home screen, a finger finds them there, and what the apps have saved
// is there, and so are the look and the icon at its new place. An iPad has a home screen of its own, which it finds again as well. At last a new
// iPad that becomes a phone. There are pictures of all of it, and how long each took.

// ofModel is another model than the usual one: what the page has to hear, and where the icons are.
type ofModel struct {
	points, picture [2]int
	row             int // icons side by side
	x, y            float64
	wide, high      float64 // from one to the next
}

var (
	names = map[string]string{"small": "iPhone SE (3rd generation)", "large": "iPhone 17 Pro Max", "tablet": "iPad (A16)"}
	// Measured on pictures of these with iOS 26.5.
	others = map[string]ofModel{
		"iPhone SE (3rd generation)": {[2]int{375, 667}, [2]int{736, 1312}, 4, 0.155, 0.1, 0.2298, 0.133},
		"iPhone 17 Pro Max":          {[2]int{440, 956}, [2]int{800, 1744}, 4, 0.155, 0.14, 0.2298, 0.1143},
		"iPad (A16)":                 {[2]int{820, 1180}, [2]int{1200, 1728}, 6, 0.14, 0.1, 0.144, 0.13},
	}
	usual = ofModel{points: [2]int{402, 874}, picture: [2]int{800, 1744}}
)

// goneOther takes away an iPhone that is not the usual one, so that the next opening has it as a new machine does: one that Xcode has made is there
// and never ran, and the small one is not there at all.
func (p *iPhone) goneOther() error {
	from := time.Now()
	if p.now != "" {
		p.goesOff()
		if _, err := simctl("delete", p.now); err != nil {
			return err
		}
		if p.model != names["small"] {
			if _, err := simctl("create", p.model, p.kind, p.system); err != nil {
				return err
			}
		}
		p.t.say("the %s is as in a new machine: %.1f s", p.model, time.Since(from).Seconds())
	}
	p.now, p.home, p.shared, p.model = "", "", "", ""
	return p.takes()
}

// took is said of each phone that is there: only now it is known which one the program has taken, or made.
func (p *iPhone) took() error {
	if p.model = p.next; p.model == "" {
		return nil
	}
	return p.takes()
}

// firstPage is what iOS has on the first page of the home screen, in its order.
func (p *iPhone) firstPage() []any {
	pages, _, err := p.pages()
	if err != nil || len(pages) == 0 {
		return nil
	}
	return pages[0]
}

// moves takes the icon under this finger to another place, as an owner does: it holds the icon, draws it there and presses Home.
func (v *visit) moves(from, to [2]float64) {
	at := func(phase string, x, y float64) {
		v.send(fmt.Sprintf(`{"t":"touch","phase":%q,"x":%.4f,"y":%.4f,"id":0}`, phase, x, y))
	}
	at("down", from[0], from[1])
	time.Sleep(1500 * time.Millisecond)
	const steps = 40
	for i := 1; i <= steps; i++ {
		part := float64(i) / steps
		at("move", from[0]+(to[0]-from[0])*part, from[1]+(to[1]-from[1])*part)
		time.Sleep(40 * time.Millisecond)
	}
	time.Sleep(time.Second)
	at("up", to[0], to[1])
	time.Sleep(time.Second)
	v.send(`{"t":"button","name":"home"}`)
}

// shows says how many pictures come while the home screen is moved to the side and back.
func (v *visit) shows() string {
	v.mu.Lock()
	before := len(v.pictures)
	v.mu.Unlock()
	from := time.Now()
	for range 4 {
		v.pulls(0.9, 0.1, 0.55)
		time.Sleep(400 * time.Millisecond)
		v.pulls(0.1, 0.9, 0.55)
		time.Sleep(400 * time.Millisecond)
	}
	long := time.Since(from).Seconds()
	v.mu.Lock()
	n := len(v.pictures) - before
	v.mu.Unlock()
	return fmt.Sprintf("%.1f pictures in a second, at most %.2f s without one", float64(n)/long, v.gap(from).Seconds())
}

func (p *iPhone) sizes(its *owned) error {
	t := p.t
	defer func() { t.env, p.next = nil, "" }()
	isEmpty := []string{"sign-in", "NEW", "touches", "0", "shared", "NEW"}
	touches := 0

	// one opens the phone in a size, and says what is there.
	one := func(name, size string, page []any, more ...string) (*visit, error) {
		fmt.Printf("--- %s, as %q\n", name, size)
		p.next, t.env = names[size], []string{"DEMO_SIZE=" + size}
		v, err := its.opens(its.first, its.second)
		if err != nil {
			return nil, err
		}
		want := usual
		if m, there := others[p.next]; there {
			want = m
		}
		var hello struct {
			Width, Height int
			Scale         float64
			Device        string
		}
		v.mu.Lock()
		err = json.Unmarshal(v.hello, &hello)
		v.mu.Unlock()
		off := func(points, picture int) bool { return math.Abs(float64(picture)/hello.Scale-float64(points)) > 3 }
		t.verdict(err == nil && [2]int{hello.Width, hello.Height} == want.picture && !off(want.points[0], hello.Width) && !off(want.points[1], hello.Height) &&
			hello.Device == cmp.Or(p.next, p.name), "the page hears of the form: %+v", hello)
		if page != nil {
			has := p.firstPage()
			t.verdict(slices.Equal(has, page), "each icon is in its place: %v", has)
		}
		if name != "a new phone" {
			t.verdict(p.lies() == "changed", "the look is as its owner has chosen it: %s", p.lies())
			more = append(more, "touches", fmt.Sprint(touches), "left", fmt.Sprint(touches))
		}
		its.finds(v, "the first app opens and finds all", more...)
		p.shot("an-app-as-" + size)
		time.Sleep(3 * time.Second)
		if name == "a new phone" {
			touches = 0
		}
		v.tap(2)
		touches += 2
		v.goesHome(p)
		time.Sleep(2 * time.Second)
		p.shot("home-as-" + size)
		t.say("as %q: %s", size, v.shows())
		v.goesHome(p)
		return v, nil
	}
	ends := func(v *visit) {
		time.Sleep(3 * time.Second)
		t.verdict(v.close() == nil && t.service.Done() == `{"last_save":1}`, "it is saved at the end: %s", t.service.Done())
	}

	v, err := one("a new phone", "normal", nil, isEmpty...)
	if err != nil {
		return err
	}
	if err := p.lays("changed"); err != nil {
		t.verdict(false, "the owner chooses the dark look: %v", err)
	}
	was := p.firstPage()
	x, y := p.places(slices.Index(was, any(keeperID)))
	toX, toY := p.places(len(was) + 2) // the end of the list, or behind it
	v.moves([2]float64{x, y}, [2]float64{toX, toY})
	moved := soon(20*time.Second, func() bool { return !slices.Equal(p.firstPage(), was) })
	ofPhone := p.firstPage()
	t.verdict(moved && slices.Contains(ofPhone, any(keeperID)), "its owner moves an icon: from %v to %v", was, ofPhone)
	p.shot("the-icon-is-moved")
	ends(v)

	var ofTablet []any
	for _, size := range []string{"tablet", "normal", "small", "large", "tablet"} {
		page := ofPhone
		if size == "tablet" {
			page = ofTablet // nil: whatever iOS makes of a new one
		}
		if v, err = one("the same phone", size, page); err != nil {
			return err
		}
		if size == "tablet" {
			ofTablet = p.firstPage()
		}
		ends(v)
	}

	t.fresh()
	if v, err = one("a new phone", "tablet", nil, isEmpty...); err != nil {
		return err
	}
	if err := p.lays("changed"); err != nil {
		t.verdict(false, "the owner chooses the dark look: %v", err)
	}
	ends(v)
	if v, err = one("the new tablet", "normal", nil); err != nil {
		return err
	}
	ends(v)
	return nil
}
