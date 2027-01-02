//go:build linux || windows

package app

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"regexp"
	"strings"
	"testing"
	"time"
)

func openDoor(t *testing.T) (d *door, address string) {
	t.Helper()
	d = newDoor(Panel(pretend()))
	address, err := d.address()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.server.Close() })
	return d, address
}

// browser is one that keeps its cookies.
func browser() *http.Client {
	jar, _ := cookiejar.New(nil)
	return &http.Client{Jar: jar, Timeout: 5 * time.Second}
}

func get(t *testing.T, c *http.Client, address string) (*http.Response, string) {
	t.Helper()
	r, err := c.Get(address)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Body.Close() }()
	b, _ := io.ReadAll(r.Body)
	return r, string(b)
}

func TestDoorOpensOnce(t *testing.T) {
	d, address := openDoor(t)
	mine := browser()
	r, page := get(t, mine, address)
	if r.StatusCode != http.StatusOK || r.Request.URL.Path != "/" || !strings.Contains(page, "ioGrid VPN") {
		t.Fatal(r.Status, r.Request.URL, page)
	}
	if r, _ := get(t, mine, "http://"+d.host+"/here"); r.StatusCode != http.StatusOK {
		t.Error("the page cannot ask: ", r.Status)
	}
	if r, _ := get(t, browser(), address); r.StatusCode != http.StatusForbidden {
		t.Error("the key opens twice")
	}
	if r, _ := get(t, browser(), "http://"+d.host+"/"); r.StatusCode != http.StatusForbidden {
		t.Error("it opens without a key")
	}
	if r, _ := get(t, browser(), "http://"+d.host+"/open/"); r.StatusCode != http.StatusForbidden {
		t.Error("it opens with an empty key")
	}
	second, err := d.address()
	if err != nil {
		t.Fatal(err)
	}
	d.mu.Lock()
	d.keys[second[strings.LastIndex(second, "/")+1:]] = key{until: time.Now()}
	d.mu.Unlock()
	if r, _ := get(t, browser(), second); r.StatusCode != http.StatusForbidden {
		t.Error("an old key opens")
	}
}

func TestCookieOfTheDoor(t *testing.T) {
	_, address := openDoor(t)
	c := browser()
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	r, _ := get(t, c, address)
	all := r.Cookies()
	if len(all) != 1 || !all[0].HttpOnly || all[0].SameSite != http.SameSiteStrictMode || all[0].Domain != "" || all[0].MaxAge != 0 {
		t.Error(all)
	}
	if r.Header.Get("Location") != "/" || r.Header.Get("Referrer-Policy") != "no-referrer" {
		t.Error(r.Header)
	}
}

// What a website can make a browser ask, with the cookie, as if the browser had let it out.
func TestDoorTakesOnlyItsOwnPage(t *testing.T) {
	d, address := openDoor(t)
	mine := browser()
	get(t, mine, address)
	own, port := "http://"+d.host, d.host[strings.LastIndex(d.host, ":"):]
	for _, c := range []struct {
		name, method, path, host, origin, site string
		code                                   int
	}{
		{"our page", "POST", "/ask", "", own, "same-origin", 200},
		{"our page in a browser that does not say from where", "POST", "/ask", "", own, "", 200},
		{"our page looks", "GET", "/here", "", "", "same-origin", 200},
		{"a website sends a form", "POST", "/ask", "", "https://example.com", "cross-site", 403},
		{"a website without an origin", "POST", "/ask", "", "null", "cross-site", 403},
		{"something without an origin", "POST", "/ask", "", "", "", 403},
		{"a page of another program here", "POST", "/ask", "", "http://127.0.0.1:1", "same-site", 403},
		{"the same port with another name", "POST", "/ask", "", "http://localhost" + port, "cross-site", 403},
		{"a picture in another page here", "GET", "/here", "", "", "same-site", 403},
		{"a link in a website", "GET", "/", "", "", "cross-site", 403},
		{"a name that points here", "GET", "/here", "example.com" + port, "", "same-origin", 403},
		{"a name that points here, with an order", "POST", "/ask", "example.com" + port, "http://example.com" + port, "same-origin", 403},
		{"localhost", "GET", "/", "localhost" + port, "", "none", 403},
		{"asking first whether it may", "OPTIONS", "/ask", "", "https://example.com", "cross-site", 403},
	} {
		r, err := http.NewRequest(c.method, own+c.path, strings.NewReader(`{"do":"off"}`))
		if err != nil {
			t.Fatal(err)
		}
		if c.host != "" {
			r.Host = c.host
		}
		for name, value := range map[string]string{"Origin": c.origin, "Sec-Fetch-Site": c.site} {
			if value != "" {
				r.Header.Set(name, value)
			}
		}
		// A jar would hold the cookie back for another host, and then something else would have refused it.
		for _, k := range mine.Jar.Cookies(r.URL) {
			r.AddCookie(k)
		}
		answer, err := http.DefaultTransport.RoundTrip(r)
		if err != nil {
			t.Fatal(c.name, err)
		}
		_ = answer.Body.Close()
		if answer.StatusCode != c.code {
			t.Errorf("%s: %s", c.name, answer.Status)
		}
		for name := range answer.Header {
			if strings.HasPrefix(name, "Access-Control-") {
				t.Error(c.name, name)
			}
		}
	}
}

// Each answer proves that it is ours, for its own question. What the page does with that is in stranger.mjs.
func TestDoorProvesItself(t *testing.T) {
	d, address := openDoor(t)
	first := d.server
	t.Cleanup(func() { _ = first.Close() })
	secrets := map[string]bool{}
	for range 2 {
		mine := browser()
		_, page := get(t, mine, address)
		found := regexp.MustCompile(`<data id="secret" value="([A-Z2-7]{26})" hidden>`).FindStringSubmatch(page)
		if found == nil || secrets[found[1]] {
			t.Fatal("the page has no secret of its own: ", page[max(0, len(page)-200):])
		}
		secrets[found[1]] = true
		if strings.Contains(address, found[1]) {
			t.Error("the secret is in the address")
		}
		ask := func(c *http.Client, question string) http.Header {
			r, err := http.NewRequest("GET", "http://"+d.host+"/here", nil)
			if err != nil {
				t.Fatal(err)
			}
			r.Header.Set("Iogrid-Question", question)
			answer, err := c.Do(r)
			if err != nil {
				t.Fatal(err)
			}
			_ = answer.Body.Close()
			if strings.Contains(fmt.Sprint(answer.Header), found[1]) {
				t.Error("the secret is in an answer")
			}
			return answer.Header
		}
		for _, question := range []string{"1", "2"} {
			h := hmac.New(sha256.New, []byte(found[1]))
			_, _ = io.WriteString(h, question)
			if got, want := ask(mine, question).Get("Iogrid-Proof"), hex.EncodeToString(h.Sum(nil)); got != want {
				t.Errorf("%s: %q, not %q", question, got, want)
			}
		}
		if got := ask(browser(), "1").Get("Iogrid-Proof"); got != "" {
			t.Error("who has not come in by the key gets a proof: ", got)
		}
		// The next time it opens.
		d.mu.Lock()
		_, d.server = d.server.Close(), nil
		d.mu.Unlock()
		var err error
		if address, err = d.address(); err != nil {
			t.Fatal(err)
		}
	}
}

// The address and the code of a sign-in come sealed. Why is in stranger.mjs.
func TestDoorOpensWhatIsSealed(t *testing.T) {
	d, address := openDoor(t)
	mine := browser()
	get(t, mine, address)
	const order, no = `{"do":"use","code":"123456"}`, `{"error":"not_understood"}`
	sealed := func(secret string) []byte {
		key := sha256.Sum256([]byte(secret))
		b, err := aes.NewCipher(key[:])
		if err != nil {
			t.Fatal(err)
		}
		box, err := cipher.NewGCM(b)
		if err != nil {
			t.Fatal(err)
		}
		once := []byte(rand.Text()[:box.NonceSize()])
		return box.Seal(once, once, []byte(order), nil)
	}
	for _, c := range []struct {
		what   string
		body   []byte
		answer string
	}{{"ours", sealed(d.secret), order}, {"of another page", sealed("another"), no}, {"not sealed", []byte(order), no}, {"nothing", nil, no}} {
		r, err := http.NewRequest("POST", "http://"+d.host+"/ask", bytes.NewReader(c.body))
		if err != nil {
			t.Fatal(err)
		}
		r.Header.Set("Origin", "http://"+d.host)
		r.Header.Set("Iogrid-Sealed", "1")
		got, err := mine.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(got.Body)
		_ = got.Body.Close()
		if strings.TrimSpace(string(b)) != c.answer {
			t.Errorf("%s: %s %s", c.what, got.Status, b)
		}
	}
}

// Another account of the computer gets nothing, with the right key too.
func TestDoorIsClosedToOtherAccounts(t *testing.T) {
	d := newDoor(Panel(pretend()))
	d.isMine = func(net.Conn) bool { return false } // so we are somebody else
	defer func() { _ = d.server.Close() }()
	for _, to := range []string{"", "https://iogrid.org/connect#s=secret"} {
		address, err := d.leadTo(to)
		if err != nil {
			t.Fatal(err)
		}
		if r, err := browser().Get(address); err == nil {
			_ = r.Body.Close()
			t.Error("another account gets an answer: ", r.Status, r.Header)
		}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.keys) != 2 {
		t.Error("its knock has used up a key")
	}
}

func TestDoorClosesWhenNobodyLooks(t *testing.T) {
	d := newDoor(Panel(pretend()))
	d.quiet = time.Second
	over := make(chan struct{}, 9)
	d.closed = func() { over <- struct{}{} }
	address, err := d.address()
	if err != nil {
		t.Fatal(err)
	}
	c, first := browser(), d.host
	get(t, c, address)
	for range 10 {
		time.Sleep(150 * time.Millisecond)
		if r, _ := get(t, c, "http://"+d.host+"/here"); r.StatusCode != http.StatusOK {
			t.Fatal("it has closed while somebody looks")
		}
	}
	// Knocking without the cookie keeps nothing open.
	stop := make(chan struct{})
	go func() {
		for {
			select {
			case <-stop:
				return
			case <-time.After(20 * time.Millisecond):
				if r, err := http.Get("http://" + first + "/"); err == nil {
					_ = r.Body.Close()
				}
			}
		}
	}()
	select {
	case <-over:
	case <-time.After(5 * time.Second):
		t.Error("it stays open")
	}
	close(stop)
	if _, err := net.Dial("tcp4", first); err == nil {
		t.Error("somebody still listens")
	}
	if d.isOpen() {
		t.Error("it says that it is open")
	}
	address, err = d.address()
	if err != nil {
		t.Fatal(err)
	}
	if r, _ := get(t, browser(), address); r.StatusCode != http.StatusOK {
		t.Error("it does not open again")
	}
}
