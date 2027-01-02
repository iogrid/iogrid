package computer_test

import (
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/iogrid/iogrid/vpn/account"
	"github.com/iogrid/iogrid/vpn/account/standin"
	"github.com/iogrid/iogrid/vpn/app"
	"github.com/iogrid/iogrid/vpn/computer"
)

// Somebody signs in with the panel, and the service behind it is the real one. Only our server is played. The page itself
// is walked through in vpn/app/walk_linux_test.go.
func TestTheSignInInThePanel(t *testing.T) {
	service, knows := computer.AccountWorld(t)
	ours := standin.New()
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ours.ServeHTTP(w, r)
		ours.Set(func(o *standin.Server) { // the server of the service knows each key at once
			for key := range maps.Values(o.Devices) {
				knows(key, standin.Customer, o.Available)
			}
		})
	}))
	t.Cleanup(web.Close)
	mine := &account.Account{Server: web.URL, File: filepath.Join(t.TempDir(), "session"), Name: "desk", Service: service}
	panel := httptest.NewServer(app.Panel(app.Computer{Ask: service.Say, Here: computer.Here, Account: mine}))
	t.Cleanup(panel.Close)

	ask := func(path, order string) (s struct {
		Step, Email, Wrong, Problem, State, Available string
		SignedIn                                      bool `json:"signed_in"`
	}) {
		t.Helper()
		r, err := http.Post(panel.URL+path, "application/json", strings.NewReader(order))
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = r.Body.Close() }()
		answer, err := io.ReadAll(r.Body)
		if err != nil || json.Unmarshal(answer, &s) != nil || strings.Contains(string(answer), "iog_") {
			t.Fatalf("%s: %s %v", order, answer, err)
		}
		return s
	}
	if s := ask("/ask", `{"do":"status"}`); s.State != "off" || s.SignedIn {
		t.Errorf("%+v", s)
	}
	if s := ask("/account", `{"do":"code","email":"somebody@example.org"}`); s.Step != "code" {
		t.Fatalf("%+v", s)
	}
	if s := ask("/account", `{"do":"use","code":"`+standin.Digits+`"}`); s.Step != "in" || s.Available != "2000000000" || s.Problem != "" {
		t.Fatalf("%+v", s)
	}
	if s := ask("/ask", `{"do":"status"}`); !s.SignedIn {
		t.Errorf("%+v", s)
	}
	if s := ask("/account", `{"do":"sign-out"}`); s.Step != "email" || s.Wrong != "" {
		t.Errorf("%+v", s)
	}
	if s := ask("/ask", `{"do":"status"}`); s.SignedIn {
		t.Errorf("%+v", s)
	}
	if n := ours.Asked("DELETE /api/v1/vpn/devices/"); n != 1 || len(ours.Devices) != 0 {
		t.Errorf("%d: %v", n, ours.Devices)
	}
}
