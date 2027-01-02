package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/clients"
	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/config"
)

// The app of a phone through its owner's own home: whoever has a code goes out through it, so each call is about the
// account of the login and no other.
func TestAPhoneStraightToOnesOwnHome(t *testing.T) {
	var calls []string
	says, body := http.StatusOK, ""
	vpn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+r.URL.String())
		if r.Header.Get("Authorization") != "Bearer s3cret" {
			t.Error("without the service token")
		}
		w.WriteHeader(says)
		_, _ = io.WriteString(w, body)
	}))
	defer vpn.Close()
	jwt := anyJWT{}
	jwt.claims.Subject, jwt.claims.SignedInAt = vpnOwner, time.Now()
	ask := func(base, method, path, login string) *httptest.ResponseRecorder {
		calls = nil
		t.Setenv("VPN_SVC_URL", base)
		r := chi.NewRouter()
		Mount(Deps{Config: &config.Config{ServiceToken: "s3cret"}, Verifier: jwt, Clients: &clients.Set{
			ProvidersRegistration: ownComputers{},
			BillingRaw:            clients.IdentityRawForwarder{ServiceToken: "s3cret", HTTPClient: vpn.Client()},
		}})(r)
		req := httptest.NewRequestWithContext(t.Context(), method, path, nil)
		if login != "" {
			req.Header.Set("Authorization", "Bearer "+login)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if login != "" && w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%s %s may be kept", method, path)
		}
		return w
	}
	const own, codes, device = "/api/v1/vpn/own", "/api/v1/vpn/own/codes", "/api/v1/vpn/own/devices/55555555-5555-4555-8555-555555555555"
	const internal = "/internal/v1/vpn/accounts/" + vpnOwner

	// The laptop is silent for providers-svc and has its line to vpn-svc: then it is there.
	body = `{"devices":[{"id":"d1","name":"iPhone"}],"homes":[{"id":"` + laptop + `","line":3}],"not_offered_in":["OM"]}`
	w := ask(vpn.URL, "GET", own, "x")
	var is struct {
		On        bool
		Computers []struct {
			ID, Name, System    string
			There, Yes, Offered bool
		}
		Devices []struct{ ID string }
	}
	if err := json.Unmarshal(w.Body.Bytes(), &is); err != nil || w.Code != 200 || !is.On || len(is.Computers) != 2 || len(is.Devices) != 1 {
		t.Fatalf("%d %s, %v", w.Code, w.Body, err)
	}
	if c := is.Computers[0]; c.ID != study || c.Name != "Study" || c.System != "windows" || !c.There || c.Yes || !c.Offered {
		t.Errorf("%+v", c)
	}
	if c := is.Computers[1]; c.ID != laptop || !c.There || !c.Yes || c.Offered {
		t.Errorf("%+v", c)
	}
	if !slices.Equal(calls, []string{"GET " + internal + "/devices"}) {
		t.Errorf("%q", calls)
	}

	says, body = http.StatusCreated, `{"code":"ABCDE-FGHJK"}`
	if w = ask(vpn.URL, "POST", codes, "x"); w.Code != 201 || w.Body.String() != body || w.Header().Get("Content-Type") != "application/json" ||
		!slices.Equal(calls, []string{"POST " + internal + "/device-codes"}) {
		t.Errorf("a code: %d %v %s, %q", w.Code, w.Header(), w.Body, calls)
	}
	// An open browser of this person is not enough for a code, and enough for everything else.
	jwt.claims.SignedInAt = time.Now().Add(-6 * time.Minute)
	if w = ask(vpn.URL, "POST", codes, "x"); w.Code != 403 || !strings.Contains(w.Body.String(), `"sign_in_again"`) || len(calls) != 0 {
		t.Errorf("a code after six minutes: %d %s, %q", w.Code, w.Body, calls)
	}
	says, body = http.StatusNoContent, ""
	if w = ask(vpn.URL, "DELETE", device, "x"); w.Code != 204 || !slices.Equal(calls, []string{"DELETE " + internal + "/devices/55555555-5555-4555-8555-555555555555"}) {
		t.Errorf("an end: %d, %q", w.Code, calls)
	}
	if w = ask(vpn.URL, "DELETE", own+"/devices/x", "x"); w.Code != 400 || len(calls) != 0 {
		t.Errorf("no device at all: %d, %q", w.Code, calls)
	}

	jwt.claims.SignedInAt = time.Now()

	// Switched off, or no such service here.
	says = http.StatusNotFound
	for _, base := range []string{vpn.URL, ""} {
		if w = ask(base, "GET", own, "x"); w.Code != 200 || strings.TrimSpace(w.Body.String()) != `{"on":false}` {
			t.Errorf("before it is open: %d %s", w.Code, w.Body)
		}
		for method, path := range map[string]string{"POST": codes, "DELETE": device} {
			if w = ask(base, method, path, "x"); w.Code != 404 {
				t.Errorf("%s before it is open: %d", method, w.Code)
			}
		}
	}
	for method, path := range map[string]string{"GET": own, "POST": codes, "DELETE": device} {
		for _, says = range []int{http.StatusUnauthorized, http.StatusInternalServerError} {
			if w = ask(vpn.URL, method, path, "x"); w.Code < 500 {
				t.Errorf("%s while vpn-svc says %d: %d", method, says, w.Code)
			}
		}
		if w = ask(vpn.URL, method, path, ""); w.Code != 401 || len(calls) != 0 {
			t.Errorf("%s without a login: %d, %q", method, w.Code, calls)
		}
	}
	// A login of no person is none.
	jwt.claims.Subject = "a-service"
	for method, path := range map[string]string{"GET": own, "POST": codes, "DELETE": device} {
		if w = ask(vpn.URL, method, path, "x"); w.Code != 401 || len(calls) != 0 {
			t.Errorf("%s for nobody: %d, %q", method, w.Code, calls)
		}
	}
}
