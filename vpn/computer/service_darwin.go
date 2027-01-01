package computer

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"
)

const (
	// command is what people and menus call. The system starts the other one: on many Macs /usr/local/bin belongs to a
	// person (Homebrew), and what they can change must not run as the system.
	command = "/usr/local/bin/iogrid-vpn"
	program = "/Library/PrivilegedHelperTools/io.iogrid.vpn"
	job     = "io.iogrid.vpn"
	plist   = "/Library/LaunchDaemons/" + job + ".plist"
	journal = "/var/log/iogrid-vpn.log"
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

var errNotRoot = errors.New("only an administrator can do that: sudo iogrid-vpn ...")

// Install makes this program a service of the system and starts it. Over an older one it is an update. When the new one
// does not run, the network is as it is without a VPN.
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
	// A version that has come by itself may just be taking over. Whatever somebody installs is the one that counts.
	if err := os.RemoveAll(newUpdates(Folder).folder); err != nil {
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
	if err = stop(); err == nil {
		err = start()
	}
	if err == nil {
		return nil
	}
	// The old one may have died with its rules still in the firewall, and then this computer has no internet.
	if no := putBack(); no != nil {
		return errors.Join(err, no, errors.New("the network is not as it was. Restart the computer"))
	}
	return errors.Join(err, errors.New("this computer is on its own connection"))
}

// putBack does what the service does when it ends, for one that could not.
func putBack() error {
	s, err := thisSystem(Folder)
	if err != nil {
		return err
	}
	return s.release()
}

// Uninstall leaves only the number of this computer behind, in a file for the system alone. Who forgets it too loses what
// is left of a paid month.
func Uninstall(forget bool) error {
	if os.Geteuid() != 0 {
		return errNotRoot
	}
	if err := stop(); err != nil {
		return errors.Join(err, putBack())
	}
	if err := putBack(); err != nil {
		// The rules of the firewall may still stand, and without this program nobody would take them away. The service goes
		// on trying.
		return errors.Join(errors.New("the network is not as it was yet, so the VPN stays on this computer, switched off; try again"), err, switchedOff(Folder), start())
	}
	err := errors.Join(removed(plist), removed(command), removed(program), removed(Socket), removed(journal), os.RemoveAll(newUpdates(Folder).folder))
	if forget {
		return errors.Join(err, os.RemoveAll(Folder))
	}
	return errors.Join(err, rest(Folder))
}

// start has to ask more than once: for a moment after the end of a service macOS may refuse to start it again.
func start() (err error) {
	for range 10 {
		if err = run("", "/bin/launchctl", "bootstrap", "system", plist); err == nil {
			return nil
		}
		time.Sleep(500 * time.Millisecond)
	}
	return err
}

// stop waits until the service has ended. After 20 seconds macOS ends one that does not end by itself.
func stop() error {
	target := "system/" + job
	if run("", "/bin/launchctl", "print", target) != nil {
		return nil // there is none
	}
	err := run("", "/bin/launchctl", "bootout", target)
	for range 150 {
		if run("", "/bin/launchctl", "print", target) != nil {
			return nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	return errors.Join(errors.New("the service does not end"), err)
}

func removed(file string) error {
	if err := os.Remove(file); !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// copyTo puts a program there in one step: the old one may be running.
func copyTo(to, from string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		return err
	}
	out, err := os.CreateTemp(filepath.Dir(to), ".new-*")
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	if err = errors.Join(err, out.Chmod(0o755), out.Close()); err == nil {
		err = os.Rename(out.Name(), to)
	}
	if err != nil {
		return errors.Join(err, os.Remove(out.Name()))
	}
	return nil
}
