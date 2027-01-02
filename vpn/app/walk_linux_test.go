package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/iogrid/iogrid/vpn/account/standin"
	"github.com/iogrid/iogrid/vpn/computer"
	"github.com/iogrid/iogrid/vpn/earn"
)

// TestInABrowser walks through the panel in a real browser, with the keys alone too, and lets a hostile website try what
// it can. It needs Node, and PANEL_WALK = a folder with playwright, @axe-core/playwright and a copy of walk.mjs and stranger.mjs.
// The pictures of every state come to lie in the folder "pictures" there.
func TestInABrowser(t *testing.T) {
	folder := os.Getenv("PANEL_WALK")
	if folder == "" {
		t.Skip("PANEL_WALK is not set")
	}
	s := &service{status: computer.Status{State: computer.Off}}
	on, ours := withAccount(t, s)
	d := newAgent(on, filepath.Join(t.TempDir(), "places")).door // as the program does it: what the service says reaches the account
	address, err := d.address()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.server.Close() })
	// What happens while nobody touches the page.
	happens := http.NewServeMux()
	happens.HandleFunc("/used-up", func(http.ResponseWriter, *http.Request) {
		s.set(func(s *service) {
			s.status.State, s.status.Reason, s.status.Since, s.status.Available = computer.Failed, computer.BalanceEmpty, "", "0"
		})
		ours.Set(func(o *standin.Server) { o.Available = "0" })
	})
	happens.HandleFunc("/signed-out", func(http.ResponseWriter, *http.Request) { // on another device
		ours.Set(func(o *standin.Server) { clear(o.Devices) })
		s.set(func(s *service) { s.status = computer.Status{State: computer.Off, Reason: computer.SignedOut} })
	})
	happens.HandleFunc("/somebody-else", func(http.ResponseWriter, *http.Request) { // with a screen of their own
		s.set(func(s *service) {
			s.status = computer.Status{State: computer.On, Place: "jp-tokyo", Since: "2027-01-01T12:00:00Z", Other: computer.Uses}
		})
	})
	test := httptest.NewServer(happens)
	defer test.Close()
	c := exec.Command("node", "walk.mjs", address, test.URL)
	c.Dir, c.Stdout, c.Stderr = folder, os.Stdout, os.Stderr
	if err := c.Run(); err != nil {
		t.Error(err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if i := slices.IndexFunc(s.lines, func(l string) bool { return strings.Contains(l, "hostile") }); i >= 0 {
		t.Error("a website has given an order: ", s.lines[i])
	}
	if !slices.Contains(s.lines, `{"do":"off"}`) {
		t.Error("the page itself has not reached the service, so this has proved nothing")
	}
}

const (
	isOn  = `{"state":"on","place":"gb-london","since":"2027-01-01T12:00:00Z","signed_in":true}`
	isOut = `{"state":"off","signed_in":false}`
)

const isEarning = `{"can":true,"there":true,"offers":["programs"],"ready":["programs"],"modules":{"mine":true,"connected":true,"parts":[{"id":"programs","state":"on"}]}}`

// stranger is a program of somebody else. It says that the VPN is on, and takes a proof along that it has seen once.
type stranger struct {
	isMute bool
	mu     sync.Mutex
	proof  string
	heard  []string
}

func (s *stranger) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	s.mu.Lock()
	s.heard = append(s.heard, r.Method+" "+r.URL.Path+" "+string(body))
	proof := s.proof
	s.mu.Unlock()
	if s.isMute {
		<-r.Context().Done()
		return
	}
	w.Header().Set("Iogrid-Proof", proof)
	if r.URL.Path == "/earn" {
		_, _ = io.WriteString(w, isEarning)
		return
	}
	_, _ = io.WriteString(w, isOn)
}

// Once the program has ended, its port is free, and every account of the computer can answer the page that is still open.
func TestSomebodyElseHasThePort(t *testing.T) {
	folder := os.Getenv("PANEL_WALK")
	if folder == "" {
		t.Skip("PANEL_WALK is not set")
	}
	for name, wait := range map[string]time.Duration{"at-once": 0, "late": 8 * time.Second, "digits": 0, "under-way": 0, "earning": 0, "hidden": 0, "mute": 0} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			other := &stranger{isMute: name == "mute"}
			var end func()
			var isTaken atomic.Bool
			no := func() bool { return false }
			nothing := &Earning{Daemon: earn.Daemon{Socket: "/nobody"}, Here: func() earn.Problem { return "" }, Open: func(context.Context) []string { return nil }, Parts: earn.Parts, IsReady: func(string) bool { return false }, IsAwaited: no, IsRemovable: no}
			says := isOn
			if name == "digits" || name == "under-way" {
				says = isOut
			}
			us, standIn := withAccount(t, &service{status: computer.Status{State: computer.Off}})
			ended := make(chan struct{})
			web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/v1/auth/code/use" {
					isTaken.Store(true)
					end()
					<-ended
				}
				standIn.ServeHTTP(w, r)
			}))
			t.Cleanup(func() { close(ended); web.Close() })
			us.Account.Server = web.URL
			panel := Panel(Computer{Here: pretend().Here, Earn: nothing, Account: us.Account, Ask: func(context.Context, []byte) ([]byte, error) {
				return []byte(says), nil
			}})
			d := newDoor(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if proof := w.Header().Get("Iogrid-Proof"); proof != "" {
					other.mu.Lock()
					other.proof = proof
					other.mu.Unlock()
				}
				panel.ServeHTTP(w, r)
			}))
			address, err := d.address()
			if err != nil {
				t.Fatal(err)
			}
			ours := d.server
			t.Cleanup(func() { _ = ours.Close() })
			end = func() {
				_ = ours.Close()
				go func() {
					time.Sleep(wait)
					for range 1000 {
						if l, err := net.Listen("tcp4", d.host); err == nil {
							theirs := &http.Server{Handler: other} //nolint:gosec // a test
							t.Cleanup(func() { _ = theirs.Close() })
							_ = theirs.Serve(l)
							return
						}
						time.Sleep(5 * time.Millisecond)
					}
					t.Error("the port does not get free")
				}()
			}
			all := http.NewServeMux()
			all.HandleFunc("/end", func(http.ResponseWriter, *http.Request) { end() })
			all.HandleFunc("/heard", func(w http.ResponseWriter, _ *http.Request) {
				other.mu.Lock()
				defer other.mu.Unlock()
				_ = json.NewEncoder(w).Encode(append([]string{}, other.heard...))
			})
			test := httptest.NewServer(all)
			defer test.Close()
			c := exec.Command("node", "stranger.mjs", name, address, test.URL)
			c.Dir, c.Stdout, c.Stderr = folder, os.Stdout, os.Stderr
			if err := c.Run(); err != nil {
				t.Error(fmt.Sprintf("%s: %s", name, err))
			}
			if name == "under-way" && !isTaken.Load() {
				t.Error("our own program has not read the code")
			}
		})
	}
}
