package builds

import "time"

// SetTouchEvery changes touchEvery for a test and returns what restores it.
func SetTouchEvery(d time.Duration) func() {
	old := touchEvery
	touchEvery = d
	return func() { touchEvery = old }
}
