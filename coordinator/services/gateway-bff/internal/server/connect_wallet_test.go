package server

import (
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/clients"
	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/config"
	sharedserver "github.com/iogrid/iogrid/coordinator/shared/server"
)

// ledgerFor is a gateway-bff before a billing-svc that answers with a status and notes the last call.
func ledgerFor(t *testing.T, status int) (http.Handler, *string) {
	t.Helper()
	t.Setenv(auth.ServiceTokenEnv, "s3cret")
	got := new(string)
	billing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		*got = strings.TrimSpace(r.Method + " " + r.URL.RequestURI() + " " + string(body))
		w.WriteHeader(status)
		_, _ = io.WriteString(w, `{}`)
	}))
	t.Cleanup(billing.Close)
	r := chi.NewRouter()
	r.Use(sharedserver.BodySize(LargerBodies))
	Mount(Deps{Config: &config.Config{ServiceToken: "s3cret"}, Verifier: anyJWT{}, Clients: &clients.Set{
		BillingRaw: clients.IdentityRawForwarder{BaseURL: billing.URL, ServiceToken: "s3cret", HTTPClient: billing.Client()},
	}})(r)
	return r, got
}

// Who connects is the login, the browser is the one with the id, and an ask needs a new sign-in.
func TestAPersonConnectsHisPingWallet(t *testing.T) {
	const owner = "44444444-4444-4444-4444-444444444444"
	const id = "55555555-5555-4555-8555-555555555555"
	const path, own = "/api/v1/provide/earnings/wallet", "/v1/earnings/" + owner + "/wallet"
	const mail = `{"mail_to":"ada@example.org"}`
	h, got := ledgerFor(t, 200)
	for name, c := range map[string]struct {
		method, path, body string
		signed             time.Duration // ago
		nobody             bool
		want               int
		to                 string
	}{
		"asks":                       {"POST", path + "/connect", "", time.Minute, false, 200, "POST " + own + "/connect {}"},
		"asks, an hour later":        {"POST", path + "/connect", "", time.Hour, false, 403, ""},
		"looks":                      {"GET", path + "/connect/" + id, "", time.Hour, false, 200, "GET " + own + "/connect/" + id},
		"yes":                        {"POST", path + "/connect/" + id, "{}", time.Hour, false, 200, "POST " + own + "/connect/" + id + " " + mail},
		"yes, a path in the id":      {"POST", path + "/connect/..%2F..%2Fstop", "{}", time.Minute, false, 400, ""},
		"no":                         {"DELETE", path + "/connect/" + id, "", time.Hour, false, 200, "DELETE " + own + "/connect/" + id},
		"disconnects":                {"POST", path + "/disconnect", `{"id":7}`, time.Hour, false, 200, "POST " + own + `/disconnect {"id":7,"mail_to":"ada@example.org"}`},
		"disconnects, mail to other": {"POST", path + "/disconnect", `{"id":7,"mail_to":"x@example.org"}`, time.Minute, false, 400, ""},
		"nobody asks":                {"POST", path + "/connect", "", time.Minute, true, 401, ""},
		"nobody looks":               {"GET", path + "/connect/" + id, "", time.Minute, true, 401, ""},
		"nobody says yes":            {"POST", path + "/connect/" + id, "{}", time.Minute, true, 401, ""},
		"nobody says no":             {"DELETE", path + "/connect/" + id, "", time.Minute, true, 401, ""},
		"nobody disconnects":         {"POST", path + "/disconnect", `{"id":7}`, time.Minute, true, 401, ""},
	} {
		r := httptest.NewRequest(c.method, c.path, strings.NewReader(c.body))
		if !c.nobody {
			r.Header.Set("Authorization", "Bearer s3cret")
		}
		r.Header.Set(auth.ServiceUserIDHeader, owner)
		r.Header.Set(auth.ServiceUserEmailHeader, "ada@example.org")
		r.Header.Set(auth.ServiceSignedInHeader, time.Now().Add(-c.signed).UTC().Format(time.RFC3339))
		w := httptest.NewRecorder()
		*got = ""
		h.ServeHTTP(w, r)
		if w.Code != c.want || *got != c.to {
			t.Errorf("%s: %d %s, billing-svc got %q; want %d and %q", name, w.Code, w.Body, *got, c.want, c.to)
		}
		if c.want == 403 && !strings.Contains(w.Body.String(), `"sign_in_again"`) {
			t.Errorf("%s: the page is not told to offer a new sign-in: %s", name, w.Body)
		}
	}
}

func proofFor(ask string) string {
	return `{"ask":"` + ask + `","network":"devnet","address":"a","message":"m","signature":"s"`
}

// Ping has no login here. What it brings goes on, and nothing of it into the log.
func TestPingBringsAProof(t *testing.T) {
	const path = "/api/v1/wallet-proofs"
	const ask = "0123456789abcdefghijABCDEFGHIJ01"
	var log strings.Builder
	was := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	defer slog.SetDefault(was)
	post := func(h http.Handler, from, body string) int {
		r := httptest.NewRequest("POST", path, strings.NewReader(body))
		r.Header.Set("X-Forwarded-For", from)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if strings.Contains(w.Body.String(), ask) {
			t.Errorf("the answer repeats the ask: %s", w.Body)
		}
		return w.Code
	}

	// Its answers are those of billing-svc, and a field that is new passes.
	for _, status := range []int{200, 400, 404, 409, 410, 503} {
		h, got := ledgerFor(t, status)
		if code := post(h, "203.0.113.14", proofFor(ask)+`,"version":2}`); code != status || *got != "POST /v1/wallet-proofs "+proofFor(ask)+"}" {
			t.Errorf("%d, billing-svc got %q; want %d", code, *got, status)
		}
	}
	// Ping counts a redirect as no answer, so nothing that comes in here is ever sent elsewhere.
	for _, status := range []int{301, 302, 307, 308} {
		h, _ := ledgerFor(t, status)
		if code := post(h, "203.0.113.18", proofFor(ask)+"}"); code != 502 {
			t.Errorf("a redirect of billing-svc arrives as %d", code)
		}
	}
	h, got := ledgerFor(t, 200)
	for _, other := range []string{path + "/", "/api/v1//wallet-proofs", "/api/v1/./wallet-proofs"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("POST", other, strings.NewReader(proofFor(ask)+"}")))
		if w.Code/100 == 3 || w.Header().Get("Location") != "" {
			t.Errorf("%s: %d to %q", other, w.Code, w.Header().Get("Location"))
		}
	}
	*got = ""
	for body, want := range map[string]int{
		"": 400, "{": 400, `[]`: 400, `{"ask":7}`: 400, "{}": 404,
		proofFor("short") + "}":                                        404,
		proofFor(ask[1:]+"/") + "}":                                    404,
		proofFor(ask) + `,"more":"` + strings.Repeat("x", 4096) + `"}`: 413,
	} {
		if code := post(h, "203.0.113.15", body); code != want {
			t.Errorf("%.60q: %d, want %d", body, code, want)
		}
	}
	if *got != "" {
		t.Errorf("billing-svc was asked %q", *got)
	}

	// Ten for one ask and minute, whoever brings them; sixty of one caller in ten minutes.
	h, _ = ledgerFor(t, 200)
	count := func(n int, from func(int) string, ask func(int) string) (good int) {
		for i := range n {
			switch code := post(h, from(i), proofFor(ask(i))+"}"); code {
			case 200:
				good++
			case 429:
			default:
				t.Errorf("%d", code)
			}
		}
		return good
	}
	one := func(s string) func(int) string { return func(int) string { return s } }
	each := func(form string) func(int) string { return func(i int) string { return fmt.Sprintf(form, i) } }
	if n := count(30, each("93.184.216.%d"), one(ask)); n != 10 {
		t.Errorf("%d proofs for one ask", n)
	}
	if n := count(100, one("203.0.113.16"), each("a%031d")); n != 60 {
		t.Errorf("%d proofs of one caller", n)
	}
	if n := count(1, one("203.0.113.17"), each("b%031d")); n != 1 {
		t.Error("another caller waits as well")
	}
	// Callers whose addresses we do not know do not share the limit of one.
	if n := count(100, one("10.0.0.7"), each("c%031d")); n != 100 {
		t.Errorf("%d proofs of callers without an address", n)
	}
	if text := log.String(); strings.Contains(text, ask) {
		t.Errorf("the ask stands in the log: %s", text)
	}
}
