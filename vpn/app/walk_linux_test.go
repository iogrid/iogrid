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
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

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
	d := newDoor(Panel(s.computer()))
	address, err := d.address()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.server.Close() })
	c := exec.Command("node", "walk.mjs", address)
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

// What a service says that knows of the months too.
const isOn = `{"state":"on","place":"gb-london","since":"2027-01-01T12:00:00Z","devices":0}`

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
	for name, wait := range map[string]time.Duration{"at-once": 0, "late": 8 * time.Second, "month": 0, "under-way": 0, "earning": 0, "hidden": 0, "mute": 0} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			other := &stranger{isMute: name == "mute"}
			var end func()
			var isTaken atomic.Bool
			no := func() bool { return false }
			nothing := &Earning{Daemon: earn.Daemon{Socket: "/nobody"}, Here: func() earn.Problem { return "" }, Open: func(context.Context) []string { return nil }, Parts: earn.Parts, IsReady: func(string) bool { return false }, IsAwaited: no, IsRemovable: no}
			panel := Panel(Computer{Here: pretend().Here, Earn: nothing, Ask: func(ctx context.Context, line []byte) ([]byte, error) {
				if strings.Contains(string(line), `"code":"WALK-MONTH-CODE"`) {
					isTaken.Store(true)
					end()
					<-ctx.Done()
				}
				return []byte(isOn), nil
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
