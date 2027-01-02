package account

import (
	"errors"
	"net"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

const system = "Windows"

// fileOf is the session of this person, in the folder of theirs that stays on this computer.
func fileOf() (string, error) {
	local, err := windows.KnownFolderPath(windows.FOLDERID_LocalAppData, 0)
	return filepath.Join(local, "ioGrid VPN", "session"), err
}

func tryLock(f *os.File) (isMine bool, err error) {
	err = windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &windows.Overlapped{})
	if errors.Is(err, windows.ERROR_LOCK_VIOLATION) || errors.Is(err, windows.ERROR_IO_PENDING) {
		return false, nil
	}
	return err == nil, err
}

// unlock does not leave it to the end of the file: Windows may take its time with that.
func unlock(f *os.File) {
	_ = windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, &windows.Overlapped{})
	_ = f.Close()
}

// isRefusal: there is a network, and nobody listens there.
func isRefusal(way *net.OpError) bool { return errors.Is(way, windows.WSAECONNREFUSED) }
