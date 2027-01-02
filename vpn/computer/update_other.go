//go:build !darwin

package computer

import "io"

// A Linux gets the versions from its package manager. On Windows a person installs them: nothing there takes them by itself yet.
func newUpdates(string) *updates { return nil }

// Guard is for a service that takes its next version by itself.
func Guard(io.Reader, string) error { return errNotYet }
