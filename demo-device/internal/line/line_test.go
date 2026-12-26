package line

import (
	"testing"
	"time"
)

// The pauses grow while nobody answers, and are short again when somebody does: the next break is another one.
func TestPause(t *testing.T) {
	l := New("", "", 0)
	took := func() time.Duration {
		from := time.Now()
		l.Pause(t.Context())
		return time.Since(from)
	}
	if first := took(); first > firstPause+100*time.Millisecond {
		t.Errorf("the first one: %s", first)
	}
	l.tries = 9
	if long := took(); long < longestPause/2 {
		t.Errorf("a late one: %s", long)
	}
	l.Heard()
	if short := took(); short > firstPause+100*time.Millisecond {
		t.Errorf("after an answer: %s", short)
	}
}
