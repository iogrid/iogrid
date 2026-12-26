package handlers

import (
	"bytes"
	"encoding/json"
	"net/http"
	"regexp"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/ratelimit"
	"github.com/iogrid/iogrid/coordinator/shared/server"
)

// How a person connects his Ping wallet (ADR 0009, section 5.1). Who he is comes from the login.
// The id of an ask is what only the browser that made it has; the ask itself stands in the link.

// ConnectPing makes an ask. Like AskForWallet it wants a sign-in of the last minutes.
//
//	POST /api/v1/provide/earnings/wallet/connect
func (a *API) ConnectPing(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.FromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthenticated", "valid Bearer token required")
		return
	}
	if !claims.SignedInNow(time.Now()) {
		writeError(w, http.StatusForbidden, "sign_in_again", signInAgain)
		return
	}
	a.ownWallet(w, r, claims, "/wallet/connect", struct{}{})
}

// ConnectingPing says how far an ask is, takes the yes to the wallet that has answered it, or
// the no.
//
//	GET, POST, DELETE /api/v1/provide/earnings/wallet/connect/{id}
func (a *API) ConnectingPing(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.FromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthenticated", "valid Bearer token required")
		return
	}
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid id")
		return
	}
	part := "/wallet/connect/" + id.String()
	if r.Method != http.MethodPost {
		a.toLedger(w, r, "/v1/earnings/"+claims.UserID().String()+part, nil)
		return
	}
	a.ownWallet(w, r, claims, part, map[string]any{"mail_to": claims.PrimaryEmail})
}

// DisconnectWallet takes his wallet off his account.
//
//	POST /api/v1/provide/earnings/wallet/disconnect {"id": 7}
func (a *API) DisconnectWallet(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.FromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthenticated", "valid Bearer token required")
		return
	}
	var in struct {
		ID int64 `json:"id"`
	}
	if !readBody(w, r, &in) {
		return
	}
	a.ownWallet(w, r, claims, "/wallet/disconnect", map[string]any{"id": in.ID, "mail_to": claims.PrimaryEmail})
}

// An ask of ours. Anything else nobody has made, and billing-svc is not asked about it.
var askForm = regexp.MustCompile(`^[A-Za-z0-9]{32}$`)

// WalletProof handles POST /api/v1/wallet-proofs, where Ping brings what a wallet has signed. It
// has no login here, so the path is public: billing-svc checks the proof, and what it proves
// becomes nobody's wallet before he says yes on his own page. What came in is written into no log.
func (a *API) WalletProof(perAsk *ratelimit.Limiter) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// Ping may send more one day: what we do not know is passed over.
		var in struct {
			Ask       string `json:"ask"`
			Network   string `json:"network"`
			Address   string `json:"address"`
			Message   string `json:"message"`
			Signature string `json:"signature"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			writeError(w, server.BodyStatus(err), "bad_request", "ask, network, address, message and signature are needed")
			return
		}
		if !askForm.MatchString(in.Ask) {
			writeError(w, http.StatusNotFound, "unknown_ask", "nobody has asked for this")
			return
		}
		perAsk.Reap()
		if ok, after := perAsk.Allow(in.Ask); !ok {
			ratelimit.TooMany(w, after)
			return
		}
		raw, err := json.Marshal(in)
		if err != nil {
			writeFault(w, r, err)
			return
		}
		a.askLedger(w, r, http.MethodPost, "/v1/wallet-proofs", nil, bytes.NewReader(raw))
	}
}
