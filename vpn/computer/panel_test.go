package computer_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/iogrid/iogrid/vpn/app"
	"github.com/iogrid/iogrid/vpn/computer"
)

// The page of the panel uses a paid month of other devices. Only our server is played. What the page reads is checked in
// any case, and the page itself where there is a browser (vpn/app/walk_linux_test.go says how).
func TestTheMonthInThePanel(t *testing.T) {
	service, code := computer.MonthWorld(t)
	panel := httptest.NewServer(app.Panel(app.Computer{Ask: service.Say, Here: computer.Here}))
	t.Cleanup(panel.Close)

	type device struct {
		ID   string `json:"device"`
		Kind string
		This *bool
	}
	ask := func(order, wants string, into any) {
		t.Helper()
		r, err := http.Post(panel.URL+"/ask", "application/json", strings.NewReader(order))
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = r.Body.Close() }()
		answer, err := io.ReadAll(r.Body)
		if err != nil || json.Unmarshal(answer, into) != nil || !strings.Contains(string(answer), wants) || strings.Contains(string(answer), code) {
			t.Fatalf("%s: %s %v", strings.ReplaceAll(order, code, "<code>"), answer, err)
		}
	}
	var s struct {
		Devices int
		Paid    string `json:"paid_until"`
	}
	var full struct{ Devices []device }
	enter := `{"do":"month","code":"` + code + `"}`
	ask(enter, `"error":"month_full"`, &full)
	if len(full.Devices) != 5 || full.Devices[0].Kind == "" || full.Devices[0].This == nil {
		t.Fatalf("%+v", full)
	}
	ask(`{"do":"month-off","device":"`+full.Devices[0].ID+`"}`, `"state":"off"`, &s)
	if ask(enter, `"state":"off"`, &s); s.Devices != 5 || s.Paid == "" {
		t.Errorf("%+v", s)
	}
	if ask(`{"do":"month-off"}`, `"paid_until":""`, &s); s.Devices != 0 {
		t.Errorf("%+v", s)
	}

	folder := os.Getenv("PANEL_WALK")
	if folder == "" {
		t.Skip("the page itself: PANEL_WALK is not set")
	}
	service, code = computer.MonthWorld(t)
	page := httptest.NewServer(app.Panel(app.Computer{Ask: service.Say, Here: computer.Here}))
	t.Cleanup(page.Close)
	c := exec.Command("node", "month.mjs", page.URL, code)
	c.Dir, c.Stdout, c.Stderr = folder, os.Stdout, os.Stderr
	if err := c.Run(); err != nil {
		t.Error(err)
	}
}
