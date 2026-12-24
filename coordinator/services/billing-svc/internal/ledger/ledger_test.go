package ledger

import (
	"math"
	"testing"
	"time"
)

func TestStartedMinutes(t *testing.T) {
	for d, want := range map[time.Duration]int{
		0: 0, 1: 1, time.Minute: 1, time.Minute + 1: 2, math.MaxInt64: 153722868,
	} {
		if n := StartedMinutes(d); n != want {
			t.Errorf("%d minutes began in %s, want %d", n, d, want)
		}
	}
}
