package server

import (
	"net/http"
	"strings"
	"testing"

	"github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/providers/v1/providersv1connect"
)

// The services of Connect count each message themselves. Every other route takes the usual size,
// also without a credential.
func TestGuard_SizeOfBodies(t *testing.T) {
	base, st := startGuarded(t, svcToken)
	id, cred := pair(t, base, st, "mac-a")
	long := `{"unknown":"` + strings.Repeat("x", 100<<10) + `"}`
	for _, c := range []struct {
		method, path, token string
		want                int
	}{
		{"POST", "/api/v1/providers/pair", "", http.StatusRequestEntityTooLarge},
		{"POST", "/api/v1/providers/" + id + "/capabilities", cred, http.StatusRequestEntityTooLarge},
		{"PUT", "/internal/v1/providers/" + id + "/build-trust", svcToken, http.StatusRequestEntityTooLarge},
		{"POST", providersv1connect.ProviderRegistrationServiceListProvidersProcedure, svcToken, http.StatusOK},
		{"POST", providersv1connect.SchedulingServiceStreamHeartbeatsProcedure, "", http.StatusUnauthorized},
		{"POST", providersv1connect.DashboardServiceListAuditEventsProcedure, "", http.StatusUnauthorized},
	} {
		code, b := call(t, c.method, base+c.path, c.token, long)
		if code != c.want || (code == http.StatusRequestEntityTooLarge && !strings.Contains(b, "larger than 64 KB")) {
			t.Errorf("%s %s: %d %.200s, want %d", c.method, c.path, code, b, c.want)
		}
	}
	message := "{" + strings.Repeat(" ", 5<<20) + "}" // no fault but its length
	// One of each service that LargerBodies names.
	for _, path := range []string{
		providersv1connect.ProviderRegistrationServiceListProvidersProcedure,
		providersv1connect.SchedulingServiceGetSchedulingConfigProcedure,
		providersv1connect.DashboardServiceListAuditEventsProcedure,
	} {
		code, b := call(t, "POST", base+path, svcToken, message)
		if code < 400 || code >= 500 || !strings.Contains(b, "resource_exhausted") {
			t.Errorf("%s with 5 MB: %d %.200s", path, code, b)
		}
	}
}
