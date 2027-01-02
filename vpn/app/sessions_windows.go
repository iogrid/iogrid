package app

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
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
func EndAll() error { return everybody(20*time.Second, "end") }

// SignAll begins it for everybody who is signed in, as their next sign-in would.
func SignAll() error { return everybody(0, "--sign") }

// Leave ends it everywhere and takes away what it has kept for anybody.
func Leave() error {
	return errors.Join(EndAll(), forgetPeople())
}

// everybody starts this program once for each person who is signed in, as that person, and waits so long until all have ended.
func everybody(wait time.Duration, word string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	var first *windows.WTS_SESSION_INFO
	var n uint32
	if err := windows.WTSEnumerateSessions(0, 0, 1, &first, &n); err != nil {
		return err
	}
	defer windows.WTSFreeMemory(uintptr(unsafe.Pointer(first)))
	var all []windows.Handle
	var errs []error
	for _, s := range unsafe.Slice(first, n) {
		var t windows.Token
		err := windows.WTSQueryUserToken(s.SessionID, &t)
		if errors.Is(err, windows.ERROR_NO_TOKEN) || errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
			continue // nobody is signed in there
		}
		if err == nil {
			var p windows.Handle
			p, err = as(t, self, word)
			_ = t.Close()
			all = append(all, p)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("session %d: %w", s.SessionID, err))
		}
	}
	until := time.Now().Add(wait)
	for _, p := range all {
		if p != 0 {
			if wait > 0 {
				_, _ = windows.WaitForSingleObject(p, uint32(max(time.Until(until), 0)/time.Millisecond))
			}
			_ = windows.CloseHandle(p)
		}
	}
	return errors.Join(errs...)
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

// forgetPeople takes our folder out of the home of each account.
func forgetPeople() error {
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
			err = forget(home)
		}
		if err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// forget never leaves this home: as the system we could take away anything, and a person can lead a folder elsewhere.
func forget(home string) error {
	r, err := os.OpenRoot(home)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { _ = r.Close() }()
	for range 25 { // the browser of the window may still be ending
		if err = r.RemoveAll(filepath.Join("AppData", "Local", ownFolder)); err == nil {
			return nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	return err
}
