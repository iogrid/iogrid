package install

import "time"

// Idle reports whether the replica makes no file.
func (s *Service) Idle() bool { return len(s.places) == 0 }

// SetTouchEvery changes touchEvery for a test and returns what restores it.
func SetTouchEvery(d time.Duration) func() {
	old := touchEvery
	touchEvery = d
	return func() { touchEvery = old }
}
