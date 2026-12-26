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

// What nobody could use is not charged. The one minute that each run costs stays.
func TestMinutesOfARun(t *testing.T) {
	for _, c := range []struct {
		ran, idle      time.Duration
		reserved, want int
	}{
		{0, 0, 10, 1}, {time.Minute, 0, 10, 1}, {time.Minute + 1, 0, 10, 2}, {time.Hour, 0, 10, 10},
		{12 * time.Minute, 7 * time.Minute, 20, 5}, {12*time.Minute + 1, 7 * time.Minute, 20, 6}, {time.Hour, 40 * time.Minute, 10, 10},
		{time.Hour, time.Hour, 10, 1},
	} {
		r := Run{Started: time.Unix(1_000_000, 0), Finished: time.Unix(1_000_000, 0).Add(c.ran), Idle: c.idle}
		if n := r.minutes(c.reserved); n != c.want {
			t.Errorf("%s with %s without use, %d reserved: %d minutes, want %d", c.ran, c.idle, c.reserved, n, c.want)
		}
	}
}
