package server

import "time"

// SetIdleLimit changes idleLimit for a test and returns what restores it.
func SetIdleLimit(d time.Duration) func() {
	old := idleLimit
	idleLimit = d
	return func() { idleLimit = old }
}

// SetPerAddress is the same for perAddress.
func SetPerAddress(n int) func() {
	old := perAddress
	perAddress = n
	return func() { perAddress = old }
}
