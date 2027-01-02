package app

import (
	"bytes"
	"context"
	"fmt"
	"log"
	"net/http"
	"runtime"
	"slices"
	"strings"
	"time"
	"unsafe"

	"github.com/wailsapp/go-webview2/webviewloader"
	"golang.org/x/sys/windows"
)

// home is where the page lies in the window. It exists nowhere: every request ends in this program, and nothing listens.
const home = "https://iogrid-vpn.invalid/"

const windowStyle = 0x00C00000 | 0x00080000 | 0x00020000 // a title, the menu of Windows, and a button that makes it small

// window is the panel in a window of its own, with the WebView2 of Windows. Each thing below belongs to the desk.
type window struct {
	desk   *desk
	panel  http.Handler
	folder string // where its browser keeps what it needs
	browse func(address string) error

	hwnd       windows.HWND // 0: it is closed
	dpi        int          // the scale that it has now, 96 is 100 %
	maker      *com         // ICoreWebView2Environment
	controller *com
	web        *com
	shown      []func(bool) // who waits until it is there
	visits     int
	failed     time.Time // when its browser has ended by itself
	icons      [2]uintptr
}

// open shows the panel, or says that this computer has no WebView2 that works.
func (w *window) open(page string) bool {
	if v, err := webviewloader.GetAvailableCoreWebView2BrowserVersionString(""); err != nil || v == "" {
		return false
	}
	is := make(chan bool, 1)
	w.desk.do(func() { w.show(page, func(yes bool) { is <- yes }) })
	select {
	case yes := <-is:
		return yes
	case <-time.After(30 * time.Second):
		log.Print("the window: its browser does not come")
		w.desk.do(w.close)
		return false
	}
}

func (w *window) show(page string, shown func(bool)) {
	if w.hwnd != 0 {
		const restore = 9
		_, _, _ = showWindow.Call(uintptr(w.hwnd), restore)
		_, _, _ = setForegroundWindow.Call(uintptr(w.hwnd))
		if w.web == nil {
			w.shown = append(w.shown, shown)
			return
		}
		if page != "" {
			w.goTo(page)
		}
		shown(true)
		return
	}
	if err := w.begin(page); err != nil {
		log.Print("the window: ", err)
		w.close()
		shown(false)
		return
	}
	w.shown = append(w.shown, shown)
}

// goTo loads the page anew: one that is there already would not hear that it is to show something else.
func (w *window) goTo(page string) {
	w.visits++
	_ = w.web.call(5, uintptr(unsafe.Pointer(utf16(fmt.Sprintf("%s?%d%s", home, w.visits, page)))))
}

// begin makes the window, and asks for its browser. That one comes a moment later.
func (w *window) begin(page string) error {
	at, dpi := w.place()
	w.dpi = dpi
	h, err := newWindow("iogrid-vpn-panel", "ioGrid VPN", windowStyle, 0, at, w.hears)
	if err != nil {
		return err
	}
	w.hwnd = h
	w.looks()
	if picture, err := files.ReadFile("panel/icon.png"); err == nil {
		for i, size := range []int{16, 32} {
			w.icons[i] = iconOf(picture, size*dpi/96)
			_, _, _ = sendMessage.Call(uintptr(h), wmSetIcon, uintptr(i), w.icons[i])
		}
	}
	const showNormal = 1
	_, _, _ = showWindow.Call(uintptr(h), showNormal)
	_, _, _ = setForegroundWindow.Call(uintptr(h))

	// Each answer may come when this window has been closed already, and another one is there.
	fails := func(why error) {
		log.Print("the window: ", why)
		if w.hwnd == h {
			w.close()
		}
	}
	return webviewloader.CreateCoreWebView2EnvironmentWithOptions(made(func(code webviewloader.HRESULT, maker *com) {
		if w.hwnd != h {
			return
		}
		if code < 0 || maker == nil {
			fails(fmt.Errorf("no browser: %x", uint32(code)))
			return
		}
		maker.hold()
		w.maker = maker
		l, err := newListener("{6c4819f3-c9b7-4260-8127-c9f5bde7f68c}", func(code int32, controller *com) {
			if w.hwnd != h {
				if controller != nil {
					_ = controller.call(24) // Close
				}
				return
			}
			if code < 0 || controller == nil {
				fails(fmt.Errorf("no page: %x", uint32(code)))
				return
			}
			controller.hold()
			w.controller = controller
			if err := w.furnish(page); err != nil {
				fails(err)
			}
		})
		if err == nil {
			defer l.letGo()
			err = maker.call(3, uintptr(h), uintptr(unsafe.Pointer(l))) // CreateCoreWebView2Controller
		}
		if err != nil {
			fails(err)
		}
	}), webviewloader.WithUserDataFolder(w.folder))
}

// made hears that the browser is there.
type made func(code webviewloader.HRESULT, maker *com)

func (m made) EnvironmentCompleted(code webviewloader.HRESULT, maker *webviewloader.ICoreWebView2Environment) webviewloader.HRESULT {
	m(code, (*com)(unsafe.Pointer(maker)))
	return 0
}

// furnish puts the page into the window.
func (w *window) furnish(page string) (err error) {
	if w.web, err = w.controller.get(25); err != nil { // get_CoreWebView2
		return err
	}
	settings, err := w.web.get(3)
	if err != nil {
		return err
	}
	defer settings.release()
	for _, place := range []int{
		6,  // put_IsWebMessageEnabled
		10, // put_IsStatusBarEnabled
		12, // put_AreDevToolsEnabled
		16, // put_AreHostObjectsAllowed
		20, // put_IsBuiltInErrorPageEnabled
	} {
		if err := settings.call(place, 0); err != nil {
			return err
		}
	}
	// What a browser does besides: its keys for printing and searching, remembering what was typed (a code here), and asking
	// Microsoft about each page. An old one cannot leave it.
	if more, err := settings.as("{9e6b0e8f-86ad-4e81-8147-a9b5edb68650}"); err == nil { // ICoreWebView2Settings8
		_ = more.call(24, 0) // put_AreBrowserAcceleratorKeysEnabled
		_ = more.call(28, 0) // put_IsGeneralAutofillEnabled
		_ = more.call(36, 0) // put_IsReputationCheckingRequired
		more.release()
	}
	w.looks()
	w.fits()

	const all = 0 // kinds of requests
	if err := w.web.call(57, uintptr(unsafe.Pointer(utf16(home+"*"))), all); err != nil {
		return err
	}
	for _, one := range []struct {
		place int
		id    string
		hear  func(*com)
	}{
		{55, "{ab00b74c-15f1-4646-80e8-e76341d25d71}", w.requested},
		{7, "{9adbe429-f36d-432b-9ddc-f8881fbd76e3}", func(what *com) { w.leads(what, 8) }},  // NavigationStarting, put_Cancel
		{44, "{d4c185fe-c81c-4989-97af-2d3fa7ab5651}", func(what *com) { w.leads(what, 6) }}, // NewWindowRequested, put_Handled
		{25, "{79e0aea4-990b-42d9-aa1d-0fcc2e5bc7f1}", w.fell},
	} {
		if err := w.web.on(one.place, one.id, one.hear); err != nil {
			return err
		}
	}
	w.goTo(page)
	_ = w.controller.call(12, 0) // MoveFocus: the keys go into the page
	w.tellAll(true)
	return nil
}

func (w *window) tellAll(is bool) {
	all := w.shown
	w.shown = nil
	for _, shown := range all {
		shown(is)
	}
}

func (w *window) close() {
	if w.hwnd == 0 {
		return
	}
	h := w.hwnd
	w.hwnd = 0
	if w.controller != nil {
		_ = w.controller.call(24) // Close: its browser ends
	}
	for _, c := range []**com{&w.web, &w.controller, &w.maker} {
		(*c).release()
		*c = nil
	}
	closeWindow(h)
	for i, icon := range w.icons {
		_, _, _ = destroyIcon.Call(icon)
		w.icons[i] = 0
	}
	w.tellAll(false)
}

// fell: its browser has ended by itself. It comes back once; after that the person asks for it.
func (w *window) fell(what *com) {
	var kind uint32
	const browserEnded, pageEnded = 0, 1
	if what.call(3, uintptr(unsafe.Pointer(&kind))) != nil || kind != browserEnded && kind != pageEnded {
		return
	}
	w.desk.do(func() { // not inside its own call
		isNew := time.Since(w.failed) > time.Minute
		w.failed = time.Now()
		w.close()
		if isNew {
			w.show("", func(bool) {})
		}
	})
}

// leads: a link, or anything else that wants to show another page. That is for the person's browser, never for this window.
func (w *window) leads(what *com, stop int) {
	address, err := what.text(3)
	isNewWindow := stop == 6
	if err == nil && !isNewWindow && strings.HasPrefix(address, home) {
		return
	}
	_ = what.call(stop, 1)
	if strings.HasPrefix(address, "https://") || strings.HasPrefix(address, "http://") {
		go func() { _ = w.browse(address) }()
	}
}

// requested answers what the page asks, from the panel inside this program.
func (w *window) requested(what *com) {
	r, err := requestOf(what)
	if err != nil {
		log.Print("the window: ", err)
		return
	}
	later, err := what.get(6) // GetDeferral
	if err != nil {
		log.Print("the window: ", err)
		return
	}
	what.hold()
	maker := w.maker
	maker.hold()
	// A list of places may take seconds, and "off" must not wait for it.
	go func() {
		a := answered{head: http.Header{}, code: http.StatusOK}
		w.panel.ServeHTTP(&a, r)
		w.desk.do(func() {
			defer maker.release()
			defer what.release()
			defer later.release()
			if err := a.give(maker, what); err != nil && w.hwnd != 0 {
				log.Print("the window: ", err)
			}
			_ = later.call(3) // Complete
		})
	}()
}

func requestOf(what *com) (*http.Request, error) {
	asked, err := what.get(3) // get_Request
	if err != nil {
		return nil, err
	}
	defer asked.release()
	address, err := asked.text(3)
	if err != nil {
		return nil, err
	}
	method, err := asked.text(5)
	if err != nil {
		return nil, err
	}
	var body []byte
	content, err := asked.get(7)
	if err != nil {
		return nil, err
	}
	if content != nil {
		defer content.release()
		if body, err = content.read(mostSignIn + 1); err != nil {
			return nil, err
		}
	}
	// An order goes through also when the window is closed before its answer.
	return http.NewRequestWithContext(context.Background(), method, address, bytes.NewReader(body))
}

// answered keeps an answer until the desk gives it to the page.
type answered struct {
	head http.Header
	code int
	body bytes.Buffer
}

func (a *answered) Header() http.Header         { return a.head }
func (a *answered) WriteHeader(code int)        { a.code = code }
func (a *answered) Write(b []byte) (int, error) { return a.body.Write(b) }

func (a *answered) give(maker, what *com) error {
	var lines []string
	for name, values := range a.head {
		for _, v := range values {
			lines = append(lines, name+": "+v)
		}
	}
	slices.Sort(lines)
	content := streamOf(a.body.Bytes())
	defer content.release()
	var response *com
	if err := maker.call(4, uintptr(unsafe.Pointer(content)), uintptr(a.code), uintptr(unsafe.Pointer(utf16(http.StatusText(a.code)))),
		uintptr(unsafe.Pointer(utf16(strings.Join(lines, "\r\n")))), uintptr(unsafe.Pointer(&response))); err != nil { // CreateWebResourceResponse
		return err
	}
	defer response.release()
	return what.call(5, uintptr(unsafe.Pointer(response))) // put_Response
}

// MARK: its place, its size, its colours

// framed is the window around a page of this size.
func framed(wide, high int32, dpi int) rect {
	r := rect{0, 0, wide, high}
	_, _, _ = adjustWindowRectExForDpi.Call(uintptr(unsafe.Pointer(&r)), windowStyle, 0, 0, uintptr(dpi))
	return r
}

// place is a corner of the screen beside the clock.
func (w *window) place() (at rect, dpi int) {
	bar := taskbar()
	dpi = scale(bar)
	at = framed(int32(Width*dpi/96), int32(Height*dpi/96), dpi)
	const nearest = 2
	screen, _, _ := monitorFromWindow.Call(bar, nearest)
	info := struct {
		size      uint32
		all, free rect
		flags     uint32
	}{}
	info.size = uint32(unsafe.Sizeof(info))
	if is, _, _ := getMonitorInfo.Call(screen, uintptr(unsafe.Pointer(&info))); is == 0 {
		return at, dpi
	}
	gap := int32(12 * dpi / 96)
	wide, high := min(at.Right-at.Left, info.free.Right-info.free.Left), min(at.Bottom-at.Top, info.free.Bottom-info.free.Top)
	right, bottom := max(info.free.Right-gap, info.free.Left+wide), max(info.free.Bottom-gap, info.free.Top+high)
	return rect{right - wide, bottom - high, right, bottom}, dpi
}

// fits lays the page over the whole window.
func (w *window) fits() {
	if w.controller == nil {
		return
	}
	var r rect
	_, _, _ = getClientRect.Call(uintptr(w.hwnd), uintptr(unsafe.Pointer(&r)))
	if runtime.GOARCH == "arm64" { // there so much fits into two registers, and here it is handed over by its address
		_ = w.controller.call(6, uintptr(uint32(r.Left))|uintptr(uint32(r.Top))<<32, uintptr(uint32(r.Right))|uintptr(uint32(r.Bottom))<<32)
		return
	}
	_ = w.controller.call(6, uintptr(unsafe.Pointer(&r))) // put_Bounds
}

// ground is the colour of the page (panel.css, --night), so nothing flashes before the page is there.
func ground() (r, g, b uint32) {
	if isDark() {
		return 0x05, 0x0a, 0x1c
	}
	return 0xf1, 0xf6, 0xfe
}

// looks gives the window the colours that the person has chosen.
func (w *window) looks() {
	const darkTitle = 20 // DWMWA_USE_IMMERSIVE_DARK_MODE
	var is int32
	if isDark() {
		is = 1
	}
	_ = windows.DwmSetWindowAttribute(w.hwnd, darkTitle, unsafe.Pointer(&is), uint32(unsafe.Sizeof(is)))
	_, _, _ = invalidateRect.Call(uintptr(w.hwnd), 0, 1)
	if w.controller == nil {
		return
	}
	if more, err := w.controller.as("{c979903e-d4ca-4228-92eb-47ee3fa96eab}"); err == nil { // ICoreWebView2Controller2
		defer more.release()
		r, g, b := ground()
		_ = more.call(27, uintptr(0xff|r<<8|g<<16|b<<24)) // put_DefaultBackgroundColor
	}
}

// hears is what the window does with a message of Windows.
func (w *window) hears(message uint32, wide, long uintptr) (uintptr, bool) {
	switch message {
	case wmClose:
		w.close()
		return 0, true
	case wmEraseBkgnd:
		var all rect
		_, _, _ = getClientRect.Call(uintptr(w.hwnd), uintptr(unsafe.Pointer(&all)))
		r, g, b := ground()
		brush, _, _ := createSolidBrush.Call(uintptr(r | g<<8 | b<<16))
		_, _, _ = fillRect.Call(wide, uintptr(unsafe.Pointer(&all)), brush)
		_, _, _ = deleteObject.Call(brush)
		return 1, true
	case wmGetScaledSize: // Windows would let the frame grow like the page, but it has frames of its own for each scale
		var page rect
		_, _, _ = getClientRect.Call(uintptr(w.hwnd), uintptr(unsafe.Pointer(&page)))
		dpi := int32(uint16(wide))
		if w.dpi == 0 || dpi == 0 || page.Right == 0 { // it is small now
			return 0, false
		}
		whole := framed(page.Right*dpi/int32(w.dpi), page.Bottom*dpi/int32(w.dpi), int(dpi))
		**(**[2]int32)(unsafe.Pointer(&long)) = [2]int32{whole.Right - whole.Left, whole.Bottom - whole.Top}
		return 1, true
	case wmDpiChanged:
		w.dpi = int(uint16(wide))
		to := **(**rect)(unsafe.Pointer(&long))
		const noZOrder, noActivate = 0x0004, 0x0010
		_, _, _ = setWindowPos.Call(uintptr(w.hwnd), 0, uintptr(to.Left), uintptr(to.Top), uintptr(to.Right-to.Left), uintptr(to.Bottom-to.Top), noZOrder|noActivate)
		return 0, true
	case wmSettingChange:
		w.looks()
	}
	if w.controller == nil {
		return 0, false
	}
	switch message {
	case wmSize:
		const minimized = 1
		if wide == minimized {
			_ = w.controller.call(4, 0) // put_IsVisible: a page that nobody sees asks nobody
		} else {
			_ = w.controller.call(4, 1)
			w.fits()
		}
	case wmMove:
		_ = w.controller.call(23) // NotifyParentWindowPositionChanged
	case wmSetFocus:
		_ = w.controller.call(12, 0)
		return 0, true
	}
	return 0, false
}
