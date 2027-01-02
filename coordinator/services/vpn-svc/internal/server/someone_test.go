package server

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/vpn-svc/internal/store"
)

// goneStore is a database that is away just now for whoever asks about one customer.
type goneStore struct {
	*store.Memory
	gone bool
}

func (s *goneStore) ListSessionsByCustomer(ctx context.Context, customer uuid.UUID) ([]*store.Session, error) {
	return nil, errors.New("away")
}

func (s *goneStore) TerminateAllForCustomer(ctx context.Context, customer uuid.UUID, reason string, andDevices bool) (int, error) {
	if s.gone {
		return 0, errors.New("away")
	}
	return s.Memory.TerminateAllForCustomer(ctx, customer, reason, andDevices)
}

func (s *goneStore) SumCustomerBytesThisMonth(ctx context.Context, customer uuid.UUID) (uint64, error) {
	if s.gone {
		return 0, errors.New("away")
	}
	return s.Memory.SumCustomerBytesThisMonth(ctx, customer)
}

// A log is kept for nobody knows how long, and who uses the VPN is made from his number.
func TestNoCustomerStandsInTheLog(t *testing.T) {
	var log bytes.Buffer
	logger, before := slog.New(slog.NewJSONHandler(&log, nil)), slog.Default()
	slog.SetDefault(logger) // that of package fault
	t.Cleanup(func() { slog.SetDefault(before) })

	customer, provider := uuid.NewSHA1(uuid.NameSpaceOID, []byte(aNumber)), uuid.New()
	st := &goneStore{Memory: store.NewMemory().(*store.Memory)}
	st.SeedProvider(provider, "us-east-1", "healthy")
	if err := st.CreateSession(t.Context(), &store.Session{
		ID: uuid.New(), CustomerID: customer, Region: "us-east-1", PrimaryProvider: provider, CurrentProvider: provider,
		BytesIn: FreeTierQuotaBytes + 1, CreatedAt: time.Now(), LastActivityAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	r := chi.NewRouter()
	v := &fakeValidator{valid: map[string]struct{ ws, cust, tier string }{
		aNumber: {customer.String(), customer.String(), "SUBSCRIPTION_TIER_FREE"}, "nobody's": {"", "", ""},
	}}
	if err := Mount(r, st, logger, v, nil, nil, nil, false); err != nil {
		t.Fatal(err)
	}
	MountHomes(r, st, v, nil, Homes{}, logger)
	connect := func(key string) string {
		return `{"customer_id":"` + customer.String() + `","region":"us-east-1","client_public_key":"` + aPhoneKey + `","api_key":"` + key + `"}`
	}
	of := "/v1/vpn/customers/" + customer.String() + "/sessions"
	for _, c := range []struct {
		name, method, path, body string
		gone                     bool
		status                   int
		// Whether the line says that it is always the same one.
		someone bool
	}{
		{"a wrong key", "POST", "/v1/vpn/sessions", connect("wrong"), false, http.StatusUnauthorized, true},
		{"a wrong key of a phone", "POST", "/v1/vpn/sessions/mobile", connect("wrong"), false, http.StatusUnauthorized, true},
		{"a wrong key at the homes", "POST", pathHomeSession, connect("wrong"), false, http.StatusUnauthorized, true},
		{"a key of nobody", "POST", "/v1/vpn/sessions/mobile", connect("nobody's"), false, http.StatusUnauthorized, false},
		{"the share is used up", "POST", "/v1/vpn/sessions", connect(aNumber), false, http.StatusTooManyRequests, true},
		{"nobody knows the share", "POST", "/v1/vpn/sessions", connect(aNumber), true, http.StatusCreated, true},
		{"everything is ended", "POST", of + "/terminate-all", `{}`, false, http.StatusOK, true},
		{"everything cannot be ended", "POST", of + "/terminate-all", `{}`, true, http.StatusInternalServerError, true},
		{"nobody can read the connections", "GET", of, "", false, http.StatusInternalServerError, true},
	} {
		log.Reset()
		st.gone = c.gone
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(c.method, c.path, strings.NewReader(c.body)))
		said := log.String()
		if w.Code != c.status || said == "" {
			t.Errorf("%s: %d %s, and the log says %q; want %d", c.name, w.Code, w.Body, said, c.status)
		}
		if strings.Contains(said, customer.String()) || strings.Contains(said, aNumber) {
			t.Errorf("%s: the log says who it was: %s", c.name, said)
		}
		if strings.Contains(said, someone(customer).Value.String()) != c.someone {
			t.Errorf("%s: the log says %s", c.name, said)
		}
	}
	if other := someone(uuid.New()).Value.String(); other == someone(customer).Value.String() || !regexp.MustCompile(`^[0-9a-f]{8}$`).MatchString(other) {
		t.Errorf("another customer is %s", other)
	}
}
