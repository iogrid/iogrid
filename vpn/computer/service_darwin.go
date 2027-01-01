package computer

import (
	"errors"
	"os"
	"path/filepath"
	"time"
)

const (
	// command is what people and menus call. The system starts the other one: on many Macs /usr/local/bin belongs to a
	// person (Homebrew), and what they can change must not run as the system.
	command = "/usr/local/bin/iogrid-vpn"
	program = Program
	job     = "io.iogrid.vpn"
	plist   = "/Library/LaunchDaemons/" + job + ".plist"
	journal = "/var/log/iogrid-vpn.log"
	// Program is what an administrator calls to take the service away.
	Program = "/Library/PrivilegedHelperTools/io.iogrid.vpn"
	// Socket is where the service listens. docs/contracts/vpn-computer-v1.md says what is spoken there.
	Socket = "/var/run/iogrid-vpn.sock"
	// Folder keeps the number of this computer.
	Folder = "/Library/Application Support/iogrid-vpn"
)

const description = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key><string>` + job + `</string>
	<key>ProgramArguments</key><array><string>` + program + `</string><string>serve</string></array>
	<key>RunAtLoad</key><true/>
	<key>KeepAlive</key><true/>
	<key>ThrottleInterval</key><integer>1</integer>
	<key>ProcessType</key><string>Interactive</string>
	<key>StandardErrorPath</key><string>` + journal + `</string>
</dict>
</plist>
`

// Install makes this program a service of the system and starts it. Over an older one it is an update.
func Install() error {
	if os.Geteuid() != 0 {
		return errNotRoot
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
	if err := errors.Join(os.MkdirAll(filepath.Dir(command), 0o755), removed(command), os.Symlink(program, command)); err != nil {
		return err
	}
	if err := os.WriteFile(plist, []byte(description), 0o644); err != nil {
		return err
	}
	if err := stop(); err != nil {
		return err
	}
	return run("", "/bin/launchctl", "bootstrap", "system", plist)
}

// Uninstall leaves only the number of this computer behind, in a file for the system alone. Who forgets it loses what is
// left of a paid month.
func Uninstall(forget bool) error {
	if os.Geteuid() != 0 {
		return errNotRoot
	}
	if err := stop(); err != nil {
		return err
	}
	// It has put everything back when it ended. If it could not, this does.
	s, err := thisSystem(Folder)
	if err == nil {
		err = s.release()
	}
	err = errors.Join(err, removed(plist), removed(command), removed(program), removed(Socket), removed(journal))
	if forget {
		return errors.Join(err, os.RemoveAll(Folder))
	}
	return errors.Join(err, rest(Folder))
}

// stop waits until the service has ended.
func stop() error {
	target := "system/" + job
	if run("", "/bin/launchctl", "print", target) != nil {
		return nil // there is none
	}
	err := run("", "/bin/launchctl", "bootout", target)
	for range 100 {
		if run("", "/bin/launchctl", "print", target) != nil {
			return nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	return errors.Join(errors.New("the service does not end"), err)
}
