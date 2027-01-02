package app

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/iogrid/iogrid/vpn/computer"
)

// pretend is a computer whose service gives back what it was asked.
func pretend() Computer {
	return Computer{
		Ask:  func(_ context.Context, line []byte) ([]byte, error) { return line, nil },
		Here: func() (float64, float64, bool) { return 47.4, 8.5, true },
	}
}

func request(h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
	return w
}

func TestPanelHandsOn(t *testing.T) {
	h := Panel(pretend())
	for _, c := range []struct{ method, path, body, answer string }{
		{"POST", "/ask", `{"do":"on","place":"gb-london"}`, `{"do":"on","place":"gb-london"}`},
		{"POST", "/ask", `{"do":"month","code":"` + strings.Repeat("A", 300) + `"}`, `{"error":"not_understood"}`},
		{"POST", "/ask", "{\"do\":\"off\"}\n{\"do\":\"on\"}", `{"error":"not_understood"}`},
		{"POST", "/ask", ``, `{"error":"not_understood"}`},
		{"GET", "/here", ``, `{"east":8.5,"north":47.4}`},
	} {
		if w := request(h, c.method, c.path, c.body); w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != c.answer {
			t.Errorf("%s %s: %d %s", c.path, c.body, w.Code, w.Body)
		}
	}
	// A page of somebody else may make the browser ask in this way, and nothing may change then.
	if w := request(h, "GET", "/ask", ""); w.Code == http.StatusOK {
		t.Error("it takes an order without a body")
	}

	nobody := pretend()
	nobody.Ask = func(context.Context, []byte) ([]byte, error) { return nil, computer.ErrNoService }
	nobody.Here = func() (float64, float64, bool) { return 0, 0, false }
	h = Panel(nobody)
	if w := request(h, "POST", "/ask", `{"do":"status"}`); strings.TrimSpace(w.Body.String()) != `{"error":"silent"}` {
		t.Error("without a service: ", w.Body)
	}
	if w := request(h, "GET", "/here", ""); strings.TrimSpace(w.Body.String()) != `{}` {
		t.Error("without a time zone: ", w.Body)
	}
}

// Only Windows closes the printers and disks beside it, and the page asks nowhere else twice.
func TestBeside(t *testing.T) {
	c, opened := pretend(), 0
	if w := request(Panel(c), "GET", "/beside", ""); strings.TrimSpace(w.Body.String()) != `{}` {
		t.Error("on another system: ", w.Body)
	}
	if w := request(Panel(c), "POST", "/settings", ""); w.Code != http.StatusOK {
		t.Error("on another system: ", w.Code)
	}
	isClosed := true
	c.IsClosed, c.Settings = func() bool { return isClosed }, func() error { opened++; return errors.New("no page") }
	h := Panel(c)
	if w := request(h, "GET", "/beside", ""); strings.TrimSpace(w.Body.String()) != `{"closed":true}` {
		t.Error("closed: ", w.Body)
	}
	isClosed = false
	if w := request(h, "GET", "/beside", ""); strings.TrimSpace(w.Body.String()) != `{"closed":false}` {
		t.Error("open: ", w.Body)
	}
	if w := request(h, "GET", "/settings", ""); w.Code == http.StatusOK || opened != 0 {
		t.Error("a link opens the settings")
	}
	if w := request(h, "POST", "/settings", ""); w.Code != http.StatusOK || opened != 1 {
		t.Error("the button: ", w.Code, opened)
	}
}

// Every file of the page is served with its kind, and nothing else is.
func TestFilesOfThePage(t *testing.T) {
	h := Panel(pretend())
	all, err := fs.ReadDir(files, "panel")
	if err != nil || len(all) != len(kinds) {
		t.Fatal(len(all), "files, and kinds for", len(kinds), err)
	}
	for _, f := range all {
		path := "/" + f.Name()
		if f.Name() == "index.html" {
			path = "/"
		}
		w := request(h, "GET", path, "")
		if w.Code != http.StatusOK || w.Header().Get("Content-Type") != kinds[f.Name()] || w.Body.Len() == 0 {
			t.Error(path, w.Code, w.Header())
		}
		if !strings.Contains(w.Header().Get("Content-Security-Policy"), "default-src 'none'") || w.Header().Get("Cache-Control") != "no-store" {
			t.Error(path, w.Header())
		}
		// The rules above forbid it, and then a part of the page would be missing.
		for _, outside := range []string{"<style", "style=", "<script>", "onclick=", "@import", "url("} {
			if !strings.HasSuffix(f.Name(), ".css") && path != "/" {
				break
			}
			if strings.Contains(w.Body.String(), outside) {
				t.Error(path, "has", outside)
			}
		}
	}
	if w := request(h, "GET", "/../app.go", ""); w.Code == http.StatusOK {
		t.Error("it serves other files")
	}
}

// The places and the large crossings are those of the iPhone.
func TestPlacesAreThoseOfTheIPhone(t *testing.T) {
	theirs, err := os.ReadFile("../../mobile/iphone/Common/Place.swift")
	if errors.Is(err, fs.ErrNotExist) {
		t.Skip("only vpn/ is here")
	}
	ours, _ := files.ReadFile("panel/places.js")
	hub, place := regexp.MustCompile(`"[a-z]{2}-[a-z-]+",`), regexp.MustCompile(`"([a-z]{2}-[a-z-]+"): [\[(]("[^\])]+)[\])],`)
	hubs := slices.Equal(hub.FindAllString(string(theirs), -1), hub.FindAllString(string(ours), -1))
	a, b := place.FindAllStringSubmatch(string(theirs), -1), place.FindAllStringSubmatch(string(ours), -1)
	same := slices.EqualFunc(a, b, func(a, b []string) bool { return slices.Equal(a[1:], b[1:]) })
	if !hubs || !same || len(a) < 30 {
		t.Errorf("hubs %v, places %v: %d there, %d here", hubs, same, len(a), len(b))
	}
}

// The globe is that of the iPhone.
func TestLandIsThatOfTheIPhone(t *testing.T) {
	theirs, err := os.ReadFile("../../mobile/iphone/Common/land.bin")
	if errors.Is(err, fs.ErrNotExist) {
		t.Skip("only vpn/ is here")
	}
	ours, err2 := files.ReadFile("panel/land.bin")
	if err != nil || err2 != nil || !bytes.Equal(ours, theirs) {
		t.Error("copy mobile/iphone/Common/land.bin to vpn/app/panel", err, err2)
	}
}

func TestSign(t *testing.T) {
	seen := map[string]bool{}
	for _, s := range []*computer.Status{nil, {State: computer.On, Since: "x"}, {State: computer.Connecting},
		{State: computer.Connecting, Since: "x", Reason: computer.NoAnswer}, {State: computer.Connecting, Reason: computer.Offline}} {
		sign := SignOf(s)
		if seen[sign.Words] {
			t.Error("twice: ", sign.Words)
		}
		seen[sign.Words] = true
		for _, size := range []int{16, 22, 48} {
			p := sign.Picture(size)
			drawn := 0
			for i := 3; i < len(p.Pix); i += 4 {
				if p.Pix[i] > 128 {
					drawn++
				}
			}
			if all := size * size; drawn < all/8 || drawn > all*4/5 {
				t.Errorf("%s: %d of %d dots at %d", sign.Words, drawn, all, size)
			}
		}
	}
	for _, off := range []computer.State{computer.Off, computer.Failed} {
		if SignOf(&computer.Status{State: off}) != SignOf(nil) {
			t.Error("another sign for ", off)
		}
	}
}
