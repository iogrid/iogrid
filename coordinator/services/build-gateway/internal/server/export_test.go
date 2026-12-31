package server

import "time"

// SetIdleLimit changes idleLimit for a test and returns what restores it.
func SetIdleLimit(d time.Duration) func() {
	old := idleLimit
	idleLimit = d
	return func() { idleLimit = old }
}

// SetKeyAgain is the same for keyAgain.
func SetKeyAgain(d time.Duration) func() {
	old := keyAgain
	keyAgain = d
	return func() { keyAgain = old }
}

// SetPerSecret is the same for perSecret.
func SetPerSecret(n int) func() {
	old := perSecret
	perSecret = n
	return func() { perSecret = old }
}
