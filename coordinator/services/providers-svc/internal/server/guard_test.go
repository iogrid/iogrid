package server

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/go-chi/chi/v5"
	"golang.org/x/net/http2"
	"golang.org/x/net/http2/h2c"
	"google.golang.org/protobuf/reflect/protoreflect"

	commonv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/common/v1"
	providersv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/providers/v1"
	"github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/providers/v1/providersv1connect"
	"github.com/iogrid/iogrid/coordinator/services/providers-svc/internal/ca"
	"github.com/iogrid/iogrid/coordinator/services/providers-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/providerauth"
)

const svcToken = "test-service-token"

func startGuarded(t *testing.T, serviceToken string) (string, store.Store) {
	t.Helper()
	authority, err := ca.NewInMemory()
	if err != nil {
		t.Fatal(err)
	}
	st := store.NewInMemory()
	r := chi.NewRouter()
	MountGuarded(Deps{Store: st, CA: authority}, serviceToken)(r)
	srv := httptest.NewServer(h2c.NewHandler(r, &http2.Server{}))
	t.Cleanup(srv.Close)
	return srv.URL, st
}

// call sends one request and returns the status and the body.
func call(t *testing.T, method, url, token, body string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(method, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

// pair pairs a new daemon over the public endpoint, with no login but the
// pairing token, and returns its provider id and credential.
func pair(t *testing.T, base string, st store.Store, name string) (id, cred string) {
	t.Helper()
	tok, err := st.IssuePairingToken(context.Background(), "99999999-9999-4999-8999-999999999999", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	key, public := newKey(t)
	code, body := call(t, http.MethodPost, base+"/api/v1/providers/pair", "",
		`{"pairing_token":"`+tok+`","daemon_public_key_b64":"`+public+`","display_name":"`+name+`"}`)
	if code != http.StatusOK {
		t.Fatalf("pair: %d %s", code, body)
	}
	var out struct {
		ProviderID string `json:"provider_id"`
	}
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatal(err)
	}
	cred, err = providerauth.Token(out.ProviderID, key)
	if err != nil {
		t.Fatal(err)
	}
	return out.ProviderID, cred
}

func newKey(t *testing.T) (key *ecdsa.PrivateKey, publicB64 string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	return key, base64.StdEncoding.EncodeToString(der)
}

// Every RPC of the service, including ones added later, refuses a caller from
// outside. Only the heartbeat stream takes a provider's credential.
func TestGuard_RPCsRefuseOutsiders(t *testing.T) {
	base, st := startGuarded(t, svcToken)
	_, cred := pair(t, base, st, "mac-a")
	noToken, _ := startGuarded(t, "")

	n := 0
	for _, file := range []protoreflect.FileDescriptor{
		providersv1.File_iogrid_providers_v1_registration_proto,
		providersv1.File_iogrid_providers_v1_scheduling_proto,
		providersv1.File_iogrid_providers_v1_dashboard_proto,
	} {
		for i := 0; i < file.Services().Len(); i++ {
			svc := file.Services().Get(i)
			for j := 0; j < svc.Methods().Len(); j++ {
				n++
				path := "/" + string(svc.FullName()) + "/" + string(svc.Methods().Get(j).Name())
				if code, _ := call(t, http.MethodPost, base+path, "", "{}"); code != http.StatusUnauthorized {
					t.Errorf("%s without a credential: %d, want 401", path, code)
				}
				if code, _ := call(t, http.MethodPost, base+path, "wrong", "{}"); code != http.StatusUnauthorized {
					t.Errorf("%s with a wrong token: %d, want 401", path, code)
				}
				if path == providersv1connect.SchedulingServiceStreamHeartbeatsProcedure {
					continue
				}
				if code, _ := call(t, http.MethodPost, base+path, cred, "{}"); code != http.StatusUnauthorized {
					t.Errorf("%s with a provider's credential: %d, want 401", path, code)
				}
				if code, _ := call(t, http.MethodPost, base+path, svcToken, "{}"); code == http.StatusUnauthorized || code == http.StatusForbidden {
					t.Errorf("%s with the service token: %d", path, code)
				}
				if code, _ := call(t, http.MethodPost, noToken+path, svcToken, "{}"); code != http.StatusServiceUnavailable {
					t.Errorf("%s on a service without a token: %d, want 503", path, code)
				}
			}
		}
	}
	if n < 15 {
		t.Fatalf("only %d methods checked", n)
	}
	code, body := call(t, http.MethodPost, base+providersv1connect.ProviderRegistrationServiceListProvidersProcedure, svcToken, "{}")
	if code != http.StatusOK || !strings.Contains(body, "mac-a") {
		t.Errorf("ListProviders for a coordinator service: %d %s", code, body)
	}
}

func TestGuard_DaemonREST(t *testing.T) {
	base, st := startGuarded(t, svcToken)
	idA, credA := pair(t, base, st, "mac-a")
	_, credB := pair(t, base, st, "mac-b")
	report := base + "/api/v1/providers/" + idA + "/capabilities"
	const caps = `{"supported_types":["IOS_BUILD"],"ios_build_enabled":true,"host_macos_version":15}`

	for _, c := range []struct {
		who, cred string
		want      int
	}{
		{"nobody", "", http.StatusUnauthorized},
		{"another provider", credB, http.StatusForbidden},
		{"another provider naming A", strings.Replace(credB, credB[9:45], idA, 1), http.StatusUnauthorized},
		{"the provider itself", credA, http.StatusOK},
	} {
		if code, body := call(t, http.MethodPost, report, c.cred, caps); code != c.want {
			t.Errorf("capability report by %s: %d %s, want %d", c.who, code, body, c.want)
		}
	}
	if code, _ := call(t, http.MethodPost, base+"/api/v1/providers/"+idA+"%2Fx/capabilities", credA, caps); code != http.StatusBadRequest {
		t.Errorf("escaped slash in the path: %d, want 400", code)
	}
	_, public := newKey(t)
	if code, _ := call(t, http.MethodPost, base+"/api/v1/providers/pair", "",
		`{"pairing_token":"made-up","daemon_public_key_b64":"`+public+`"}`); code != http.StatusForbidden {
		t.Errorf("pairing with a made-up token: %d, want 403", code)
	}

	key := base + "/internal/v1/providers/" + idA + "/public-key"
	if code, _ := call(t, http.MethodGet, key, "", ""); code != http.StatusUnauthorized {
		t.Errorf("key lookup by nobody: %d, want 401", code)
	}
	if code, body := call(t, http.MethodGet, key, svcToken, ""); code != http.StatusOK || !strings.Contains(body, "public_key") {
		t.Errorf("key lookup by a coordinator service: %d %s", code, body)
	}

	// Whether a Mac is trusted is up to an administrator, not to the Mac.
	trust := base + "/internal/v1/providers/" + idA + "/build-trust"
	const mark = `{"trusted":true,"by":"88888888-8888-4888-8888-888888888888","reason":"agreed"}`
	for who, c := range map[string]string{"nobody": "", "the provider itself": credA} {
		if code, _ := call(t, http.MethodPut, trust, c, mark); code != http.StatusUnauthorized {
			t.Errorf("mark set by %s: %d, want 401", who, code)
		}
		if code, _ := call(t, http.MethodGet, trust, c, ""); code != http.StatusUnauthorized {
			t.Errorf("mark read by %s: %d, want 401", who, code)
		}
	}
	if code, body := call(t, http.MethodGet, trust, svcToken, ""); code != http.StatusOK || !strings.Contains(body, `"trusted":false`) {
		t.Errorf("mark after pairing: %d %s", code, body)
	}
	for _, bad := range []string{`{}`, `{"by":"88888888-8888-4888-8888-888888888888","reason":"x"}`, `{"trusted":true,"reason":"x"}`,
		`{"trusted":true,"by":"88888888-8888-4888-8888-888888888888","reason":" "}`} {
		if code, _ := call(t, http.MethodPut, trust, svcToken, bad); code != http.StatusBadRequest {
			t.Errorf("mark with %s: %d, want 400", bad, code)
		}
	}
	if code, body := call(t, http.MethodPut, trust, svcToken, mark); code != http.StatusOK || !strings.Contains(body, `"trusted":true`) {
		t.Errorf("mark set by a coordinator service: %d %s", code, body)
	}
	if code, _ := call(t, http.MethodGet, base+"/internal/v1/providers/x/build-trust", svcToken, ""); code != http.StatusNotFound {
		t.Errorf("mark of an unknown provider: %d, want 404", code)
	}

	// A deactivated provider is locked out here and, through the key lookup,
	// in every other service.
	if err := st.DeactivateProvider(context.Background(), idA, "test"); err != nil {
		t.Fatal(err)
	}
	if code, _ := call(t, http.MethodPost, report, credA, caps); code != http.StatusUnauthorized {
		t.Errorf("capability report by a deactivated provider: %d, want 401", code)
	}
	if code, _ := call(t, http.MethodGet, key, svcToken, ""); code != http.StatusNotFound {
		t.Errorf("key lookup of a deactivated provider: %d, want 404", code)
	}
	if _, body := call(t, http.MethodGet, trust, svcToken, ""); !strings.Contains(body, `"trusted":false`) {
		t.Errorf("a deactivated provider is still trusted: %s", body)
	}
}

func TestGuard_LargeBodies(t *testing.T) {
	url, st := startGuarded(t, svcToken)
	id, cred := pair(t, url, st, "mac")
	body := "{" + strings.Repeat(" ", 5<<20) + "}" // no fault but its length
	for path, c := range map[string]struct{ token, want string }{
		"/api/v1/providers/pair":                                           {"", "too large"},
		"/api/v1/providers/" + id + "/capabilities":                        {cred, "too large"},
		providersv1connect.ProviderRegistrationServiceGetProviderProcedure: {svcToken, "resource_exhausted"},
	} {
		if code, got := call(t, http.MethodPost, url+path, c.token, body); code < 400 || code >= 500 || !strings.Contains(got, c.want) {
			t.Errorf("%s: %d %.200s, want %q", path, code, got, c.want)
		}
	}
}

func TestGuard_HeartbeatStream(t *testing.T) {
	base, st := startGuarded(t, svcToken)
	idA, credA := pair(t, base, st, "mac-a")
	idB, _ := pair(t, base, st, "mac-b")
	client := providersv1connect.NewSchedulingServiceClient(&http.Client{Transport: &http2.Transport{
		AllowHTTP: true,
		DialTLSContext: func(ctx context.Context, network, addr string, _ *tls.Config) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, addr)
		},
	}}, base, connect.WithGRPC()) // the daemon speaks gRPC

	beat := func(cred, id string) error {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		s := client.StreamHeartbeats(ctx)
		if cred != "" {
			s.RequestHeader().Set("Authorization", "Bearer "+cred)
		}
		_ = s.Send(&providersv1.Heartbeat{ProviderId: &commonv1.UUID{Value: id}})
		_, err := s.Receive()
		_ = s.CloseRequest()
		return err
	}
	if err := beat("", idA); connect.CodeOf(err) != connect.CodeUnauthenticated {
		t.Errorf("no credential: %v", err)
	}
	if err := beat(credA, idB); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Errorf("A sends B's heartbeat: %v", err)
	}
	if err := beat(credA, idA); err != nil {
		t.Errorf("own heartbeat: %v", err)
	}
}
