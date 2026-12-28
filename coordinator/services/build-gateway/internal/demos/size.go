package demos

import (
	"slices"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
)

// Size is how large a phone in the browser is. Whoever makes one chooses between four words, and never between models. The order says the
// word (DEMO_SIZE), and the program of the device knows the form behind it: docs/contracts/demo-v1/sizes.json has both.
type Size string

// The sizes, the smallest first.
const (
	Small  Size = "small"
	Normal Size = "normal"
	Large  Size = "large"
	Tablet Size = "tablet"
)

// Sizes are those that a phone of its owner can have, for each platform. The tablet of an iPhone is an iPad.
var Sizes = map[string][]Size{
	builds.PlatformAndroid: {Small, Normal, Large, Tablet},
	builds.PlatformIOS:     {Small, Normal, Large, Tablet},
}

// SizesOfLinks are those of a phone behind a link that shows one app, where there is a choice. An iPhone is locked to that app, and which parts
// of the glass are closed for that is measured for the normal one only.
var SizesOfLinks = map[string][]Size{builds.PlatformAndroid: Sizes[builds.PlatformAndroid]}

var (
	ErrSize    = &Refusal{"wrong_size", "the size of a phone is small, normal, large or tablet"}
	ErrOneSize = &Refusal{"one_size", "an iPhone behind a link has one size; leave the size out"}
)

// SizeOf is the size of a phone whose owner says this. Empty is the usual one.
func SizeOf(platform string, said Size) (Size, error) { return sizeIn(Sizes, platform, said) }

// sizeIn is the size out of those that there are. Where there is no choice it is nothing.
func sizeIn(sizes map[string][]Size, platform string, said Size) (Size, error) {
	all := sizes[platform]
	switch {
	case all == nil && said != "":
		return "", ErrOneSize
	case all == nil:
		return "", nil
	case said == "":
		return Normal, nil
	case !slices.Contains(all, said):
		return "", ErrSize
	}
	return said, nil
}

// On is what a row of a phone or of its opening means. sized: whoever wrote it knew that there is a choice on this platform. All iPhones before
// that were normal, and their rows say small, which every row said, or nothing. A pod of the release before still writes such rows during the
// roll-out. An Android phone from before there was a choice was small, as its row says.
func (s Size) On(platform string, sized bool) Size {
	if platform == builds.PlatformIOS && !sized {
		return Normal
	}
	return s
}

// OfLink is what the row of a link says to its maker.
func (s Size) OfLink(platform string) Size {
	if SizesOfLinks[platform] == nil {
		return ""
	}
	return s
}
