package computer

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
	"golang.zx2c4.com/wintun"
)

const service = "iogrid-vpn"

// Only administrators can change something under "Program Files".
var (
	programs = filepath.Join(knownFolder(windows.FOLDERID_ProgramFiles), adapter)
	command  = filepath.Join(programs, "iogrid-vpn.exe")
	library  = filepath.Join(programs, "wintun.dll")
	names    = filepath.Join(programs, "zone.tab")
	// Folder keeps the number of this computer.
	Folder  = filepath.Join(programs, "Data")
	journal = filepath.Join(Folder, "service.log")
)

// packageKey is there while the program belongs to the .msi (installer/windows/vpn).
const packageKey = `SOFTWARE\ioGrid VPN`

// The library of Wintun 0.14.1 for the two kinds of computers, as its makers have signed it. It goes into the system, so no
// other file is taken for it.
var wintuns = map[string]bool{
	"e5da8447dc2c320edc0fc52fa01885c103de8c118481f683643cacc3220dafce": true, // x64
	"f7ba89005544be9d85231a9e0d5f23b2d15b3311667e2dad0debd344918a3f80": true, // arm64
}

var (
	errNotAdministrator = errors.New("only an administrator can do that: right-click on \"Terminal\" or \"Command Prompt\", then \"Run as administrator\"")
	errNoLibrary        = errors.New("wintun.dll has to lie beside iogrid-vpn.exe, as it comes from wintun.net (version 0.14.1)")
	errPackaged         = errors.New("it came with its installer. A newer installer updates it, and in the settings of Windows, under \"Apps\", you take \"ioGrid VPN\" away")
	errOldIogridd       = errors.New(`update ioGrid first. The one on this computer is an older version, which would have no internet while the VPN is on.
In PowerShell: iwr -useb https://iogrid.org/install/win | iex`)
)

func knownFolder(id *windows.KNOWNFOLDERID) string {
	folder, err := windows.KnownFolderPath(id, 0)
	if err != nil {
		panic(err) // there is no Windows without it
	}
	return folder
}

// private makes a folder for the system and administrators alone, also what will be in it.
func private(folder string) error {
	if _, err := os.Stat(folder); err == nil {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(folder), 0o755); err != nil {
		return err
	}
	d, err := windows.SecurityDescriptorFromString("O:BAD:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)")
	if err != nil {
		return err
	}
	name, err := windows.UTF16PtrFromString(folder)
	if err != nil {
		return err
	}
	err = windows.CreateDirectory(name, &windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: d})
	if err != nil {
		return &os.PathError{Op: "making", Path: folder, Err: err}
	}
	return nil
}

// Install makes this program a service of the system and starts it. Over an older one it is an update.
func Install() error {
	if !windows.GetCurrentProcessToken().IsElevated() {
		return errNotAdministrator
	}
	if isPackaged() && !isThis(command) {
		return errPackaged
	}
	if isOld(iogridd().file) {
		return errOldIogridd
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	dll, err := os.ReadFile(filepath.Join(filepath.Dir(self), "wintun.dll"))
	if sum := sha256.Sum256(dll); err != nil || !wintuns[hex.EncodeToString(sum[:])] {
		return errNoLibrary
	}
	program, err := os.ReadFile(self)
	if err != nil {
		return err
	}
	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer func() { _ = m.Disconnect() }()
	if err := stop(m); err != nil {
		return err
	}
	if err := private(Folder); err != nil {
		return err
	}
	for file, b := range map[string][]byte{command: program, library: dll, names: zones} {
		if file == self || file == library && filepath.Dir(self) == programs {
			continue // it is the installed one that runs
		}
		if err := errors.Join(away(file), os.WriteFile(file, b, 0o644)); err != nil {
			return err
		}
	}
	c := mgr.Config{
		DisplayName: adapter,
		Description: "Lets everything of this computer go out at another one of ioGrid, while somebody has switched it on.",
		StartType:   mgr.StartAutomatic,
		// The filters go with this one. Whoever ends it ends the VPN before.
		Dependencies: []string{"BFE", "Nsi", "Tcpip"},
		SidType:      windows.SERVICE_SID_TYPE_UNRESTRICTED,
	}
	s, err := m.OpenService(service)
	if err == nil {
		c.ServiceType, c.ErrorControl, c.ServiceStartName = windows.SERVICE_WIN32_OWN_PROCESS, mgr.ErrorNormal, "LocalSystem"
		c.BinaryPathName = windows.EscapeArg(command) + " serve"
		err = s.UpdateConfig(c)
	} else {
		s, err = m.CreateService(service, command, c, "serve")
	}
	if err != nil {
		return fmt.Errorf("the service: %w", err)
	}
	defer func() { _ = s.Close() }()
	// However it ends without being asked, Windows starts it again at once.
	again := []mgr.RecoveryAction{{Type: mgr.ServiceRestart, Delay: time.Second}}
	if err := errors.Join(s.SetRecoveryActions(again, 1), s.SetRecoveryActionsOnNonCrashFailures(true)); err != nil {
		return err
	}
	return s.Start()
}

// Uninstall takes the key of this computer away; a sign-in lies with its person (vpn/account). Where a month was paid
// before there were accounts it leaves the number of this computer, in a file for the system alone, and who forgets that
// loses what is left of the month. First is done before anything changes, once it is clear that it goes.
func Uninstall(forget bool, first func()) error {
	if !windows.GetCurrentProcessToken().IsElevated() {
		return errNotAdministrator
	}
	if isPackaged() {
		return errPackaged
	}
	// The installed one takes itself away. Beside a copy in another folder anybody may have put a wintun.dll, and to take the
	// driver away it would be run as administrator.
	isInstalled := isThis(command)
	if _, err := os.Stat(command); err == nil && !isInstalled {
		words := []string{"uninstall"}
		if forget {
			words = append(words, "--forget")
		}
		c := exec.Command(command, words...)
		c.Stdout, c.Stderr = os.Stdout, os.Stderr
		return c.Run()
	}
	first()
	if err := leave(forget, isInstalled); err != nil {
		return err
	}
	err := errors.Join(away(command), away(library))
	_ = os.Remove(programs) // when nothing is left in it
	return err
}

// Leave is Uninstall for the .msi, which takes the files that it has brought away itself.
func Leave(forget bool) error {
	if !windows.GetCurrentProcessToken().IsElevated() {
		return errNotAdministrator
	}
	return leave(forget, isThis(command))
}

// leave takes away what the program has made itself: the service, the driver, and what it has written.
func leave(forget, isInstalled bool) error {
	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer func() { _ = m.Disconnect() }()
	if err := stop(m); err != nil {
		return err
	}
	if s, err := m.OpenService(service); err == nil {
		err = errors.Join(s.Delete(), s.Close())
		if err != nil {
			return err
		}
	}
	// With the service everything it had changed has gone. The driver of the card stays in Windows until somebody takes it
	// away; another program that has a card of this kind keeps it.
	if _, err := os.Stat(library); err == nil && isInstalled {
		_ = wintun.Uninstall()
	}
	err = errors.Join(away(names), away(journal))
	if forget {
		return errors.Join(err, os.RemoveAll(Folder))
	}
	err = errors.Join(err, rest(Folder))
	_ = os.Remove(Folder) // when nothing is in it
	return err
}

func isPackaged() bool {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, packageKey, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer func() { _ = k.Close() }()
	n, _, err := k.GetIntegerValue("package")
	return err == nil && n == 1
}

// isOld: this iogridd sends at the card that Windows names, which is ours while the VPN is on. Since it finds its own one
// (beside_vpn.rs), its file has a version, and it had none before (installer/windows/resources.sh).
func isOld(file string) bool {
	if _, err := os.Stat(file); err != nil {
		return false
	}
	n, err := windows.GetFileVersionInfoSize(file, nil)
	return err != nil || n == 0
}

// isThis: it is the program that runs here.
func isThis(file string) bool {
	self, err := os.Executable()
	if err != nil {
		return false
	}
	a, err := os.Stat(self)
	b, err2 := os.Stat(file)
	return errors.Join(err, err2) == nil && os.SameFile(a, b)
}

// stop waits until the service has ended.
func stop(m *mgr.Mgr) error {
	s, err := m.OpenService(service)
	if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { _ = s.Close() }()
	for range 150 {
		now, err := s.Query()
		if err != nil {
			return err
		}
		if now.State == svc.Stopped {
			return nil
		}
		// It may be just starting, or has been killed and comes again.
		if now.State != svc.StopPending {
			_, _ = s.Control(svc.Stop)
		}
		time.Sleep(200 * time.Millisecond)
	}
	return errors.New("the service does not end")
}

// away takes a file away. Windows does not delete a program that runs, but it may have another name: then it goes at the
// next restart of the computer.
func away(file string) error {
	err := os.Remove(file)
	if err == nil || errors.Is(err, os.ErrNotExist) {
		return nil
	}
	old := filepath.Join(knownFolder(windows.FOLDERID_Windows), "Temp", fmt.Sprintf("%s.%x.old", filepath.Base(file), time.Now().UnixNano()))
	if os.Rename(file, old) != nil {
		return err
	}
	name, err := windows.UTF16PtrFromString(old)
	if err != nil {
		return err
	}
	return windows.MoveFileEx(name, nil, windows.MOVEFILE_DELAY_UNTIL_REBOOT)
}

// AsService runs the work of the service. Windows gives it nothing to write to, so it has a file of its own.
func AsService(ctx context.Context, work func(context.Context, *os.File) error) error {
	is, err := svc.IsWindowsService()
	if err != nil {
		return err
	}
	if !is { // for a trial
		return work(ctx, os.Stderr)
	}
	return svc.Run(service, worker{ctx, work})
}

type worker struct {
	ctx  context.Context
	work func(context.Context, *os.File) error
}

func (w worker) Execute(_ []string, asked <-chan svc.ChangeRequest, say chan<- svc.Status) (isOurs bool, code uint32) {
	say <- svc.Status{State: svc.StartPending}
	if err := private(Folder); err != nil {
		return true, 1
	}
	to, err := os.OpenFile(journal, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return true, 2
	}
	defer func() { _ = to.Close() }()
	if _, err := to.Seek(0, io.SeekEnd); err != nil {
		return true, 2
	}
	if err := debug.SetCrashOutput(to, debug.CrashOptions{}); err != nil { // else its last words are nowhere
		return true, 2
	}
	ctx, stop := context.WithCancel(w.ctx)
	defer stop()
	ended := make(chan error, 1)
	go func() { ended <- w.work(ctx, to) }()
	now := svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
	say <- now
	for {
		select {
		case err := <-ended:
			if err != nil {
				_, _ = fmt.Fprintln(to, err)
				return true, 3
			}
			return false, 0
		case c := <-asked:
			switch c.Cmd {
			case svc.Interrogate:
				say <- now
			case svc.Stop, svc.Shutdown:
				now = svc.Status{State: svc.StopPending, WaitHint: 20_000}
				say <- now
				stop()
			}
		}
	}
}
