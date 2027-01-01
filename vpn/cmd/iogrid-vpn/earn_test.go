package main

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/iogrid/iogrid/vpn/earn"
)

// It runs as root, so nothing but the words of its list means anything.
func TestEarnTakesOnlyItsWords(t *testing.T) {
	for _, args := range []string{"programs", "programs on now", "programs maybe", "/etc on", "iogrid off", "remove programs", "on programs", "programs on --folder /etc"} {
		var out bytes.Buffer
		err := earning(t.Context(), strings.Fields(args), strings.NewReader(""), &out)
		if err == nil || errors.As(err, new(earn.Problem)) || out.Len() > 0 {
			t.Errorf("%q: %v %q", args, err, out.String())
		}
	}
}

func TestEarnWithoutRights(t *testing.T) {
	if runtime.GOOS != "linux" || os.Geteuid() == 0 {
		t.Skip("for somebody without rights on Linux")
	}
	says := `{"open":["programs"]}`
	ours := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, says) }))
	t.Cleanup(ours.Close)
	was := earn.Service
	earn.Service = ours.URL
	t.Cleanup(func() { earn.Service = was })
	try := func(args string, want earn.Problem) {
		t.Helper()
		var out bytes.Buffer
		if err := earning(t.Context(), strings.Fields(args), strings.NewReader(""), &out); !errors.Is(err, want) || out.String() != `{"error":"`+string(want)+`"}`+"\n" {
			t.Errorf("%q: %v %q", args, err, out.String())
		}
	}
	for _, args := range []string{"programs on --lines", "--lines programs on", "remove --lines"} {
		try(args, earn.NotAllowed)
	}
	// Nobody is sent for a password for something that is not open yet.
	says = `{"open":[]}`
	try("programs on --lines", earn.Coming)
	if earn.Coming.Error() != "Coming: customers cannot order this yet." { // as the page and the contract say it
		t.Error(earn.Coming)
	}
}

// Without a screen the person brings a code from the website, and we say it at the door where the browser would.
func TestConnectWithACode(t *testing.T) {
	folder, err := os.MkdirTemp("", "e") // the name of a socket has to be short
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(folder) })
	l, err := net.Listen("unix", filepath.Join(folder, "s"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	var isConnected atomic.Bool
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			if line, _ := bufio.NewReader(c).ReadString('\n'); strings.Contains(line, `"connect"`) {
				_, _ = io.WriteString(c, `{"say":"https://iogrid.org/connect#v=1&s=for-the-door-alone&system=linux&name=attic"}`+"\n"+`{"ok":true}`+"\n")
			} else {
				_, _ = fmt.Fprintf(c, `{"ok":true,"modules":{"mine":true,"connected":%t,"parts":[]}}`+"\n", isConnected.Load())
			}
			_ = c.Close()
		}
	}()

	theirs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		isAsked := r.Method == http.MethodPost && r.URL.Path == "/connect" && r.Header.Get("Origin") == "http://"+r.Host && r.Header.Get("Content-Type") == "application/json"
		switch {
		case isAsked && string(body) == `{"secret":"for-the-door-alone","token":"AB12-CD34"}`:
			isConnected.Store(true)
			_, _ = io.WriteString(w, `{"ok":true,"words":"","next":""}`)
		case isAsked:
			_, _ = io.WriteString(w, `{"ok":false,"words":"This code has run out. Get a new one."}`)
		default:
			w.WriteHeader(http.StatusForbidden)
		}
	}))
	t.Cleanup(theirs.Close)
	was := door
	door = theirs.URL
	t.Cleanup(func() { door = was })

	d := earn.Daemon{Socket: l.Addr().String()}
	var out bytes.Buffer
	if err := connect(t.Context(), d, strings.NewReader("\n"), &out); err == nil || !strings.Contains(err.Error(), "not connected") {
		t.Error("without a code: ", err)
	}
	if err := connect(t.Context(), d, strings.NewReader("AAAA-0000\n"), &out); err == nil || err.Error() != "This code has run out. Get a new one." {
		t.Error("with an old code: ", err)
	}
	if isConnected.Load() {
		t.Fatal("it is connected already")
	}
	if err := connect(t.Context(), d, strings.NewReader(" AB12-CD34 \n"), &out); err != nil || !isConnected.Load() {
		t.Error(err)
	}
	said := out.String()
	if !strings.Contains(said, "https://iogrid.org/connect?code\n") || !strings.Contains(said, "in your account now") || strings.Contains(said, "for-the-door-alone") {
		t.Error(said)
	}
}
