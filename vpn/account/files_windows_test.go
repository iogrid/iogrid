package account

import (
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// Somebody reads the file while a renewal is written down: the window at every look, or what looks for viruses. Nothing is lost.
func TestSomebodyReadsTheFile(t *testing.T) {
	a, _, _ := signedIn(t)
	hold := func() {
		t.Helper()
		name, err := windows.UTF16PtrFromString(a.File)
		if err != nil {
			t.Fatal(err)
		}
		// As Go opens a file to read it: nobody may replace it.
		h, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		time.AfterFunc(300*time.Millisecond, func() { _ = windows.CloseHandle(h) })
	}
	hold()
	s := a.read()
	s.Refresh = "the newest one"
	if err := a.keep(s); err != nil || a.read().Refresh != s.Refresh {
		t.Errorf("the renewal is lost: %v", err)
	}
	hold()
	if err := a.keep(session{}); err != nil || a.read().Refresh != "" {
		t.Errorf("the sign-in is still there: %v", err)
	}
}
