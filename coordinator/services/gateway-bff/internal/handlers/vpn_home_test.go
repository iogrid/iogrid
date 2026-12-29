package handlers

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/clients"
)

// Whoever deletes their account takes the devices of both ways with them, also when a service is away for a moment.
func TestWhoeverLeavesTakesTheirVPN(t *testing.T) {
	var lock sync.Mutex
	var calls []string
	service := func(name string) *httptest.Server {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			lock.Lock()
			defer lock.Unlock()
			if r.Header.Get("Authorization") != "Bearer s3cret" {
				t.Errorf("%s: without the service token", name)
			}
			call := name + " " + r.Method + " " + r.URL.Path
			first := !slices.Contains(calls, call)
			calls = append(calls, call)
			if first {
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		}))
		t.Cleanup(s.Close)
		return s
	}
	ours, direct := service("program-gateway"), service("vpn-svc")
	through := "program-gateway DELETE /internal/v1/owners/" + fakeUserID + "/vpn"
	straight := "vpn-svc DELETE /internal/v1/vpn/accounts/" + fakeUserID

	for name, c := range map[string]struct {
		ours, direct string
		want         []string
	}{
		"both ways":        {ours.URL, direct.URL, []string{through, through, straight, straight}},
		"only the direct":  {"", direct.URL, []string{straight, straight}},
		"neither is there": {"", "", nil},
	} {
		t.Run(name, func(t *testing.T) {
			calls = nil
			api := newAPI(t, &clients.Set{
				ProgramsRaw: clients.IdentityRawForwarder{BaseURL: c.ours, ServiceToken: "s3cret", HTTPClient: http.DefaultClient},
			})
			api.VPNSvcBaseURL = c.direct
			if err := api.endVPN(t.Context(), fakeUserID); err != nil || !slices.Equal(calls, c.want) {
				t.Errorf("%v\n%s", err, strings.Join(calls, "\n"))
			}
		})
	}
}
