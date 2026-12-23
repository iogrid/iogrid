package handlers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	commonv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/common/v1"
	identityv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/identity/v1"
	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/auth"
	authmw "github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/server/middleware"
)

// Nobody may name another user as the owner of the wallet he signs with, and
// an anonymous caller may name nobody. The handlers have no store and no
// service here: a call that gets past the check panics.
func TestWalletBindingAndProfileAreForTheUserHimself(t *testing.T) {
	r := chi.NewRouter()
	New(nil, nil, nil).Mount(r)
	victim, attacker := uuid.New(), uuid.New()
	siws := `{"user_id":"` + victim.String() + `","wallet_address":"w","signature":"s","create_if_missing":true}`

	for _, c := range []struct{ method, path, body string }{
		{http.MethodPost, "/v1/auth/siws/start", siws},
		{http.MethodPost, "/v1/auth/siws/complete", siws},
		{http.MethodGet, "/v1/users/" + victim.String(), ""},
	} {
		for who, want := range map[uuid.UUID]int{uuid.Nil: http.StatusUnauthorized, attacker: http.StatusForbidden} {
			req := httptest.NewRequest(c.method, c.path, strings.NewReader(c.body))
			if who != uuid.Nil {
				req = req.WithContext(authmw.WithAuthedUser(req.Context(), who))
			}
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if w.Code != want {
				t.Errorf("%s %s by %s: %d %s, want %d", c.method, c.path, who, w.Code, w.Body, want)
			}
		}
	}

	h := &AuthHandler{Auth: &auth.Service{}}
	for _, who := range []uuid.UUID{uuid.Nil, attacker} {
		ctx := context.Background()
		if who != uuid.Nil {
			ctx = authmw.WithAuthedUser(ctx, who)
		}
		_, err := h.CompleteSiwsBinding(ctx, connect.NewRequest(&identityv1.CompleteSiwsBindingRequest{
			UserId: &commonv1.UUID{Value: victim.String()}, WalletAddress: "w", Signature: "s", CreateIfMissing: true,
		}))
		if connect.CodeOf(err) != connect.CodePermissionDenied {
			t.Errorf("CompleteSiwsBinding for the victim by %s: %v", who, err)
		}
	}
}
