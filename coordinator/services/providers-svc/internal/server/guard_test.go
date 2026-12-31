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
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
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
	"github.com/iogrid/iogrid/coordinator/services/providers-svc/internal/homeaddr"
	"github.com/iogrid/iogrid/coordinator/services/providers-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/fault"
	"github.com/iogrid/iogrid/coordinator/shared/providerauth"
	sharedserver "github.com/iogrid/iogrid/coordinator/shared/server"
)

const svcToken = "test-service-token"

func startGuarded(t *testing.T, serviceToken string, before ...func(http.Handler) http.Handler) (string, store.Store) {
	t.Helper()
	authority, err := ca.NewInMemory()
	if err != nil {
		t.Fatal(err)
	}
	st := store.NewInMemory()
	r := chi.NewRouter()
	r.Use(before...)
	r.Use(sharedserver.BodySize(LargerBodies))
	MountGuarded(Deps{Store: st, CA: authority, Released: releasedHere, Log: slog.New(slog.DiscardHandler)}, serviceToken)(r)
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
	tok, err := st.IssuePairingToken(context.Background(), "99999999-9999-4999-8999-999999999999", "", time.Minute)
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

	// The key says what its machine may do, if there is a limit: the other services know it only from here.
	if _, body := call(t, http.MethodGet, key, svcToken, ""); strings.Contains(body, "only_kinds") {
		t.Errorf("a machine without a limit: %s", body)
	}
	tok, err := st.IssuePairingToken(context.Background(), "99999999-9999-4999-8999-999999999999", "", time.Minute, providerauth.KindIOSBuild)
	if err != nil {
		t.Fatal(err)
	}
	_, limitedKey := newKey(t)
	var limited struct {
		ProviderID string `json:"provider_id"`
	}
	if _, body := call(t, http.MethodPost, base+"/api/v1/providers/pair", "",
		`{"pairing_token":"`+tok+`","daemon_public_key_b64":"`+limitedKey+`"}`); json.Unmarshal([]byte(body), &limited) != nil || limited.ProviderID == "" {
		t.Fatalf("pairing with a limit: %s", body)
	}
	if code, body := call(t, http.MethodGet, base+"/internal/v1/providers/"+limited.ProviderID+"/public-key", svcToken, ""); code != http.StatusNotFound {
		t.Errorf("a service that does not know of limits gets the key of a machine with one: %d %s", code, body)
	}
	for id, want := range map[string]providerauth.Limit{idA: nil, limited.ProviderID: {providerauth.KindIOSBuild}} {
		if got, err := providerauth.NewRemote(base, svcToken, providerauth.EveryKind).Limit(t.Context(), id); err != nil || !slices.Equal(got, want) || (got == nil) != (want == nil) {
			t.Errorf("a service that knows of them: %q, %v; want %q", got, err, want)
		}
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

// The owner of a limited computer sees the limit, and the computer hears it where it may not work. One without a limit has
// no word about it anywhere.
func TestGuard_ALimitIsSaid(t *testing.T) {
	base, st := startGuarded(t, svcToken)
	key, public := newKey(t)
	const owner = "99999999-9999-4999-8999-999999999999"
	for _, only := range [][]string{nil, {providerauth.KindIOSBuild}} {
		tok, err := st.IssuePairingToken(t.Context(), owner, "", time.Minute, only...)
		if err != nil {
			t.Fatal(err)
		}
		_, answer := call(t, http.MethodPost, base+"/api/v1/providers/pair", "", `{"pairing_token":"`+tok+`","daemon_public_key_b64":"`+public+`"}`)
		var paired struct {
			ProviderID string   `json:"provider_id"`
			OnlyKinds  []string `json:"only_kinds"`
		}
		if json.Unmarshal([]byte(answer), &paired) != nil || !slices.Equal(paired.OnlyKinds, only) {
			t.Errorf("paired with the limit %q: %s", only, answer)
		}
		_, one := call(t, http.MethodPost, base+providersv1connect.ProviderRegistrationServiceGetProviderProcedure, svcToken, `{"providerId":{"value":"`+paired.ProviderID+`"}}`)
		_, list := call(t, http.MethodPost, base+providersv1connect.ProviderRegistrationServiceListProvidersProcedure, svcToken, `{"ownerUserId":{"value":"`+owner+`"}}`)
		for name, body := range map[string]string{"one": one, "the list": list} {
			body = strings.ReplaceAll(body, " ", "")
			if !strings.Contains(body, paired.ProviderID) || strings.Contains(body, `"onlyKinds":{"kinds":["WORKLOAD_TYPE_IOS_BUILD"]}`) != (only != nil) ||
				strings.Contains(body, "onlyKinds") != (only != nil) {
				t.Errorf("%s, with the limit %q: %s", name, only, body)
			}
		}

		cred, err := providerauth.Token(paired.ProviderID, key)
		if err != nil {
			t.Fatal(err)
		}
		for _, kind := range []string{providerauth.KindProgram, providerauth.KindBandwidth, providerauth.EveryKind} {
			w, r := httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil)
			r.Header.Set("Authorization", "Bearer "+cred)
			_, in := providerauth.Authenticate(w, r, providerauth.RemoteKeys(base, svcToken, kind))
			if may := only == nil || kind == providerauth.EveryKind; in != may || !may && (w.Code != http.StatusForbidden ||
				!strings.Contains(w.Body.String(), "kind_not_allowed") || strings.Contains(w.Body.String(), "pair this host")) {
				t.Errorf("a service for %q, with the limit %q: %d %s", kind, only, w.Code, w.Body)
			}
		}
	}
}

// A daemon asks which address its home has. The edge puts it into the header.
func TestGuard_AddressIsOpenAndTheCallersOwn(t *testing.T) {
	base, _ := startGuarded(t, svcToken)
	for _, c := range []struct{ header, want string }{
		{"93.184.215.14", "93.184.215.14"},
		{"198.51.100.1, 93.184.215.14", "93.184.215.14"}, // the first one is the caller's own
		{"", "127.0.0.1"},
	} {
		req, err := http.NewRequest(http.MethodGet, base+"/api/v1/providers/address", nil)
		if err != nil {
			t.Fatal(err)
		}
		if c.header != "" {
			req.Header.Set("X-Forwarded-For", c.header)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if want := `{"address":"` + c.want + `"}`; resp.StatusCode != http.StatusOK || strings.TrimSpace(string(body)) != want {
			t.Errorf("%d %s, want %s", resp.StatusCode, body, want)
		}
		if got := resp.Header.Get("Cache-Control"); got != "no-store" {
			t.Errorf("Cache-Control %q: a cache would answer with another home's address", got)
		}
	}
}

// Three owners under one address: it is not that of a home, and none is told it.
// How many there are is counted every ten seconds.
func TestAddressOfManyHomesIsNotTold(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const proxy, home, carrier, inside = "93.184.216.34", "93.184.215.14", "8.8.8.8", "10.42.0.1"
		ctx := context.Background()
		st := store.NewInMemory()
		known, err := homeaddr.ParseKnown(carrier)
		if err != nil {
			t.Fatal(err)
		}
		broken := &brokenStore{Store: st}
		r := chi.NewRouter()
		MountGuarded(Deps{Store: broken, CarrierNAT: known}, svcToken)(r)
		sender := "192.0.2.1:1234"
		ask := func(address string) (int, string) {
			req := httptest.NewRequest(http.MethodGet, "/api/v1/providers/address", nil)
			req.RemoteAddr = sender
			req.Header.Set("X-Forwarded-For", address)
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if got := w.Header().Get("Cache-Control"); got != "no-store" {
				t.Errorf("Cache-Control %q", got)
			}
			return w.Code, w.Body.String()
		}
		told := func(address string) bool {
			t.Helper()
			code, body := ask(address)
			if code != http.StatusOK && code != http.StatusServiceUnavailable || (code == http.StatusOK) != strings.Contains(body, address) {
				t.Fatalf("%s: %d %s", address, code, body)
			}
			return code == http.StatusOK
		}
		see := func(owner, address string, status store.Status, ago time.Duration) *store.Provider {
			p := &store.Provider{
				OwnerUserID: owner, Status: status, LastSeenAt: time.Now().Add(-ago),
				NetworkInfo: store.NetworkInfo{PublicIP: address},
			}
			if err := st.CreateProvider(ctx, p); err != nil {
				t.Fatal(err)
			}
			return p
		}
		for _, address := range []string{proxy, carrier} {
			see("one", address, store.StatusActive, 0)
			see("one", address, store.StatusActive, 0)
			see("two", address, store.StatusActive, 0)
			see("gone", address, store.StatusActive, 5*time.Minute+time.Second)
			see("suspended", address, store.StatusSuspended, 0)
		}
		if !told(proxy) || !told(home) {
			t.Error("two owners can live in one home")
		}
		third := see("three", proxy, store.StatusActive, 4*time.Minute)
		see("three", carrier, store.StatusActive, 0)
		for _, owner := range []string{"one", "two", "three"} {
			see(owner, inside, store.StatusActive, 0)
		}
		time.Sleep(10 * time.Second)
		if told(proxy) {
			t.Error("the address of three owners was told")
		}
		if !told(home) || !told(carrier) {
			t.Error("another home, or one behind a known carrier NAT, was not told its address")
		}
		if !told(inside) {
			t.Error("the daemon has to see that the edge hides its home")
		}
		third.Status = store.StatusSuspended
		if err := put(ctx, st, third); err != nil {
			t.Fatal(err)
		}
		time.Sleep(10 * time.Second)
		if !told(proxy) {
			t.Error("it is over, and the address is still not told")
		}
		sender = "@" // of a connection over a socket file
		if code, body := ask(""); code != http.StatusServiceUnavailable {
			t.Errorf("%d %s", code, body)
		}
		broken.err = fault.Away("the database is away")
		for range 2 {
			if told(home) {
				t.Error("told without a look at the others")
			}
		}
	})
}

// Everybody can ask; the database is not asked each time.
func TestAddressQuestionsShareOneCount(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		counted := &brokenStore{Store: store.NewInMemory(), slow: time.Second}
		r := chi.NewRouter()
		MountGuarded(Deps{Store: counted}, svcToken)(r)
		ask := func(times int, address string) {
			t.Helper()
			var all sync.WaitGroup
			for range times {
				all.Go(func() {
					req := httptest.NewRequest(http.MethodGet, "/api/v1/providers/address", nil)
					req.RemoteAddr = address + ":1234"
					w := httptest.NewRecorder()
					r.ServeHTTP(w, req)
					if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), address) {
						t.Errorf("%s: %d %s", address, w.Code, w.Body)
					}
				})
			}
			all.Wait()
		}
		for step, want := range []int32{1, 1, 2} {
			ask(50, "93.184.215.14")
			if got := counted.counts.Load(); got != want {
				t.Errorf("question %d: counted %d times, want %d", step, got, want)
			}
			time.Sleep(5 * time.Second)
		}
		ask(1, "93.184.216.34")
		if got := counted.counts.Load(); got != 3 {
			t.Errorf("another address: counted %d times, want 3", got)
		}
		// Many addresses do not fill the memory: the first is forgotten.
		counted.slow = 0
		for i := range 10_000 {
			ask(1, fmt.Sprintf("80.1.%d.%d", i/256, i%256))
		}
		ask(1, "93.184.216.34")
		if got := counted.counts.Load(); got != 10_004 {
			t.Errorf("after many addresses: counted %d times, want 10004", got)
		}
	})
}

type brokenStore struct {
	store.Store
	err    error
	slow   time.Duration
	counts atomic.Int32
}

func (b *brokenStore) CountOwnersAt(ctx context.Context, address string, since time.Time) (int, error) {
	b.counts.Add(1)
	time.Sleep(b.slow)
	if b.err != nil {
		return 0, b.err
	}
	return b.Store.CountOwnersAt(ctx, address, since)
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

// put makes the entry of p like p.
func put(ctx context.Context, s store.Store, p *store.Provider) error {
	_, err := s.UpdateProvider(ctx, p.ID, p.PublicKey, func(q *store.Provider) { *q = *p })
	return err
}
