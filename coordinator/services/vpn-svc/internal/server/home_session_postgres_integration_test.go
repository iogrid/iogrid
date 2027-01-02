//go:build integration

package server

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iogrid/iogrid/coordinator/services/vpn-svc/internal/db"
	"github.com/iogrid/iogrid/coordinator/services/vpn-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/services/vpn-svc/way"
)

// A guest with a real database and two homes in one country: the credential counts at the home that was given to him, and
// that is what a complaint finds, also when he has tried to move on and when the connection is over.
func TestPostgresAGuestStaysAtTheHomeThatWasGivenToHim(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Fatal("DATABASE_URL is not set: this has not run")
	}
	if err := db.Apply(t.Context(), dsn); err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.New(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	customer, given, other := uuid.New(), uuid.New(), uuid.New()
	st := store.NewPostgres(pool)
	for _, id := range []uuid.UUID{given, other} {
		if err := st.RegisterProvider(t.Context(), &store.ProviderInfo{ID: id, Region: "de", Status: "healthy", LastSeenAt: time.Now(), WgPublicKey: "key of " + id.String()}); err != nil {
			t.Fatal(err)
		}
	}
	v := &fakeValidator{valid: map[string]struct{ ws, cust, tier string }{keyOne: {customer.String(), customer.String(), "SUBSCRIPTION_TIER_UNSPECIFIED"}}}
	homes := &Homes{
		Pick: func(context.Context, string, string) (way.Place, error) {
			return way.Place{Computer: given.String(), Country: "de", Key: "the key of the home"}, nil
		},
		Add: func(ctx context.Context, s *store.Session, homeKey string, key, secret []byte) (int, error) {
			ended, err := store.AddGuest(ctx, pool, s, homeKey, key, secret)
			return len(ended), err
		},
	}
	r := chi.NewRouter()
	if err := MountGuarded(r, st, slog.New(slog.NewTextHandler(io.Discard, nil)), v, nil, Access{ServiceToken: svcToken, Customers: v, IsExit: anyExit, Homes: homes}); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)

	began := time.Now().Add(-time.Minute)
	resp, body := postJSON(t, srv.URL+pathHomeSession, map[string]string{"api_key": keyOne, "client_public_key": aDeviceKey})
	var said struct {
		ID string `json:"session_id"`
	}
	if err := json.Unmarshal(body, &said); err != nil || resp.StatusCode != http.StatusCreated {
		t.Fatalf("%d %s %v", resp.StatusCode, body, err)
	}
	at := srv.URL + "/v1/vpn/sessions/" + said.ID
	for _, url := range []string{at, srv.URL + "/v1/vpn/customers/" + customer.String() + "/sessions"} {
		if code, answer := customerAsks(t, http.MethodGet, url, ""); code != http.StatusOK || !strings.Contains(answer, said.ID) ||
			strings.Contains(answer, given.String()) || strings.Contains(answer, "the key of the home") {
			t.Errorf("a guest reads %d %s", code, answer)
		}
	}
	if code, answer := customerAsks(t, http.MethodPost, at+"/failover", `{"failure_reason":"none at all"}`); code != http.StatusConflict {
		t.Errorf("failover: %d %s", code, answer)
	}
	if g, err := (way.Postgres{Pool: pool}).Guest(t.Context(), said.ID); err != nil || g.Computer != given.String() {
		t.Errorf("it counts at %+v, %v", g, err)
	}
	var status string
	if err := pool.QueryRow(t.Context(), `SELECT status FROM vpn_providers WHERE id = $1`, given).Scan(&status); err != nil || status != "healthy" {
		t.Errorf("the home is %q, %v", status, err)
	}

	if code, answer := customerAsks(t, http.MethodPost, at+"/terminate", `{}`); code != http.StatusOK {
		t.Errorf("terminate: %d %s", code, answer)
	}
	// As ForgetEveryHour does when the connection is over.
	if _, err := pool.Exec(t.Context(), `DELETE FROM vpn_way_guests WHERE session_id = $1`, said.ID); err != nil {
		t.Fatal(err)
	}
	if code, answer := customerAsks(t, http.MethodPost, at+"/failover", `{}`); code != http.StatusConflict {
		t.Errorf("failover of what is over: %d %s", code, answer)
	}
	before := time.Now().Add(time.Minute)
	found, err := store.NewTraffic(pool).Connections(t.Context(), store.Which{Machine: &given, Since: &began, Before: &before, Limit: 100})
	if err != nil || len(found) != 1 || found[0].ID.String() != said.ID {
		t.Errorf("a complaint finds %+v, %v", found, err)
	}
}
