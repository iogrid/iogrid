package server

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	pb "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/vpn/v1"
	"github.com/iogrid/iogrid/coordinator/services/vpn-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/providerauth"
	"github.com/iogrid/iogrid/coordinator/shared/uplink"
)

const (
	svcToken = "test-service-token"
	keyOne   = "iog_customer_one"
	keyTwo   = "iog_customer_two"
)

// twoKeys knows the keys of two customers.
type twoKeys map[string]uuid.UUID

func (k twoKeys) Validate(_ context.Context, key string) (Key, error) {
	id, ok := k[key]
	if !ok {
		return Key{}, errInvalidKey
	}
	out := Key{Workspace: id.String(), Customer: id.String(), Tier: "SUBSCRIPTION_TIER_GROWTH"}
	if maker, ok := k[madeBy+key]; ok {
		out.Maker = maker.String()
	}
	return out, nil
}

// madeBy and a key are who has made it.
const madeBy = "made by "

// guardedVPN is a running vpn-svc with one session: it belongs to customer one
// and is assigned to provider A. Customer one is a phone without an account, customer two a workspace, and somebody has
// made its key.
type guardedVPN struct {
	url          string
	st           store.Store
	one, two     uuid.UUID
	maker        uuid.UUID
	provA, provB uuid.UUID
	credA, credB string
	session      uuid.UUID
	router       chi.Routes
	traffic      *told
	held         map[string]bool    // the computers that get nothing new
	strangers    map[uuid.UUID]bool // the computers that may be no exit
	uplinks      map[string]uplink.Uplink
	stops        *written
}

func bootGuarded(t *testing.T, validator APIKeyValidator, serviceToken string, more ...func(*Access)) guardedVPN {
	t.Helper()
	g := guardedVPN{st: store.NewMemory(), one: uuid.NewSHA1(uuid.NameSpaceOID, []byte(t.Name())), two: uuid.New(), maker: uuid.New(), session: uuid.New(), traffic: &told{}, held: map[string]bool{}, strangers: map[uuid.UUID]bool{}, uplinks: map[string]uplink.Uplink{},
		stops: &written{all: map[uuid.UUID][]store.KeptStop{}}}
	keys := map[string][]byte{}
	provider := func() (uuid.UUID, string) {
		id := uuid.New()
		k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		if keys[id.String()], err = x509.MarshalPKIXPublicKey(&k.PublicKey); err != nil {
			t.Fatal(err)
		}
		cred, err := providerauth.Token(id.String(), k)
		if err != nil {
			t.Fatal(err)
		}
		g.st.(*store.Memory).SeedProvider(id, "us-east-1", "healthy")
		return id, cred
	}
	g.provA, g.credA = provider()
	g.provB, g.credB = provider()
	access := Access{ServiceToken: serviceToken, ProviderKeys: func(_ context.Context, id string) ([]byte, error) {
		if k, ok := keys[id]; ok {
			return k, nil
		}
		return nil, providerauth.ErrInvalid
	}}
	access.Held = func(id string) bool { return g.held[id] }
	access.HeldNow = func(_ context.Context, id string) bool { return g.held[id] }
	access.IsExit = func(_ context.Context, id uuid.UUID) (bool, error) { return !g.strangers[id], nil }
	access.Uplink = func(id string) (uplink.Uplink, bool) { u, ok := g.uplinks[id]; return u, ok }
	access.Traffic = g.traffic
	access.Months = paidMonths{}
	access.Stops = g.stops
	access.UsedUp = func() []UsedUp { return nil }
	access.NetworkStops = &stoppedNetworks{all: map[string]store.NetworkStop{}}
	access.BadHosts = NewBadHosts("", slog.New(slog.DiscardHandler))
	for _, set := range more {
		set(&access)
	}
	if validator != nil {
		v := twoKeys{keyOne: g.one, keyTwo: g.two, madeBy + keyTwo: g.maker}
		validator, access.Customers = v, v
	}
	if err := g.st.CreateSession(context.Background(), &store.Session{
		ID: g.session, CustomerID: g.one, Region: "us-east-1", PrimaryProvider: g.provA, CurrentProvider: g.provA,
		CustomerWgPublicKey: "customer-key",
	}); err != nil {
		t.Fatal(err)
	}
	r := chi.NewRouter()
	if err := MountGuarded(r, g.st, slog.Default(), validator, nil, access); err != nil {
		t.Fatal(err)
	}
	g.router = r
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	g.url = srv.URL
	return g
}

// path fills in the parameters of a route.
func (g guardedVPN) path(route string) string {
	return strings.NewReplacer("{sessionID}", g.session.String(), "{providerID}", g.provA.String(),
		"{customerID}", g.one.String(), "{customer}", g.one.String(), "{region}", "us-east-1").Replace(route)
}

func (g guardedVPN) call(t *testing.T, method, path, header, value, body string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(method, g.url+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if header != "" {
		req.Header.Set(header, value)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

// The router itself says which routes exist, so a new route cannot be
// forgotten here: without a rule in guard.go it only takes the service token.
func TestGuard_EveryRouteRefusesTheWrongCaller(t *testing.T) {
	g := bootGuarded(t, twoKeys{}, svcToken)
	const auth = "Authorization"
	open := map[string]bool{"GET /v1/vpn/regions": true, "GET /v1/vpn/regions/{region}/providers": true}
	providerRoute := regexp.MustCompile(`/providers/\{providerID\}/|/bind-provider$`)
	n := 0
	err := chi.Walk(g.router, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		route = strings.TrimSuffix(route, "/")
		name, path := method+" "+route, g.path(route)
		if open[name] {
			return nil
		}
		n++
		refused := func(who, header, value string, want int) {
			t.Helper()
			if code, body := g.call(t, method, path, header, value, "{}"); code != want {
				t.Errorf("%s by %s: %d %s, want %d", name, who, code, body, want)
			}
		}
		switch {
		case route == "/v1/vpn/sessions" || route == "/v1/vpn/sessions/mobile" || route == pathMonths || route == pathTakeOff:
			// The key is in the body; see TestGuard_SessionRequestNeedsAKey and TestMonth_NeedsAKeyAndASecret.
		case providerRoute.MatchString(route):
			wrong := http.StatusForbidden
			if strings.HasSuffix(route, "/bind-provider") {
				wrong = http.StatusNotFound // a session of another provider
			}
			refused("nobody", "", "", http.StatusUnauthorized)
			refused("a customer", auth, "Bearer "+keyOne, http.StatusUnauthorized)
			refused("another provider", auth, "Bearer "+g.credB, wrong)
		default:
			wrong := http.StatusNotFound // a session of another customer
			if strings.Contains(route, "/customers/") {
				wrong = http.StatusForbidden
			}
			if strings.Contains(route, "/operator/") {
				wrong = http.StatusUnauthorized // no customer at all
			}
			refused("nobody", "", "", http.StatusUnauthorized)
			refused("an unknown key", auth, "Bearer made-up", http.StatusUnauthorized)
			refused("a provider", auth, "Bearer "+g.credA, http.StatusUnauthorized)
			refused("another customer", auth, "Bearer "+keyTwo, wrong)
			refused("another customer (X-API-Key)", "X-API-Key", keyTwo, wrong)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if n != 33 {
		t.Errorf("%d routes checked, want 33: add the new route's caller to guard.go and to this test", n)
	}
	s, err := g.st.GetSession(context.Background(), g.session)
	if err != nil || s.TerminatedAt != nil || s.BytesIn != 0 || s.ProviderWgPublicKey != "" || s.CustomerWgPublicKey != "customer-key" {
		t.Errorf("a refused call changed the session: %+v, %v", s, err)
	}
}

// A copy of the service token is worth nothing outside the cluster.
func TestGuard_TheServiceTokenDoesNotCountFromOutside(t *testing.T) {
	g := bootGuarded(t, twoKeys{}, svcToken)
	for from, want := range map[string]int{"": http.StatusOK, "1": http.StatusUnauthorized} {
		req, err := http.NewRequest(http.MethodGet, g.url+g.path("/v1/vpn/customers/{customerID}/sessions"), nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+svcToken)
		if from != "" {
			req.Header.Set("X-Iogrid-From-Outside", from)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != want {
			t.Errorf("X-Iogrid-From-Outside %q: %d, want %d", from, resp.StatusCode, want)
		}
	}
}

func TestGuard_LegitimateCallers(t *testing.T) {
	g := bootGuarded(t, twoKeys{}, svcToken)
	const auth, own = "Authorization", "Bearer " + keyOne
	provider := "Bearer " + g.credA
	for _, c := range []struct{ method, route, header, value, body string }{
		// provider daemon
		{"POST", "/v1/vpn/providers/{providerID}/register", auth, provider, `{"region":"us-east-1","wg_public_key":"k"}`},
		{"POST", "/v1/vpn/providers/{providerID}/health", auth, provider, `{"status":"healthy"}`},
		{"GET", "/v1/vpn/providers/{providerID}/candidates", auth, provider, ""},
		{"GET", "/v1/vpn/providers/{providerID}/assigned-sessions", auth, provider, ""},
		{"GET", "/v1/vpn/providers/{providerID}/bound-sessions", auth, provider, ""},
		{"POST", "/v1/vpn/sessions/{sessionID}/bind-provider", auth, provider, `{"provider_wg_public_key":"k"}`},
		// customer: CLI and SDK with a bearer key, iOS app with X-API-Key
		{"GET", "/v1/vpn/sessions/{sessionID}", auth, own, ""},
		{"GET", "/v1/vpn/sessions/{sessionID}", "X-API-Key", keyOne, ""},
		{"POST", "/v1/vpn/sessions/{sessionID}/bind-customer-wg-key", auth, own, `{"customer_wg_public_key":"cGhvbmUuLi4uLi4uLi4uLi4uLi4uLi4uLi4uLi4uLi4="}`},
		{"POST", "/v1/vpn/sessions/{sessionID}/refresh", auth, own, `{"bytes_in":1}`},
		{"POST", "/v1/vpn/sessions/{sessionID}/failover", auth, own, `{}`},
		{"GET", "/v1/vpn/customers/{customerID}/sessions", auth, own, ""},
		{"POST", "/v1/vpn/sessions/{sessionID}/terminate", auth, own, `{}`},
		{"POST", "/v1/vpn/customers/{customerID}/sessions/terminate-all", auth, own, `{}`},
		// gateway-bff
		{"GET", "/v1/vpn/customers/{customerID}/sessions", auth, "Bearer " + svcToken, ""},
		// anybody
		{"GET", "/v1/vpn/regions", "", "", ""},
	} {
		if code, body := g.call(t, c.method, g.path(c.route), c.header, c.value, c.body); code/100 != 2 {
			t.Errorf("%s %s: %d %s", c.method, c.route, code, body)
		}
	}
}

// The list says where our providers live. Any login gets an API key, so a key
// must not open it either.
func TestGuard_ProviderListIsNotPublic(t *testing.T) {
	g := bootGuarded(t, twoKeys{}, svcToken)
	if err := g.st.RegisterCandidates(context.Background(), g.provA, []*pb.IceCandidate{
		{ConnectionAddress: "203.0.113.7", ConnectionPort: 51820, CandidateType: "srflx"},
	}); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/v1/vpn/regions/us-east-1/providers", "/v1/vpn/regions/us-east-1/providers?limit=3"} {
		for _, key := range []string{"", "made-up", keyOne} {
			code, body := g.call(t, "GET", path, "X-API-Key", key, "")
			if code != http.StatusOK || !strings.Contains(body, `"count":2`) || strings.Contains(body, g.provA.String()) || strings.Contains(body, "203.0.113.7") {
				t.Errorf("%s with key %q: %d %s", path, key, code, body)
			}
		}
	}
	if code, body := g.call(t, "GET", "/v1/vpn/regions/us-east-1/providers?limit=3", "Authorization", "Bearer "+svcToken, ""); code != http.StatusOK || !strings.Contains(body, "203.0.113.7") {
		t.Errorf("a coordinator service: %d %s", code, body)
	}
	// The customer still gets the address of his own session's provider, as
	// long as the session lasts.
	own := func() (int, string) {
		return g.call(t, "GET", "/v1/vpn/sessions/"+g.session.String(), "X-API-Key", keyOne, "")
	}
	if code, body := own(); code != http.StatusOK || !strings.Contains(body, "203.0.113.7") {
		t.Errorf("own session: %d %s", code, body)
	}
	if err := g.st.TerminateSession(context.Background(), g.session, "test"); err != nil {
		t.Fatal(err)
	}
	if code, body := own(); code != http.StatusOK || strings.Contains(body, "203.0.113.7") {
		t.Errorf("own session after its end: %d %s", code, body)
	}
}

// Earlier daemons send the addresses of their machine inside the home as well.
func TestCustomersGetPublicAddressesOfAProviderOnly(t *testing.T) {
	g := bootGuarded(t, twoKeys{}, svcToken)
	inside := []string{
		"192.168.1.9", "10.0.0.5", "172.17.0.1", "169.254.3.4", "100.64.0.7", "127.0.0.1", "0.0.0.0", "224.0.0.1",
		"::ffff:192.168.1.9", "::ffff:100.64.0.7", "fd00::9", "fe80::9", "::1", "", "no address",
	}
	var all []string
	for _, address := range append(inside, "203.0.113.7", "2001:db8:1:2::9") {
		all = append(all, `{"connection_address":"`+address+`","connection_port":51820,"candidate_type":"srflx",`+
			`"related_address":"192.168.1.9","related_port":51820}`)
	}
	code, body := g.call(t, "POST", "/v1/vpn/providers/"+g.provA.String()+"/candidates", "Authorization", "Bearer "+g.credA,
		`{"candidates":[`+strings.Join(all, ",")+`,null]}`)
	if code != http.StatusCreated || !strings.Contains(body, `"candidate_count":2`) {
		t.Fatalf("%d %s", code, body)
	}
	code, body = g.call(t, "GET", "/v1/vpn/sessions/"+g.session.String(), "X-API-Key", keyOne, "")
	if code != http.StatusOK || !strings.Contains(body, `"203.0.113.7"`) || !strings.Contains(body, `"2001:db8:1:2::9"`) {
		t.Errorf("the public addresses are missing: %d %s", code, body)
	}
	if strings.Contains(body, "192.168.") || strings.Count(body, `"connection_address"`) != 2 {
		t.Errorf("an address inside the home: %s", body)
	}
}

func TestGuard_SessionRequestNeedsAKey(t *testing.T) {
	g := bootGuarded(t, twoKeys{}, svcToken)
	body := func(key string) string {
		return `{"customer_id":"` + uuid.NewString() + `","region":"us-east-1","client_public_key":"cGhvbmUuLi4uLi4uLi4uLi4uLi4uLi4uLi4uLi4uLi4=","api_key":"` + key + `"}`
	}
	for _, path := range []string{"/v1/vpn/sessions", "/v1/vpn/sessions/mobile"} {
		for _, key := range []string{"", "made-up"} {
			if code, _ := g.call(t, "POST", path, "", "", body(key)); code != http.StatusUnauthorized {
				t.Errorf("%s with key %q: %d, want 401", path, key, code)
			}
		}
	}
	if code, b := g.call(t, "POST", "/v1/vpn/sessions", "", "", body(keyOne)); code != http.StatusCreated {
		t.Errorf("with a key: %d %s", code, b)
	}
}

// A service that cannot check a credential refuses it.
func TestGuard_FailsClosedWhenNotConfigured(t *testing.T) {
	g := bootGuarded(t, nil, "")
	for _, c := range []struct{ method, path string }{
		{"POST", "/v1/vpn/sessions"},
		{"POST", "/v1/vpn/sessions/mobile"},
		{"GET", "/v1/vpn/sessions/" + g.session.String()},
		{"GET", "/v1/vpn/customers/" + g.one.String() + "/sessions"},
	} {
		if code, body := g.call(t, c.method, c.path, "Authorization", "Bearer "+svcToken, "{}"); code != http.StatusServiceUnavailable {
			t.Errorf("%s %s: %d %s, want 503", c.method, c.path, code, body)
		}
	}
}
