package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"google.golang.org/protobuf/types/known/timestamppb"

	commonv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/common/v1"
	providersv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/providers/v1"
	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/clients"
	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/config"
)

const (
	vpnOwner = "11111111-1111-4111-8111-111111111111"
	study    = "22222222-2222-4222-8222-222222222222"
	laptop   = "33333333-3333-4333-8333-333333333333"
)

type ownComputers struct {
	clients.ProvidersRegistrationClient
}

func (ownComputers) ListProviders(_ context.Context, r *providersv1.ListProvidersRequest) (*providersv1.ListProvidersResponse, error) {
	if r.GetOwnerUserId().GetValue() != vpnOwner {
		return &providersv1.ListProvidersResponse{}, nil
	}
	in := func(country string) *providersv1.NetworkInfo {
		return &providersv1.NetworkInfo{InferredRegion: &commonv1.Region{CountryCode: country}}
	}
	return &providersv1.ListProvidersResponse{Providers: []*providersv1.Provider{
		{Id: &commonv1.UUID{Value: study}, DisplayName: "Study", NetworkInfo: in("DE"), LastSeenAt: timestamppb.Now(), HostInfo: &providersv1.HostInfo{Platform: providersv1.Platform_PLATFORM_WINDOWS}},
		{Id: &commonv1.UUID{Value: laptop}, NetworkInfo: in("OM"), LastSeenAt: timestamppb.New(time.Now().Add(-time.Hour))},
		// It was added for iPhone builds and nothing else: no page offers it for the VPN.
		{Id: &commonv1.UUID{Value: "44444444-4444-4444-8444-444444444444"}, NetworkInfo: in("DE"), LastSeenAt: timestamppb.Now(),
			OnlyKinds: &providersv1.Limit{Kinds: []commonv1.WorkloadType{commonv1.WorkloadType_WORKLOAD_TYPE_IOS_BUILD}}},
	}}, nil
}

func TestVPNThroughOnesOwnHome(t *testing.T) {
	var calls []string
	says, body := http.StatusOK, ""
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		calls = append(calls, strings.TrimSpace(r.Method+" "+r.URL.String()+" "+string(raw)))
		if r.Header.Get("Authorization") != "Bearer s3cret" {
			t.Error("without the service token")
		}
		if says == http.StatusCreated {
			w.Header().Set("Content-Type", "application/x-apple-aspen-config")
			w.Header().Set("Content-Disposition", "attachment")
		} else {
			w.Header().Set("Content-Type", "application/json")
		}
		w.WriteHeader(says)
		_, _ = io.WriteString(w, body)
	}))
	defer gateway.Close()
	jwt := anyJWT{}
	jwt.claims.Subject = vpnOwner
	ask := func(base, method, path, login, body string) *httptest.ResponseRecorder {
		calls = nil
		r := chi.NewRouter()
		Mount(Deps{Config: &config.Config{ServiceToken: "s3cret"}, Verifier: jwt, Clients: &clients.Set{
			ProvidersRegistration: ownComputers{},
			ProgramsRaw:           clients.IdentityRawForwarder{BaseURL: base, ServiceToken: "s3cret", HTTPClient: gateway.Client()},
		}})(r)
		req := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body))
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
	const home, devices = "/api/v1/vpn/home", "/api/v1/vpn/home/devices"
	const internal = "/internal/v1/owners/" + vpnOwner + "/vpn"

	body = `{"on":true,"not_offered_in":["OM"],"gb_a_day":10,"lines":["` + study + `"],"devices":[{"id":"d1"}]}`
	w := ask(gateway.URL, "GET", home, "x", "")
	var is struct {
		On        bool `json:"on"`
		GB        int  `json:"gb_a_day"`
		Computers []struct {
			ID, Name, System    string
			There, Yes, Offered bool
		} `json:"computers"`
		Devices []struct{ ID string } `json:"devices"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &is); err != nil || !is.On || is.GB != 10 || len(is.Computers) != 2 || len(is.Devices) != 1 {
		t.Fatalf("%d %s, %v", w.Code, w.Body, err)
	}
	if c := is.Computers[0]; c.ID != study || c.Name != "Study" || c.System != "windows" || !c.There || !c.Yes || !c.Offered {
		t.Errorf("%+v", c)
	}
	if c := is.Computers[1]; c.ID != laptop || c.Name == "" || c.System != "" || c.There || c.Yes || c.Offered {
		t.Errorf("%+v", c)
	}
	if want := []string{"GET " + internal + "?computer=" + study + "&computer=" + laptop + "&computer=44444444-4444-4444-8444-444444444444"}; !slices.Equal(calls, want) {
		t.Errorf("%q", calls)
	}

	says, body = http.StatusCreated, "<the file>"
	w = ask(gateway.URL, "POST", devices, "x", `{"computer":"`+study+`","name":"My iPhone"}`)
	if w.Code != http.StatusCreated || w.Body.String() != body || w.Header().Get("Content-Type") != "application/x-apple-aspen-config" || w.Header().Get("Content-Disposition") != "attachment" {
		t.Errorf("%d %v %s", w.Code, w.Header(), w.Body)
	}
	// The name of the computer is ours to say.
	if want := []string{"POST " + internal + `/devices {"computer":"` + study + `","computer_name":"Study","name":"My iPhone"}`}; !slices.Equal(calls, want) {
		t.Errorf("%q", calls)
	}
	for _, wrong := range []struct {
		body string
		want int
	}{
		{`{"computer":"` + vpnOwner + `","name":"x"}`, http.StatusNotFound},
		{`{"computer":"x","name":"x"}`, http.StatusBadRequest},
		{`{"computer":"` + study + `","name":"x","country":"DE"}`, http.StatusBadRequest},
		{``, http.StatusBadRequest},
	} {
		if w := ask(gateway.URL, "POST", devices, "x", wrong.body); w.Code != wrong.want || len(calls) != 0 {
			t.Errorf("%s: %d, %q", wrong.body, w.Code, calls)
		}
	}
	says, body = http.StatusConflict, `{"error":"no_line"}`
	if w := ask(gateway.URL, "POST", devices, "x", `{"computer":"`+study+`","name":"x"}`); w.Code != says || w.Body.String() != body {
		t.Errorf("%d %s", w.Code, w.Body)
	}

	says, body = http.StatusNoContent, ""
	if w := ask(gateway.URL, "DELETE", devices+"/"+study, "x", ""); w.Code != says || !slices.Equal(calls, []string{"DELETE " + internal + "/devices/" + study}) {
		t.Errorf("%d, %q", w.Code, calls)
	}
	if w := ask(gateway.URL, "DELETE", devices+"/x", "x", ""); w.Code != http.StatusBadRequest || len(calls) != 0 {
		t.Errorf("%d, %q", w.Code, calls)
	}
	// A wrong token is a fault of ours and no word to the person.
	says = http.StatusUnauthorized
	for method, path := range map[string]string{"DELETE": devices + "/" + study, "GET": home} {
		if w := ask(gateway.URL, method, path, "x", ""); w.Code < 500 {
			t.Errorf("%s: %d", method, w.Code)
		}
	}

	// Nobody without a login, and nothing while there is no such service.
	for method, path := range map[string]string{"GET": home, "POST": devices, "DELETE": devices + "/" + study} {
		if w := ask(gateway.URL, method, path, "", ""); w.Code != http.StatusUnauthorized || len(calls) != 0 {
			t.Errorf("%s: %d, %q", method, w.Code, calls)
		}
		want := http.StatusServiceUnavailable
		if method == "GET" {
			want = http.StatusOK
		}
		if w := ask("", method, path, "x", ""); w.Code != want || len(calls) != 0 || strings.Contains(w.Body.String(), "true") {
			t.Errorf("%s while it is off: %d %s", method, w.Code, w.Body)
		}
	}
}
