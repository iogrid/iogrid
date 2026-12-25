package server

import "time"

// SetIdleLimit changes idleLimit for a test and returns what restores it.
func SetIdleLimit(d time.Duration) func() {
	old := idleLimit
	idleLimit = d
	return func() { idleLimit = old }
}

// SetPerSecret is the same for perSecret.
func SetPerSecret(n int) func() {
	old := perSecret
	perSecret = n
	return func() { perSecret = old }
}
