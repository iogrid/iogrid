package app

import (
	"errors"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/wailsapp/go-webview2/webviewloader"
	"golang.org/x/sys/windows"

	"github.com/iogrid/iogrid/vpn/computer"
)

// newDesk is a thread with a window of its own, as Run makes it.
func newDesk(t *testing.T) *desk {
	t.Helper()
	d, is, ended := &desk{}, make(chan error), make(chan struct{})
	go func() {
		defer close(ended)
		err := sit()
		if err == nil {
			d.hwnd, err = newWindow("iogrid-vpn-test", "", 0, 0, rect{}, func(message uint32, _, _ uintptr) (uintptr, bool) {
				if message == wmTodo {
					d.work()
				}
				return 0, message == wmTodo
			})
		}
		is <- err
		if err == nil {
			d.stay()
		}
	}()
	if err := <-is; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.leave(); <-ended })
	return d
}

// now has something done on the desk, and waits for it.
func (d *desk) now(what func()) {
	is := make(chan struct{})
	d.do(func() { what(); close(is) })
	<-is
}

func TestDeskGoesOnUnderAnOpenMenu(t *testing.T) {
	d := newDesk(t)
	isOpen, isDone := make(chan struct{}), make(chan struct{})
	d.do(func() {
		close(isOpen)
		var m message
		for { // as a menu does it
			select {
			case <-isDone:
				return
			default:
				_, _, _ = getMessage.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
				_, _, _ = dispatchMessage.Call(uintptr(unsafe.Pointer(&m)))
			}
		}
	})
	d.do(func() {}) // it waits behind the menu
	<-isOpen
	d.do(func() { close(isDone) })
	select {
	case <-isDone:
	case <-time.After(5 * time.Second):
		t.Fatal("nothing is done while a menu is open")
	}
}

func TestMenuOfWindows(t *testing.T) {
	did := ""
	h, err := menuOf([]entry{
		{id: "state", words: "You are in Trinidad & Tobago"},
		{id: "off", words: "Switch off", do: func() { did = "off" }},
		{id: "line"},
		{id: "place", words: "London", do: func() {}, isPlace: true, isMarked: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _, _, _ = destroyMenu.Call(h) }()
	getState, getString := user32.NewProc("GetMenuState"), user32.NewProc("GetMenuStringW")
	const byPlace, grey, checked, separator = 0x400, 0x1, 0x8, 0x800
	for i, want := range []struct {
		words string
		state uintptr
	}{{"You are in Trinidad && Tobago", grey}, {"Switch off", 0}, {"", separator}, {"London", checked}} {
		var b [100]uint16
		_, _, _ = getString.Call(h, uintptr(i), uintptr(unsafe.Pointer(&b[0])), uintptr(len(b)), byPlace)
		state, _, _ := getState.Call(h, uintptr(i), byPlace)
		if state&separator != 0 {
			state = separator // whether it is grey as well is up to Windows
		}
		if words := windows.UTF16ToString(b[:]); words != want.words || state&(grey|checked|separator) != want.state {
			t.Errorf("line %d: %q %x", i, words, state)
		}
	}
	if did != "" {
		t.Error("it has done something by itself")
	}
}

func TestWordsInAField(t *testing.T) {
	var field [8]uint16
	put(field[:], "123456789")
	if got := windows.UTF16ToString(field[:]); got != "1234567" || field[7] != 0 {
		t.Errorf("%q", got)
	}
	put(field[:], "ab")
	if got := windows.UTF16ToString(field[:]); got != "ab" {
		t.Errorf("%q", got)
	}
	if size := unsafe.Sizeof(notifyIcon{}); size != 976 { // as Windows' own compiler has it, for 64 bits
		t.Error("the sign has another shape: ", size)
	}
}

// Windows calls an object of ours, and it goes when nobody has it any more.
func TestListener(t *testing.T) {
	const id, other = "{9adbe429-f36d-432b-9ddc-f8881fbd76e3}", "{d4c185fe-c81c-4989-97af-2d3fa7ab5651}"
	heard := make(chan int32, 1)
	l, err := newListener(id, func(code int32, _ *com) { heard <- code })
	if err != nil {
		t.Fatal(err)
	}
	c := (*com)(unsafe.Pointer(l))
	same, err := c.as(id)
	if err != nil || same != c {
		t.Fatal(same, err)
	}
	if _, err := c.as(other); !errors.Is(err, syscall.Errno(windows.E_NOINTERFACE)) {
		t.Error("it says to be another one: ", err)
	}
	failed := int32(-2147467259) // E_FAIL
	if err := c.call(3, uintptr(uint32(failed)), 0); err != nil || <-heard != failed {
		t.Error("the code does not arrive: ", err)
	}
	same.release()
	if _, is := listeners.Load(l); !is {
		t.Error("it has gone, and somebody still has it")
	}
	c.release()
	if _, is := listeners.Load(l); is {
		t.Error("it stays for ever")
	}
}

func TestStreams(t *testing.T) {
	s := streamOf([]byte("some words"))
	defer s.release()
	if b, err := s.read(100); err != nil || string(b) != "some words" {
		t.Errorf("%q %v", b, err)
	}
	if streamOf(nil) != nil {
		t.Error("nothing is something")
	}
}

// The real thing: the page comes from this program, its clicks arrive, and its links go elsewhere.
func TestWindow(t *testing.T) {
	if v, err := webviewloader.GetAvailableCoreWebView2BrowserVersionString(""); err != nil || v == "" {
		t.Skip("there is no WebView2 here")
	}
	s := &service{status: computer.Status{State: computer.Off}}
	folder, err := os.MkdirTemp("", "iogrid-vpn-window")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { // its browser ends a moment after the window
		for range 50 {
			if os.RemoveAll(folder) == nil {
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
	})
	var mu sync.Mutex
	asked, gone := map[string]int{}, make(chan string, 4)
	panel := Panel(s.computer())
	w := &window{desk: newDesk(t), folder: folder, browse: func(address string) error { gone <- address; return nil },
		panel: http.HandlerFunc(func(to http.ResponseWriter, r *http.Request) {
			mu.Lock()
			asked[r.Method+" "+r.URL.Path]++
			mu.Unlock()
			panel.ServeHTTP(to, r)
		})}
	count := func(what string) int {
		mu.Lock()
		defer mu.Unlock()
		return asked[what]
	}
	script := func(text string) {
		w.desk.now(func() { _ = w.web.call(29, uintptr(unsafe.Pointer(utf16(text))), 0) }) // ExecuteScript
	}
	if !w.open("") {
		t.Fatal("it does not open")
	}
	until(t, "the order of a click, with the place that is suggested here", func() bool { // the page waits for its first status
		script("document.getElementById('switch').click()")
		return s.heard(`{"do":"on","place":"gb-london"}`) > 0
	})

	script("document.getElementById('to-earning').click()")
	if got := next(t, gone); got != earnPage {
		t.Error("the link leads to ", got)
	}
	script("location.href = 'https://example.org/'")
	if got := next(t, gone); got != "https://example.org/" {
		t.Error("the page leads to ", got)
	}
	script("location.href = 'file:///C:/Windows/win.ini'")
	here := count("GET /here")
	script("fetch('here')")
	until(t, "a word of the page, which is still there", func() bool { return count("GET /here") > here })

	// The screen gets another scale. Windows asks how large the window wants to be: the page grows with the scale, and not with
	// the frame, which is another one there. What the answer makes of a real screen: test/at-the-screen.ps1.
	w.desk.now(func() {
		var page rect
		var size [2]int32
		_, _, _ = getClientRect.Call(uintptr(w.hwnd), uintptr(unsafe.Pointer(&page)))
		dpi := w.dpi * 3 / 2
		is, _, _ := sendMessage.Call(uintptr(w.hwnd), wmGetScaledSize, uintptr(dpi), uintptr(unsafe.Pointer(&size)))
		want := framed(page.Right*3/2, page.Bottom*3/2, dpi)
		if is != 1 || page.Right != int32(Width*w.dpi/96) || size != [2]int32{want.Right - want.Left, want.Bottom - want.Top} {
			t.Error("its size at another scale: ", is, page, size, want)
		}
	})
	// Then it says how large the window is to be, and the page fills it.
	to := rect{20, 20, 500, 420}
	w.desk.now(func() {
		_, _, _ = sendMessage.Call(uintptr(w.hwnd), wmDpiChanged, 144|144<<16, uintptr(unsafe.Pointer(&to)))
		var whole, inside, page rect
		_, _, _ = user32.NewProc("GetWindowRect").Call(uintptr(w.hwnd), uintptr(unsafe.Pointer(&whole)))
		_, _, _ = getClientRect.Call(uintptr(w.hwnd), uintptr(unsafe.Pointer(&inside)))
		if err := w.controller.call(5, uintptr(unsafe.Pointer(&page))); err != nil || whole != to || page != inside { // get_Bounds
			t.Error("another scale: ", whole, inside, page, err)
		}
	})

	// An open window goes to what was asked for, and there is still one.
	first, pages := w.hwnd, count("GET /")
	if !w.open("#places") {
		t.Fatal("it does not go on")
	}
	until(t, "the page once more", func() bool { return count("GET /") == pages+1 })
	if w.hwnd != first {
		t.Error("there is a second window")
	}
	w.desk.now(w.close)
	if w.hwnd != 0 || w.web != nil || w.controller != nil {
		t.Error("something of it is left")
	}
	if !w.open("") {
		t.Error("it does not open a second time")
	}
	w.desk.now(w.close)
	select {
	case more := <-gone:
		t.Error("and it has opened ", more)
	default:
	}
}

func TestOwnerOfAConnection(t *testing.T) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	mine, err := net.Dial("tcp4", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	c, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	from, to := netip.MustParseAddrPort(c.RemoteAddr().String()), netip.MustParseAddrPort(c.LocalAddr().String())
	if who, err := processOf(from, to); err != nil || int(who) != os.Getpid() || !isMine(c) {
		t.Error(who, err)
	}
	if who, err := processOf(to, netip.AddrPortFrom(from.Addr(), 1)); err == nil {
		t.Error("nobody has that one: ", who)
	}
	if isOurs(4) { // the system
		t.Error("the system is not this person")
	}
	_, _ = mine.Close(), c.Close()
	until(t, "the end of the connection", func() bool { _, err := processOf(from, to); return err != nil })
	// The list has each one as soon as it is there.
	for n := range 300 {
		mine, err := net.Dial("tcp4", l.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		c, err := l.Accept()
		if err != nil {
			t.Fatal(err)
		}
		if !isMine(c) {
			t.Fatal("not the one of connection ", n)
		}
		_, _ = mine.Close(), c.Close()
	}
}

func TestBrowsers(t *testing.T) {
	for program, can := range map[string]bool{
		`C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe`: true,
		`C:\Program Files\Google\Chrome\Application\chrome.EXE`:        true,
		`C:\Program Files\Mozilla Firefox\firefox.exe`:                 false,
		`C:\Windows\System32\chrome`:                                   false,
		``:                                                             false,
	} {
		if canAlone(program) != can {
			t.Error(program)
		}
	}
	for _, address := range []string{`C:\Windows\System32\calc.exe`, "file:///C:/", "ms-settings:", "", " https://iogrid.org"} {
		if browse(address) == nil {
			t.Errorf("it opens %q", address)
		}
	}
	t.Log("the browser here: ", filepath.Base(standard()))
}

// The trial on a Windows says what the network is called, for only an administrator can call it something.
func TestNetworkIsCalled(t *testing.T) {
	card, isWiFi, err := computer.Beside()
	if err != nil {
		t.Skip("there is no network here: ", err)
	}
	isPublic, err := calledPublic(card)
	t.Logf("public %v, Wi-Fi %v, %v", isPublic, isWiFi, err)
	if is := os.Getenv("THIS_NETWORK_IS"); is != "" && (err != nil || isPublic != (is == "Public")) {
		t.Errorf("Windows calls it %s", is)
	}
	if _, err := calledPublic(windows.GUID{Data1: 1}); err == nil {
		t.Error("there is no such card")
	}
}

// Another person can lead our folder anywhere. The system, which takes it away, must not follow.
func TestForgetStaysInThatHome(t *testing.T) {
	home, other := t.TempDir(), t.TempDir()
	keep := filepath.Join(other, "keep")
	local := filepath.Join(home, "AppData", "Local")
	if err := errors.Join(os.WriteFile(keep, nil, 0o600), os.MkdirAll(filepath.Join(local, ownFolder, "WebView2", "x"), 0o700)); err != nil {
		t.Fatal(err)
	}
	link := func(from string) {
		t.Helper()
		if out, err := exec.Command("cmd.exe", "/c", "mklink", "/J", from, other).CombinedOutput(); err != nil {
			t.Fatal(string(out), err)
		}
	}
	left := func() []string {
		all, _ := os.ReadDir(local)
		var names []string
		for _, one := range all {
			names = append(names, one.Name())
		}
		return names
	}
	// Whoever is still in the account keeps the sign-in, and nothing else.
	session := filepath.Join(local, ownFolder, "session")
	if err := errors.Join(os.WriteFile(session, []byte("sealed"), 0o600), os.WriteFile(filepath.Join(local, ownFolder, "places"), nil, 0o600)); err != nil {
		t.Fatal(err)
	}
	link(filepath.Join(local, ownFolder, "WebView2", "elsewhere"))
	err := forget(home, false)
	all, _ := os.ReadDir(filepath.Dir(session))
	if is, _ := os.ReadFile(session); err != nil || len(all) != 1 || string(is) != "sealed" {
		t.Errorf("the sign-in does not stay alone: %v %q %v", all, is, err)
	}
	if err := errors.Join(forget(home, true), os.MkdirAll(filepath.Join(local, ownFolder, "WebView2"), 0o700)); err != nil {
		t.Fatal(err)
	}
	link(filepath.Join(local, ownFolder, "WebView2", "elsewhere"))
	if err := forget(home, false); err != nil || len(left()) != 0 {
		t.Error("a link inside: ", left(), err)
	}
	for _, isOut := range []bool{true, false} {
		link(filepath.Join(local, ownFolder))
		if err := errors.Join(os.WriteFile(filepath.Join(other, "session"), nil, 0o600), forget(home, isOut)); err != nil || len(left()) != 0 {
			t.Error("the folder is a link: ", left(), err)
		}
		if _, err := os.Stat(filepath.Join(other, "session")); err != nil {
			t.Error("it has gone through the link: ", err)
		}
	}
	if err := os.Remove(local); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(other, ownFolder), 0o700); err != nil {
		t.Fatal(err)
	}
	link(local)
	_ = forget(home, false) // an error is fine, going there is not
	if _, err := os.Stat(filepath.Join(other, ownFolder)); err != nil {
		t.Error("it has gone out of that home")
	}
	if _, err := os.Stat(keep); err != nil {
		t.Error("it has taken something else away")
	}
	if err := forget(filepath.Join(home, "nobody"), false); err != nil {
		t.Error("a home that is not there: ", err)
	}
}
