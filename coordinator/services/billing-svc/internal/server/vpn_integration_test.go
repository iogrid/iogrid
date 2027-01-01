//go:build integration

package server

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"

	billingv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/billing/v1"
	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/ledger"
	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/store"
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
	price := func(want any, who ...string) {
		t.Helper()
		var out map[string]any
		path := "/v1/credit/accounts/" + ws.String() + "/topups"
		for _, shares := range who {
			path += "?shares=" + shares
		}
		w := asService(d, "GET", path, "")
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
	open, hers := finger(), finger()
	paid := ledger.PaidWith(open)
	pay := `{"workspace_id":"` + ws.String() + `","paid":"` + paid + `","most":"60000000000","by":"her"}`
	claim := func(whose string) string { return `{"open":"` + open + `","claim":"` + whose + `"}` }

	is := `{"paid":"` + paid + `"}`

	price(nil)
	ask("", pay, 404, `"not_offered"`)
	ask("/paid", is, 200, `{"paid":false}`)
	d.VPNMonths = true
	price("60000000000")
	ask("/claim", claim(hers), 404, `"unknown_month"`)
	ask("", strings.Replace(pay, `"most":"6`, `"most":"5`, 1), 409, `"price_changed"`)
	ask("", pay, 200, `{"charged":"60000000000"}`)
	ask("", pay, 200, `{"charged":"60000000000"}`)
	ask("", strings.Replace(pay, paid, finger(), 1), 402, `"available":"40000000000"`)
	// Somebody whose home is a place of the VPN for others, and who sees 0 before the tap.
	she := uuid.NewString()
	price("0", she)
	gift := strings.NewReplacer(paid, finger(), `"most":"60000000000"`, `"most":"0"`, `"her"`, `"`+she+`","shares":true`).Replace(pay)
	ask("", strings.Replace(gift, `"shares":true`, `"shares":false`, 1), 409, `"price_changed"`)
	ask("", gift, 200, `{"charged":"0"}`)
	ask("", gift, 200, `{"charged":"0"}`)
	price("60000000000", she)
	ask("", strings.Replace(pay, `"most":"6`, `"most":"-6`, 1), 400, "")
	d.VPNMonths = false                                                                    // whoever has paid gets his month also when none is sold any more
	ask("/claim", strings.Replace(claim(finger()), open, paid, 1), 404, `"unknown_month"`) // what stands in the books opens nothing
	ask("/claim", claim(hers), 200, `{}`)
	ask("/claim", claim(hers), 200, `{}`)
	ask("/claim", claim(finger()), 409, `"month_used"`)
	ask("/paid", is, 200, `{"paid":true}`) // also a month that is used, or that none is sold any more
	ask("/paid", `{"paid":"`+open+`"}`, 200, `{"paid":false}`)
}

// Of a customer of the VPN the books keep the day on which he came and nothing else: beside the time of a payment, more
// would say whose number it is. Of any other key they keep when it was last used.
func TestACustomerOfTheVPNLeavesNoTime(t *testing.T) {
	_, pool := testDatabase(t)
	h := NewApiKeyHandler(store.New(pool))
	number := strings.Map(func(r rune) rune { return '0' + r%10 }, strings.ReplaceAll(uuid.NewString(), "-", "")[:16])
	if _, err := h.RegisterConsumerAccount(t.Context(), connect.NewRequest(&billingv1.RegisterConsumerAccountRequest{AccountNumber: number})); err != nil {
		t.Fatal(err)
	}
	other := uuid.NewString()
	if err := h.Store.InsertApiKey(t.Context(), store.ApiKey{WorkspaceID: uuid.New(), Label: "a laptop", KeyHash: hashKey(other), Tier: "free"}); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{number, other} {
		if a, err := h.ValidateApiKey(t.Context(), connect.NewRequest(&billingv1.ValidateApiKeyRequest{ApiKey: key})); err != nil || !a.Msg.GetValid() {
			t.Fatalf("a good key: %v, %v", a, err)
		}
	}
	// The other key is marked in the background. When it is, his would be too: he asked first.
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		k, err := h.Store.LookupApiKeyByHash(t.Context(), hashKey(other))
		if err != nil || time.Now().After(end) {
			t.Fatalf("the last use of another key is not kept: %v", err)
		}
		if k.LastUsedAt != nil {
			break
		}
	}
	time.Sleep(200 * time.Millisecond)
	k, err := h.Store.LookupApiKeyByHash(t.Context(), hashKey(number))
	if err != nil || k.LastUsedAt != nil || !k.CreatedAt.Equal(k.CreatedAt.UTC().Truncate(24*time.Hour)) || time.Since(k.CreatedAt) > 25*time.Hour {
		t.Errorf("kept of him: came %v, last seen %v, %v", k.CreatedAt, k.LastUsedAt, err)
	}
}
