package vpn

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// These run the daemon's own code in place of the made-up computer, if OWN_DEVICES_LINE names the program:
//
//	cargo build -p iogrid-routing --example own_devices_line    (in daemon)
//	OWN_DEVICES_LINE=…/target/debug/examples/own_devices_line go test ./internal/vpn

func (w *world) atHome(t *testing.T) (says *syncBuffer, yes func(bool)) {
	t.Helper()
	folder, says := realComputer(t, w.line, w.its.website)
	return says, func(is bool) {
		t.Helper()
		file := filepath.Join(folder, "own-devices")
		err := os.Remove(file)
		if is {
			err = os.WriteFile(file, []byte("yes\n"), 0o600)
		}
		if err != nil {
			t.Fatal(err)
		}
		eventually(t, "the computer hears it", func() bool { return w.Yes(t.Context(), home) == is })
	}
}

func TestThroughTheRealComputer(t *testing.T) {
	w := newWorld(t)
	says, yes := w.atHome(t)
	d, pass := w.device(t)
	p := w.phone(pass)
	if status, _ := p.refusal(t, "web.example:443"); status != 503 {
		t.Errorf("without a yes: %d", status)
	}
	yes(true)
	conn := p.mustConnect(t, "Web.example:443")
	conn.says(t, "hello from the phone")

	const no = "iogrid; error=destination_ip_prohibited"
	for _, to := range []string{"inside.example:443", "192.168.1.1:80", "[::1]:80", "printer.local:80", "93.184.215.14:443", "93.184.215.1:443", "web.example:25"} {
		if status, why := p.refusal(t, to); status != 403 || why != no {
			t.Errorf("%s: %d, %s", to, status, why)
		}
	}
	// We might be wrong or in other hands. The computer refuses by itself.
	for _, to := range []string{"192.168.1.1:80", "127.0.0.1:22", "[fd00::1]:443", "93.184.220.1:443", "web.example:587"} {
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://localhost"+openPath, nil)
		req.Header.Set(toHeader, to)
		resp, err := w.line.Do(t.Context(), home, run, req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != 403 || resp.Header.Get(whyName) != "refused" {
			t.Errorf("%s: %s, %s", to, resp.Status, resp.Header.Get(whyName))
		}
	}
	// A name that turns to the router after it was looked up once.
	p.mustConnect(t, "turns.example:443").says(t, "the public one")
	if status, why := p.refusal(t, "turns.example:443"); status != 403 || why != no {
		t.Errorf("it turned: %d, %s", status, why)
	}
	if status, why := p.refusal(t, "nowhere.example:443"); status != 502 || why != "iogrid; error=dns_error" {
		t.Errorf("no such name: %d, %s", status, why)
	}

	// Both ends can take it back, in the middle.
	conn.says(t, "still here")
	yes(false)
	conn.breaksOff(t)
	yes(true)
	conn = p.mustConnect(t, "web.example:443")
	conn.says(t, "again")
	if err := w.Passes.End(t.Context(), owner, d.ID); err != nil {
		t.Fatal(err)
	}
	w.End(d.ID)
	conn.breaksOff(t)

	for _, name := range []string{"web.example", "turns.example", "93.184.216.34", "inside.example", pass, "GUARD LET"} {
		if strings.Contains(strings.ToLower(says.String()), strings.ToLower(name)) {
			t.Errorf("the computer has written %q down: %s", name, says)
		}
		if strings.Contains(w.log.String(), name) {
			t.Errorf("we have written %q down: %s", name, w.log)
		}
	}
}

// curl is a client that nobody here has written: with nghttp2 it asks for the connection in HTTP/2, and in
// it speaks TLS with the website, which sees only that.
func TestWithCurlThroughTheRealComputer(t *testing.T) {
	version, err := exec.CommandContext(t.Context(), "curl", "--version").Output()
	if err != nil || !bytes.Contains(version, []byte("HTTPS-proxy")) || !bytes.Contains(version, []byte("HTTP2")) {
		t.Skip("there is no curl with HTTP/2 to a proxy")
	}
	w := newWorld(t)
	page := bytes.Repeat([]byte("a page of a website\n"), 1<<20)
	siteCert, siteKey, _ := newCertificate(t, "web.example")
	site := listen(t)
	srv := &http.Server{ReadHeaderTimeout: time.Minute, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			sum := sha256.New()
			_, _ = io.Copy(sum, r.Body)
			_, _ = io.WriteString(w, hex.EncodeToString(sum.Sum(nil)))
			return
		}
		_, _ = w.Write(page)
	})}
	go func() { _ = srv.ServeTLS(site, siteCert, siteKey) }()
	t.Cleanup(func() { _ = srv.Close() })
	w.its.website = site.Addr().String()
	_, yes := w.atHome(t)
	yes(true)
	d, pass := w.device(t)
	secret := filepath.Join(t.TempDir(), "header")
	if err := os.WriteFile(secret, []byte(passHeader+": "+pass+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, port, _ := net.SplitHostPort(w.addr)
	curl := func(more ...string) (string, error) {
		args := append([]string{
			"--silent", "--show-error", "--max-time", "60", "--proxy-http2", "--proxy", "https://localhost:" + port,
			"--proxy-cacert", w.files[0], "--proxy-header", "@" + secret, "--cacert", siteCert,
		}, more...)
		out, err := exec.CommandContext(t.Context(), "curl", args...).CombinedOutput() //nolint:gosec // our own
		return string(out), err
	}
	if out, err := curl("https://web.example/"); err != nil || out != string(page) {
		t.Fatalf("%d bytes, %v: %.300s", len(out), err, out)
	}
	upload := filepath.Join(t.TempDir(), "upload")
	if err := os.WriteFile(upload, page, 0o600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(page)
	if out, err := curl("--data-binary", "@"+upload, "https://web.example/"); err != nil || out != hex.EncodeToString(sum[:]) {
		t.Errorf("%v: %.300s", err, out)
	}
	// It has no better words for a refusal of its proxy in HTTP/2.
	if out, err := curl("https://inside.example/"); err == nil || !strings.Contains(out, "(56)") {
		t.Errorf("%v: %.300s", err, out)
	}
	w.count(t.Context())
	if got := w.table.today(d.ID); got < int64(2*len(page)) {
		t.Errorf("%d bytes are counted", got)
	}
	if err := w.Passes.End(t.Context(), owner, d.ID); err != nil {
		t.Fatal(err)
	}
	w.End(d.ID)
	if out, err := curl("https://web.example/"); err == nil {
		t.Errorf("a pass that was ended: %.300s", out)
	}
}
