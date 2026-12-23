package handlers

import (
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/auth"

	commonv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/common/v1"
	providersv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/providers/v1"
)

// pairingTokenTTL leaves time to carry the command to another machine and to
// download the program there. providers-svc caps it at one hour.
const pairingTokenTTL = 30 * time.Minute

// IssuePairingToken returns a single-use token that ties the machine it is used
// on to the signed-in user. The website shows it inside the install command and
// "iogridd pair <token>" redeems it at providers-svc.
//
// The owner is always the caller: the request has no body. The token is a
// secret, so it is neither cached nor logged.
//
//	POST /api/v1/provide/pairing-tokens
//	  → 201 { "token": "...", "expires_at": "<RFC 3339>", "expires_in": <seconds> }
func (a *API) IssuePairingToken(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	claims, ok := auth.FromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthenticated", "valid Bearer token required")
		return
	}
	owner := claims.UserID()
	if owner == uuid.Nil {
		writeError(w, http.StatusForbidden, "forbidden", "this login has no user id")
		return
	}
	if a.Clients == nil || a.Clients.ProvidersRegistration == nil {
		writeError(w, http.StatusServiceUnavailable, "registration_client_unwired",
			"providers-svc Registration client not configured")
		return
	}
	resp, err := a.Clients.ProvidersRegistration.IssuePairingToken(r.Context(), &providersv1.IssuePairingTokenRequest{
		OwnerUserId: &commonv1.UUID{Value: owner.String()},
		TtlSeconds:  uint32(pairingTokenTTL / time.Second),
	})
	if err != nil {
		writeUpstreamError(w, err)
		return
	}
	expires := resp.GetExpiresAt().AsTime()
	a.Logger.Info("pairing token issued",
		slog.String("owner_user_id", owner.String()), slog.Time("expires_at", expires))
	writeJSON(w, http.StatusCreated, map[string]any{
		"token":      resp.GetPairingToken(),
		"expires_at": expires.Format(time.RFC3339),
		// For a browser whose clock is wrong.
		"expires_in": int(max(0, time.Until(expires)) / time.Second),
	})
}
