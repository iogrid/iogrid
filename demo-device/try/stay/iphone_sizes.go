package main

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/iogrid/iogrid/demo-device/internal/command"
)

// WHOLE=1 SHORT=sizes, on a Mac: an iPhone whose owner has moved an icon and chosen the dark look, and then the same phone in each size and back.
// SIZES has them in their order, the first one of a phone that is new: "normal tablet normal" is over in a quarter of an hour.
// The page hears the new form, the owner's apps are on the first page of the home screen, a finger finds them there, and what the apps have saved
// is there, and so are the look and the icon at its new place. An iPad has a home screen of its own, which it finds again as well. There are
// pictures of all of it, and how long each took and what it needed.

// ofModel is another model than the usual one: what the page has to hear, and where the icons are.
type ofModel struct {
	points, picture [2]int
	row             int // icons side by side
	x, y            float64
	wide, high      float64 // from one to the next
}

var (
	names = map[string]string{"small": "iPhone SE (3rd generation)", "large": "iPhone 17 Pro Max", "tablet": "iPad (A16)"}
	// Measured on pictures of these with iOS 26.5, the iPad upright.
	others = map[string]ofModel{
		"iPhone SE (3rd generation)": {[2]int{375, 667}, [2]int{736, 1312}, 4, 0.155, 0.1, 0.2298, 0.133},
		"iPhone 17 Pro Max":          {[2]int{440, 956}, [2]int{800, 1744}, 4, 0.155, 0.14, 0.2298, 0.1143},
		"iPad (A16)":                 {[2]int{820, 1180}, [2]int{1200, 1728}, 5, 0.178, 0.107, 0.161, 0.138},
	}
	// A new iPad has a widget of one place and one of two on its first page, and four places side by side.
	newTablet = ofModel{row: 4, x: 0.199, y: 0.107, wide: 0.2, high: 0.138}
	usual     = ofModel{points: [2]int{402, 874}, picture: [2]int{800, 1744}}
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

// comesHome is an owner who presses Home until the home screen is there. On an iPad an app may lie in a window, which the first time only moves aside.
func (v *visit) comesHome(p *iPhone) {
	if p.model == names["tablet"] {
		v.send(`{"t":"button","name":"home"}`)
		time.Sleep(3 * time.Second)
		if p.atHome() {
			return
		}
		p.t.say("the first Home has left it in front: %q", p.front)
	}
	v.goesHome(p)
}

// windows says how an app leaves the glass of an iPad: what is still in front after each way home. The device asks for the program of the home
// screen, and an owner has the button.
func (p *iPhone) windows(v *visit) {
	for _, way := range []string{"opened", "pressed"} {
		if err := p.launches(); err != nil || !soon(10*time.Second, func() bool { return !p.atHome() }) {
			p.t.say("the app does not come to the front: %v", err)
			return
		}
		for n := 1; n <= 3; n++ {
			if way == "pressed" {
				v.send(`{"t":"button","name":"home"}`)
			} else if _, err := simctl("launch", p.now, "com.apple.springboard"); err != nil {
				p.t.say("the home screen is not opened: %v", err)
			}
			time.Sleep(3 * time.Second)
			home := p.atHome()
			p.t.say("the home screen %s %d times: in front is %q", way, n, p.front)
			p.shot(fmt.Sprintf("home-%s-%d", way, n))
			if home {
				break
			}
		}
	}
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

// room says how much memory of the machine is still to be had while the phone runs.
func room() string {
	said, err := command.Run(context.Background(), 10*time.Second, "", "vm_stat")
	if err != nil {
		return err.Error()
	}
	size, pages := 0, map[string]int{}
	if m := regexp.MustCompile(`page size of (\d+)`).FindStringSubmatch(said); m != nil {
		size, _ = strconv.Atoi(m[1])
	}
	for _, m := range regexp.MustCompile(`(?m)^"?([A-Z][^:"]+)"?:\s+(\d+)\.$`).FindAllStringSubmatch(said, -1) {
		pages[m[1]], _ = strconv.Atoi(m[2])
	}
	mb := func(names ...string) (n int) {
		for _, name := range names {
			n += pages[name] * size >> 20
		}
		return n
	}
	swap, _ := command.Run(context.Background(), 10*time.Second, "", "sysctl", "-n", "vm.swapusage")
	return fmt.Sprintf("%d MB free or only a copy of files, %d MB of the programs, %d MB pressed together; swap %s",
		mb("Pages free", "Pages speculative", "File-backed pages"), mb("Anonymous pages"), mb("Pages occupied by compressor"), strings.TrimSpace(swap))
}

func (p *iPhone) sizes(its *owned) error {
	t := p.t
	defer func() { t.env, p.next, p.put = nil, "", nil }()
	p.put = map[bool]int{}
	looked := false
	touches := 0
	pages := map[bool][]any{} // the first page as it was the last time: on a tablet, and on a phone

	for i, size := range strings.Fields(cmp.Or(os.Getenv("SIZES"), "normal tablet normal small large tablet")) {
		fmt.Printf("--- %d. the phone, as %q\n", i+1, size)
		tablet := size == "tablet"
		p.next, t.env = names[size], []string{"DEMO_SIZE=" + size}
		v, err := its.opens(its.first, its.second)
		if err != nil {
			return err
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

		has := p.firstPage()
		if before := pages[tablet]; before != nil {
			t.verdict(slices.Equal(has, before), "each icon is in its place: %v", has)
		} else {
			t.say("the first page of its home screen: %v", has)
		}
		if i == 0 {
			its.finds(v, "a new phone is empty", "sign-in", "NEW", "touches", "0", "shared", "NEW")
		} else {
			t.verdict(p.lies() == "changed", "the look is as its owner has chosen it: %s", p.lies())
			its.finds(v, "the app finds all that it had", "touches", fmt.Sprint(touches), "left", fmt.Sprint(touches))
		}
		time.Sleep(3 * time.Second)
		p.shot("an-app-as-" + size)
		v.tap(2)
		touches += 2
		t.say("as %q: %s", size, room())
		v.comesHome(p)
		time.Sleep(2 * time.Second)
		p.shot("home-as-" + size)
		t.say("as %q: %s", size, v.shows())
		v.comesHome(p)
		if tablet && !looked {
			looked = true
			p.windows(v)
		}

		if i == 0 {
			if err := p.lays("changed"); err != nil {
				t.verdict(false, "the owner chooses the dark look: %v", err)
			}
			was := p.firstPage()
			x, y := p.places(slices.Index(was, any(keeperID)))
			p.put[tablet] = len(was) + 1 // behind the last one, with a gap where there is no widget of two places
			toX, toY := p.places(p.put[tablet])
			v.moves([2]float64{x, y}, [2]float64{toX, toY})
			moved := soon(20*time.Second, func() bool { return !slices.Equal(p.firstPage(), was) })
			t.verdict(moved && slices.Contains(p.firstPage(), any(keeperID)), "its owner moves an icon: from %v to %v", was, p.firstPage())
			p.shot("the-icon-is-moved")
		}
		pages[tablet] = p.firstPage()
		time.Sleep(3 * time.Second)
		// Its owner pauses it with the app in front, which writes something down only when it leaves the glass: the next opening looks for that.
		front := p.launches() == nil && soon(10*time.Second, func() bool { return !p.atHome() })
		t.verdict(front, "the app is in front when the phone is paused: %q", p.front)
		time.Sleep(time.Second)
		v.tap(1)
		touches++
		t.verdict(v.close() == nil && regexp.MustCompile(`^\{"last_save":\d+\}$`).MatchString(t.service.Done()), "it is saved at the end: %s", t.service.Done())
	}
	return nil
}
