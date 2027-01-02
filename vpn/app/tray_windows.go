package app

import (
	"errors"
	"log"
	"strings"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// tray is the sign beside the clock, with its menu.
type tray struct {
	desk    *desk
	opened  func() // the person has clicked the sign
	looks   func() // the menu is about to be shown: it may wait a moment for the newest answer
	changed func() // the sign is there now, or not any more

	mu      sync.Mutex
	isShown bool
	sign    Sign
	menu    []entry

	icon  uintptr // what comes now belongs to the desk
	tries int
}

// notifyIcon is NOTIFYICONDATAW.
type notifyIcon struct {
	Size             uint32
	Window           windows.HWND
	ID               uint32
	Flags            uint32
	Callback         uint32
	Icon             uintptr
	Tip              [128]uint16
	State, StateMask uint32
	Info             [256]uint16
	Version          uint32
	InfoTitle        [64]uint16
	InfoFlags        uint32
	GUID             windows.GUID
	BalloonIcon      uintptr
}

const (
	nimAdd, nimModify, nimDelete, nimSetFocus, nimSetVersion = 0, 1, 2, 3, 4

	nifMessage, nifIcon, nifTip, nifInfo, nifShowTip = 0x01, 0x02, 0x04, 0x10, 0x80

	ninSelect, ninKeySelect = wmUser, wmUser + 1
)

// put copies words into a field of Windows, which ends with a zero.
func put(field []uint16, words string) {
	all, err := windows.UTF16FromString(words)
	if err != nil {
		return
	}
	n := copy(field[:len(field)-1], all)
	field[n] = 0
}

func (t *tray) notify(what uintptr, n notifyIcon) bool {
	n.Size, n.Window, n.ID = uint32(unsafe.Sizeof(n)), t.desk.hwnd, 1
	is, _, _ := shellNotifyIcon.Call(what, uintptr(unsafe.Pointer(&n)))
	return is != 0
}

func (t *tray) isThere() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.isShown
}

func (t *tray) show(sign Sign, menu []entry) {
	t.mu.Lock()
	isNew := sign != t.sign
	t.sign, t.menu = sign, menu
	t.mu.Unlock()
	if isNew {
		t.desk.do(t.draw)
	}
}

// draw puts the sign there as it is now: at the sign-in the bar may not be ready for it yet, and it may start anew.
func (t *tray) draw() {
	t.mu.Lock()
	sign := t.sign
	t.mu.Unlock()
	const small = 49 // SM_CXSMICON
	size, _, _ := getSystemMetricsForDpi.Call(small, uintptr(scale(taskbar())))
	icon := iconOfSign(sign, max(int(size), 16))
	n := notifyIcon{Flags: nifMessage | nifIcon | nifTip | nifShowTip, Callback: wmSign, Icon: icon, Version: 4}
	first := n
	put(n.Tip[:], sign.Words)
	is := t.notify(nimModify, n)
	if !is {
		// It comes without words: to a screen reader the bar says those with which a sign came into it, and then those
		// of now, as "off on". When the person drags it out from behind the arrow, that stays so until the next sign-in.
		t.notify(nimAdd, first) // Windows says "no" when it has worked and the bar was slow
		is = t.notify(nimModify, n)
	}
	if is {
		t.notify(nimSetVersion, n)
	}
	if t.icon != 0 {
		_, _, _ = destroyIcon.Call(t.icon)
	}
	t.icon = icon

	t.mu.Lock()
	isNews := t.isShown != is
	t.isShown = is
	t.mu.Unlock()
	if isNews {
		t.changed()
	}
	if is {
		t.tries = 0
	} else if t.tries++; t.tries < 30 { // after that the bar says itself when it is there
		time.AfterFunc(2*time.Second, func() { t.desk.do(t.draw) })
	}
}

func (t *tray) goes() { t.notify(nimDelete, notifyIcon{}) }

// tell shows a note beside the sign.
func (t *tray) tell(title, words string) {
	if !t.isThere() {
		log.Print(title, ": ", words)
		return
	}
	n := notifyIcon{Flags: nifInfo, InfoFlags: 0x80} // it waits while the person is not to be disturbed
	put(n.InfoTitle[:], title)
	put(n.Info[:], words)
	t.desk.do(func() { t.notify(nimModify, n) })
}

// heard is what the bar says of the sign.
func (t *tray) heard(w, l uintptr) {
	switch uint32(l) & 0xffff {
	case ninSelect, ninKeySelect:
		go t.opened()
	case wmContextMenu:
		x, y := int32(int16(w)), int32(int16(w>>16))
		go func() {
			t.looks()
			t.desk.do(func() { t.popup(x, y) })
		}()
	}
}

// popup shows the menu until the person has chosen.
func (t *tray) popup(x, y int32) {
	t.mu.Lock()
	all := t.menu
	t.mu.Unlock()
	h, err := menuOf(all)
	if err != nil {
		log.Print("the menu: ", err)
		return
	}
	defer func() { _, _, _ = destroyMenu.Call(h) }()
	// Without the first and the last of these a click beside the menu does not close it.
	_, _, _ = setForegroundWindow.Call(uintptr(t.desk.hwnd))
	const rightButton, returnCommand = 0x0002, 0x0100
	n, _, _ := trackPopupMenuEx.Call(h, rightButton|returnCommand, uintptr(x), uintptr(y), uintptr(t.desk.hwnd), 0)
	_, _, _ = postMessage.Call(uintptr(t.desk.hwnd), 0, 0, 0)
	if n == 0 {
		t.notify(nimSetFocus, notifyIcon{}) // for those who came with the keys
	} else if i := int(n) - 1; i < len(all) && all[i].do != nil {
		go all[i].do()
	}
}

// menuOf makes a menu of Windows. Line i answers with i+1.
func menuOf(all []entry) (uintptr, error) {
	h, _, err := createPopupMenu.Call()
	if h == 0 {
		return 0, err
	}
	const grey, checked, separator = 0x0001, 0x0008, 0x0800
	for i, e := range all {
		var flags uintptr
		switch {
		case e.words == "":
			flags = separator
		case e.do == nil:
			flags = grey
		}
		if e.isMarked {
			flags |= checked
		}
		words := strings.ReplaceAll(e.words, "&", "&&") // one of them would be the key for the line
		if is, _, err := appendMenu.Call(h, flags, uintptr(i+1), uintptr(unsafe.Pointer(utf16(words)))); is == 0 {
			_, _, _ = destroyMenu.Call(h)
			return 0, errors.Join(errors.New(e.id), err)
		}
	}
	return h, nil
}
