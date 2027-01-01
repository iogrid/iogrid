package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	identityv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/identity/v1"
	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/clients"
	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/config"
)

// What an owner sees of a shared internet connection, and the no from the website.
func TestWhatAnOwnerSeesOfASharedConnection(t *testing.T) {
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
	jwt.claims.Subject = vpnOwner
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
	const shares = "/api/v1/vpn/shares"
	const internal = "/internal/v1/vpn/accounts/" + vpnOwner

	type computer struct {
		ID, State, Waits string
		Offered          bool
		Takes, Guests    int
	}
	see := func(homes string) []computer {
		t.Helper()
		body = `{"homes":[` + homes + `],"not_offered_in":["OM"],"minutes":90,"needs_minutes":1440,"days":7,"enough":false}`
		w := ask(vpn.URL, "GET", shares, "x")
		var is struct {
			On        bool       `json:"on"`
			Computers []computer `json:"computers"`
			Month     struct {
				Minutes, Days int
				Needs         int `json:"needs_minutes"`
				Enough        bool
			} `json:"month"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &is); err != nil || w.Code != 200 || !is.On ||
			is.Month.Minutes != 90 || is.Month.Needs != 1440 || is.Month.Days != 7 || is.Month.Enough {
			t.Fatalf("%d %s, %v", w.Code, w.Body, err)
		}
		if !slices.Equal(calls, []string{"GET " + internal + "/shared"}) {
			t.Errorf("%q", calls)
		}
		return is.Computers
	}
	// The one that was added for iPhone builds alone is no place of the VPN, whatever anybody says of it.
	const third = `{"id":"44444444-4444-4444-8444-444444444444","takes":5,"guests":1}`
	away := computer{ID: laptop, State: "off"} // in a country where it is not offered
	for homes, want := range map[string]computer{
		third: {ID: study, State: "off", Offered: true},
		`{"id":"` + study + `","takes":5,"guests":2},` + third:          {ID: study, State: "on", Offered: true, Takes: 5, Guests: 2},
		`{"id":"` + study + `","takes":0,"guests":0,"waits":"battery"}`: {ID: study, State: "waits", Waits: "battery", Offered: true},
		`{"id":"` + study + `","takes":0,"guests":0}`:                   {ID: study, State: "waits", Offered: true},
	} {
		if is := see(homes); !slices.Equal(is, []computer{want, away}) {
			t.Errorf("%s: %+v", homes, is)
		}
	}

	says = http.StatusNoContent
	if w := ask(vpn.URL, "DELETE", shares+"/"+study, "x"); w.Code != 204 || !slices.Equal(calls, []string{"DELETE " + internal + "/homes/" + study + "/guests"}) {
		t.Errorf("off: %d, %q", w.Code, calls)
	}
	if w := ask(vpn.URL, "DELETE", shares+"/x", "x"); w.Code != 400 || len(calls) != 0 {
		t.Errorf("no computer at all: %d, %q", w.Code, calls)
	}
	says = http.StatusNotFound // the service does not know it, or homes are no places of the VPN
	if w := ask(vpn.URL, "DELETE", shares+"/"+study, "x"); w.Code != 404 {
		t.Errorf("an unknown one: %d", w.Code)
	}
	if w := ask(vpn.URL, "GET", shares, "x"); w.Code != 200 || strings.TrimSpace(w.Body.String()) != `{"on":false}` {
		t.Errorf("before it is open: %d %s", w.Code, w.Body)
	}
	for method, path := range map[string]string{"DELETE": shares + "/" + study, "GET": shares} {
		for _, says = range []int{http.StatusUnauthorized, http.StatusInternalServerError} {
			if w := ask(vpn.URL, method, path, "x"); w.Code < 500 {
				t.Errorf("%s while vpn-svc says %d: %d", method, says, w.Code)
			}
		}
		if w := ask(vpn.URL, method, path, ""); w.Code != 401 || len(calls) != 0 {
			t.Errorf("%s without a login: %d, %q", method, w.Code, calls)
		}
	}
	if w := ask("", "GET", shares, "x"); w.Code != 200 || strings.TrimSpace(w.Body.String()) != `{"on":false}` {
		t.Errorf("without vpn-svc: %d %s", w.Code, w.Body)
	}
	if w := ask("", "DELETE", shares+"/"+study, "x"); w.Code != 404 {
		t.Errorf("without vpn-svc: %d", w.Code)
	}
}

// A month costs nothing for whoever shares: billing-svc hears it from us, and only when vpn-svc says so.
func TestWhoSharesHearsOfAMonthForNothing(t *testing.T) {
	paid := strings.Repeat("ab", 32)
	list := "/v1/credit/accounts/" + team + "/topups"
	for name, c := range map[string]struct {
		status  int
		body    string
		returns bool
		want    string // behind the address of the shop
		shares  string // in the order
	}{
		"who shares":                   {200, `{"homes":[],"enough":true}`, false, "?shares=" + buyer, `"shares":true,`},
		"who has just paid and shares": {200, `{"homes":[],"enough":true}`, true, "?returned=" + buyer + "&shares=" + buyer, `"shares":true,`},
		"who has shared too little":    {200, `{"homes":[],"enough":false}`, false, "", ""},
		"before it is open":            {404, ``, false, "", ""},
		"while nobody knows":           {500, `{"enough":true}`, true, "?returned=" + buyer, ""},
	} {
		t.Run(name, func(t *testing.T) {
			vpn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/internal/v1/vpn/accounts/"+buyer+"/shared" {
					t.Errorf("vpn-svc is asked for %s", r.URL)
				}
				w.WriteHeader(c.status)
				_, _ = io.WriteString(w, c.body)
			}))
			defer vpn.Close()
			t.Setenv("VPN_SVC_URL", vpn.URL)
			h, got := till(t, member{role: identityv1.Role_ROLE_OWNER}, 200)
			path := "/api/v1/customer/billing/topups?workspace_id=" + team
			if c.returns {
				path += "&returned=" + buyer
			}
			if code := send(h, "GET", path, "a login", ""); code != 200 {
				t.Errorf("the shop: %d", code)
			}
			order := `{"workspace_id":"` + team + `","paid":"` + paid + `","most":"0"}`
			if code := send(h, "POST", "/api/v1/customer/billing/vpn-months", "a login", order); code != 200 {
				t.Errorf("the month: %d", code)
			}
			if len(*got) != 2 || (*got)[0].line != "GET "+list+c.want ||
				(*got)[1].body != `{"by":"`+buyer+`","most":"0","paid":"`+paid+`",`+c.shares+`"workspace_id":"`+team+`"}` {
				t.Errorf("billing-svc heard %+v", *got)
			}
		})
	}
}
