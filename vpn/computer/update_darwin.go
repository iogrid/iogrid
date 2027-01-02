package computer

import (
	_ "embed"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

var _ renewed = (*mac)(nil)

// The menu runs this script as the system, so it comes out of this program, which codesign has seen. It is the one of the
// package, installer/macos/vpn/uninstall, and a copy because go:embed takes no file from outside the module.
//
//go:embed uninstall
var removes string

// Removal is the script that takes the VPN and the app off a Mac.
func Removal() string { return removes }

// newUpdates: this service takes the next versions by itself.
func newUpdates(folder string) *updates {
	often, err := time.ParseDuration(pace)
	if err != nil || often <= 0 {
		often = day
	}
	var keys []string
	for _, key := range []string{signer, nextSigner} {
		if _, isOne := keyOf(key); isOne {
			keys = append(keys, key)
		}
	}
	m := &mac{}
	return &updates{
		keys: keys, team: team, from: versions, pace: often, web: newWeb(), folder: filepath.Join(folder, "update"), free: freeAt, kit: kit,
		places: spots{program: program, plist: plist, describes: description, uninstall: filepath.Join(Folder, "uninstall"), removes: removes,
			app: "/Applications/iogridd.app", whole: "/Library/LaunchDaemons/org.iogrid.update.plist",
			daemon: "/Library/Application Support/iogrid/run/iogridd.sock"},
		showApp: func() { m.showApp() },
	}
}

// NewWhole gets the package of the whole ioGrid of this version into a folder below that one, which belongs to the system
// alone.
func NewWhole(own, folder string) *Whole { return &Whole{newUpdates(folder), own} }

func freeAt(folder string) (uint64, error) {
	var disk unix.Statfs_t
	err := unix.Statfs(folder, &disk)
	return disk.Bavail * uint64(disk.Bsize), err
}

// showApp: the app that runs is still the one of before. Somebody who has ended it does not get it back.
func (m *mac) showApp() {
	target := "gui/" + m.sits() + "/io.iogrid.statusbar"
	if said, _ := output("", "/bin/launchctl", "print", target); strings.Contains(said, "state = running") {
		_ = run("", "/bin/launchctl", "kickstart", "-k", target)
	}
}

// Guard is for the service alone: it decides whether the next version works, and the service of before tells it which.
func Guard(in io.Reader, parent string) error {
	process, err := strconv.Atoi(parent)
	if err != nil || process != os.Getppid() {
		return errors.New("this is for the service alone")
	}
	return watch(in, process, Client{Socket}, program, trust, steady, proven)
}
