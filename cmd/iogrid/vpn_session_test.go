//go:build !windows

package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// aTunnel takes a moment to close.
type aTunnel struct{ closed atomic.Bool }

func (*aTunnel) RefreshMetrics(context.Context, uint64, uint64) error { return nil }
func (a *aTunnel) Disconnect(context.Context) error {
	time.Sleep(100 * time.Millisecond)
	a.closed.Store(true)
	return nil
}

// says is what a command prints.
func says(t *testing.T, command func([]string)) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	was := os.Stdout
	os.Stdout = w
	command(nil)
	os.Stdout = was
	_ = w.Close()
	out, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

// aLogin is a coordinator with the session s1, a login for it, and an own folder for the settings. Its path is short,
// because the name of a socket has at most about 100 characters.
func aLogin(t *testing.T) (answer *atomic.Int32) {
	t.Helper()
	dir, err := os.MkdirTemp("", "v")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("HOME", dir)
	answer = new(atomic.Int32)
	answer.Store(http.StatusOK)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/vpn/customers/c1/sessions/terminate-all" {
			_, _ = io.WriteString(w, `{"terminated":1}`)
			return
		}
		if r.URL.Path != "/v1/vpn/sessions/s1" || r.Header.Get("Authorization") != "Bearer key" {
			t.Errorf("asked for %s", r.URL.Path)
		}
		w.WriteHeader(int(answer.Load()))
		_, _ = io.WriteString(w, `{"session_id":"s1","state":"ACTIVE","region":"asia","bytes_in":7}`)
	}))
	t.Cleanup(server.Close)
	if err := writeCredentials(credentials{CustomerID: "c1", APIKey: "key", Coordinator: server.URL}); err != nil {
		t.Fatal(err)
	}
	return answer
}

// hold is what "vpn connect" does once the tunnel is open.
func hold(t *testing.T, ctx context.Context, tunnel openTunnel) (ended chan struct{}) {
	t.Helper()
	ended = make(chan struct{})
	go func() {
		defer close(ended)
		holdTunnel(ctx, tunnel, sessionState{SessionID: "s1", Region: "asia", ConnectedAt: time.Now()}, time.Hour)
	}()
	for range 200 {
		if _, err := readSessionState(); err == nil {
			time.Sleep(50 * time.Millisecond) // the socket comes right after the file
			return ended
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("nothing says that the tunnel is open")
	return nil
}

func TestOtherCommandsFindTheTunnel(t *testing.T) {
	answer := aLogin(t)
	const none = "no active VPN session"
	if got := says(t, cmdVPNStatus); !strings.Contains(got, none) {
		t.Errorf("status before: %s", got)
	}
	tunnel := &aTunnel{}
	ended := hold(t, t.Context(), tunnel)
	for range 2 { // asking changes nothing
		if got := says(t, cmdVPNStatus); !strings.Contains(got, "status: connected") || !strings.Contains(got, "s1") {
			t.Errorf("status of an open tunnel: %s", got)
		}
	}
	answer.Store(http.StatusNotFound)
	if got := says(t, cmdVPNStatus); !strings.Contains(got, "still open here") {
		t.Errorf("status when only the coordinator has ended it: %s", got)
	}

	got := says(t, cmdVPNDisconnect)
	if !tunnel.closed.Load() || !strings.Contains(got, "✓ VPN tunnel closed.") {
		t.Errorf("disconnect: closed %t, and it says: %s", tunnel.closed.Load(), got)
	}
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Fatal("connect still holds the tunnel")
	}
	for name, command := range map[string]func([]string){"status": cmdVPNStatus, "disconnect": cmdVPNDisconnect} {
		if got := says(t, command); !strings.Contains(got, none) {
			t.Errorf("%s after it: %s", name, got)
		}
	}
}

func TestLogoutEndsTheTunnel(t *testing.T) {
	aLogin(t)
	tunnel := &aTunnel{}
	ended := hold(t, t.Context(), tunnel)
	got := says(t, cmdLogout)
	if !tunnel.closed.Load() || !strings.Contains(got, "✓ VPN tunnel closed.") {
		t.Errorf("logout: closed %t, and it says: %s", tunnel.closed.Load(), got)
	}
	<-ended
	if _, err := readCredentials(); err == nil {
		t.Error("the login is still there")
	}
	// Without a tunnel it speaks of none.
	aLogin(t)
	if got := says(t, cmdLogout); strings.Contains(got, "VPN") || !strings.Contains(got, "Logged out") {
		t.Errorf("logout without a tunnel: %s", got)
	}
}

// A process that was killed leaves its files. They are no open tunnel, and the next one can be held.
func TestAKilledConnectIsNoTunnel(t *testing.T) {
	aLogin(t)
	ctx, killed := context.WithCancel(t.Context())
	ended := hold(t, ctx, &aTunnel{})
	leave := sessionSocketPath() + ".left"
	if err := os.Rename(sessionSocketPath(), leave); err != nil {
		t.Fatal(err)
	}
	killed()
	<-ended
	if err := os.Rename(leave, sessionSocketPath()); err != nil {
		t.Fatal(err)
	}
	if err := writeSessionState(sessionState{SessionID: "s1", Region: "asia"}); err != nil {
		t.Fatal(err)
	}
	if got := says(t, cmdVPNStatus); !strings.Contains(got, "no active VPN session") {
		t.Errorf("status: %s", got)
	}
	tunnel := &aTunnel{}
	ended = hold(t, t.Context(), tunnel)
	says(t, cmdVPNDisconnect)
	if <-ended; !tunnel.closed.Load() {
		t.Error("the next tunnel is not closed")
	}
}
