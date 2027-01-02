package server

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/ledger"
	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/workload"
	"github.com/iogrid/iogrid/coordinator/shared/workload/workloadtest"
)

// The table of docs/adr/0004-paying-for-builds.md, section 8. The database is away,
// so an answer of 503 or 500 is one behind the check.
func TestWhoCallsIsCounted(t *testing.T) {
	cluster := workloadtest.New(t)
	cluster.Setenv(t, workload.BillingSvc)
	pool, err := pgxpool.New(t.Context(), "postgres://nobody@127.0.0.1:1/none")
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	log := slog.New(slog.DiscardHandler)
	credit := ledger.New(pool, ledger.Limits{})
	gateway, shop := shopWith(t, credit)
	r := chi.NewRouter()
	Mount(Deps{
		Store: store.New(pool), Grid: &GridDeps{},
		Credit:  &CreditDeps{ServiceToken: "token", Ledger: credit, Ping: shop},
		Callers: workload.NewReceiver(workload.BillingSvc, log),
	})(r)

	call := func(method, path string) func() *http.Request {
		return func() *http.Request {
			req := httptest.NewRequest(method, path, strings.NewReader("{}"))
			if strings.HasSuffix(path, "/ping/events") {
				req.Header = gateway.Sign([]byte("{}"), time.Now())
			}
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer token")
			return req
		}
	}
	ledgerRoutes := map[string]string{
		"POST /v1/credit/holds/{buildID}":                   workload.BuildGateway,
		"GET /v1/credit/holds/{buildID}":                    workload.BuildGateway,
		"POST /v1/credit/holds/{buildID}/extend":            workload.BuildGateway,
		"POST /v1/credit/holds/{buildID}/close":             workload.BuildGateway,
		"GET /v1/credit/accounts/{workspaceID}":             workload.BuildGateway,
		"POST /v1/credit/storage":                           workload.BuildGateway,
		"POST /v1/credit/ai/{buildID}":                      workload.ProgramGateway,
		"POST /v1/credit/ai/{buildID}/end":                  workload.ProgramGateway,
		"POST /v1/credit/holds/{buildID}/refund":            workload.GatewayBFF,
		"POST /v1/credit/grants":                            workload.GatewayBFF,
		"POST /v1/credit/accounts/{workspaceID}/freeze":     workload.GatewayBFF,
		"GET /v1/credit":                                    workload.GatewayBFF,
		"GET /v1/alarms":                                    workload.GatewayBFF,
		"POST /v1/alarms/{id}/close":                        workload.GatewayBFF,
		"GET /v1/credit/money":                              workload.GatewayBFF,
		"POST /v1/credit/money":                             workload.GatewayBFF,
		"POST /v1/credit/money/{id}/book":                   workload.GatewayBFF,
		"POST /v1/credit/money/{id}/close":                  workload.GatewayBFF,
		"POST /v1/credit/takebacks":                         workload.GatewayBFF,
		"POST /v1/alarms":                                   "", // not in the table
		"POST /v1/credit/vpn-months/claim":                  "", // vpn-svc
		"POST /v1/credit/vpn-numbers/delete":                "", // vpn-svc
		"GET /v1/credit/accounts/{workspaceID}/vpn":         "", // vpn-svc
		"POST /v1/credit/vpn-use":                           "", // vpn-svc
		"POST /v1/credit/vpn-start":                         workload.GatewayBFF,
		"POST /v1/credit/vpn-months":                        workload.GatewayBFF,
		"POST /v1/credit/vpn-months/paid":                   workload.GatewayBFF,
		"POST /v1/credit/ping/events":                       workload.GatewayBFF,
		"GET /v1/credit/accounts/{workspaceID}/balance":     workload.GatewayBFF,
		"GET /v1/credit/accounts/{workspaceID}/topups":      workload.GatewayBFF,
		"GET /v1/credit/accounts/{workspaceID}/topups/{id}": workload.GatewayBFF,
		"POST /v1/credit/topups":                            workload.GatewayBFF,
		"POST /v1/credit/topups/{id}/cancel":                workload.GatewayBFF,
		"GET /v1/credit/receipts":                           workload.GatewayBFF,
		"POST /v1/credit/receipts/{id}/book":                workload.GatewayBFF,
		"POST /v1/credit/receipts/{id}/close":               workload.GatewayBFF,
		"GET /v1/credit/accounts/{workspaceID}/sends":       workload.GatewayBFF,
		"POST /v1/credit/sends":                             workload.GatewayBFF,
	}
	known := 0
	if err := chi.Walk(r, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		if !strings.HasPrefix(route, "/v1/credit") && !strings.HasPrefix(route, "/v1/alarms") {
			return nil
		}
		from, listed := ledgerRoutes[method+" "+route]
		if !listed {
			t.Errorf("%s %s is not here: who calls it?", method, route)
			return nil
		}
		known++
		c := call(method, strings.NewReplacer("{buildID}", aBuild, "{workspaceID}", aWorkspace, "{id}", "7").Replace(route))
		if from == "" {
			cluster.NoDoor(t, workload.BillingSvc, r, c)
			return nil
		}
		may := []string{from}
		if method+" "+route == "GET /v1/credit/accounts/{workspaceID}" { // the door for AI asks before it reads a call
			may = append(may, workload.ProgramGateway)
		}
		cluster.Door(t, workload.BillingSvc, r, c, "Authorization", may...)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if known != len(ledgerRoutes) {
		t.Errorf("%d routes of the ledger, want %d", known, len(ledgerRoutes))
	}

	// These take no service token yet, so there is no wrong one either.
	cluster.Door(t, workload.BillingSvc, r, call("POST", "/iogrid.billing.v1.ApiKeyService/CreateApiKey"), "", workload.GatewayBFF, workload.BuildGateway)
	cluster.Door(t, workload.BillingSvc, r, call("POST", "/iogrid.billing.v1.ApiKeyService/RevokeApiKey"), "", workload.GatewayBFF, workload.BuildGateway)
	cluster.Door(t, workload.BillingSvc, r, call("POST", "/iogrid.billing.v1.ApiKeyService/ListApiKeys"), "", workload.GatewayBFF)
	// The older ones have other callers too, which show nothing.
	for _, c := range [][2]string{
		{"POST", "/iogrid.billing.v1.ApiKeyService/ValidateApiKey"}, {"POST", "/iogrid.billing.v1.ApiKeyService/RegisterConsumerAccount"},
		{"POST", "/iogrid.billing.v1.SubscriptionService/GetSubscription"}, {"POST", "/v1/grid/session-end"},
		{"GET", "/v1/"},
	} {
		cluster.NoDoor(t, workload.BillingSvc, r, call(c[0], c[1]))
	}
}
