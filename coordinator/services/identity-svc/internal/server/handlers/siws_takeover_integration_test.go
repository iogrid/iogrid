//go:build integration
// +build integration

package handlers

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/siws"
	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/store"
)

// A stranger with a wallet of his own asks for an anonymous challenge, signs
// it, and then completes it "for" somebody else. /v1/auth is public, so before
// the fix this put his wallet into the victim's account.
func TestSiws_StrangerCannotBindIntoAnotherAccount(t *testing.T) {
	pool, cleanup := pgFixture(t)
	defer cleanup()
	ctx, st := context.Background(), store.New(pool)
	victim := seedUser(t, ctx, st, "victim@example.com")
	r := chi.NewRouter()
	New(auth.New(auth.Options{Store: st}), st, nil).Mount(r)

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	wallet := siws.EncodeAddress(pub)
	post := func(path, body string) (int, string) {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, path, strings.NewReader(body)))
		return w.Code, w.Body.String()
	}
	code, body := post("/v1/auth/siws/start", `{"wallet_address":"`+wallet+`"}`)
	var start struct {
		Challenge string `json:"challenge"`
	}
	if err := json.Unmarshal([]byte(body), &start); code != http.StatusOK || err != nil {
		t.Fatalf("start: %d %s", code, body)
	}
	sig := siws.EncodeSignature(ed25519.Sign(priv, []byte(start.Challenge)))

	code, body = post("/v1/auth/siws/complete",
		`{"user_id":"`+victim.String()+`","wallet_address":"`+wallet+`","signature":"`+sig+`"}`)
	if code != http.StatusUnauthorized {
		t.Errorf("complete: %d %s, want 401", code, body)
	}
	bound, err := st.ListIdentifiersForUserByKind(ctx, nil, victim, store.KindSolana)
	if err != nil || len(bound) != 0 {
		t.Errorf("wallets in the victim's account: %+v, %v", bound, err)
	}
}
