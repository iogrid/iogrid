package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/ledger"
	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/ping"
	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
)

const (
	aBuild = "0123456789abcdef0123456789abcdef"
	// The form of a signature on the chain.
	aSignature     = "5555555555555555555555555555555555555555555555555555555555555555555555555555555555555555"
	otherSignature = "4444444444444444444444444444444444444444444444444444444444444444444444444444444444444444"
	aWorkspace     = "22222222-2222-4222-8222-222222222222"
	aHold          = "/v1/credit/holds/" + aBuild
)

// asService calls the routes of the ledger with the token of the services.
func asService(d *CreditDeps, method, path, body string, header ...string) *httptest.ResponseRecorder {
	r := chi.NewRouter()
	mountCredit(r, d, nil)
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer token")
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

// The ledger here has no database, so a call that got past the check would panic.
func TestTheLedgerAnswersOnlyServices(t *testing.T) {
	routes := chi.NewRouter()
	shop := ping.NewShop(ping.Settings{}, nil, nil)
	mountCredit(routes, &CreditDeps{Ping: shop}, nil)
	n := 0
	if err := chi.Walk(routes, func(method, path string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		n++
		path = strings.NewReplacer("{buildID}", aBuild, "{workspaceID}", aWorkspace, "{ownerID}", aWorkspace, "{id}", "7").Replace(path)
		for name, c := range map[string]struct {
			token  string // of billing-svc
			header []string
			want   int
		}{
			"another token":      {"token", []string{"Authorization", "Bearer wrong"}, http.StatusUnauthorized},
			"no token":           {"token", []string{"Authorization", ""}, http.StatusUnauthorized},
			"from outside":       {"token", []string{svcauth.OutsideHeader, "1"}, http.StatusUnauthorized},
			"none is configured": {"", nil, http.StatusServiceUnavailable},
		} {
			if w := asService(&CreditDeps{ServiceToken: c.token, Ping: shop}, method, path, "{}", c.header...); w.Code != c.want {
				t.Errorf("%s %s, %s: %d, want %d", method, path, name, w.Code, c.want)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if n != 42 {
		t.Errorf("%d routes were tried, want 42", n)
	}
}

// The database refuses some of these texts and a mail server others, however often they come.
func TestTheLedgerTakesOnlyPlainTexts(t *testing.T) {
	d := &CreditDeps{ServiceToken: "token", Ledger: ledger.New(nil, ledger.Limits{}), Ping: ping.NewShop(ping.Settings{}, nil, nil)}
	const ws = `"workspace_id":"` + aWorkspace + `"`
	for _, c := range []struct {
		path, body string // %s: the text
		longest    int
	}{
		{aHold, `{` + ws + `,"api_key":"%s","timeout_secs":60}`, 200},
		{aHold, `{` + ws + `,"api_key":"x","timeout_secs":600,"renewable":true,"phone_id":"%s"}`, 200},
		{"/v1/credit/storage", `{` + ws + `,"phone_id":"%s","day":"` + time.Now().UTC().Format(time.DateOnly) + `","bytes":1}`, 200},
		{aHold + "/refund", `{"by":"%s","reason":"x"}`, 200},
		{aHold + "/refund", `{"by":"x","reason":"%s"}`, 2000},
		{"/v1/credit/grants", `{"id":"` + aWorkspace + `",` + ws + `,"amount":"5","by":"x","reason":"%s"}`, 2000},
		{"/v1/credit/accounts/" + aWorkspace + "/freeze", `{"frozen":true,"by":"x","reason":"%s"}`, 2000},
		{"/v1/earnings/" + aWorkspace + "/stop", `{"stopped":true,"by":"%s","reason":"x"}`, 200},
		{"/v1/earnings/" + aWorkspace + "/stop", `{"stopped":true,"by":"x","reason":"%s"}`, 2000},
		{"/v1/alarms", `{"kind":"%s","reference":"x","text":"x"}`, 200},
		{"/v1/alarms", `{"kind":"x","reference":"%s","text":"x"}`, 200},
		{"/v1/alarms", `{"kind":"x","reference":"x","text":"%s"}`, 2000},
		{"/v1/alarms/7/close", `{"by":"%s"}`, 200},
		{"/v1/credit/money", `{"transaction":"` + aSignature + `","amount":"1","by":"%s","reason":"x"}`, 200},
		{"/v1/credit/money", `{"transaction":"` + aSignature + `","amount":"1","by":"x","reason":"%s"}`, 2000},
		{"/v1/credit/money/7/book", `{` + ws + `,"by":"x","reason":"%s"}`, 2000},
		{"/v1/credit/money/7/close", `{"sent_back":true,"by":"x","reason":"%s"}`, 2000},
		{"/v1/credit/takebacks", `{"id":"` + aWorkspace + `",` + ws + `,"amount":"1","by":"x","reason":"%s"}`, 2000},
		{"/v1/credit/topups", `{"id":"` + aWorkspace + `",` + ws + `,"units":1,"by":"%s"}`, 200},
		{"/v1/credit/receipts/7/book", `{` + ws + `,"by":"%s","reason":"x"}`, 200},
		{"/v1/credit/receipts/7/book", `{` + ws + `,"by":"x","reason":"%s"}`, 2000},
		{"/v1/credit/receipts/7/close", `{"sent_back":true,"transfers":1,"by":"x","reason":"%s"}`, 2000},
	} {
		for name, text := range map[string]string{
			"a NUL": `a\u0000b`, "a new line": `a\nb`, "only spaces": "  ", "too long": strings.Repeat("ä", c.longest+1),
		} {
			if w := asService(d, http.MethodPost, c.path, fmt.Sprintf(c.body, text)); w.Code != http.StatusBadRequest {
				t.Errorf("%s %s with %s: %d %s", c.path, c.body, name, w.Code, w.Body)
			}
		}
	}
}

func TestTheLedgerRefusesHalfARequest(t *testing.T) {
	d := &CreditDeps{ServiceToken: "token", Ledger: ledger.New(nil, ledger.Limits{}), Ping: ping.NewShop(ping.Settings{}, nil, nil)}
	const ws, id = `"workspace_id":"` + aWorkspace + `"`, `"id":"` + aWorkspace + `"`
	const run = `"started_at":"2026-12-24T10:00:00Z","finished_at":"2026-12-24T10:05:00Z","provider_id":"` + aWorkspace + `"`
	today := time.Now().UTC().Format(time.DateOnly)
	for _, c := range []struct{ path, body string }{
		{aHold, `{}`},
		{aHold, `{` + ws + `,"api_key":"ci"}`},
		{aHold, `{` + ws + `,"timeout_secs":60}`},
		{aHold, `{"api_key":"ci","timeout_secs":60}`},
		{aHold, `{` + ws + `,"api_key":"ci","timeout_secs":0}`},
		{aHold, `{` + ws + `,"api_key":"ci","timeout_secs":86401}`},
		{aHold, `{` + ws + `,"api_key":"ci","timeout_secs":60,"price":"1"}`},
		{"/v1/credit/holds/" + strings.ToUpper(aBuild), `{` + ws + `,"api_key":"ci","timeout_secs":60}`},
		{"/v1/credit/holds/b1", `{` + ws + `,"api_key":"ci","timeout_secs":60}`},
		// Only what runs without an end can be a phone of somebody.
		{aHold, `{` + ws + `,"api_key":"ci","timeout_secs":60,"phone_id":"p1"}`},
		{aHold + "/extend", `{` + ws + `,"slice":1,"minutes":20,"idle_seconds":5}`},
		{aHold + "/extend", `{` + ws + `,"slice":1,"minutes":20,"started_at":"2026-12-24T10:00:00Z","idle_seconds":-1}`},
		{aHold + "/extend", `{` + ws + `,"slice":1,"minutes":20,"started_at":"0001-01-01T00:00:00Z"}`},
		{"/v1/credit/storage", `{` + ws + `,"day":"` + today + `","bytes":1}`},
		{"/v1/credit/storage", `{"phone_id":"p1","day":"` + today + `","bytes":1}`},
		{"/v1/credit/storage", `{` + ws + `,"phone_id":"p1","bytes":1}`},
		{"/v1/credit/storage", `{` + ws + `,"phone_id":"p1","day":"` + today + `T00:00:00Z","bytes":1}`},
		{"/v1/credit/storage", `{` + ws + `,"phone_id":"p1","day":"` + today + `"}`},
		{"/v1/credit/storage", `{` + ws + `,"phone_id":"p1","day":"` + today + `","bytes":-1}`},
		{"/v1/credit/storage", `{` + ws + `,"phone_id":"p1","day":"` + today + `","bytes":9000000000000000}`},
		{aHold + "/extend", `{"slice":1,"minutes":20}`},
		{aHold + "/extend", `{` + ws + `,"minutes":20}`},
		{aHold + "/extend", `{` + ws + `,"slice":1}`},
		{aHold + "/extend", `{` + ws + `,"slice":1,"minutes":9999999}`},
		{aHold + "/close", `{}`},
		{aHold + "/close", `{` + run + `}`},
		// A misspelt end must not close the hold with nothing.
		{aHold + "/close", `{` + ws + `,"finishedAt":"2026-12-24T10:05:00Z"}`},
		{aHold + "/close", `{` + ws + `,"started_at":"2026-12-24T10:00:00Z","finished_at":"2026-12-24T10:05:00Z"}`},
		{aHold + "/close", `{` + ws + `,"started_at":"2026-12-24T10:06:00Z","finished_at":"2026-12-24T10:05:00Z","provider_id":"` + aWorkspace + `"}`},
		// A start that was never set, in Go and in Unix time.
		{aHold + "/close", `{` + ws + `,"started_at":"0001-01-01T00:00:00Z","finished_at":"0001-01-01T00:00:00Z","provider_id":"` + aWorkspace + `"}`},
		{aHold + "/close", `{` + ws + `,"started_at":"0001-01-01T00:00:00Z","finished_at":"2026-12-24T10:05:00Z","provider_id":"` + aWorkspace + `"}`},
		{aHold + "/close", `{` + ws + `,"started_at":"1970-01-01T00:00:00Z","finished_at":"2026-12-24T10:05:00Z","provider_id":"` + aWorkspace + `"}`},
		{aHold + "/refund", `{"by":"x"}`},
		{aHold + "/refund", `{"by":"x","reason":" "}`},
		{aHold + "/refund", `{"reason":"x"}`},
		{"/v1/credit/grants", `{` + id + `,` + ws + `,"amount":"0","by":"x","reason":"x"}`},
		{"/v1/credit/grants", `{` + id + `,` + ws + `,"amount":"-5","by":"x","reason":"x"}`},
		{"/v1/credit/grants", `{` + id + `,` + ws + `,"amount":"0.5","by":"x","reason":"x"}`},
		{"/v1/credit/grants", `{` + id + `,` + ws + `,"amount":5,"by":"x","reason":"x"}`},
		{"/v1/credit/grants", `{` + id + `,` + ws + `,"amount":"9223372036854775808","by":"x","reason":"x"}`},
		{"/v1/credit/grants", `{` + ws + `,"amount":"5","by":"x","reason":"x"}`},
		{"/v1/credit/grants", `{` + id + `,"amount":"5","by":"x","reason":"x"}`},
		{"/v1/credit/grants", `{` + id + `,` + ws + `,"amount":"5","reason":"x"}`},
		{"/v1/credit/grants", `{` + id + `,` + ws + `,"amount":"5","by":"x"}`},
		{"/v1/credit/accounts/" + aWorkspace + "/freeze", `{"by":"x","reason":"x"}`},
		{"/v1/credit/accounts/" + aWorkspace + "/freeze", `{"frozen":true,"reason":"x"}`},
		{"/v1/credit/accounts/x/freeze", `{"frozen":true,"by":"x","reason":"x"}`},
		{"/v1/earnings/" + aWorkspace + "/stop", `{"by":"x","reason":"x"}`},
		{"/v1/earnings/" + aWorkspace + "/stop", `{"stopped":true,"by":"x"}`},
		{"/v1/earnings/x/stop", `{"stopped":true,"by":"x","reason":"x"}`},
		{"/v1/earnings/00000000-0000-0000-0000-000000000000/stop", `{"stopped":true,"by":"x","reason":"x"}`},
		{aHold + "/close", `{` + ws + `,` + run + `,"owner_user_id":"x"}`},
		// More than it ran, less than nothing, and nothing that it could belong to.
		{aHold + "/close", `{` + ws + `,` + run + `,"idle_seconds":301}`},
		{aHold + "/close", `{` + ws + `,` + run + `,"idle_seconds":-1}`},
		{aHold + "/close", `{` + ws + `,"idle_seconds":60}`},
		{"/v1/alarms", `{"kind":"x","reference":"x"}`},
		{"/v1/alarms/x/close", `{"by":"x"}`},
		{"/v1/alarms/7/close", `{}`},
		{"/v1/credit/money", `{"amount":"1","by":"x","reason":"x"}`},
		{"/v1/credit/money", `{"transaction":"` + aSignature[1:] + `0","amount":"1","by":"x","reason":"x"}`},
		{"/v1/credit/money", `{"transaction":" ` + aSignature + `","amount":"1","by":"x","reason":"x"}`},
		{"/v1/credit/money", `{"transaction":"` + aSignature + `5","amount":"1","by":"x","reason":"x"}`},
		{"/v1/credit/money", `{"transaction":"` + aSignature + `","by":"x","reason":"x"}`},
		{"/v1/credit/money", `{"transaction":"` + aSignature + `","amount":"-1","by":"x","reason":"x"}`},
		{"/v1/credit/money", `{"transaction":"` + aSignature + `","amount":"1","sender":"somebody","by":"x","reason":"x"}`},
		{"/v1/credit/money", `{"transaction":"` + aSignature + `","amount":"1","by":"x"}`},
		{"/v1/credit/money/x/book", `{` + ws + `,"by":"x","reason":"x"}`},
		{"/v1/credit/money/7/book", `{"by":"x","reason":"x"}`},
		{"/v1/credit/money/7/book", `{` + ws + `,"by":"x"}`},
		{"/v1/credit/money/7/close", `{"by":"x","reason":"x"}`},
		{"/v1/credit/money/7/close", `{"sent_back":true,"by":"x"}`},
		{"/v1/credit/takebacks", `{` + id + `,` + ws + `,"amount":"0","by":"x","reason":"x"}`},
		{"/v1/credit/takebacks", `{` + id + `,"amount":"1","by":"x","reason":"x"}`},
		{"/v1/credit/takebacks", `{` + ws + `,"amount":"1","by":"x","reason":"x"}`},
		{"/v1/credit/topups", `{` + id + `,` + ws + `,"units":10.5,"by":"x"}`},
		{"/v1/credit/topups", `{` + id + `,` + ws + `,"units":10}`},
		{"/v1/credit/topups", `{` + id + `,"units":10,"by":"x"}`},
		{"/v1/credit/topups", `{` + ws + `,"units":10,"by":"x"}`},
		{"/v1/credit/receipts/x/book", `{` + ws + `,"by":"x","reason":"x"}`},
		{"/v1/credit/receipts/7/book", `{"by":"x","reason":"x"}`},
		{"/v1/credit/receipts/7/book", `{` + ws + `,"by":"x"}`},
		{"/v1/credit/receipts/7/close", `{"transfers":1,"by":"x","reason":"x"}`},
		{"/v1/credit/receipts/7/close", `{"transfers":1,"sent_back":true,"by":"x"}`},
		{"/v1/credit/receipts/7/close", `{"sent_back":true,"by":"x","reason":"x"}`},
	} {
		if w := asService(d, http.MethodPost, c.path, c.body); w.Code != http.StatusBadRequest {
			t.Errorf("%s %s: %d %s", c.path, c.body, w.Code, w.Body)
		}
	}
}
