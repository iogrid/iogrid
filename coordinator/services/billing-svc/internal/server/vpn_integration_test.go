//go:build integration

package server

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/ledger"
)

// The way of a month from the shop of the app to vpn-svc. The app may repeat each step.
func TestAMonthOfTheVPN(t *testing.T) {
	l, _ := testDatabase(t)
	_, shop := shopWith(t, l)
	d := &CreditDeps{ServiceToken: "token", Ledger: l, Ping: shop}
	ws := uuid.New()
	if err := l.Grant(t.Context(), uuid.New(), ws, 100*ledger.Grid, "op", "a test"); err != nil {
		t.Fatal(err)
	}
	price := func(want any) {
		t.Helper()
		var out map[string]any
		w := asService(d, "GET", "/v1/credit/accounts/"+ws.String()+"/topups", "")
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || w.Code != 200 || out["vpn_month"] != want {
			t.Errorf("the shop: %d %v, %v; want the price %v", w.Code, out["vpn_month"], err, want)
		}
	}
	ask := func(path, body string, code int, want string) {
		t.Helper()
		if w := asService(d, "POST", "/v1/credit/vpn-months"+path, body); w.Code != code || !strings.Contains(w.Body.String(), want) {
			t.Errorf("%s: %d %s, want %d %s", path, w.Code, w.Body, code, want)
		}
	}
	// A database of an earlier run holds its months for ever: each run has fingerprints of its own.
	finger := func() string { return strings.ReplaceAll(uuid.NewString()+uuid.NewString(), "-", "") }
	paid, hers := finger(), finger()
	pay := `{"workspace_id":"` + ws.String() + `","paid":"` + paid + `","most":"60000000000","by":"her"}`
	claim := func(whose string) string { return `{"paid":"` + paid + `","claim":"` + whose + `"}` }

	price(nil)
	ask("", pay, 404, `"not_offered"`)
	d.VPNMonths = true
	price("60000000000")
	ask("/claim", claim(hers), 404, `"unknown_month"`)
	ask("", strings.Replace(pay, `"6`, `"5`, 1), 409, `"price_changed"`)
	ask("", pay, 200, `{"charged":"60000000000"}`)
	ask("", pay, 200, `{"charged":"60000000000"}`)
	ask("", strings.Replace(pay, paid, finger(), 1), 402, `"available":"40000000000"`)
	d.VPNMonths = false // whoever has paid gets his month also when none is sold any more
	ask("/claim", claim(hers), 200, `{}`)
	ask("/claim", claim(hers), 200, `{}`)
	ask("/claim", claim(finger()), 409, `"month_used"`)
}
