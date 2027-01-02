package app

import (
	"image"
	"image/color"
	"math"

	"github.com/iogrid/iogrid/vpn/computer"
)

// Sign is what stands beside the clock. It says what the service says, as the one of the Mac does
// (installer/macos/statusbar, VPN.swift).
type Sign struct {
	Words string
	shape shape
}

type shape int

const (
	empty shape = iota
	full
	going
	bare
)

// SignOf is the sign for an answer of the service; nil where there is none.
func SignOf(s *computer.Status) Sign {
	switch {
	case s != nil && s.Other == computer.Uses:
		return Sign{"ioGrid VPN: somebody else uses it now", empty}
	case s != nil && s.State == computer.On:
		return Sign{"ioGrid VPN: on", full}
	case s != nil && s.State == computer.Connecting && s.Since != "":
		// It has lost its way: whoever has no internet then sees here why.
		return Sign{"ioGrid VPN: connecting again. Until then nothing leaves your computer", going}
	case s != nil && s.State == computer.Connecting && s.Reason != "":
		return Sign{"ioGrid VPN: not protected now", bare}
	case s != nil && s.State == computer.Connecting:
		return Sign{"ioGrid VPN: connecting", going}
	}
	return Sign{"ioGrid VPN: off", empty}
}

// Each of them can be told from a white ground and from a black one: nobody says which one the bar has.
var (
	blue   = color.NRGBA{0x1E, 0x84, 0xEE, 0xFF}
	grey   = color.NRGBA{0x7C, 0x85, 0x98, 0xFF}
	orange = color.NRGBA{0xDD, 0x6B, 0x00, 0xFF}
	white  = color.NRGBA{0xFF, 0xFF, 0xFF, 0xFF}
)

type dot struct{ x, y float64 }

// A flash that lies, in a square of 24.
var flash = []dot{{3.2, 10.2}, {13.2, 5.8}, {12.9, 11.1}, {20.8, 13.8}, {10.8, 18.2}, {11.1, 12.9}}

// Picture is the sign as a square of so many pixels.
func (s Sign) Picture(size int) *image.NRGBA {
	const fine = 6 // so many looks in each direction for one pixel
	p := image.NewNRGBA(image.Rect(0, 0, size, size))
	for y := range size {
		for x := range size {
			var c color.NRGBA
			hits := 0
			for i := range fine * fine {
				at := dot{24 * (float64(x) + (float64(i%fine)+0.5)/fine) / float64(size), 24 * (float64(y) + (float64(i/fine)+0.5)/fine) / float64(size)}
				if one := s.at(at); one.A != 0 {
					hits++
					if hits == 1 || one == white {
						c = one
					}
				}
			}
			c.A = uint8(255 * hits / (fine * fine))
			p.SetNRGBA(x, y, c)
		}
	}
	return p
}

// at is the colour of one dot, or none.
func (s Sign) at(p dot) color.NRGBA {
	away := math.Hypot(p.x-12, p.y-12)
	ring := away < 11.4 && away > 9.6
	switch s.shape {
	case full:
		if within(p, flash) {
			return white
		}
		if away < 11.4 {
			return blue
		}
	case going:
		if ring || math.Hypot(math.Abs(p.x-12)-4.6, p.y-12) < 1.5 || away < 1.5 {
			return blue
		}
	case bare:
		if ring || math.Abs(p.x-12) < 1.1 && p.y > 6 && p.y < 13.4 || math.Hypot(p.x-12, p.y-16.6) < 1.4 {
			return orange
		}
	default:
		if ring || within(p, flash) && away < 9 {
			return grey
		}
	}
	return color.NRGBA{}
}

// within counts how often a line to the right crosses the edge.
func within(p dot, edge []dot) bool {
	in := false
	for i, a := range edge {
		b := edge[(i+1)%len(edge)]
		if (a.y > p.y) != (b.y > p.y) && p.x < a.x+(b.x-a.x)*(p.y-a.y)/(b.y-a.y) {
			in = !in
		}
	}
	return in
}
