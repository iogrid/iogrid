package app

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/iogrid/iogrid/vpn/earn"
)

// attic is a computer that could earn. Nothing of ioGrid is there yet but the VPN.
type attic struct {
	*Earning
	panel http.Handler

	mu      sync.Mutex
	daemon  string // what iogridd says about the parts; empty: it is not there
	offWith error
	changes [][]string
	opened  []string
	tell    chan earn.Step // what the administrator's part says
	end     chan error     // and how it ends
}

func newAttic(t *testing.T) *attic {
	folder, err := os.MkdirTemp("", "e") // the name of a socket has to be short
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(folder) })
	l, err := net.Listen("unix", filepath.Join(folder, "s"))
	if err != nil {
		t.Skip("no sockets of this kind here: ", err)
	}
	t.Cleanup(func() { _ = l.Close() })
	a := &attic{tell: make(chan earn.Step), end: make(chan error)}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			a.mu.Lock()
			line, _ := bufio.NewReader(c).ReadString('\n')
			switch {
			case a.daemon == "":
			case strings.Contains(line, `"connect"`):
				_, _ = io.WriteString(c, `{"say":"https://iogrid.org/connect#s=once"}`+"\n"+`{"ok":true}`+"\n")
			default:
				_, _ = io.WriteString(c, `{"ok":true,"modules":`+a.daemon+"}\n")
			}
			a.mu.Unlock()
			_ = c.Close()
		}
	}()
	a.Earning = &Earning{Daemon: earn.Daemon{Socket: l.Addr().String()}, Here: func() earn.Problem { return "" }, Parts: func() []string { return []string{"programs"} },
		Open:    func(context.Context) []string { return []string{"programs"} },
		IsReady: func(string) bool { return a.says() != "" }, IsAwaited: func() bool { return false }, IsRemovable: func() bool { return a.says() != "" },
		Off: func(context.Context, string) (earn.Modules, error) {
			a.mu.Lock()
			defer a.mu.Unlock()
			return earn.Modules{}, a.offWith
		},
		Change: func(words []string, tell func(earn.Step)) error {
			a.mu.Lock()
			a.changes = append(a.changes, words)
			a.mu.Unlock()
			for {
				select {
				case s := <-a.tell:
					tell(s)
				case err := <-a.end:
					return err
				}
			}
		},
		Browse: func(address string) error {
			a.mu.Lock()
			defer a.mu.Unlock()
			a.opened = append(a.opened, address)
			return nil
		}}
	a.panel = Panel(Computer{Here: pretend().Here, Ask: pretend().Ask, Earn: a.Earning})
	a.until(t, "what is open today", func(is earnings) bool { return is.Open != nil })
	return a
}

func (a *attic) says() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.daemon
}

func (a *attic) set(daemon string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.daemon = daemon
}

func (a *attic) done() (changes [][]string, opened []string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.changes), slices.Clone(a.opened)
}

func (a *attic) ask(t *testing.T, order string) earnings {
	t.Helper()
	method := http.MethodPost
	if order == "" {
		method = http.MethodGet
	}
	w := request(a.panel, method, "/earn", order)
	var is earnings
	if err := json.Unmarshal(w.Body.Bytes(), &is); err != nil || w.Code != http.StatusOK {
		t.Fatal(order, w.Code, w.Body, err)
	}
	return is
}

// until asks as the page does.
func (a *attic) until(t *testing.T, what string, isSo func(earnings) bool) earnings {
	t.Helper()
	var is earnings
	for range 300 {
		if is = a.ask(t, ""); isSo(is) {
			return is
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("%s: %+v", what, is)
	return is
}

func isIdle(is earnings) bool { return is.Work == nil }

const (
	on    = `{"part":"programs","on":true}`
	isNew = `{"mine":true,"connected":false,"account":"","parts":[{"id":"programs","state":"needs_account","words":""}]}`
	isOld = `{"mine":true,"connected":true,"account":"a@example.org","parts":[{"id":"programs","state":"off","words":""}]}`
)

// On a system without parts the page leads to the website.
func TestEarnWithoutParts(t *testing.T) {
	h := Panel(pretend())
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		if w := request(h, method, "/earn", on); strings.TrimSpace(w.Body.String()) != "{}" {
			t.Error(method, w.Body)
		}
	}
}

func TestEarnAddsAPart(t *testing.T) {
	a := newAttic(t)
	if is := a.ask(t, ""); !is.Can || is.There || is.Removable || !slices.Equal(is.Offers, []string{"programs"}) || len(is.Ready) > 0 || is.Work != nil {
		t.Errorf("%+v", is)
	}
	if is := a.ask(t, on); is.Work == nil || is.Work.Step != asking || is.Work.Part != "programs" {
		t.Errorf("the question for the administrator: %+v", is)
	}
	if !a.IsBusy() {
		t.Error("the program would start again in the middle")
	}
	a.ask(t, on) // somebody clicks twice
	a.ask(t, `{"remove":true}`)
	a.tell <- earn.Step{Step: earn.Fetching, Percent: 40}
	a.until(t, "the bar", func(is earnings) bool {
		return is.Work != nil && is.Work.Percent == 40 && is.Work.Step == earn.Fetching
	})
	a.set(isNew)
	a.end <- nil
	is := a.until(t, "it is there", func(is earnings) bool { _, opened := a.done(); return isIdle(is) && len(opened) > 0 })
	if changes, opened := a.done(); len(changes) != 1 || !slices.Equal(changes[0], []string{"programs", "on"}) || len(opened) != 1 || opened[0] != "https://iogrid.org/connect#s=once" {
		t.Errorf("%q %q", changes, opened)
	}
	if is.Trouble != "" || !is.There || is.Modules.Part("programs").State != earn.StateNeedsAccount || a.IsBusy() {
		t.Errorf("%+v", is)
	}
	// The person has closed the browser, and asks for it once more.
	a.ask(t, `{"connect":true}`)
	if _, opened := a.done(); len(opened) != 2 {
		t.Error("the browser: ", opened)
	}
}

// What our service does not call open nobody begins. What is on stays on, and can go off.
func TestEarnWhatIsNotOpen(t *testing.T) {
	a := newAttic(t)
	a.Earning.mu.Lock()
	a.isOpen = []string{}
	a.Earning.mu.Unlock()
	for _, daemon := range []string{"", isOld} {
		a.set(daemon)
		if is := a.ask(t, on); is.Trouble != earn.Coming || is.Work != nil || is.Open == nil || len(is.Open) > 0 {
			t.Errorf("%+v", is)
		}
	}
	a.set(strings.Replace(isOld, `"off"`, `"on"`, 1))
	if is := a.ask(t, `{"part":"programs","on":false}`); is.Trouble != "" || is.Modules.Part("programs").State != "on" {
		t.Errorf("%+v", is)
	}
	if changes, opened := a.done(); len(changes)+len(opened) != 0 {
		t.Errorf("%q %q", changes, opened)
	}
}

// The page comes at once, however long our service takes, and it asks for no more than one answer at a time.
func TestEarnAsksWhatIsOpen(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var asked atomic.Int32
		e := &Earning{Open: func(context.Context) []string {
			time.Sleep(5 * time.Second)
			if asked.Add(1) == 2 {
				return []string{} // no answer
			}
			return []string{"programs"}
		}}
		for _, one := range []struct {
			after  time.Duration
			isOpen bool
		}{{0, false}, {4 * time.Second, false}, {2 * time.Second, true}, {20 * time.Second, true},
			{openStays, true}, {6 * time.Second, false}, {openStays, false}, {6 * time.Second, true}} {
			time.Sleep(one.after)
			synctest.Wait()
			if open := e.open(); slices.Contains(open, "programs") != one.isOpen || (open == nil) != (asked.Load() == 0) {
				t.Errorf("after %v: %#v", one.after, open)
			}
		}
		if asked.Load() != 3 {
			t.Error("asked: ", asked.Load())
		}
	})
}

// What is there already is switched at the socket, and nobody is asked for a password.
func TestEarnSwitches(t *testing.T) {
	a := newAttic(t)
	a.set(isOld)
	if is := a.ask(t, on); is.Work != nil || is.Trouble != "" || is.Modules.Account != "a@example.org" || !slices.Equal(is.Ready, is.Offers) {
		t.Errorf("%+v", is)
	}
	a.ask(t, `{"part":"programs","on":false}`)
	if changes, opened := a.done(); len(changes)+len(opened) != 0 {
		t.Errorf("%q %q", changes, opened)
	}
	// Somebody else has set it up: then the administrator is asked, also for "off".
	a.mu.Lock()
	a.offWith = earn.NotAllowed
	a.mu.Unlock()
	a.ask(t, `{"part":"programs","on":false}`)
	a.end <- nil
	a.until(t, "off", isIdle)
	if changes, _ := a.done(); len(changes) != 1 || !slices.Equal(changes[0], []string{"programs", "off"}) {
		t.Errorf("%q", changes)
	}
	// It is in an account of somebody else, and nobody connects it to another one in passing.
	a.set(strings.Replace(isNew, `"mine":true`, `"mine":false`, 1))
	a.ask(t, on)
	if _, opened := a.done(); len(opened) != 0 {
		t.Error("the browser: ", opened)
	}
}

func TestEarnGoesWrong(t *testing.T) {
	a := newAttic(t)
	for _, one := range []struct {
		err  error
		want earn.Problem
	}{{earn.Offline, earn.Offline}, {io.ErrUnexpectedEOF, earn.Broken}, {errDismissed, ""}} {
		a.ask(t, on)
		a.end <- one.err
		if is := a.until(t, "the end", func(is earnings) bool { return isIdle(is) && is.Trouble == one.want }); is.There {
			t.Errorf("%+v", is)
		}
	}
	if _, opened := a.done(); len(opened) != 0 {
		t.Error("the browser, for nothing: ", opened)
	}
	before, _ := a.done()
	for _, order := range []string{`{}`, `{"part":"programs"}`, `{"part":"/etc","on":true}`, `{"part":"programs on","on":true}`, `[]`, `x`} {
		if w := request(a.panel, http.MethodPost, "/earn", order); strings.TrimSpace(w.Body.String()) != `{"error":"not_understood"}` {
			t.Error(order, w.Body)
		}
	}
	if after, _ := a.done(); len(after) != len(before) {
		t.Errorf("%q", after)
	}
}
