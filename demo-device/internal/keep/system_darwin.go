package keep

import (
	"io/fs"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// carried: what an app may have given to its files. Not what macOS notes there about this Mac.
func carried(name string) bool {
	switch name {
	case "com.apple.provenance", "com.apple.quarantine", "com.apple.macl", "com.apple.rootless", "com.apple.ResourceFork", "com.apple.decmpfs":
		return false
	}
	return true
}

func changed(info fs.FileInfo) time.Time {
	at := info.Sys().(*syscall.Stat_t).Ctimespec
	return time.Unix(at.Unix())
}

func settle(string) error { return unix.Sync() }
