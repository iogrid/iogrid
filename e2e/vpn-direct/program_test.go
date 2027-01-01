package vpndirect

import (
	"bufio"
	"io"
	"net/http"
	"net/url"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// What a person does with a laptop: join with a code, start the program, load a page through it. Then the owner switches
// the VPN off at home and on again, and in the end removes the laptop. Real programs on the real network of this computer.
func TestTheProgramOfALaptop(t *testing.T) {
	s := setUp(t, nil, nil, 0)
	program := filepath.Join(t.TempDir(), "iogrid-vpn")
	// In its own module, which knows what the program needs.
	if out, err := exec.Command("go", "build", "-C", filepath.Join("..", "..", "vpn"), "-o", program, "./cmd/iogrid-vpn").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	state := filepath.Join(t.TempDir(), "state.json")
	made := s.call("POST", "/internal/v1/vpn/accounts/ann/device-codes", nil)
	if out, err := exec.Command(program, "join", "-server", s.server, "-name", "laptop", "-state", state, made["code"].(string)).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if out, err := exec.Command(program, "join", "-server", s.server, "-state", state+"2", made["code"].(string)).CombinedOutput(); err == nil {
		t.Fatalf("a code works twice: %s", out)
	}

	up := exec.Command(program, "up", "-state", state, "-listen", "127.0.0.1:0")
	out, err := up.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := up.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = up.Process.Kill() })
	var mu sync.Mutex
	var said []string
	read := make(chan struct{})
	go func() {
		defer close(read)
		for lines := bufio.NewScanner(out); lines.Scan(); {
			mu.Lock()
			said = append(said, lines.Text())
			mu.Unlock()
		}
	}()
	last := func() string {
		mu.Lock()
		defer mu.Unlock()
		if len(said) == 0 {
			return ""
		}
		return said[len(said)-1]
	}
	says := func(what string) {
		t.Helper()
		took := s.until(20*time.Second, what, func() bool { return strings.Contains(last(), what) })
		t.Logf("%q after %v", last(), round(took))
	}
	says("straight to the computer at home")

	mu.Lock()
	address := strings.Fields(strings.TrimPrefix(said[0], "For the programs of this computer: "))[0]
	mu.Unlock()
	load := func(kind, at string) (string, error) {
		client := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{Proxy: http.ProxyURL(&url.URL{Scheme: kind, Host: address}), DisableKeepAlives: true}}
		resp, err := client.Get(at)
		if err != nil {
			return "", err
		}
		defer func() { _ = resp.Body.Close() }()
		b, err := io.ReadAll(resp.Body)
		return string(b), err
	}
	for _, kind := range []string{"http", "socks5h", "socks5"} {
		if page, err := load(kind, "http://website.example/page"); err != nil || page != "the page /page" {
			t.Errorf("%s: %q %v", kind, page, err)
		}
	}
	// The home lets nobody there, and says so at once.
	began := time.Now()
	if page, err := load("socks5h", "http://192.0.2.1/"); err == nil || time.Since(began) > 2*time.Second {
		t.Errorf("%q after %v", page, time.Since(began))
	}

	_, _ = s.stdin.Write([]byte("off\n"))
	s.until(20*time.Second, "off", func() bool {
		return strings.Contains(last(), "switched off at home") || strings.Contains(last(), "is not there")
	})
	t.Logf("%q", last())
	_, _ = s.stdin.Write([]byte("on\n"))
	says("straight to the computer at home")
	if page, err := load("http", "http://website.example/again"); err != nil || page != "the page /again" {
		t.Errorf("%q %v", page, err)
	}

	devices := s.call("GET", "/internal/v1/vpn/accounts/ann/devices", nil)["devices"].([]any)
	for _, d := range devices {
		if d := d.(map[string]any); d["name"] == "laptop" {
			req, _ := http.NewRequest(http.MethodDelete, s.server+"/internal/v1/vpn/accounts/ann/devices/"+d["id"].(string), nil)
			req.Header.Set("Authorization", "Bearer "+serviceToken)
			resp, err := http.DefaultClient.Do(req)
			if err != nil || resp.StatusCode != http.StatusNoContent {
				t.Fatal(resp, err)
			}
			_ = resp.Body.Close()
		}
	}
	says("has been removed")
	<-read
	if err := up.Wait(); err == nil {
		t.Error("it ends as if all were well")
	}
}
