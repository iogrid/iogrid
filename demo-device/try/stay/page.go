package main

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"
)

// webs is what a phone with a browser of its own has for this.
type webs interface {
	reaches(port int) error          // the phone finds this port of the machine at its own 127.0.0.1
	addressLine() (x, y float64)     // of the browser, for a finger
	hasBrowser() (is string, _ bool) // what is in front, and whether it is the browser
}

// browses: the address of a web page that comes as a link opens in the browser, and a long one that its owner pastes there arrives whole.
// The pages are on this machine, which says what was asked of it.
func (v *visit) browses(o ofOwner) error {
	p, ok := o.(webs)
	if !ok {
		return fmt.Errorf("the trial knows no browser of this phone")
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	port := listener.Addr().(*net.TCPAddr).Port
	if err := p.reaches(port); err != nil {
		return err
	}
	asked := make(chan string, 100)
	site := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case asked <- r.RequestURI:
		default:
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, `<!doctype html><meta name="viewport" content="width=device-width"><title>A page</title><h1>A page of this machine</h1>`)
	})}
	go func() { _ = site.Serve(listener) }()
	defer site.Close()
	got := func(want string) (last string, is bool) {
		is = soon(40*time.Second, func() bool {
			for {
				select {
				case last = <-asked:
					if last == want {
						return true
					}
				default:
					return false
				}
			}
		})
		return last, is
	}

	const page = "/a/page?b=c%20d&e=f"
	v.send(fmt.Sprintf(`{"t":"link","id":1,"link":"http://127.0.0.1:%d%s"}`, port, page))
	last, is := got(page)
	v.verdict(is, "the address of a web page that comes as a link is asked for: %.200q", last)
	name, front := p.hasBrowser()
	v.verdict(front, "and the browser has the glass: %s", name)
	o.shot("a-page-by-a-link")

	// As the page of the visitor sends what he pastes: in parts of 250 letters.
	long := "/pasted?" + strings.Repeat("0123456789-", 50) + "the-end"
	rest := fmt.Sprintf("http://127.0.0.1:%d%s", port, long)
	// Over the first page of a new phone Safari lays a hint of its own, and the next touch only closes it, wherever it is: a press on the
	// address line did nothing else (iOS 26.5). So he touches the page before. The first of these pictures shows whether the hint stays
	// until then, the second one that it is gone.
	time.Sleep(3 * time.Second)
	o.shot("nobody-has-touched-it")
	v.press(0.5, 0.4)
	time.Sleep(2 * time.Second)
	o.shot("after-a-touch-on-the-page")
	v.press(p.addressLine())
	time.Sleep(3 * time.Second)
	o.shot("the-address-line")
	for rest != "" {
		n := min(250, len(rest))
		v.send(fmt.Sprintf(`{"t":"text","text":%q}`, rest[:n]))
		rest = rest[n:]
	}
	time.Sleep(6 * time.Second)
	o.shot("the-pasted-address")
	v.send(`{"t":"key","key":"enter"}`)
	last, is = got(long)
	v.verdict(is, "a pasted address of %d letters arrives whole: %.700q", len(long), last)
	o.shot("the-page-of-the-pasted-address")
	v.goesHome(o)
	return nil
}
