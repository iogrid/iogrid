package app

import (
	"context"
	"errors"
	"log"
	"path/filepath"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.zx2c4.com/wireguard/windows/tunnel/winipcfg"
)

// own is the name of the window that nobody sees. Another start of this program finds the first one by it.
const own = "iogrid-vpn-app"

// ownFolder lies in the folder of the person that stays on this computer.
const ownFolder = "ioGrid VPN"

// Run shows the sign and the panel until the person quits or signs out. With onlySign the panel stays closed at first.
func Run(onlySign bool) error {
	err := run(onlySign)
	if err != nil && !onlySign { // it has no terminal to say it in
		const isError = 0x10
		_, _ = windows.MessageBox(0, utf16(err.Error()), utf16("ioGrid VPN"), isError)
	}
	return err
}

func run(onlySign bool) error {
	if windows.GetCurrentProcessToken().IsElevated() && isSystem() {
		return errors.New("start it as yourself, not as the system")
	}
	isFirst, err := begin(onlySign)
	if err != nil || !isFirst {
		return err
	}
	local, err := windows.KnownFolderPath(windows.FOLDERID_LocalAppData, 0)
	if err != nil {
		return err
	}
	if err := sit(); err != nil {
		return err
	}
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	c := This()
	c.IsClosed, c.Settings = isClosed, openSettings
	a := newAgent(c, filepath.Join(local, ownFolder, "places"))
	d := &desk{}
	t := &tray{desk: d, opened: func() { _ = a.open("") }, changed: a.look, looks: func() {
		isAnswered := make(chan struct{})
		go func() { a.ask(ctx); close(isAnswered) }()
		select {
		case <-isAnswered:
		case <-time.After(300 * time.Millisecond): // the menu comes anyway
		}
	}}
	w := &window{desk: d, panel: a.door.panel, folder: filepath.Join(local, ownFolder, "WebView2"), browse: browse}
	a.tray, a.window, a.show, a.tell, a.stop = t, w.open, browseAlone, t.tell, d.leave

	created, _, _ := registerWindowMessage.Call(uintptr(unsafe.Pointer(utf16("TaskbarCreated"))))
	d.hwnd, err = newWindow(own, "ioGrid VPN", 0, 0, rect{}, func(message uint32, wide, long uintptr) (uintptr, bool) {
		switch message {
		case wmTodo:
			d.work()
		case wmSign:
			t.heard(wide, long)
		case wmOpen:
			go func() { _ = a.open("") }()
		case wmClose: // a new version comes: the VPN stays as it is
			d.leave()
		case wmDisplayChange, wmSettingChange, wmDpiChanged, uint32(created):
			t.draw()
		default:
			return 0, false
		}
		return 0, true
	})
	if err != nil {
		return err
	}
	defer t.goes()
	defer w.close()
	a.draw()
	if !onlySign {
		go func() { _ = a.open("") }()
	}
	// It notices when somebody switches the VPN in another way, as with the command: the card of the tunnel stays, and
	// only while the VPN is on it has an address.
	cards, err := winipcfg.RegisterUnicastAddressChangeCallback(func(what winipcfg.MibNotificationType, _ *winipcfg.MibUnicastIPAddressRow) {
		if what == winipcfg.MibAddInstance || what == winipcfg.MibDeleteInstance {
			a.look()
		}
	})
	if err != nil {
		log.Print("the network cards: ", err)
	} else {
		defer func() { _ = cards.Unregister() }()
	}
	go a.run(ctx)
	d.stay()
	return nil
}

// begin says whether this is the first one of this session. Where another one runs already, that one shows the panel.
func begin(onlySign bool) (isFirst bool, err error) {
	for range 50 { // that one may be just beginning, or ending
		h, err := windows.CreateMutex(nil, false, utf16(`Local\`+own))
		if err == nil {
			return true, nil // it is ours as long as we run
		}
		if h != 0 {
			_ = windows.CloseHandle(h)
		}
		if !errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
			return false, err
		}
		if onlySign {
			return false, nil
		}
		if first, process := running(); first != 0 {
			_, _, _ = allowSetForegroundWindow.Call(uintptr(process))
			if is, _, err := postMessage.Call(uintptr(first), wmOpen, 0, 0); is == 0 {
				return false, err
			}
			return false, nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return false, errors.New("it runs already, and does not answer. Sign out of Windows and in again")
}

// running is the window of the one that runs in this session, and its process; or 0.
func running() (hwnd windows.HWND, process uint32) {
	h, _, _ := findWindow.Call(uintptr(unsafe.Pointer(utf16(own))), 0)
	if h != 0 {
		_, _ = windows.GetWindowThreadProcessId(windows.HWND(h), &process)
	}
	return windows.HWND(h), process
}

func isSystem() bool {
	person, err := windows.GetCurrentProcessToken().GetTokenUser()
	return err == nil && person.User.Sid.IsWellKnown(windows.WinLocalSystemSid)
}
