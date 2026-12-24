package server

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/ledger"
	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
)

const (
	aBuild     = "0123456789abcdef0123456789abcdef"
	aWorkspace = "22222222-2222-4222-8222-222222222222"
	aHold      = "/v1/credit/holds/" + aBuild
)

// asService calls the routes of the ledger with the token of the services.
func asService(d *CreditDeps, method, path, body string, header ...string) *httptest.ResponseRecorder {
	r := chi.NewRouter()
	mountCredit(r, d)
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
	mountCredit(routes, &CreditDeps{})
	n := 0
	if err := chi.Walk(routes, func(method, path string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		n++
		path = strings.NewReplacer("{buildID}", aBuild, "{workspaceID}", aWorkspace, "{id}", "7").Replace(path)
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
			if w := asService(&CreditDeps{ServiceToken: c.token}, method, path, "{}", c.header...); w.Code != c.want {
				t.Errorf("%s %s, %s: %d, want %d", method, path, name, w.Code, c.want)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if n != 10 {
		t.Errorf("%d routes were tried, want 10", n)
	}
}

func TestTheLedgerRefusesHalfARequest(t *testing.T) {
	d := &CreditDeps{ServiceToken: "token", Ledger: ledger.New(nil, ledger.Limits{}), Logger: slog.New(slog.DiscardHandler)}
	const ws, id = `"workspace_id":"` + aWorkspace + `"`, `"id":"` + aWorkspace + `"`
	const run = `"started_at":"2026-12-24T10:00:00Z","finished_at":"2026-12-24T10:05:00Z","provider_id":"` + aWorkspace + `"`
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
		{aHold + "/close", `{}`},
		{aHold + "/close", `{` + run + `}`},
		// A misspelt end must not close the hold with nothing.
		{aHold + "/close", `{` + ws + `,"finishedAt":"2026-12-24T10:05:00Z"}`},
		{aHold + "/close", `{` + ws + `,"started_at":"2026-12-24T10:00:00Z","finished_at":"2026-12-24T10:05:00Z"}`},
		{aHold + "/close", `{` + ws + `,"started_at":"2026-12-24T10:06:00Z","finished_at":"2026-12-24T10:05:00Z","provider_id":"` + aWorkspace + `"}`},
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
		{"/v1/alarms", `{"kind":"x","reference":"x"}`},
		{"/v1/alarms/x/close", `{"by":"x"}`},
		{"/v1/alarms/7/close", `{}`},
	} {
		if w := asService(d, http.MethodPost, c.path, c.body); w.Code != http.StatusBadRequest {
			t.Errorf("%s %s: %d %s", c.path, c.body, w.Code, w.Body)
		}
	}
}
