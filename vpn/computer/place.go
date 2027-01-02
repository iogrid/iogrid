package computer

import (
	"bufio"
	"math"
	"os"
	"slices"
	"strconv"
	"strings"
)

// Place is where one can go out: its name between programs, like "de-frankfurt", and how many computers are on there.
type Place struct {
	ID        string `json:"id"`
	Computers int    `json:"computers"`
}

// Places is the list to choose from.
type Places struct {
	Places []Place `json:"places"`
}

var written = map[string]string{"br-sao-paulo": "São Paulo", "ca-montreal": "Montréal", "mx-queretaro": "Querétaro"}

// Name is what a place is called for people: "Frankfurt, DE".
func Name(id string) string {
	country, rest, _ := strings.Cut(id, "-")
	city := written[id]
	if city == "" {
		words := strings.Split(rest, "-")
		for i, w := range words {
			if w != "" {
				words[i] = strings.ToUpper(w[:1]) + w[1:]
			}
		}
		city = strings.Join(words, " ")
	}
	if city == "" {
		return strings.ToUpper(country)
	}
	return city + ", " + strings.ToUpper(country)
}

type point struct{ north, east float64 }

// hubs are the large crossings of the internet, with where they are (mobile/iphone/Shared/Place.swift has the same).
// Every other place is somebody's own choice.
var hubs = []struct {
	id string
	at point
}{
	{"de-frankfurt", point{50.1, 8.7}}, {"gb-london", point{51.5, -0.1}}, {"fr-paris", point{48.9, 2.4}}, {"it-milan", point{45.5, 9.2}},
	{"se-stockholm", point{59.3, 18.1}}, {"us-virginia", point{39.0, -77.5}}, {"us-california", point{37.4, -121.9}},
	{"sg-singapore", point{1.35, 103.8}}, {"jp-tokyo", point{35.7, 139.7}}, {"au-sydney", point{-33.9, 151.2}},
	{"br-sao-paulo", point{-23.6, -46.6}}, {"za-cape-town", point{-33.9, 18.4}},
}

func list(there map[string]int) Places {
	all := Places{Places: []Place{}}
	for id, n := range there {
		all.Places = append(all.Places, Place{id, n})
	}
	slices.SortFunc(all.Places, func(a, b Place) int { return strings.Compare(a.ID, b.ID) })
	return all
}

// nearest is the place for somebody who has not chosen: the nearest hub that is there, else any place. The computer is
// never asked where it is; its time zone is enough.
func nearest(there map[string]int, zone func() (name, file string)) (place string) {
	here, isKnown := whereIs(zone())
	least := math.Inf(1)
	for i, h := range hubs {
		far := float64(i) // without a zone their order counts
		if isKnown {
			far = here.to(h.at)
		}
		if there[h.id] > 0 && far < least {
			least, place = far, h.id
		}
	}
	if all := list(there).Places; place == "" && len(all) > 0 {
		return all[0].ID
	}
	return place
}

// to is the way over the ground, as a part of half the way around the earth.
func (a point) to(b point) float64 {
	r := func(degrees float64) float64 { return degrees * math.Pi / 180 }
	c := math.Sin(r(a.north))*math.Sin(r(b.north)) + math.Cos(r(a.north))*math.Cos(r(b.north))*math.Cos(r(b.east-a.east))
	return math.Acos(min(1, max(-1, c)))
}

// Here is roughly where this computer is, in degrees.
func Here() (north, east float64, isKnown bool) {
	s, err := thisSystem(Folder)
	if err != nil {
		return 0, 0, false
	}
	p, isKnown := whereIs(s.zone())
	return p.north, p.east, isKnown
}

// whereIs looks a time zone up in zone.tab, which every Unix has: "CH	+4723+00832	Europe/Zurich".
func whereIs(zone, file string) (point, bool) {
	if zone == "" {
		return point{}, false
	}
	f, err := os.Open(file)
	if err != nil {
		return point{}, false
	}
	defer func() { _ = f.Close() }()
	for lines := bufio.NewScanner(f); lines.Scan(); {
		parts := strings.Split(lines.Text(), "\t")
		if len(parts) < 3 || parts[2] != zone {
			continue
		}
		at := parts[1]
		cut := strings.LastIndexAny(at, "+-")
		if cut < 1 {
			break
		}
		north, ok := degrees(at[:cut], 2)
		east, ok2 := degrees(at[cut:], 3)
		return point{north, east}, ok && ok2
	}
	return point{}, false
}

// degrees reads "+4723" or "-0235030": degrees of so many digits, minutes, and sometimes seconds.
func degrees(text string, digits int) (float64, bool) {
	if len(text) < 1+digits+2 {
		return 0, false
	}
	whole, err := strconv.Atoi(text[1 : 1+digits])
	minutes, err2 := strconv.Atoi(text[1+digits : 3+digits])
	value := float64(whole) + float64(minutes)/60
	if text[0] == '-' {
		value = -value
	}
	return value, err == nil && err2 == nil
}
