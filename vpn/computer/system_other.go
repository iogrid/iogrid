//go:build !darwin

package computer

import "io"

// Not on this system yet: what it needs is an implementation of system, and how its services are installed.

// Folder keeps the number of this computer.
const Folder = ""

func thisSystem(string) (system, error) { return nil, errNotYet }
func newUpdates(string) *updates        { return nil }

// Install and Uninstall make this program a service of the system, and take it away again. Guard is for the service alone.
func Install() error                { return errNotYet }
func Uninstall(bool) error          { return errNotYet }
func Guard(io.Reader, string) error { return errNotYet }
