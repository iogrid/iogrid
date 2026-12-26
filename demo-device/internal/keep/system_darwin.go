package keep

import (
	"io/fs"
	"syscall"
	"time"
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

// tells: a program can write into a file that it has in its memory, and macOS changes the time of the file only when it writes that down
// later. Some apps keep their settings so. So what looks unchanged is compared: reading it goes through the same memory.
var tells = false

func settle(string) error { return nil }
