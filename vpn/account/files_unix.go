//go:build !windows

package account

import (
	"errors"
	"net"
	"os"
	"os/user"
	"path/filepath"

	"golang.org/x/sys/unix"
)

const system = "Linux"

// fileOf is the session of this person. With sudo the variables may still be those of somebody else.
func fileOf() (string, error) {
	if folder := os.Getenv("XDG_STATE_HOME"); filepath.IsAbs(folder) && os.Geteuid() != 0 {
		return filepath.Join(folder, "iogrid-vpn", "session"), nil
	}
	home, err := os.UserHomeDir()
	if os.Geteuid() == 0 {
		var root *user.User
		if root, err = user.LookupId("0"); err == nil {
			home = root.HomeDir
		}
	}
	return filepath.Join(home, ".local", "state", "iogrid-vpn", "session"), err
}

func tryLock(f *os.File) (isMine bool, err error) {
	err = unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
	if errors.Is(err, unix.EWOULDBLOCK) || errors.Is(err, unix.EINTR) {
		return false, nil
	}
	return err == nil, err
}

func unlock(f *os.File) { _ = f.Close() }

// isBusy: here a file can be replaced while somebody reads it.
func isBusy(error) bool { return false }

// isRefusal: there is a network, and nobody listens there.
func isRefusal(way *net.OpError) bool { return errors.Is(way, unix.ECONNREFUSED) }
