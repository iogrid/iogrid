package app

import (
	"errors"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// browse shows an address in the browser of this person.
func browse(address string) error {
	if !strings.HasPrefix(address, "https://") && !strings.HasPrefix(address, "http://") {
		return errors.New("that is no page") // Windows would start anything
	}
	return execute(address)
}

func execute(what string) error {
	said := make(chan error)
	go func() { // some browsers are asked with COM, and that belongs to a thread
		runtime.LockOSThread() // it goes with us
		if windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED|windows.COINIT_DISABLE_OLE1DDE) == nil {
			defer windows.CoUninitialize()
		}
		const showNormal = 1
		said <- windows.ShellExecute(0, utf16("open"), utf16(what), nil, nil, showNormal)
	}()
	return <-said
}

// browseAlone shows it in a window of its own where that browser can, else in a tab.
func browseAlone(address string) error {
	if program := standard(); canAlone(program) {
		c := exec.Command(program, "--app="+address)
		if c.Start() == nil {
			ended := make(chan error, 1)
			go func() { ended <- c.Wait() }()
			select {
			case err := <-ended:
				if err == nil {
					return nil
				}
			case <-time.After(3 * time.Second):
				return nil
			}
		}
	}
	return browse(address)
}

func canAlone(program string) bool {
	name, isProgram := strings.CutSuffix(strings.ToLower(filepath.Base(program)), ".exe")
	return isProgram && slices.Contains([]string{"msedge", "chrome", "chromium", "brave", "vivaldi"}, name)
}

var assocQueryString = windows.NewLazySystemDLL("shlwapi.dll").NewProc("AssocQueryStringW")

// standard is the program of the browser that the person has chosen, or nothing.
func standard() string {
	const isProtocol, executable = 0x1000, 2
	b := make([]uint16, 1024)
	n := uint32(len(b))
	r, _, _ := assocQueryString.Call(isProtocol, executable, uintptr(unsafe.Pointer(utf16("http"))), uintptr(unsafe.Pointer(utf16("open"))),
		uintptr(unsafe.Pointer(&b[0])), uintptr(unsafe.Pointer(&n)))
	if r != 0 {
		return ""
	}
	return windows.UTF16ToString(b)
}
