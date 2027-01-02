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
	"os"
	"path/filepath"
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

// The address of iogridd has a secret in it. Everybody may read what the browser was called with.
func TestSecretIsOnNoCommandLine(t *testing.T) {
	const secret = "https://iogrid.org/connect#v=1&s=5ec4e7&name=x%20y"
	folder := t.TempDir()
	called := filepath.Join(folder, "called")
	if err := os.WriteFile(filepath.Join(folder, "xdg-open"), []byte("#!/bin/sh\necho \"$@\" >"+called+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", folder+":"+os.Getenv("PATH"))
	this := pretend()
	this.Earn = &Earning{}
	a := newAgent(this, filepath.Join(folder, "places"))
	if err := this.Earn.Browse(secret); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.door.server.Close() })
	said, err := os.ReadFile(called)
	if err != nil {
		t.Fatal(err)
	}
	address := strings.TrimSpace(string(said))
	if !strings.HasPrefix(address, "http://"+a.door.host+"/open/") || strings.Contains(address, "5ec4e7") {
		t.Fatal(address)
	}
	// It leads on once, also in the browser in which the panel is open, and is no way into the panel.
	panel, err := a.door.address()
	if err != nil {
		t.Fatal(err)
	}
	with, without := browser(), browser()
	get(t, with, panel)
	with.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	without.CheckRedirect = with.CheckRedirect
	r, _ := get(t, without, address)
	if r.StatusCode != http.StatusSeeOther || r.Header.Get("Location") != secret || r.Header.Get("Cache-Control") != "no-store" ||
		r.Header.Get("Referrer-Policy") != "no-referrer" || len(r.Cookies()) != 0 {
		t.Error(r.Status, r.Header)
	}
	if r, _ := get(t, without, address); r.StatusCode != http.StatusForbidden {
		t.Error("it leads there twice: ", r.Status, r.Header)
	}
	if address, err = a.door.leadTo(secret); err != nil {
		t.Fatal(err)
	}
	for _, where := range []string{secret, "/"} {
		if r, _ := get(t, with, address); r.Header.Get("Location") != where {
			t.Error(r.Status, r.Header)
		}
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

// The code of a month comes sealed. Why is in stranger.mjs.
func TestDoorOpensWhatIsSealed(t *testing.T) {
	d, address := openDoor(t)
	mine := browser()
	get(t, mine, address)
	const order, no = `{"do":"month","code":"AB12"}`, `{"error":"not_understood"}`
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
	d.uid++ // so we are somebody else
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

func TestOwnerOfAConnection(t *testing.T) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	for _, kind := range []string{"tcp4", "tcp"} {
		mine, err := net.Dial(kind, l.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		c, err := l.Accept()
		if err != nil {
			t.Fatal(err)
		}
		if who, err := ownerOf(c, newDoor(nil).tables); err != nil || who != os.Getuid() {
			t.Error(kind, who, err)
		}

		// Lines that look like ours, and are not.
		from, to := c.RemoteAddr().(*net.TCPAddr).Port, c.LocalAddr().(*net.TCPAddr).Port
		const head, tail = "  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode\n", " 00000000:00000000 00:00000000 00000000  %d        0 1 1 0 20 4 30 10 -1\n"
		line := func(a, b, state string, who int) string { return fmt.Sprintf("   1: %s %s %s"+tail, a, b, state, who) }
		a, b := fmt.Sprintf("0100007F:%04X", from), fmt.Sprintf("0100007F:%04X", to)
		others := line(b, a, "01", 11) + line(a, b, "06", 0) + line(fmt.Sprintf("0200007F:%04X", from), b, "01", 12) + line("00000000:0000", b, "0A", 13)
		for _, l := range []struct {
			lines string
			who   int
			ok    bool
		}{
			{others, 0, false},
			{others + line(a, b, "01", 1234), 1234, true},
			{line("0000000000000000FFFF0000"+a, "0000000000000000FFFF0000"+b, "01", 77), 77, true},
			{"", 0, false},
		} {
			table := filepath.Join(t.TempDir(), "tcp")
			if err := os.WriteFile(table, []byte(head+l.lines), 0o600); err != nil {
				t.Fatal(err)
			}
			if who, err := ownerOf(c, []string{table}); who != l.who || (err == nil) != l.ok {
				t.Errorf("%d %v of\n%s", who, err, l.lines)
			}
		}
		if _, err := ownerOf(c, []string{"/does/not/exist"}); err == nil {
			t.Error("without the list of the kernel it lets somebody in")
		}
		_, _ = mine.Close(), c.Close()
	}
}

func TestDoorClosesWhenNobodyLooks(t *testing.T) {
	d := newDoor(Panel(pretend()))
	d.quiet = 300 * time.Millisecond
	over := make(chan struct{}, 9)
	d.closed = func() { over <- struct{}{} }
	address, err := d.address()
	if err != nil {
		t.Fatal(err)
	}
	c, first := browser(), d.host
	get(t, c, address)
	for range 10 {
		time.Sleep(60 * time.Millisecond)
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
