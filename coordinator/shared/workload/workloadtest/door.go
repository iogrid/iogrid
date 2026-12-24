package workloadtest

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/iogrid/iogrid/coordinator/shared/workload"
)

// everybody that may show who it is.
var everybody = []string{workload.Admin, workload.BuildGateway, workload.GatewayBFF, workload.TransparencyReport, workload.Web, workload.WorkloadsSvc}

// Door tries a call that only the services in from make, on the handler of the
// receiver. Whoever makes it gets the same answer, and is counted. credential is
// the header with the secret that the call needs: without it nothing is counted,
// and the answer is a refusal as before. "" is a call that needs none.
func (c *Cluster) Door(t *testing.T, receiver string, h http.Handler, call func() *http.Request, credential string, from ...string) {
	t.Helper()
	send := func(token string, change ...func(*http.Request)) int {
		r := call()
		if token != "" {
			r.Header.Set(workload.Header, token)
		}
		for _, f := range change {
			f(r)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	name := call().Method + " " + call().URL.Path
	served := 0
	Counts(t, receiver, map[string]int{"unknown missing": 1}, func() { served = send("") })
	if served == http.StatusUnauthorized || served == http.StatusForbidden || served == http.StatusNotFound {
		t.Fatalf("%s: %d, so this does not try the call", name, served)
	}
	for _, who := range everybody {
		want := who + " caller"
		if slices.Contains(from, who) {
			want = who + " ok"
		}
		Counts(t, receiver, map[string]int{want: 1}, func() {
			if code := send(c.Token(Claims(who, receiver))); code != served {
				t.Errorf("%s from %s: %d, but %d without a token", name, who, code, served)
			}
		})
	}
	for what, token := range map[string]string{
		"gateway-bff audience": c.Token(Claims(workload.GatewayBFF, "another")), "unknown malformed": "nonsense",
	} {
		Counts(t, receiver, map[string]int{what: 1}, func() {
			if code := send(token); code != served {
				t.Errorf("%s with a token for another one: %d, but %d without", name, code, served)
			}
		})
	}
	if credential == "" {
		return
	}
	good := c.Token(Claims(from[0], receiver))
	Counts(t, receiver, map[string]int{}, func() {
		if code := send(good, func(r *http.Request) { r.Header.Set(credential, "wrong") }); code == served {
			t.Errorf("%s with the wrong secret: %d, as with the right one", name, code)
		}
	})
}

// NoDoor tries a call that others make too: it is not counted.
func (c *Cluster) NoDoor(t *testing.T, receiver string, h http.Handler, call func() *http.Request) {
	t.Helper()
	Counts(t, receiver, map[string]int{}, func() {
		for _, token := range []string{"", c.Token(Claims(workload.GatewayBFF, receiver))} {
			r := call()
			if token != "" {
				r.Header.Set(workload.Header, token)
			}
			h.ServeHTTP(httptest.NewRecorder(), r)
		}
	})
}
