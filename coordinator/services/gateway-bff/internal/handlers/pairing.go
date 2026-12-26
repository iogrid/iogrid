package handlers

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/auth"

	commonv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/common/v1"
	providersv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/providers/v1"
)

// How long somebody may take to start the command, for example on another
// machine; the website shows this time. The installer uses the token last, when
// the program runs, so the token itself lives longer by the time of an
// installation. providers-svc caps the sum at one hour.
const (
	pairingStartTime   = 30 * time.Minute
	pairingInstallTime = 5 * time.Minute
)

// IssuePairingToken returns a single-use token that ties the machine it is used
// on to the signed-in user. The website shows it inside the install command and
// "iogridd pair" redeems it at providers-svc.
//
// The owner is always the caller. A page that has shown an account says which
// one: somebody may have signed in with another one since, in another tab. The
// token is a secret, so it is neither cached nor logged. The id is not one, it
// names the token in PairingState.
//
//	POST /api/v1/provide/pairing-tokens, also with { "account": "<mail address on the page>" }
//	  → 201 { "id": "...", "token": "...", "expires_at": "<RFC 3339>", "expires_in": <seconds> }
//	  → 409 { "code": "another_account" }: the caller is signed in with another one
//
// expires_at is the time until which the command must be started.
func (a *API) IssuePairingToken(w http.ResponseWriter, r *http.Request) {
	owner, ok := a.pairingOwner(w, r)
	if !ok {
		return
	}
	var in struct {
		Account string `json:"account"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4<<10)).Decode(&in); err != nil && !errors.Is(err, io.EOF) {
		writeFailure(w, r, http.StatusBadRequest, "bad_request", err)
		return
	}
	claims, _ := auth.FromContext(r.Context())
	if in.Account != "" && !strings.EqualFold(in.Account, claims.PrimaryEmail) {
		writeError(w, http.StatusConflict, "another_account", "you are signed in with another account now")
		return
	}
	resp, err := a.Clients.ProvidersRegistration.IssuePairingToken(r.Context(), &providersv1.IssuePairingTokenRequest{
		OwnerUserId: &commonv1.UUID{Value: owner},
		TtlSeconds:  uint32((pairingStartTime + pairingInstallTime) / time.Second),
		OwnerLabel:  ownerLabel(claims.PrimaryEmail),
	})
	if err != nil {
		writeUpstreamError(w, r, err)
		return
	}
	expires := resp.GetExpiresAt().AsTime().Add(-pairingInstallTime)
	a.Logger.Info("pairing token issued",
		slog.String("owner_user_id", owner), slog.Time("expires_at", expires))
	writeJSON(w, http.StatusCreated, map[string]any{
		"id":         resp.GetPairingId(),
		"token":      resp.GetPairingToken(),
		"expires_at": expires.Format(time.RFC3339),
		// For a browser whose clock is wrong.
		"expires_in": int(max(0, time.Until(expires)) / time.Second),
	})
}

// ownerLabel is what a machine shows of its owner's account. He recognises his address, and
// whoever else looks at the machine does not get it: "alice@example.com" is "al…@example.com".
func ownerLabel(mail string) string {
	at := strings.LastIndexByte(mail, '@')
	if at < 1 {
		return ""
	}
	name, shown := []rune(mail[:at]), 2
	if len(name) < 4 {
		shown = 1
	}
	label := string(name[:shown]) + "…" + mail[at:]
	if len(label) > 100 { // as providers-svc takes it
		return ""
	}
	return label
}

// PairingState says what became of one of the caller's tokens, so that the page
// with the install command can show the machine it was used on.
//
//	GET /api/v1/provide/pairing-tokens/{id}
//	  → 200 { "state": "waiting" | "expired" }
//	  → 200 { "state": "paired" | "online", "machine": { "id": "<UUID>", "name": "..." } }
//
// expired: no machine used the token in time. paired: a machine has used it,
// and its program has not reported in since. A token of somebody else is 404.
func (a *API) PairingState(w http.ResponseWriter, r *http.Request) {
	owner, ok := a.pairingOwner(w, r)
	if !ok {
		return
	}
	resp, err := a.Clients.ProvidersRegistration.GetPairing(r.Context(), &providersv1.GetPairingRequest{
		OwnerUserId: &commonv1.UUID{Value: owner},
		PairingId:   chi.URLParam(r, "id"),
	})
	if err != nil {
		writeUpstreamError(w, r, err)
		return
	}
	p := resp.GetProvider()
	if p == nil {
		state := "waiting"
		if !time.Now().Before(resp.GetExpiresAt().AsTime()) {
			state = "expired"
		}
		writeJSON(w, http.StatusOK, map[string]any{"state": state})
		return
	}
	state := "paired"
	if resp.GetOnline() {
		state = "online"
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"state":   state,
		"machine": map[string]string{"id": p.GetId().GetValue(), "name": p.GetDisplayName()},
	})
}

// pairingOwner returns the signed-in user, or answers the request itself.
func (a *API) pairingOwner(w http.ResponseWriter, r *http.Request) (string, bool) {
	w.Header().Set("Cache-Control", "no-store")
	claims, ok := auth.FromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthenticated", "valid Bearer token required")
		return "", false
	}
	owner := claims.UserID()
	if owner == uuid.Nil {
		writeError(w, http.StatusForbidden, "forbidden", "this login has no user id")
		return "", false
	}
	if a.Clients == nil || a.Clients.ProvidersRegistration == nil {
		writeError(w, http.StatusServiceUnavailable, "registration_client_unwired",
			"providers-svc Registration client not configured")
		return "", false
	}
	return owner.String(), true
}
