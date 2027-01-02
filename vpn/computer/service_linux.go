package computer

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const (
	// Program is what an administrator calls to take the service away.
	Program = "iogrid-vpn"
	// Socket is where the service listens. docs/contracts/vpn-computer-v1.md says what is spoken there.
	Socket = "/run/iogrid-vpn/iogrid-vpn.sock"
	// Folder keeps the number of this computer.
	Folder = "/var/lib/iogrid-vpn"

	packaged = "/usr/bin/iogrid-vpn" // from the package (installer/linux)
	program  = "/usr/local/bin/iogrid-vpn"
	unit     = "/etc/systemd/system/iogrid-vpn.service"
	script   = "/etc/init.d/iogrid-vpn"
	journal  = "/var/log/iogrid-vpn.log" // of OpenRC; with systemd it is in the journal
)

// The package has the same two, with its own place of the program in them.
var (
	//go:embed iogrid-vpn.service
	unitText string
	//go:embed iogrid-vpn.openrc
	scriptText string
)

var (
	errPackaged = errors.New(`it came with the package iogrid-vpn of this system, which also brings its updates. To take it away:
  sudo apt remove iogrid-vpn   or   sudo dnf remove iogrid-vpn
It takes this computer out of the account that is signed in here. A month that was paid here before there were accounts stays
for the next time. "apt purge" takes that away as well; after "dnf remove" it is the
folder ` + Folder)
	errNoServices = errors.New("the VPN needs systemd or OpenRC, and this Linux has neither")
)

// starter is what starts the services of this Linux.
type starter struct {
	file, text string
	mode       os.FileMode
	start      [][]string
	stop       [][]string
	after      [][]string // when the file is gone
}

func starterOf() (starter, error) {
	const systemctl, service, update = "/usr/bin/systemctl", "/sbin/rc-service", "/sbin/rc-update"
	switch {
	case isThere("/run/systemd/system"):
		return starter{unit, unitText, 0o644,
			[][]string{{systemctl, "daemon-reload"}, {systemctl, "enable", "iogrid-vpn.service"}, {systemctl, "restart", "iogrid-vpn.service"}},
			[][]string{{systemctl, "disable", "--now", "iogrid-vpn.service"}},
			[][]string{{systemctl, "daemon-reload"}}}, nil
	case isThere("/sbin/openrc-run"):
		return starter{script, scriptText, 0o755,
			[][]string{{update, "add", "iogrid-vpn", "default"}, {service, "iogrid-vpn", "restart"}},
			[][]string{{service, "iogrid-vpn", "stop"}, {update, "delete", "iogrid-vpn", "default"}},
			nil}, nil
	}
	return starter{}, errNoServices
}

// Install makes this program a service of the system and starts it. Over an older one it is an update.
func Install() error {
	if os.Geteuid() != 0 {
		return errNotRoot
	}
	if isThere(packaged) {
		return errPackaged
	}
	s, err := starterOf()
	if err != nil {
		return err
	}
	self, err := os.Executable()
	if err == nil {
		self, err = filepath.EvalSymlinks(self)
	}
	if err != nil {
		return err
	}
	if self != program {
		if err := copyTo(program, self); err != nil {
			return err
		}
	}
	if err := addGroup(); err != nil {
		return err
	}
	if err := os.WriteFile(s.file, []byte(strings.ReplaceAll(s.text, packaged, program)), s.mode); err != nil {
		return err
	}
	return all(s.start)
}

// Uninstall takes the key of this computer away; a sign-in lies with its person (vpn/account). Where a month was paid
// before there were accounts it leaves the number of this computer, in a file for the system alone, and who forgets that
// loses what is left of the month. First is done before anything changes, once it is clear that it goes.
func Uninstall(forget bool, first func()) error {
	if os.Geteuid() != 0 {
		return errNotRoot
	}
	if isThere(packaged) {
		return errPackaged
	}
	s, err := starterOf()
	if err != nil {
		return err
	}
	first()
	if isThere(s.file) {
		if err := all(s.stop); err != nil {
			return err
		}
	}
	// The service has put everything back when it ended. If it could not, this does.
	err = errors.Join(PutBack(!forget), removed(s.file), all(s.after), removed(program), removed(journal),
		removed(Socket), removed(filepath.Dir(Socket))) // OpenRC leaves the place of the socket there
	if forget {
		return errors.Join(err, os.RemoveAll(Folder))
	}
	_ = os.Remove(Folder) // when nothing is in it
	return err
}

// Owner is the account of this system whose key is here, and what this computer is in their account of ioGrid. It is for root,
// and asks the file: the service may have ended.
func Owner() (who, device string) { return ownerIn(Folder) }

func ownerIn(folder string) (who, device string) {
	var m memory
	b, err := os.ReadFile(memoryOf(folder))
	if err != nil || json.Unmarshal(b, &m) != nil || m.Account == nil {
		return "", ""
	}
	return m.Account.For, m.Account.Device
}

func all(commands [][]string) error {
	for _, c := range commands {
		if err := run(c); err != nil {
			return err
		}
	}
	return nil
}

// run has no limit in time: a slow computer needs longer, systemd has limits of its own, and somebody waits who can end it.
func run(command []string) error {
	c := exec.Command(command[0], command[1:]...)
	c.Env = []string{"LC_ALL=C"}
	if said, err := c.CombinedOutput(); err != nil {
		return fmt.Errorf("%s %s: %w: %s", filepath.Base(command[0]), command[1], err, bytes.TrimSpace(said))
	}
	return nil
}

// addGroup makes the group of those who may use the VPN on a computer without a screen. Nobody is in it.
func addGroup() error {
	text, err := os.ReadFile("/etc/group")
	if err != nil {
		return err
	}
	if strings.Contains("\n"+string(text), "\n"+Group+":") {
		return nil
	}
	for _, c := range [][]string{{"/usr/sbin/groupadd", "--system", Group}, {"/usr/sbin/addgroup", "-S", Group}} {
		if isThere(c[0]) {
			return run(c)
		}
	}
	return fmt.Errorf("this Linux has no program that makes the group %s", Group)
}

func isThere(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
