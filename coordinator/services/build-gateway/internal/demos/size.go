package demos

import (
	"slices"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
)

// Size is how large a phone in the browser is. Whoever makes one chooses between four words, and never between models. The order says the
// word (DEMO_SIZE), and the program of the device knows the form behind it: docs/contracts/demo-v1/sizes.json has both.
type Size string

// The sizes, the smallest first. Small is what every phone was before there was a choice.
const (
	Small  Size = "small"
	Normal Size = "normal"
	Large  Size = "large"
	Tablet Size = "tablet"
)

// Sizes are those of each platform that has a choice. An iPhone has one form.
var Sizes = map[string][]Size{builds.PlatformAndroid: {Small, Normal, Large, Tablet}}

var (
	ErrSize    = &Refusal{"wrong_size", "the size of a phone is small, normal, large or tablet"}
	ErrOneSize = &Refusal{"one_size", "only a phone with Android has a choice of sizes; leave the size out"}
)

// SizeOf is the size of a phone whose maker says this. Empty is the usual one, and on a platform without a choice nothing.
func SizeOf(platform string, said Size) (Size, error) {
	all := Sizes[platform]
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

// On is what a table says of the size of a phone, as far as its platform has a choice.
func (s Size) On(platform string) Size {
	if Sizes[platform] == nil {
		return ""
	}
	return s
}
