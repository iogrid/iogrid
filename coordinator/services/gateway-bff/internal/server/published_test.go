package server

import (
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/clients"
	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/config"
)

// tests/startup asks every published route what it says while something inside is away. It can
// only ask what stands in its list, so a route of ours that is missing there fails here.
func TestTheListHasEveryRoute(t *testing.T) {
	text, err := os.ReadFile("../../../../tests/startup/testdata/published.txt")
	if err != nil {
		t.Fatal(err)
	}
	listed := map[string]bool{}
	for line := range strings.Lines(string(text)) {
		if part := strings.Fields(line); len(part) > 3 && part[0] == "gateway-bff" {
			path, _, _ := strings.Cut(part[2], "?")
			listed[part[1]+" "+path] = true
		}
	}
	r := chi.NewRouter()
	Mount(Deps{Config: &config.Config{ServiceToken: "s3cret"}, Clients: &clients.Set{}, Verifier: noJWT{}, TransparencyPublishToken: "x"})(r)
	// They say the name of the service, and the number of a report has a line with an example.
	known := map[string]string{"GET ": "", "GET /api/v1": "", "GET /v1": "", "GET /status": "",
		"GET /status/transparency/{year}/{quarter}": "GET /status/transparency/2026/4"}
	routes := 0
	if err := chi.Walk(r, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		route = method + " " + strings.ReplaceAll(strings.TrimSuffix(route, "/"), "/*", "")
		routes++
		if as, ok := known[route]; ok {
			delete(listed, as)
			return nil
		}
		if !listed[route] {
			t.Errorf("%s is not in tests/startup/testdata/published.txt", route)
		}
		delete(listed, route)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	delete(listed, "GET /healthz") // of shared/server
	if len(listed) > 0 || routes < 60 {
		t.Errorf("%d routes; the list has some that are not there: %v", routes, listed)
	}
}
