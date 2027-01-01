//go:build !darwin && !windows

package computer

// Not on this system yet: what it needs is an implementation of system, and how its services are installed.

// Folder keeps the number of this computer.
const Folder = ""

func thisSystem(string) (system, error) { return nil, errNotYet }

// Install and Uninstall make this program a service of the system, and take it away again.
func Install() error       { return errNotYet }
func Uninstall(bool) error { return errNotYet }
