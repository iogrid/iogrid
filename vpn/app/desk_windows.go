package app

import (
	"bytes"
	"errors"
	"image/png"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// What Windows calls things: learn.microsoft.com/windows/win32.
var (
	user32  = windows.NewLazySystemDLL("user32.dll")
	shell32 = windows.NewLazySystemDLL("shell32.dll")

	adjustWindowRectExForDpi         = user32.NewProc("AdjustWindowRectExForDpi")
	allowSetForegroundWindow         = user32.NewProc("AllowSetForegroundWindow")
	appendMenu                       = user32.NewProc("AppendMenuW")
	createIconFromResourceEx         = user32.NewProc("CreateIconFromResourceEx")
	createPopupMenu                  = user32.NewProc("CreatePopupMenu")
	createWindowEx                   = user32.NewProc("CreateWindowExW")
	defWindowProc                    = user32.NewProc("DefWindowProcW")
	destroyIcon                      = user32.NewProc("DestroyIcon")
	destroyMenu                      = user32.NewProc("DestroyMenu")
	destroyWindow                    = user32.NewProc("DestroyWindow")
	dispatchMessage                  = user32.NewProc("DispatchMessageW")
	fillRect                         = user32.NewProc("FillRect")
	findWindow                       = user32.NewProc("FindWindowW")
	getClientRect                    = user32.NewProc("GetClientRect")
	getDpiForWindow                  = user32.NewProc("GetDpiForWindow")
	getMessage                       = user32.NewProc("GetMessageW")
	getMonitorInfo                   = user32.NewProc("GetMonitorInfoW")
	getSystemMetricsForDpi           = user32.NewProc("GetSystemMetricsForDpi")
	invalidateRect                   = user32.NewProc("InvalidateRect")
	loadCursor                       = user32.NewProc("LoadCursorW")
	monitorFromWindow                = user32.NewProc("MonitorFromWindow")
	postMessage                      = user32.NewProc("PostMessageW")
	postQuitMessage                  = user32.NewProc("PostQuitMessage")
	registerClassEx                  = user32.NewProc("RegisterClassExW")
	registerWindowMessage            = user32.NewProc("RegisterWindowMessageW")
	sendMessage                      = user32.NewProc("SendMessageW")
	setForegroundWindow              = user32.NewProc("SetForegroundWindow")
	setProcessDpiAwareness           = user32.NewProc("SetProcessDpiAwarenessContext")
	setWindowPos                     = user32.NewProc("SetWindowPos")
	showWindow                       = user32.NewProc("ShowWindow")
	trackPopupMenuEx                 = user32.NewProc("TrackPopupMenuEx")
	translateMessage                 = user32.NewProc("TranslateMessage")
	shellNotifyIcon                  = shell32.NewProc("Shell_NotifyIconW")
	createSolidBrush                 = windows.NewLazySystemDLL("gdi32.dll").NewProc("CreateSolidBrush")
	deleteObject                     = windows.NewLazySystemDLL("gdi32.dll").NewProc("DeleteObject")
	shCreateMemStream                = windows.NewLazySystemDLL("shlwapi.dll").NewProc("SHCreateMemStream")
	getModuleHandle                  = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetModuleHandleW")
	perMonitorAware          uintptr = ^uintptr(3) // -4: sharp on every screen, also when a window moves to another one
)

const (
	wmMove          = 0x0003
	wmSize          = 0x0005
	wmSetFocus      = 0x0007
	wmClose         = 0x0010
	wmEraseBkgnd    = 0x0014
	wmSettingChange = 0x001A
	wmContextMenu   = 0x007B
	wmDisplayChange = 0x007E
	wmSetIcon       = 0x0080
	wmDpiChanged    = 0x02E0
	wmGetScaledSize = 0x02E4
	wmUser          = 0x0400
	wmTodo          = 0x8000 + 1 // there is something to do on this thread
	wmSign          = 0x8000 + 2 // somebody has done something with the sign
	wmOpen          = 0x8000 + 3 // another start of this program: show the panel
)

type rect struct{ Left, Top, Right, Bottom int32 }

type message struct {
	Window  windows.HWND
	Message uint32
	W, L    uintptr
	Time    uint32
	X, Y    int32
}

type class struct {
	Size, Style    uint32
	Proc           uintptr
	ClassExtra     int32
	WindowExtra    int32
	Instance       windows.Handle
	Icon           windows.Handle
	Cursor         windows.Handle
	Background     windows.Handle
	MenuName, Name *uint16
	SmallIcon      windows.Handle
}

func utf16(s string) *uint16 {
	p, err := windows.UTF16PtrFromString(strings.ReplaceAll(s, "\x00", ""))
	if err != nil {
		panic(err) // it is nowhere but for a zero in it
	}
	return p
}

// answers has for each window of ours what it does with a message. Not handled: Windows does what is usual.
var answers sync.Map // windows.HWND: answer

type answer func(message uint32, w, l uintptr) (result uintptr, isHandled bool)

var proc = windows.NewCallback(func(hwnd windows.HWND, message uint32, w, l uintptr) uintptr {
	if a, ok := answers.Load(hwnd); ok {
		if result, isHandled := a.(answer)(message, w, l); isHandled {
			return result
		}
	}
	result, _, _ := defWindowProc.Call(uintptr(hwnd), uintptr(message), w, l)
	return result
})

// newWindow makes one that nobody sees yet.
func newWindow(name, title string, style, styleEx uintptr, at rect, a answer) (windows.HWND, error) {
	instance, _, _ := getModuleHandle.Call(0)
	arrow, _, _ := loadCursor.Call(0, 32512)
	c := class{Proc: proc, Instance: windows.Handle(instance), Cursor: windows.Handle(arrow), Name: utf16(name)}
	c.Size = uint32(unsafe.Sizeof(c))
	if r, _, err := registerClassEx.Call(uintptr(unsafe.Pointer(&c))); r == 0 && !errors.Is(err, windows.ERROR_CLASS_ALREADY_EXISTS) {
		return 0, err
	}
	h, _, err := createWindowEx.Call(styleEx, uintptr(unsafe.Pointer(c.Name)), uintptr(unsafe.Pointer(utf16(title))), style,
		uintptr(at.Left), uintptr(at.Top), uintptr(at.Right-at.Left), uintptr(at.Bottom-at.Top), 0, 0, instance, 0)
	if h == 0 {
		return 0, err
	}
	answers.Store(windows.HWND(h), a)
	return windows.HWND(h), nil
}

func closeWindow(h windows.HWND) {
	_, _, _ = destroyWindow.Call(uintptr(h))
	answers.Delete(h)
}

// desk is the one thread that has our windows. Windows lets nobody else touch them, and neither does WebView2.
type desk struct {
	hwnd windows.HWND // a window that nobody sees: the sign belongs to it, and another start of this program finds it

	mu   sync.Mutex
	todo []func()
}

// do has something done on that thread, soon.
func (d *desk) do(what func()) {
	d.mu.Lock()
	d.todo = append(d.todo, what)
	d.mu.Unlock()
	_, _, _ = postMessage.Call(uintptr(d.hwnd), wmTodo, 0, 0)
}

// work takes one after the other: while a menu is open the first has not ended, and Windows calls this again from inside.
func (d *desk) work() {
	for {
		d.mu.Lock()
		if len(d.todo) == 0 {
			d.mu.Unlock()
			return
		}
		what := d.todo[0]
		d.todo = d.todo[1:]
		d.mu.Unlock()
		what()
	}
}

// sit makes this thread the desk. Nothing else may run on it from then on.
func sit() error {
	runtime.LockOSThread()
	if setProcessDpiAwareness.Find() == nil {
		_, _, _ = setProcessDpiAwareness.Call(perMonitorAware) // it fails where the program itself says so already
	}
	// S_FALSE: this thread has done it before.
	if err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED|windows.COINIT_DISABLE_OLE1DDE); err != nil && !errors.Is(err, syscall.Errno(windows.S_FALSE)) {
		return err
	}
	darkMenus()
	return nil
}

// stay works until somebody calls leave.
func (d *desk) stay() {
	var m message
	for {
		if is, _, _ := getMessage.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0); int32(is) <= 0 {
			return
		}
		_, _, _ = translateMessage.Call(uintptr(unsafe.Pointer(&m)))
		_, _, _ = dispatchMessage.Call(uintptr(unsafe.Pointer(&m)))
	}
}

func (d *desk) leave() { d.do(func() { _, _, _ = postQuitMessage.Call(0) }) }

// taskbar is where the clock is, or 0.
func taskbar() uintptr {
	h, _, _ := findWindow.Call(uintptr(unsafe.Pointer(utf16("Shell_TrayWnd"))), 0)
	return h
}

// scale is how many dots of the screen an inch has where this window is. 96 is the usual size.
func scale(hwnd uintptr) int {
	if dpi, _, _ := getDpiForWindow.Call(hwnd); dpi != 0 {
		return int(dpi)
	}
	return 96
}

// iconOf makes an icon of a picture.
func iconOf(picture []byte, size int) uintptr {
	h, _, _ := createIconFromResourceEx.Call(uintptr(unsafe.Pointer(&picture[0])), uintptr(len(picture)), 1, 0x00030000, uintptr(size), uintptr(size), 0)
	return h
}

func iconOfSign(s Sign, size int) uintptr {
	var b bytes.Buffer
	if png.Encode(&b, s.Picture(size)) != nil {
		return 0
	}
	return iconOf(b.Bytes(), size)
}

// isDark: the person wants programs dark.
func isDark() bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Themes\Personalize`, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer func() { _ = k.Close() }()
	isLight, _, err := k.GetIntegerValue("AppsUseLightTheme")
	return err == nil && isLight == 0
}

// darkMenus lets our menus follow the colours of Windows, as those of its own programs do. Windows has the call since
// version 1903 and no name for it. Without it they are light.
func darkMenus() {
	if _, _, build := windows.RtlGetNtVersionNumbers(); build&0xffff < 18362 {
		return
	}
	const setPreferredAppMode, flushMenuThemes, allowDark = 135, 136, 1
	uxtheme := windows.NewLazySystemDLL("uxtheme.dll")
	if uxtheme.Load() != nil {
		return
	}
	set, err := windows.GetProcAddressByOrdinal(windows.Handle(uxtheme.Handle()), setPreferredAppMode)
	if err != nil {
		return
	}
	flush, err := windows.GetProcAddressByOrdinal(windows.Handle(uxtheme.Handle()), flushMenuThemes)
	if err != nil {
		return
	}
	_, _, _ = syscall.SyscallN(set, allowDark)
	_, _, _ = syscall.SyscallN(flush)
}
