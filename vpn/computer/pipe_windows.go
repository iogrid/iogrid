package computer

import (
	"context"
	"errors"
	"net"
	"os"
	"runtime"
	"slices"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.zx2c4.com/wireguard/ipc/namedpipe"
)

// Socket is the pipe where the service listens. docs/contracts/vpn-computer-v1.md says what is spoken there. Only an
// administrator can make one under this name, so nobody else can pretend to be the service.
const Socket = `\\.\pipe\ProtectedPrefix\Administrators\iogrid-vpn`

// Everybody of this computer may knock, and nobody from the network. Who it is decides, and that Windows says. readAndWrite is
// without the right to make one more pipe of the same name.
const (
	readAndWrite = 0x12019b
	knocks       = "D:P(D;;GA;;;NU)(A;;GA;;;SY)(A;;GA;;;BA)(A;;0x12019b;;;AU)"
)

func listen(_ context.Context, _ system, socket string) (net.Listener, error) {
	d, err := windows.SecurityDescriptorFromString(knocks)
	if err != nil {
		return nil, err
	}
	// Without room in the pipe a word waits until the other side reads it: two that speak at the same time would both wait.
	l, err := (&namedpipe.ListenConfig{SecurityDescriptor: d, InputBufferSize: 4096, OutputBufferSize: 4096}).Listen(socket)
	return door{l}, err
}

type door struct{ net.Listener }

// Accept: whoever knocked and has gone already is nobody. As a fault each of them would cost the next one some time, and a
// line in the log.
func (d door) Accept() (net.Conn, error) {
	for {
		c, err := d.Listener.Accept()
		if !errors.Is(err, windows.ERROR_BROKEN_PIPE) {
			return c, err
		}
	}
}

// dial lets the service see who asks, and do nothing in their name.
func dial(ctx context.Context, socket string) (net.Conn, error) {
	name, err := windows.UTF16PtrFromString(socket)
	if err != nil {
		return nil, err
	}
	for {
		h, err := windows.CreateFile(name, readAndWrite, 0, nil, windows.OPEN_EXISTING,
			windows.FILE_FLAG_OVERLAPPED|windows.SECURITY_SQOS_PRESENT|windows.SECURITY_IDENTIFICATION, 0)
		if err == nil {
			return pipe{os.NewFile(uintptr(h), socket)}, nil
		}
		if !errors.Is(err, windows.ERROR_PIPE_BUSY) {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(10 * time.Millisecond):
		}
	}
}

type pipe struct{ *os.File }

func (p pipe) LocalAddr() net.Addr  { return pipeName(p.Name()) }
func (p pipe) RemoteAddr() net.Addr { return pipeName(p.Name()) }

type pipeName string

func (pipeName) Network() string  { return "pipe" }
func (n pipeName) String() string { return string(n) }

// account is the number that Windows gives an account.
func (w *win) account(c net.Conn) string {
	who, err := whoAsks(c)
	if err != nil {
		return ""
	}
	defer func() { _ = who.Close() }()
	person, err := who.GetTokenUser()
	if err != nil {
		return ""
	}
	return person.User.Sid.String()
}

// mayAsk: Windows says who is at the other end, and who sits at the screen.
func (w *win) mayAsk(c net.Conn) bool {
	who, err := whoAsks(c)
	if err != nil {
		return false
	}
	defer func() { _ = who.Close() }()
	administrators, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		return false
	}
	if is, err := who.IsMember(administrators); err == nil && is {
		return true
	}
	person, err := who.GetTokenUser()
	return err == nil && slices.Contains(atTheScreen(), person.User.Sid.String())
}

var impersonate = windows.NewLazySystemDLL("advapi32.dll").NewProc("ImpersonateNamedPipeClient")

// whoAsks is the account of the program at the other end of the pipe.
func whoAsks(c net.Conn) (who windows.Token, err error) {
	p, ok := c.(interface{ Handle() windows.Handle })
	if !ok {
		return 0, windows.ERROR_INVALID_HANDLE
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if is, _, err := impersonate.Call(uintptr(p.Handle())); is == 0 {
		return 0, err
	}
	err = windows.OpenThreadToken(windows.CurrentThread(), windows.TOKEN_QUERY, true, &who)
	if windows.RevertToSelf() != nil {
		panic("the service cannot be itself again") // Windows starts a new one
	}
	return who, err
}

// sits: where several people are at screens of their own, over remote desktop, nobody is the one.
func (w *win) sits() string {
	if people := atTheScreen(); len(people) == 1 {
		return people[0]
	}
	return ""
}

// atTheScreen are the accounts with a session that is shown on a screen now, here or over remote desktop.
func atTheScreen() (people []string) {
	var first *windows.WTS_SESSION_INFO
	var n uint32
	if windows.WTSEnumerateSessions(0, 0, 1, &first, &n) != nil {
		return nil
	}
	defer windows.WTSFreeMemory(uintptr(unsafe.Pointer(first)))
	for _, s := range unsafe.Slice(first, n) {
		var t windows.Token
		if s.State != windows.WTSActive || windows.WTSQueryUserToken(s.SessionID, &t) != nil {
			continue
		}
		if person, err := t.GetTokenUser(); err == nil && !slices.Contains(people, person.User.Sid.String()) {
			people = append(people, person.User.Sid.String())
		}
		_ = t.Close()
	}
	return people
}
