package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/vpn-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/services/vpn-svc/way"
)

const aDeviceKey = "cGhvbmUuLi4uLi4uLi4uLi4uLi4uLi4uLi4uLi4uLi4="

// madeUpHomes are homes of which one is free, or none, or the hub has a fault.
type madeUpHomes struct {
	place     way.Place
	err       error
	country   string
	added     []*store.Session
	countries []string
	homeKey   string
	ownHome   bool
	key       []byte
	secret    []byte
}

func (m *madeUpHomes) homes() *Homes {
	return &Homes{
		Pick: func(_ context.Context, session, country string) (way.Place, error) {
			if _, err := uuid.Parse(session); err != nil {
				return way.Place{}, err
			}
			m.country = country
			return m.place, m.err
		},
		Add: func(_ context.Context, s *store.Session, homeKey string, key, secret []byte) (int, error) {
			m.added, m.homeKey, m.key, m.secret = append(m.added, s), homeKey, key, secret
			return 0, nil
		},
		Countries: func() []string { return m.countries },
	}
}

func bootHomes(t *testing.T, m *madeUpHomes) (url string, customer uuid.UUID, st store.Store) {
	t.Helper()
	customer, st = uuid.New(), store.NewMemory()
	v := &fakeValidator{valid: map[string]struct{ ws, cust, tier string }{
		keyOne: {customer.String(), customer.String(), "SUBSCRIPTION_TIER_UNSPECIFIED"},
		keyTwo: {"w", "no uuid", "SUBSCRIPTION_TIER_UNSPECIFIED"},
	}}
	access := Access{ServiceToken: svcToken, Customers: v, IsExit: anyExit}
	if m != nil {
		access.Homes, access.OwnHome = m.homes(), m.ownHome
	}
	r := chi.NewRouter()
	if err := MountGuarded(r, st, slog.New(slog.NewTextHandler(io.Discard, nil)), v, nil, access); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	return srv.URL + pathHomeSession, customer, st
}

func TestHomeSession_TheAnswerLetsTheDeviceInAndNamesNobody(t *testing.T) {
	home := uuid.New()
	m := &madeUpHomes{place: way.Place{Computer: home.String(), Country: "de", Key: "the key of the home"}}
	url, customer, _ := bootHomes(t, m)
	resp, body := postJSON(t, url, map[string]string{"api_key": keyOne, "client_public_key": aDeviceKey, "region": "DE", "customer_id": uuid.NewString()})
	if resp.StatusCode != http.StatusCreated || resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}
	var said map[string]string
	if err := json.Unmarshal(body, &said); err != nil {
		t.Fatal(err)
	}
	if len(m.added) != 1 || m.country != "de" {
		t.Fatalf("%d sessions, in %q", len(m.added), m.country)
	}
	s := m.added[0]
	if s.CustomerID != customer || s.CurrentProvider != home || s.PrimaryProvider != home || s.Region != "de" || m.homeKey != "the key of the home" || len(m.key) != 32 {
		t.Errorf("kept is %+v", s)
	}
	if left := time.Until(*s.ExpiresAt); left < 23*time.Hour || left > 24*time.Hour {
		t.Errorf("it lasts %v", left)
	}
	if said["your_address"] != "127.0.0.1" {
		t.Errorf("the address of the device: %s", body)
	}
	if said["session_id"] != s.ID.String() || !strings.HasPrefix(said["credential"], "iogvg_"+s.ID.String()+"_") || said["region"] != "de" || said["expires_at"] == "" {
		t.Errorf("the answer is %s", body)
	}
	if strings.Contains(string(body), home.String()) || strings.Contains(string(body), m.homeKey) {
		t.Errorf("the answer names the computer: %s", body)
	}
	if postJSON(t, url, map[string]string{"api_key": keyOne, "client_public_key": aDeviceKey, "region": "auto"}); m.country != "" {
		t.Errorf("anywhere is %q", m.country)
	}
}

func TestHomeSession_WhoIsNotLetIn(t *testing.T) {
	m := &madeUpHomes{place: way.Place{Computer: uuid.NewString(), Country: "de"}}
	url, customer, st := bootHomes(t, m)
	for name, c := range map[string]struct {
		key, device string
		want        int
	}{
		"without a key":          {"", aDeviceKey, http.StatusUnauthorized},
		"a made-up key":          {"made-up", aDeviceKey, http.StatusUnauthorized},
		"a key without a person": {keyTwo, aDeviceKey, http.StatusUnauthorized},
		"no key of a device":     {keyOne, "", http.StatusBadRequest},
		"half a key":             {keyOne, "AAAA", http.StatusBadRequest},
	} {
		if resp, body := postJSON(t, url, map[string]string{"api_key": c.key, "client_public_key": c.device}); resp.StatusCode != c.want {
			t.Errorf("%s: %d %s", name, resp.StatusCode, body)
		}
	}
	// The free share counts for every way out.
	provider := uuid.New()
	st.(*store.Memory).SeedProvider(provider, "us-east-1", "healthy")
	if err := st.CreateSession(t.Context(), &store.Session{ID: uuid.New(), CustomerID: customer, Region: "us-east-1", PrimaryProvider: provider,
		CurrentProvider: provider, BytesIn: FreeTierQuotaBytes + 1, CreatedAt: time.Now(), LastActivityAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if resp, body := postJSON(t, url, map[string]string{"api_key": keyOne, "client_public_key": aDeviceKey}); resp.StatusCode != http.StatusTooManyRequests {
		t.Errorf("the share is used: %d %s", resp.StatusCode, body)
	}
	if len(m.added) != 0 {
		t.Errorf("%d of them are kept", len(m.added))
	}
}

// A guest stays at the home that was chosen for him, can only look at the connection and end it, and is never told which
// computer it is.
func TestHomeSession_ItStaysAtItsHome(t *testing.T) {
	url, customer, st := bootHomes(t, &madeUpHomes{})
	const homeKey = "the key of the home"
	home, other := uuid.New(), uuid.New()
	for _, id := range []uuid.UUID{home, other} {
		st.(*store.Memory).SeedProvider(id, "de", "healthy")
	}
	id := uuid.New()
	if err := st.CreateSession(t.Context(), &store.Session{ID: id, CustomerID: customer, Region: "de", PrimaryProvider: home, CurrentProvider: home,
		ThroughHome: true, ProviderWgPublicKey: homeKey, CreatedAt: time.Now(), LastActivityAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	vpn := strings.TrimSuffix(url, "/sessions/home")
	at := "/sessions/" + id.String()
	for _, c := range []struct {
		method, path string
		want         int
	}{
		{http.MethodPost, at + "/failover", http.StatusConflict},
		{http.MethodPut, at + "/confirm", http.StatusConflict},
		{http.MethodPost, at + "/bind-customer-wg-key", http.StatusConflict},
		{http.MethodPost, at + "/refresh", http.StatusConflict},
		{http.MethodPost, at + "/heartbeat", http.StatusConflict},
		{http.MethodGet, at, http.StatusOK},
		{http.MethodGet, "/customers/" + customer.String() + "/sessions", http.StatusOK},
		{http.MethodPost, at + "/terminate", http.StatusOK},
		{http.MethodGet, at, http.StatusOK},
	} {
		code, body := customerAsks(t, c.method, vpn+c.path, `{}`)
		if code != c.want {
			t.Errorf("%s %s: %d %s", c.method, c.path, code, body)
		}
		if strings.Contains(body, home.String()) || strings.Contains(body, homeKey) {
			t.Errorf("%s %s names the computer: %s", c.method, c.path, body)
		}
	}
	if s, err := st.GetSession(t.Context(), id); err != nil || s.CurrentProvider != home || s.FailoverCount != 0 {
		t.Errorf("%+v %v", s, err)
	}
}

// customerAsks returns the answer to the customer with the key keyOne.
func customerAsks(t *testing.T, method, url, body string) (int, string) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-API-Key", keyOne)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	said, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, string(said)
}

func TestHomeSession_WithoutAHome(t *testing.T) {
	ask := map[string]string{"api_key": keyOne, "client_public_key": aDeviceKey}
	none := &madeUpHomes{err: way.ErrNoHome}
	url, _, _ := bootHomes(t, none)
	if resp, body := postJSON(t, url, ask); resp.StatusCode != http.StatusServiceUnavailable || resp.Header.Get("Retry-After") == "" || !strings.Contains(string(body), "no_provider") {
		t.Errorf("no home is free: %d %s", resp.StatusCode, body)
	}
	none.err = errors.New("a secret of the inside")
	if resp, body := postJSON(t, url, ask); resp.StatusCode < 500 || strings.Contains(string(body), "secret") {
		t.Errorf("a fault: %d %s", resp.StatusCode, body)
	}
	if len(none.added) != 0 {
		t.Error("a connection to nowhere is kept")
	}
	off, _, _ := bootHomes(t, nil)
	if resp, body := postJSON(t, off, ask); resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("the homes of others are off: %d %s", resp.StatusCode, body)
	}
}

// An app asks what there is, so that one version does while homes are off and when they are on.
func TestTheListNamesTheCountriesWithAHome(t *testing.T) {
	list := func(m *madeUpHomes) string {
		t.Helper()
		url, _, _ := bootHomes(t, m)
		resp, err := http.Get(strings.Replace(url, pathHomeSession, "/v1/vpn/regions", 1))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return string(body)
	}
	if body := list(nil); strings.Contains(body, "homes") || !strings.Contains(body, `"regions":[]`) {
		t.Errorf("homes are off: %s", body)
	}
	if body := list(&madeUpHomes{countries: []string{}}); !strings.Contains(body, `"homes":[]`) {
		t.Errorf("there is none: %s", body)
	}
	if body := list(&madeUpHomes{countries: []string{"de", "tr"}}); !strings.Contains(body, `"homes":["de","tr"]`) {
		t.Errorf("there are some: %s", body)
	}
	if body := list(&madeUpHomes{}); strings.Contains(body, "own_home") {
		t.Errorf("one's own home is off: %s", body)
	}
	if body := list(&madeUpHomes{ownHome: true}); !strings.Contains(body, `"own_home":true`) {
		t.Errorf("one's own home is on: %s", body)
	}
}
