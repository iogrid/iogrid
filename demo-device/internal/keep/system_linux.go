package keep

import (
	"io/fs"
	"os"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// carried: the attributes that Android gives to its files, and those that a program may give to its own. Not the one that makes a program
// stronger (security.capability): nothing in /data has it.
func carried(name string) bool {
	return strings.HasPrefix(name, "user.") || strings.HasPrefix(name, "security.se") || name == "security.restorecon_last" ||
		strings.HasPrefix(name, "system.posix_acl_")
}

// changed is when anything about a file was changed last. No program can say another time than now.
func changed(info fs.FileInfo) time.Time {
	at := info.Sys().(*syscall.Stat_t).Ctim
	return time.Unix(at.Unix())
}

// tells: when a program writes into a file that it has in its memory, the file counts as changed, once after each settle.
var tells = true // not so in tests

// settle has all written that waits in memory for the disk below a folder. What a program writes from then on into a file that it has in
// its memory counts as a change of that file again.
func settle(folder string) error {
	f, err := os.Open(folder)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	return unix.Syncfs(int(f.Fd()))
}
