package app

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"github.com/iogrid/iogrid/vpn/account"
	"github.com/iogrid/iogrid/vpn/computer"
)

// What the installer needs. It runs as the system, where nobody sits: what belongs to a person is done as that person.

// End ends the switch of this session and waits for it. The VPN stays as it is.
func End() error {
	h, process := running()
	if h == 0 {
		return nil
	}
	p, err := windows.OpenProcess(windows.SYNCHRONIZE, false, process)
	if err != nil {
		return err
	}
	defer func() { _ = windows.CloseHandle(p) }()
	if is, _, err := postMessage.Call(uintptr(h), wmClose, 0, 0); is == 0 {
		return err
	}
	if what, err := windows.WaitForSingleObject(p, 10_000); what != windows.WAIT_OBJECT_0 {
		return errors.Join(errors.New("the switch does not end"), err)
	}
	return nil
}

// EndAll ends the switch of everybody who is signed in.
func EndAll() error {
	_, err := everybody(20*time.Second, "end")
	return err
}

// SignAll begins it for everybody who is signed in, as their next sign-in would.
func SignAll() error {
	_, err := everybody(0, "--sign")
	return err
}

// Leave ends it everywhere, takes this computer out of the account of whoever is signed in to Windows, and takes away what it
// has kept for anybody. The service still runs.
func Leave() error {
	err := EndAll()
	endVPN() // then the way to our server is the one of this computer
	people, err2 := everybody(25*time.Second, "take-out")
	isOut := map[string]bool{}
	for _, p := range people {
		isOut[p.who] = p.isDone
		if !p.isDone {
			tellAt(p.session, account.StillIn.Error())
		}
	}
	return errors.Join(err, err2, forgetPeople(isOut))
}

// TakeOut takes this computer out of the account of this person.
func TakeOut() error {
	a, err := account.Mine(computer.Client{Socket: computer.Socket})
	if err != nil {
		return err
	}
	return a.TakeOut(context.Background(), "")
}

func endVPN() {
	ctx, done := context.WithTimeout(context.Background(), 10*time.Second)
	defer done()
	c := computer.Client{Socket: computer.Socket}
	for s, err := c.Off(ctx); err == nil && s.State != computer.Off && s.State != computer.Failed; s, err = c.Status(ctx) {
		time.Sleep(200 * time.Millisecond)
	}
}

// person is somebody who is signed in to Windows, and whether this program has done for them what it was told.
type person struct {
	session uint32
	who     string
	isDone  bool
}

// everybody starts this program once for each person who is signed in, as that person, and waits so long until all have ended.
func everybody(wait time.Duration, word string) ([]person, error) {
	self, err := os.Executable()
	if err != nil {
		return nil, err
	}
	var first *windows.WTS_SESSION_INFO
	var n uint32
	if err := windows.WTSEnumerateSessions(0, 0, 1, &first, &n); err != nil {
		return nil, err
	}
	defer windows.WTSFreeMemory(uintptr(unsafe.Pointer(first)))
	var people []person
	var all []windows.Handle // one for each of them, 0 where it did not start
	var errs []error
	for _, s := range unsafe.Slice(first, n) {
		var t windows.Token
		err := windows.WTSQueryUserToken(s.SessionID, &t)
		if errors.Is(err, windows.ERROR_NO_TOKEN) || errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
			continue // nobody is signed in there
		}
		if err == nil {
			p := person{session: s.SessionID}
			if user, err := t.GetTokenUser(); err == nil {
				p.who = user.User.Sid.String()
			}
			var h windows.Handle
			h, err = as(t, self, word)
			_ = t.Close()
			people, all = append(people, p), append(all, h)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("session %d: %w", s.SessionID, err))
		}
	}
	until := time.Now().Add(wait)
	for i, h := range all {
		if h == 0 {
			continue
		}
		if wait > 0 {
			code := uint32(1)
			if what, _ := windows.WaitForSingleObject(h, uint32(max(time.Until(until), 0)/time.Millisecond)); what == windows.WAIT_OBJECT_0 {
				_ = windows.GetExitCodeProcess(h, &code)
			}
			people[i].isDone = code == 0
		}
		_ = windows.CloseHandle(h)
	}
	return people, errors.Join(errs...)
}

var wtsSendMessage = windows.NewLazySystemDLL("wtsapi32.dll").NewProc("WTSSendMessageW")

// tellAt shows a sentence on somebody's screen and does not wait until they have read it.
func tellAt(session uint32, words string) {
	const isInformation = 0x40
	title, err := windows.UTF16FromString("ioGrid VPN")
	said, err2 := windows.UTF16FromString(words)
	if err != nil || err2 != nil {
		return
	}
	var answer uint32
	_, _, _ = wtsSendMessage.Call(0, uintptr(session), uintptr(unsafe.Pointer(&title[0])), uintptr(2*len(title)),
		uintptr(unsafe.Pointer(&said[0])), uintptr(2*len(said)), isInformation, 0, uintptr(unsafe.Pointer(&answer)), 0)
}

// as starts a program on the screen of somebody.
func as(who windows.Token, program, word string) (windows.Handle, error) {
	var around *uint16
	if err := windows.CreateEnvironmentBlock(&around, who, false); err != nil {
		return 0, err
	}
	defer func() { _ = windows.DestroyEnvironmentBlock(around) }()
	system, err := windows.GetSystemDirectory() // not in our folder: nobody could take it away then
	if err != nil {
		return 0, err
	}
	si := windows.StartupInfo{Desktop: utf16(`winsta0\default`)}
	si.Cb = uint32(unsafe.Sizeof(si))
	var pi windows.ProcessInformation
	line := utf16(windows.ComposeCommandLine([]string{program, word}))
	if err := windows.CreateProcessAsUser(who, utf16(program), line, nil, nil, false, windows.CREATE_UNICODE_ENVIRONMENT, around, utf16(system), &si, &pi); err != nil {
		return 0, err
	}
	_ = windows.CloseHandle(pi.Thread)
	return pi.Process, nil
}

// forgetPeople takes our folder out of the home of each account. isOut has those who are out of their account at ioGrid.
func forgetPeople(isOut map[string]bool) error {
	const list = `SOFTWARE\Microsoft\Windows NT\CurrentVersion\ProfileList`
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, list, registry.ENUMERATE_SUB_KEYS)
	if err != nil {
		return err
	}
	defer func() { _ = k.Close() }()
	accounts, err := k.ReadSubKeyNames(-1)
	if err != nil {
		return err
	}
	var errs []error
	for _, one := range accounts {
		if !strings.HasPrefix(one, "S-1-5-21-") && !strings.HasPrefix(one, "S-1-12-1-") { // people, here or of a company
			continue
		}
		p, err := registry.OpenKey(registry.LOCAL_MACHINE, list+`\`+one, registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		home, _, err := p.GetStringValue("ProfileImagePath")
		_ = p.Close()
		if err == nil {
			home, err = registry.ExpandString(home)
		}
		if err == nil {
			err = forget(home, isOut[one])
		}
		if err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// forget never leaves this home: as the system we could take away anything, and a person can lead a folder elsewhere. Whoever
// is not out of the account keeps the sign-in, which only they can read: with it their next sign-in here ends the old key.
func forget(home string, isOut bool) error {
	r, err := os.OpenRoot(home)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { _ = r.Close() }()
	for range 25 { // the browser of the window may still be ending
		if err = takeFolder(r, filepath.Join("AppData", "Local", ownFolder), isOut); err == nil {
			return nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	return err
}

func takeFolder(home *os.Root, folder string, isOut bool) error {
	const session = "session"
	at, err := home.Lstat(folder)
	file, err2 := home.Lstat(filepath.Join(folder, session))
	if isOut || err != nil || err2 != nil || !at.IsDir() || !file.Mode().IsRegular() {
		return home.RemoveAll(folder)
	}
	r, err := home.OpenRoot(folder)
	if err != nil {
		return err
	}
	defer func() { _ = r.Close() }()
	all, err := fs.ReadDir(r.FS(), ".")
	errs := []error{err}
	for _, one := range all {
		if one.Name() != session {
			errs = append(errs, r.RemoveAll(one.Name()))
		}
	}
	return errors.Join(errs...)
}
