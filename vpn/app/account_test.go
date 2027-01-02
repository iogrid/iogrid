//go:build linux || windows

package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/iogrid/iogrid/vpn/account"
	"github.com/iogrid/iogrid/vpn/account/standin"
	"github.com/iogrid/iogrid/vpn/computer"
)

// The service as the account sees it.

func (s *service) Status(context.Context) (computer.Status, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.status, nil
}

func (s *service) SignIn(_ context.Context, device, _, _ string) (computer.Status, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.status = computer.Status{State: computer.Off, SignedIn: true, Device: device, Available: "1600000000"}
	return s.status, nil
}

func (s *service) SignOut(context.Context) (computer.Status, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.status = computer.Status{State: computer.Off}
	return s.status, nil
}

// withAccount is a computer on which nobody has signed in yet, and our server is played.
func withAccount(t *testing.T, s *service) (Computer, *standin.Server) {
	ours := standin.New()
	web := httptest.NewServer(ours)
	t.Cleanup(web.Close)
	s.set(func(s *service) { s.asks = true })
	c := s.computer()
	c.Account = &account.Account{Server: web.URL, File: filepath.Join(t.TempDir(), "session"), Name: "desk", Service: s}
	return c, ours
}

// state is what the page reads after an order; "" only looks.
func state(t *testing.T, panel http.Handler, order string) (s account.State) {
	t.Helper()
	method := "GET"
	if order != "" {
		method = "POST"
	}
	w := request(panel, method, "/account", order)
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &s) != nil || s.Step == "" {
		t.Fatalf("%s: %d %s", order, w.Code, w.Body)
	}
	for _, secret := range []string{"iog_", "opens-", "renews-", standin.Customer} {
		if strings.Contains(w.Body.String(), secret) {
			t.Errorf("%s: the page reads %s", order, w.Body)
		}
	}
	return s
}

const somebody = `{"do":"code","email":"somebody@example.org"}`

func TestThePageSignsSomebodyIn(t *testing.T) {
	s := &service{status: computer.Status{State: computer.Off}}
	c, ours := withAccount(t, s)
	panel := Panel(c)
	if now := state(t, panel, ""); now.Step != account.Email || now.Wrong != "" {
		t.Errorf("%+v", now)
	}
	if now := state(t, panel, `{"do":"code","email":"somebody"}`); now.Step != account.Email || now.Wrong == "" {
		t.Errorf("%+v", now)
	}
	if now := state(t, panel, somebody); now.Step != account.Code || now.Email != "somebody@example.org" || now.Wrong != "" {
		t.Errorf("%+v", now)
	}
	if now := state(t, panel, `{"do":"change"}`); now.Step != account.Email {
		t.Errorf("%+v", now)
	}
	state(t, panel, somebody)
	if now := state(t, panel, `{"do":"use","code":"999999"}`); now.Step != account.Code || now.Wrong == "" {
		t.Errorf("%+v", now)
	}
	now := state(t, panel, `{"do":"use","code":"`+standin.Digits+`"}`)
	if at, _ := s.Status(t.Context()); now.Step != account.In || now.Available != "2000000000" || !at.SignedIn {
		t.Errorf("%+v %+v", now, at)
	}
	ours.Set(func(o *standin.Server) { o.Available, o.Gift = "500000000", "waiting" })
	if now := state(t, panel, `{"do":"look"}`); now.Available != "500000000" || !now.IsGiftWaiting {
		t.Errorf("%+v", now)
	}
	now = state(t, panel, `{"do":"sign-out"}`)
	if at, _ := s.Status(t.Context()); now.Step != account.Email || at.SignedIn || len(ours.Devices) > 0 {
		t.Errorf("%+v %+v %v", now, at, ours.Devices)
	}

	for _, order := range []string{"", "{", `{"do":"on"}`, `{"do":"code","email":"` + strings.Repeat("a", mostSignIn) + `"}`} {
		if w := request(panel, "POST", "/account", order); strings.TrimSpace(w.Body.String()) != `{"error":"not_understood"}` {
			t.Errorf("%.40s: %s", order, w.Body)
		}
	}
	// A program that does not know whose file it may use has no sign-in.
	if w := request(Panel(s.computer()), "GET", "/account", ""); strings.TrimSpace(w.Body.String()) != `{}` {
		t.Error(w.Body)
	}
}

// The menu beside the clock leads to the sign-in, and never to a switch that cannot do anything.
func TestTheMenuOfSomebodyWhoIsNotSignedIn(t *testing.T) {
	s := &service{status: computer.Status{State: computer.Off}}
	c, ours := withAccount(t, s)
	a := newAgent(c, filepath.Join(t.TempDir(), "places"))
	a.last = []string{"gb-london"}
	opened, told := 0, []string{}
	a.window = func(string) bool { opened++; return true }
	a.tell = func(title, words string) { told = append(told, title+". "+words) }
	line := func(id string) entry {
		a.mu.Lock()
		defer a.mu.Unlock()
		all := a.menu()
		i := slices.IndexFunc(all, func(e entry) bool { return e.id == id })
		if i < 0 {
			t.Fatal("no line ", id)
		}
		return all[i]
	}

	a.ask(t.Context())
	if on := line("on"); on.words != "Sign in" {
		t.Error(on.words)
	}
	line("on").do()
	line("place gb-london").do()
	if opened != 2 || s.heard(`{"do":"on","place":"gb-london"}`) > 0 {
		t.Error("opened: ", opened)
	}
	// A month that was paid before there were accounts goes on without one.
	s.set(func(s *service) { s.status.PaidUntil = "2027-02-01T00:00:00Z" })
	a.ask(t.Context())
	if on := line("on"); on.words != "Switch on" {
		t.Error(on.words)
	}
	s.set(func(s *service) { s.status.PaidUntil = "" })

	state(t, a.door.panel, somebody)
	state(t, a.door.panel, `{"do":"use","code":"`+standin.Digits+`"}`)
	a.ask(t.Context())
	if line("on").words != "Switch on" {
		t.Error(line("on").words)
	}
	// The key has gone, as when another person has used this computer meanwhile: the next one comes before the VPN goes on.
	s.set(func(s *service) { s.status = computer.Status{State: computer.Off} })
	a.take(a.number(), &computer.Status{State: computer.Off}, "")
	line("place gb-london").do()
	if now, _ := s.Status(t.Context()); now.State != computer.On || !now.SignedIn || len(told) > 0 {
		t.Errorf("%+v %v", now, told)
	}
	// The page does the same.
	s.set(func(s *service) { s.status = computer.Status{State: computer.Off} })
	a.take(a.number(), &computer.Status{State: computer.Off}, "")
	if w := request(a.door.panel, "POST", "/ask", `{"do":"on"}`); !strings.Contains(w.Body.String(), `"state":"on"`) {
		t.Error(w.Body)
	}
	if n := len(ours.Devices); n != 1 {
		t.Errorf("%d keys are good", n)
	}

	// The balance is used up while no window is open.
	s.set(func(s *service) { s.status.State, s.status.Reason = computer.Failed, computer.BalanceEmpty })
	a.ask(t.Context())
	a.ask(t.Context())
	if !slices.Equal(told, []string{"The VPN is off. Your GRID is used up."}) {
		t.Errorf("%q", told)
	}
}
