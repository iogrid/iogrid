package server

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/ledger"
	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/workload"
	"github.com/iogrid/iogrid/coordinator/shared/workload/workloadtest"
)

// The two doors are for gateway-bff alone. The database is away here, so 503 is one behind them.
func TestTheDoorsOfAnAccountThatGoes(t *testing.T) {
	cluster := workloadtest.New(t)
	cluster.Setenv(t, workload.BillingSvc)
	pool, err := pgxpool.New(t.Context(), "postgres://nobody@127.0.0.1:1/none")
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	r := chi.NewRouter()
	MountLeaving(r, store.New(pool), &CreditDeps{ServiceToken: "token", Ledger: ledger.New(pool, ledger.Limits{})},
		workload.NewReceiver(workload.BillingSvc, slog.New(slog.DiscardHandler)))
	call := func(path, body string) func() *http.Request {
		return func() *http.Request {
			req := httptest.NewRequest("POST", "/v1/accounts/"+path, strings.NewReader(body))
			req.Header.Set("Authorization", "Bearer token")
			return req
		}
	}
	const person = `{"user_id":"11111111-1111-4111-8111-111111111111","workspace_ids":[]}`
	for _, path := range []string{"open", "close"} {
		cluster.Door(t, workload.BillingSvc, r, call(path, person), "Authorization", workload.GatewayBFF)
		for body, want := range map[string]int{person: 503, `{}`: 400, `{"user_id":"x"}`: 400, `{"user":"x"}`: 400} {
			w := httptest.NewRecorder()
			r.ServeHTTP(w, call(path, body)())
			if w.Code != want {
				t.Errorf("%s %s: %d %s, want %d", path, body, w.Code, w.Body, want)
			}
		}
	}
	none := chi.NewRouter()
	MountLeaving(none, store.New(pool), nil, nil)
	w := httptest.NewRecorder()
	none.ServeHTTP(w, call("close", person)())
	if w.Code != http.StatusNotFound {
		t.Errorf("without a ledger: %d", w.Code)
	}
}
