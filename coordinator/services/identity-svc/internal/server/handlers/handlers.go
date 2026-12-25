// Package handlers wires the auth.Service onto HTTP routes. Endpoints
// follow the AuthService / IdentityService proto contracts so a future
// Connect-Go bridge is a thin shim over these JSON handlers.
package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/oauth/google"
	authmw "github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/server/middleware"
	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/tokens"
	"github.com/iogrid/iogrid/coordinator/shared/mail"
	"github.com/iogrid/iogrid/coordinator/shared/server"
)

// authedUserID extracts the bearer-token user from the request context.
// Returns (zero, false) when no valid Authorization header was present.
func authedUserID(r *http.Request) (uuid.UUID, bool) {
	return authmw.AuthedUser(r.Context())
}

// API is the wired HTTP surface; one per process.
type API struct {
	Auth   *auth.Service
	Store  *store.Store
	Logger *slog.Logger
}

// New constructs an API.
func New(svc *auth.Service, st *store.Store, logger *slog.Logger) *API {
	if logger == nil {
		logger = slog.Default()
	}
	return &API{Auth: svc, Store: st, Logger: logger}
}

// Mount attaches all routes onto the supplied chi router under /v1.
// Kept for the existing tests that pass a bare chi.Router and expect
// the /v1 prefix to be added here.
func (a *API) Mount(r chi.Router) {
	r.Route("/v1", a.MountV1)
}

// MountV1 attaches the API's routes directly onto the supplied router
// WITHOUT adding the /v1 prefix. The caller is expected to already be
// scoped to /v1 (this lets routes.go combine API + Workspace + Identity
// handlers under a single shared /v1 Route — chi rejects duplicate
// Route("/v1") on the same parent).
func (a *API) MountV1(r chi.Router) {
	{
		r.Get("/", a.index)

		r.Route("/auth", func(r chi.Router) {
			r.Post("/google/start", a.startGoogle)
			r.Post("/google/complete", a.completeGoogle)
			// GET form supports redirecting straight from Google's
			// callback into the browser, which is how real apps wire
			// the flow.
			r.Get("/google/callback", a.completeGoogleGET)

			r.Post("/magic-link/request", a.requestMagicLink)
			r.Post("/magic-link/complete", a.completeMagicLink)
			r.Get("/magic-link/complete", a.completeMagicLinkGET)

			r.Post("/refresh", a.refresh)
			r.Post("/sign-out", a.signOut)

			r.Post("/step-up/request", a.requestStepUp)
			r.Post("/step-up/complete", a.completeStepUp)

			// Sign-In-With-Solana wallet binding. Start is always
			// public (the caller may have no bearer yet — first-time
			// Solana sign-in). Complete is also public because the
			// signature itself authenticates the bind when
			// create_if_missing=true.
			r.Post("/siws/start", a.startSiws)
			r.Post("/siws/complete", a.completeSiws)
		})

		r.Route("/wallets", func(r chi.Router) {
			r.Get("/", a.listBoundWallets)
			r.Delete("/{address}", a.unbindWallet)
		})

		r.Route("/sessions", func(r chi.Router) {
			r.Get("/", a.listSessions)
			r.Delete("/{id}", a.revokeSession)
		})

		r.Route("/users", func(r chi.Router) {
			r.Get("/{id}", a.getUser)
			r.Patch("/{id}", a.updateUser)
		})

		// /me/preferred-landing-role — write the consumer-app persona
		// the caller picked on /welcome (EPIC #422 / PR #445). PUT
		// with `{"role": "provider"|"customer"|"vpn"}` sets it; PUT
		// with `{"role": ""}` clears it so the next sign-in re-prompts
		// the picker.
		r.Put("/me/preferred-landing-role", a.setPreferredLandingRole)

		// /me/notification-prefs — read + write the caller's
		// notification-channel preferences (Refs #631). GET returns the
		// stored JSON object (or null when never customised); PUT with
		// `{"prefs": {...}}` persists it. gateway-bff forwards
		// /api/v1/account/notifications onto these routes via the
		// service-token shim.
		r.Get("/me/notification-prefs", a.getNotificationPrefs)
		r.Put("/me/notification-prefs", a.setNotificationPrefs)

		// Apple Sign-in JSON endpoint (Refs #582). Mobile-iOS calls
		// POST /v1/identity/apple-signin with the Apple identity_token;
		// validates against Apple's JWKS, finds/creates the user by
		// apple_sub_hash, returns the standard AuthBundle. Cherry-
		// picked from PR #601; route mount was missed in the initial
		// 5aeb150 cherry-pick which caused the apple_signin_test
		// suite to 404.
		a.MountAppleJSON(r)
	}
}

// --- shared HTTP helpers -------------------------------------------------

// errResp is the JSON envelope returned for non-2xx responses.
type errResp struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func writeError(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, errResp{Code: code, Message: msg})
}

const (
	notYourFault = "this did not work just now, and it is not your fault: "
	tryAgain     = notYourFault + "please try again in a moment"
	startAgain   = notYourFault + "please start the sign-in again"
)

// writeAuthError answers for a call of auth that has failed. A Refusal is for the
// caller and gets the status of the route. Everything else is no fault of theirs:
// their link or token may be as good as before, so they are told to try again.
// What went wrong then is for the log, with the route and not the path, which can
// hold an address. It is no error there when the caller did not wait for the answer.
func (a *API) writeAuthError(w http.ResponseWriter, r *http.Request, err error, refused int, code string) {
	a.writeAuthErrorAdvice(w, r, err, refused, code, tryAgain)
}

// writeAuthErrorAdvice is writeAuthError with other words for a fault: what the
// second step of a sign-in with Google or a wallet has used up cannot be sent again.
func (a *API) writeAuthErrorAdvice(w http.ResponseWriter, r *http.Request, err error, refused int, code, advice string) {
	_, refusal := errors.AsType[auth.Refusal](err)
	switch {
	case refusal, errors.Is(err, store.ErrNotFound):
		writeError(w, refused, code, err.Error())
	case errors.Is(err, google.ErrNotConfigured), errors.Is(err, auth.ErrAppleNotConfigured):
		writeError(w, http.StatusNotImplemented, "not_configured", err.Error())
	default:
		level := slog.LevelError
		if errors.Is(r.Context().Err(), context.Canceled) {
			level = slog.LevelInfo
		}
		a.Logger.Log(r.Context(), level, "a call failed, its caller is told to try again",
			slog.String("route", chi.RouteContext(r.Context()).RoutePattern()), slog.String("error", err.Error()))
		writeError(w, http.StatusServiceUnavailable, "unavailable", advice)
	}
}

func bundleToJSON(b *auth.Bundle) map[string]any {
	if b == nil {
		return nil
	}
	user := map[string]any{}
	if b.User != nil {
		user = userToJSON(b.User)
	}
	return map[string]any{
		"access_token":             b.AccessToken,
		"access_token_expires_at":  b.AccessTokenExpiresAt.UTC().Format(time.RFC3339Nano),
		"refresh_token":            b.RefreshToken,
		"refresh_token_expires_at": b.RefreshTokenExpiresAt.UTC().Format(time.RFC3339Nano),
		"user":                     user,
		"new_user":                 b.NewUser,
		"merged":                   b.Merged,
	}
}

func userToJSON(u *store.User) map[string]any {
	out := map[string]any{
		"id":            u.ID.String(),
		"primary_email": u.PrimaryEmail,
		"display_name":  u.DisplayName,
		"picture_url":   u.PictureURL,
		"roles":         u.Roles,
		"created_at":    u.CreatedAt.UTC().Format(time.RFC3339Nano),
		"updated_at":    u.UpdatedAt.UTC().Format(time.RFC3339Nano),
	}
	if u.LastLoginAt != nil {
		out["last_login_at"] = u.LastLoginAt.UTC().Format(time.RFC3339Nano)
	}
	if u.DeletedAt != nil {
		out["deleted_at"] = u.DeletedAt.UTC().Format(time.RFC3339Nano)
	}
	// notification_prefs is a raw JSON object string in the store; emit
	// it as a parsed object (or null) so the web reads it as structured
	// JSON rather than an escaped string (Refs #631).
	if u.NotificationPrefs != nil && *u.NotificationPrefs != "" {
		out["notification_prefs"] = json.RawMessage(*u.NotificationPrefs)
	} else {
		out["notification_prefs"] = nil
	}
	return out
}

// --- index --------------------------------------------------------------

func (a *API) index(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{
		"service": "identity-svc",
		"status":  "ok",
	})
}

// JWKS publishes the public keys of the access tokens (RFC 7517).
func JWKS(signer *tokens.Signer) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"keys": signer.Keys()})
	}
}

// --- Google -------------------------------------------------------------

type startGoogleReq struct {
	ReturnTo string `json:"return_to"`
}

func (a *API) startGoogle(w http.ResponseWriter, r *http.Request) {
	var req startGoogleReq
	if r.Body != http.NoBody {
		_ = json.NewDecoder(r.Body).Decode(&req)
	}
	url, state, err := a.Auth.StartGoogle(r.Context(), req.ReturnTo)
	if err != nil {
		a.writeAuthError(w, r, err, http.StatusBadRequest, "invalid_argument")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"authorize_url": url,
		"state":         state,
	})
}

type completeGoogleReq struct {
	Code  string `json:"code"`
	State string `json:"state"`
}

func (a *API) completeGoogle(w http.ResponseWriter, r *http.Request) {
	var req completeGoogleReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_argument", err.Error())
		return
	}
	bundle, err := a.Auth.CompleteGoogle(r.Context(), req.Code, req.State, r)
	if err != nil {
		a.writeAuthErrorAdvice(w, r, err, http.StatusUnauthorized, "unauthenticated", startAgain)
		return
	}
	writeJSON(w, http.StatusOK, bundleToJSON(bundle))
}

// completeGoogleGET handles the redirect-from-Google callback. Same logic
// as the POST form; reads `code` + `state` from the query string.
func (a *API) completeGoogleGET(w http.ResponseWriter, r *http.Request) {
	code := r.URL.Query().Get("code")
	state := r.URL.Query().Get("state")
	bundle, err := a.Auth.CompleteGoogle(r.Context(), code, state, r)
	if err != nil {
		a.writeAuthErrorAdvice(w, r, err, http.StatusUnauthorized, "unauthenticated", startAgain)
		return
	}
	writeJSON(w, http.StatusOK, bundleToJSON(bundle))
}

// --- magic-link --------------------------------------------------------

type requestMagicLinkReq struct {
	Email    string `json:"email"`
	ReturnTo string `json:"return_to"`
}

func (a *API) requestMagicLink(w http.ResponseWriter, r *http.Request) {
	var req requestMagicLinkReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_argument", err.Error())
		return
	}
	resp, err := a.Auth.RequestMagicLink(r.Context(), req.Email, req.ReturnTo, server.ClientIP(r.Header, r.RemoteAddr), store.IntentSignIn)
	if err != nil {
		if strings.Contains(err.Error(), "too many") {
			writeError(w, http.StatusTooManyRequests, "rate_limited", err.Error())
			return
		}
		writeError(w, http.StatusBadRequest, "invalid_argument", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"accepted":   resp.Accepted,
		"expires_in": int(resp.ExpiresIn.Seconds()),
	})
}

type completeMagicLinkReq struct {
	Token string `json:"token"`
}

func (a *API) completeMagicLink(w http.ResponseWriter, r *http.Request) {
	var req completeMagicLinkReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_argument", err.Error())
		return
	}
	bundle, err := a.Auth.CompleteMagicLink(r.Context(), req.Token, r)
	if err != nil {
		a.writeAuthError(w, r, err, http.StatusUnauthorized, "unauthenticated")
		return
	}
	writeJSON(w, http.StatusOK, bundleToJSON(bundle))
}

// completeMagicLinkGET handles the click-from-email flow — token is in
// the URL query string. Real browser deployments redirect to the
// management-plane after success; we keep it simple and return JSON.
func (a *API) completeMagicLinkGET(w http.ResponseWriter, r *http.Request) {
	bundle, err := a.Auth.CompleteMagicLink(r.Context(), r.URL.Query().Get("token"), r)
	if err != nil {
		a.writeAuthError(w, r, err, http.StatusUnauthorized, "unauthenticated")
		return
	}
	writeJSON(w, http.StatusOK, bundleToJSON(bundle))
}

// --- session lifecycle -------------------------------------------------

type refreshReq struct {
	RefreshToken string `json:"refresh_token"`
}

func (a *API) refresh(w http.ResponseWriter, r *http.Request) {
	var req refreshReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_argument", err.Error())
		return
	}
	bundle, err := a.Auth.Refresh(r.Context(), req.RefreshToken, r)
	if err != nil {
		a.writeAuthError(w, r, err, http.StatusUnauthorized, "unauthenticated")
		return
	}
	writeJSON(w, http.StatusOK, bundleToJSON(bundle))
}

type signOutReq struct {
	RefreshToken string `json:"refresh_token"`
}

func (a *API) signOut(w http.ResponseWriter, r *http.Request) {
	var req signOutReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_argument", err.Error())
		return
	}
	if err := a.Auth.SignOut(r.Context(), req.RefreshToken); err != nil {
		a.writeAuthError(w, r, err, http.StatusUnauthorized, "unauthenticated")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (a *API) listSessions(w http.ResponseWriter, r *http.Request) {
	userID, ok := authedUserID(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthenticated", "missing bearer token")
		return
	}
	sessions, err := a.Auth.ListSessions(r.Context(), userID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	out := make([]map[string]any, 0, len(sessions))
	for _, s := range sessions {
		entry := map[string]any{
			"id":           s.ID.String(),
			"user_agent":   s.UserAgent,
			"created_at":   s.CreatedAt.UTC().Format(time.RFC3339Nano),
			"last_used_at": s.LastUsedAt.UTC().Format(time.RFC3339Nano),
			"expires_at":   s.ExpiresAt.UTC().Format(time.RFC3339Nano),
		}
		if s.IP != nil {
			entry["ip_address"] = s.IP.String()
		}
		out = append(out, entry)
	}
	writeJSON(w, http.StatusOK, map[string]any{"sessions": out})
}

func (a *API) revokeSession(w http.ResponseWriter, r *http.Request) {
	userID, ok := authedUserID(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthenticated", "missing bearer token")
		return
	}
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_argument", "bad session id")
		return
	}
	if err := a.Auth.RevokeSession(r.Context(), userID, id); err != nil {
		a.writeAuthError(w, r, err, http.StatusNotFound, "not_found")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// --- step-up -----------------------------------------------------------

type requestStepUpReq struct {
	Reason string `json:"reason"`
}

func (a *API) requestStepUp(w http.ResponseWriter, r *http.Request) {
	userID, ok := authedUserID(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthenticated", "missing bearer token")
		return
	}
	if err := a.Auth.RequestStepUp(r.Context(), userID, server.ClientIP(r.Header, r.RemoteAddr)); errors.Is(err, mail.ErrNotOneAddress) {
		writeError(w, http.StatusBadRequest, "invalid_argument", err.Error())
		return
	} else if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"magic_link_sent": true})
}

type completeStepUpReq struct {
	MagicLinkToken string `json:"magic_link_token"`
}

func (a *API) completeStepUp(w http.ResponseWriter, r *http.Request) {
	var req completeStepUpReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_argument", err.Error())
		return
	}
	bundle, err := a.Auth.CompleteMagicLink(r.Context(), req.MagicLinkToken, r)
	if err != nil {
		a.writeAuthError(w, r, err, http.StatusUnauthorized, "unauthenticated")
		return
	}
	// Note: completeStepUpTx (inside CompleteMagicLink) flips
	// step_up_until on the freshest session; the access token here is
	// the one we just rotated.
	if bundle == nil {
		// Pure step-up redemption — return a 204.
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
		return
	}
	writeJSON(w, http.StatusOK, bundleToJSON(bundle))
}

// --- users -------------------------------------------------------------

func (a *API) getUser(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_argument", "bad user id")
		return
	}
	if !requireSelf(w, r, id) {
		return
	}
	user, err := a.Store.GetUser(r.Context(), nil, id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", "user not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	identifiers, err := a.Store.ListIdentifiersForUser(r.Context(), nil, id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	idJSON := make([]map[string]any, 0, len(identifiers))
	for _, i := range identifiers {
		idJSON = append(idJSON, map[string]any{
			"id":             i.ID.String(),
			"kind":           string(i.Kind),
			"subject":        i.Subject,
			"email":          i.Email,
			"verified":       i.Verified,
			"hosted_domain":  i.HostedDomain,
			"created_at":     i.CreatedAt.UTC().Format(time.RFC3339Nano),
			"last_used_at":   i.LastUsedAt.UTC().Format(time.RFC3339Nano),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"user":        userToJSON(user),
		"identifiers": idJSON,
	})
}

type updateUserReq struct {
	DisplayName  string `json:"display_name"`
	PrimaryEmail string `json:"primary_email"`
	PictureURL   string `json:"picture_url"`
}

// preferredLandingRoleReq is the JSON payload for
// PUT /v1/me/preferred-landing-role (EPIC #422 / PR #445).
type preferredLandingRoleReq struct {
	// Role MUST be one of "provider" / "customer" / "vpn" — those
	// are the consumer virtual apps the persona rail surfaces. An
	// empty string clears the preference and re-arms the /welcome
	// picker on the next sign-in.
	Role string `json:"role"`
}

// validPreferredLandingRoles is the allowlist enforced before we touch
// the database. Postgres also enforces it via the enum cast — this
// check just gives the caller a more specific error message earlier.
var validPreferredLandingRoles = map[string]struct{}{
	"":         {},
	"provider": {},
	"customer": {},
	"vpn":      {},
}

// setPreferredLandingRole persists the consumer-app persona the caller
// picked on /welcome.
//
//	PUT /v1/me/preferred-landing-role
//	  { "role": "provider" | "customer" | "vpn" | "" }
//	→ 204 No Content
//
// The shared chi router already runs the bearer middleware (every
// /v1/* route under MountV1 sits behind authedUserID), so the caller's
// user id is always available here.
func (a *API) setPreferredLandingRole(w http.ResponseWriter, r *http.Request) {
	authedID, ok := authedUserID(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthenticated", "missing bearer token")
		return
	}
	var req preferredLandingRoleReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_argument", err.Error())
		return
	}
	if _, ok := validPreferredLandingRoles[req.Role]; !ok {
		writeError(w, http.StatusBadRequest, "invalid_argument",
			`role must be one of "provider", "customer", "vpn", or "" (clear)`)
		return
	}
	if err := a.Store.SetPreferredLandingRole(r.Context(), nil, authedID, req.Role); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// notificationPrefsReq is the JSON payload for
// PUT /v1/me/notification-prefs (Refs #631). `prefs` is the JSON object
// the /account/notifications panel submits — a map of event category →
// {email, in_app} flags. A null / omitted `prefs` clears the column.
type notificationPrefsReq struct {
	Prefs json.RawMessage `json:"prefs"`
}

// getNotificationPrefs returns the caller's stored notification
// preferences as a JSON object (or null when never customised).
//
//	GET /v1/me/notification-prefs
//	→ 200 { "prefs": { ... } | null }
func (a *API) getNotificationPrefs(w http.ResponseWriter, r *http.Request) {
	authedID, ok := authedUserID(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthenticated", "missing bearer token")
		return
	}
	user, err := a.Store.GetUser(r.Context(), nil, authedID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", "user not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	var prefs any
	if user.NotificationPrefs != nil && *user.NotificationPrefs != "" {
		prefs = json.RawMessage(*user.NotificationPrefs)
	}
	writeJSON(w, http.StatusOK, map[string]any{"prefs": prefs})
}

// setNotificationPrefs persists the caller's notification preferences.
//
//	PUT /v1/me/notification-prefs
//	  { "prefs": { "<category>": { "email": bool, "in_app": bool }, ... } }
//	→ 204 No Content
//
// A null / empty `prefs` clears the stored value back to the all-on
// default. We validate that a non-empty payload is a JSON object before
// touching the database so a malformed body surfaces as a 400 rather
// than a generic 500 from the ::jsonb cast.
func (a *API) setNotificationPrefs(w http.ResponseWriter, r *http.Request) {
	authedID, ok := authedUserID(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthenticated", "missing bearer token")
		return
	}
	var req notificationPrefsReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_argument", err.Error())
		return
	}
	prefsJSON := ""
	if len(req.Prefs) > 0 && string(req.Prefs) != "null" {
		var obj map[string]any
		if err := json.Unmarshal(req.Prefs, &obj); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_argument",
				"prefs must be a JSON object")
			return
		}
		prefsJSON = string(req.Prefs)
	}
	if err := a.Store.SetNotificationPrefs(r.Context(), nil, authedID, prefsJSON); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *API) updateUser(w http.ResponseWriter, r *http.Request) {
	authedID, ok := authedUserID(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthenticated", "missing bearer token")
		return
	}
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_argument", "bad user id")
		return
	}
	if id != authedID {
		writeError(w, http.StatusForbidden, "permission_denied", "cannot edit another user")
		return
	}
	var req updateUserReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_argument", err.Error())
		return
	}
	email := req.PrimaryEmail
	if email != "" { // empty: it stays as it is
		if email, err = mail.Address(email); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_argument", "primary_email: "+err.Error())
			return
		}
	}
	user, err := a.Store.UpdateUserProfile(r.Context(), nil, id, req.DisplayName, email, req.PictureURL)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, userToJSON(user))
}

// --- Sign-In-With-Solana ------------------------------------------------

type startSiwsReq struct {
	// The signed-in user's UUID. Empty when this is a first-time Solana
	// sign-in (the user record will be minted by Complete when
	// create_if_missing is true).
	UserID string `json:"user_id"`
	// Base58-encoded Solana public key. Required.
	WalletAddress string `json:"wallet_address"`
}

func (a *API) startSiws(w http.ResponseWriter, r *http.Request) {
	var req startSiwsReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_argument", err.Error())
		return
	}
	var userID uuid.UUID
	if req.UserID != "" {
		id, err := uuid.Parse(req.UserID)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_argument", "bad user_id")
			return
		}
		if !requireSelf(w, r, id) {
			return
		}
		userID = id
	} else if authed, ok := authedUserID(r); ok {
		userID = authed
	}
	res, err := a.Auth.StartSiwsBinding(r.Context(), userID, req.WalletAddress)
	if err != nil {
		a.writeAuthError(w, r, err, http.StatusBadRequest, "invalid_argument")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"challenge":  res.Challenge,
		"expires_at": res.ExpiresAt.UTC().Format(time.RFC3339Nano),
	})
}

// requireSelf locks a user_id from the request body to the signed-in user.
// These routes also take anonymous callers (a first sign-in with a wallet), but
// an anonymous caller may not name a user: he would bind his own wallet to that
// user's account.
func requireSelf(w http.ResponseWriter, r *http.Request, id uuid.UUID) bool {
	authed, ok := authedUserID(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthenticated", "missing bearer token")
		return false
	}
	if authed != id {
		writeError(w, http.StatusForbidden, "permission_denied", "user_id does not match bearer")
		return false
	}
	return true
}

type completeSiwsReq struct {
	UserID          string `json:"user_id"`
	WalletAddress   string `json:"wallet_address"`
	Signature       string `json:"signature"`
	CreateIfMissing bool   `json:"create_if_missing"`
}

func (a *API) completeSiws(w http.ResponseWriter, r *http.Request) {
	var req completeSiwsReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_argument", err.Error())
		return
	}
	var userID uuid.UUID
	if req.UserID != "" {
		id, err := uuid.Parse(req.UserID)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_argument", "bad user_id")
			return
		}
		if !requireSelf(w, r, id) {
			return
		}
		userID = id
	} else if authed, ok := authedUserID(r); ok {
		userID = authed
	}
	res, err := a.Auth.CompleteSiwsBinding(r.Context(), userID, req.WalletAddress, req.Signature, req.CreateIfMissing, r)
	if err != nil {
		a.writeAuthErrorAdvice(w, r, err, http.StatusUnauthorized, "unauthenticated", startAgain)
		return
	}
	resp := map[string]any{
		"binding": map[string]any{
			"id":           res.IdentifierID.String(),
			"user_id":      res.UserID.String(),
			"address":      res.Address,
			"created_at":   res.BoundAt.UTC().Format(time.RFC3339Nano),
			"last_used_at": res.BoundAt.UTC().Format(time.RFC3339Nano),
		},
		"new_user": res.NewUser,
	}
	if res.Bundle != nil {
		resp["bundle"] = bundleToJSON(res.Bundle)
	}
	writeJSON(w, http.StatusOK, resp)
}

func (a *API) listBoundWallets(w http.ResponseWriter, r *http.Request) {
	userID, ok := authedUserID(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthenticated", "missing bearer token")
		return
	}
	bindings, err := a.Auth.ListBoundWallets(r.Context(), userID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	out := make([]map[string]any, 0, len(bindings))
	for _, b := range bindings {
		out = append(out, map[string]any{
			"id":           b.ID.String(),
			"user_id":      b.UserID.String(),
			"address":      b.Subject,
			"created_at":   b.CreatedAt.UTC().Format(time.RFC3339Nano),
			"last_used_at": b.LastUsedAt.UTC().Format(time.RFC3339Nano),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"bindings": out})
}

func (a *API) unbindWallet(w http.ResponseWriter, r *http.Request) {
	userID, ok := authedUserID(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthenticated", "missing bearer token")
		return
	}
	address := chi.URLParam(r, "address")
	if err := a.Auth.UnbindWallet(r.Context(), userID, address); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", "wallet not bound to caller")
			return
		}
		if errors.Is(err, store.ErrLastIdentifier) {
			writeStoreError(w, err)
			return
		}
		a.writeAuthError(w, r, err, http.StatusBadRequest, "invalid_argument")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
