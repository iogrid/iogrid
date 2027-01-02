//go:build !darwin

package computer

import "io"

// A Linux gets the versions from its package manager. Windows has no service yet.
func newUpdates(string) *updates { return nil }

// Guard is for a service that takes its next version by itself.
func Guard(io.Reader, string) error { return errNotYet }
