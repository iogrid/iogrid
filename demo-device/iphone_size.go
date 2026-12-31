package main

import (
	"context"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/iogrid/iogrid/demo-device/internal/keep"
	"github.com/iogrid/iogrid/demo-device/internal/wire"
)

// An iPhone of its owner has a size. The order says a word (DEMO_SIZE), and only this file knows which simulated iPhone is meant with it. What the
// page has to know is its points (docs/contracts/demo-v1/sizes.json). Nothing that is kept belongs to a simulated iPhone (iphone_stay.go), so the
// next opening lays the same folders into another one. Only the home screen of a tablet is another one than that of a phone: each has its own.

// model is a simulated iPhone, or iPad.
type model struct {
	// name is what Xcode calls it. Empty: the plain iPhone with the highest number.
	name string
	// kind makes one where Xcode has not made it itself.
	kind string
	// points are what an app sees of its glass, and picture is what we send of it: whole blocks of 16, as close to its form as they get.
	points, picture [2]int
	places          int // icons on a page of its home screen
	tablet          bool
}

const usualSize = "normal"

var models = map[string]model{
	"small":   {name: "iPhone SE (3rd generation)", kind: "iPhone-SE-3rd-generation", points: [2]int{375, 667}, picture: [2]int{736, 1312}, places: 24},
	usualSize: {points: [2]int{402, 874}, picture: [2]int{800, longestSide}, places: 24},
	"large":   {name: "iPhone 17 Pro Max", kind: "iPhone-17-Pro-Max", points: [2]int{440, 956}, picture: [2]int{800, longestSide}, places: 24},
	"tablet":  {name: "iPad (A16)", kind: "iPad-A16", points: [2]int{820, 1180}, picture: [2]int{1200, 1728}, places: 30, tablet: true},
}

// modelOf is the one of this word. A phone that is locked to its app has the usual one: which parts of its glass are closed (edge.go) is measured
// for that alone. So has one with no word, or with one of a later day.
func modelOf(size string, whole bool) model {
	if m, there := models[size]; there && whole {
		return m
	}
	return models[usualSize]
}

// scale is how many points of the picture one point of the phone has. The blocks make it a little different across and along.
func (m model) scale() float64 {
	return math.Sqrt(float64(m.picture[0]*m.picture[1]) / float64(m.points[0]*m.points[1]))
}

// tells the page which form this phone has, before its first picture.
func (d *demo) tells(m model) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.device.Scale = m.scale()
	// The usual codec. The first picture brings the real one.
	d.form = wire.Form{Width: m.picture[0], Height: m.picture[1], Codec: "avc1.42e028"}
}

// takes finds the phone of the model, or makes it. A Mac that has no such one opens the usual one: its owner has all that is on it all the same, and
// the page says in one sentence that it is another size.
func (p *phone) takes(ctx context.Context, list string) (simulated, error) {
	usual, err := choose(list, "")
	if err != nil || p.model.name == "" {
		return usual, err
	}
	if its, err := choose(list, p.model.name); err == nil && its.iOS == usual.iOS {
		return its, nil
	}
	from := time.Now()
	made, err := simctl(ctx, 2*time.Minute, "create", p.model.name, "com.apple.CoreSimulator.SimDeviceType."+p.model.kind, usual.iOS)
	if err == nil {
		if list, err = simctl(ctx, 5*time.Minute, "list", "devices", "available", "--json"); err == nil {
			var its simulated
			if its, err = choose(list, p.model.name); err == nil {
				p.log("the %s %s is made: %.1f s", its.Name, strings.TrimSpace(made), time.Since(from).Seconds())
				return its, nil
			}
		}
	}
	if ctx.Err() != nil {
		return usual, ctx.Err()
	}
	p.log("this Mac has no %s, so it is the %s: %v", p.model.name, usual.Name, err)
	p.model = models[usualSize]
	return usual, nil
}

// homeOf is the name under which the home screen of a phone is kept, and that of a tablet. Each of the two goes along with the other one, and a
// program that knows only the first carries the second as it came.
var homeOf = map[bool]string{false: "home-screen", true: "home-screen-tablet"}

// ofTablet stands in the head of a phone that was a tablet when it was saved.
const ofTablet = "tablet"

// own is what belongs to this phone itself.
func (b *belongings) own() []keep.Named {
	all := slices.Clone(keep.Own)
	for i := range all {
		if all[i].Name == homeOf[false] {
			all[i].Name = homeOf[b.tablet]
		}
	}
	return all
}

// grid says of a phone that is saved now whether it is a tablet. A locked one has no home screen, so what came stays right.
func (b *belongings) grid() string {
	switch {
	case b.whole == nil:
		return b.head.Grid
	case b.tablet:
		return ofTablet
	}
	return ""
}

// hadHome says whether the data that came has a home screen for this kind, and whether that was the one which its owner saw last.
func (b *belongings) hadHome() (has, last bool) {
	return b.file != "" && slices.Contains(b.head.Own, homeOf[b.tablet]), b.tablet == (b.head.Grid == ofTablet)
}
