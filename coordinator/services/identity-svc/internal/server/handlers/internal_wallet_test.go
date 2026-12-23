package handlers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/store"
)

func TestInternalAuth(t *testing.T) {
	ok := func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }
	cases := []struct {
		name, token, header string
		want                int
	}{
		{"empty token disabled", "", "anything", http.StatusServiceUnavailable},
		{"wrong token forbidden", "secret", "nope", http.StatusForbidden},
		{"missing header forbidden", "secret", "", http.StatusForbidden},
		{"correct token ok", "secret", "secret", http.StatusOK},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/internal/v1/users/x/wallet", nil)
			if c.header != "" {
				r.Header.Set("X-Internal-Token", c.header)
			}
			w := httptest.NewRecorder()
			InternalAuth(c.token, ok)(w, r)
			if w.Code != c.want {
				t.Fatalf("token=%q header=%q: got %d want %d", c.token, c.header, w.Code, c.want)
			}
		})
	}
}

func TestInternalGetUserWallet_NoStore(t *testing.T) {
	h := &AuthHandler{} // Store nil
	w := httptest.NewRecorder()
	h.InternalGetUserWallet(w, httptest.NewRequest(http.MethodGet, "/", nil))
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("nil store: got %d want 503", w.Code)
	}
}

// userWallet asks for the wallet of userID, routed as in production.
func userWallet(pool *pgxpool.Pool, userID uuid.UUID) *httptest.ResponseRecorder {
	h := &AuthHandler{Store: &store.Store{Pool: pool}}
	r := chi.NewRouter()
	r.Get("/internal/v1/users/{userID}/wallet", h.InternalGetUserWallet)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/internal/v1/users/"+userID.String()+"/wallet", nil))
	return w
}

// #843: a database error is not "no wallet". The build-gateway takes a 404 as
// final and settles the build without paying its provider; it retries a 500.
func TestInternalGetUserWallet_DatabaseAway(t *testing.T) {
	pool, err := pgxpool.New(context.Background(), "postgres://u:p@127.0.0.1:1/none?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if w := userWallet(pool, uuid.New()); w.Code != http.StatusInternalServerError {
		t.Fatalf("database away: got %d %q, want 500", w.Code, w.Body)
	}
}
