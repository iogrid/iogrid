package install

import (
	"bytes"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"
)

// The numbers of ADR 0005: a store of 5000 MB, 100 MB for each maker for sure, 1500 MB above
// that for all of them together, and 1000 MB at most for one.
func TestRoom(t *testing.T) {
	makers := func(n int, mb int64) []int64 { return slices.Repeat([]int64{mb}, n) }
	for what, c := range map[string]struct {
		mine   int64 // with the new file, in MB, as all below
		others []int64
		all    int64
		want   error
		warns  bool
	}{
		"the first one":                           {mine: 1000, all: 1000},
		"above what one may have":                 {mine: 1001, all: 1001, want: ErrTooMuchStored},
		"the common part is used up exactly":      {mine: 700, others: []int64{1000}, all: 1700},
		"one more":                                {mine: 701, others: []int64{1000}, all: 1701, want: ErrStoreFull, warns: true},
		"the sure part, when all others are full": {mine: 100, others: []int64{1000, 700}, all: 5000},
		"the sure part, when the store is full":   {mine: 100, others: []int64{1000, 1000, 1000}, all: 6000},
		"above it, when the store is full":        {mine: 101, all: 5001, want: ErrStoreFull, warns: true},
		"what others have for sure is not common": {mine: 1000, others: makers(7, 100), all: 1700},
		"the sure parts are nearly used up":       {mine: 100, others: makers(8, 100), all: 900, warns: true},
		"many with little are not":                {mine: 10, others: makers(70, 10), all: 710},
		"and nobody is refused then":              {mine: 100, others: makers(40, 100), all: 4100, warns: true},
	} {
		var log bytes.Buffer
		s := New(Options{Logger: slog.New(slog.NewJSONHandler(&log, nil))})
		u := Usage{Customer: c.mine << 20, All: c.all << 20}
		for _, n := range c.others {
			u.Others = append(u.Others, n<<20)
		}
		if got := s.room(u); !errors.Is(got, c.want) || c.want == nil && got != nil {
			t.Errorf("%s: %v, want %v", what, got, c.want)
		}
		if warned := strings.Contains(log.String(), `"level":"WARN"`); warned != c.warns {
			t.Errorf("%s: warned %t: %s", what, warned, log.String())
		}
	}
}
