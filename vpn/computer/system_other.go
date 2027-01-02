//go:build !darwin && !linux && !windows

package computer

// Not on this system yet: what it needs is an implementation of system, and how its services are installed.

// Folder keeps the number of this computer. The service listens at Socket, and an administrator takes it away with Program.
const (
	Folder  = ""
	Socket  = ""
	Program = "iogrid-vpn"
)

func thisSystem(string) (system, error) { return nil, errNotYet }

// Install and Uninstall make this program a service of the system, and take it away again.
func Install() error               { return errNotYet }
func Uninstall(bool, func()) error { return errNotYet }
