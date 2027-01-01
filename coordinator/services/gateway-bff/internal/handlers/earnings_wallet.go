package handlers

import (
	"bytes"
	"encoding/json"
	"net/http"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/auth"
)

// The wallet an owner is paid to (ADR 0009, section 5). Whose it is and which address is told
// about a change come from the login: a body that names either is refused, like any field that
// is not listed here. Only an older billing-svc reads mail_to, and it writes no mail
// without it. The one of today tells identity-svc, which knows the address.

const signInAgain = "Sign in again first, with the mail that we send you: where your money goes can be changed only in the first five minutes after that."

// AskForWallet gives the number and the text that the wallet signs. It is the one step that
// wants a sign-in by mail of the last minutes: a browser that somebody left open cannot begin.
//
//	POST /api/v1/provide/earnings/wallet/ask {"wallet": "..."}
func (a *API) AskForWallet(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.FromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthenticated", "valid Bearer token required")
		return
	}
	if !claims.SignedInNow(time.Now()) {
		writeError(w, http.StatusForbidden, "sign_in_again", signInAgain)
		return
	}
	var in struct {
		Wallet string `json:"wallet"`
	}
	if !readBody(w, r, &in) {
		return
	}
	a.ownWallet(w, r, claims, "/wallet/ask", in)
}

// SetWallet makes the wallet that signed the number the one he is paid to.
//
//	POST /api/v1/provide/earnings/wallet {"wallet": "...", "number": "...", "signature": "..."}
func (a *API) SetWallet(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.FromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthenticated", "valid Bearer token required")
		return
	}
	var in struct {
		Wallet    string `json:"wallet"`
		Number    string `json:"number"`
		Signature string `json:"signature"`
	}
	if !readBody(w, r, &in) {
		return
	}
	a.ownWallet(w, r, claims, "/wallet", map[string]any{
		"wallet": in.Wallet, "number": in.Number, "signature": in.Signature, "mail_to": claims.PrimaryEmail,
	})
}

// UndoWallet takes back a new wallet that still waits.
//
//	POST /api/v1/provide/earnings/wallet/undo {"id": 7}
func (a *API) UndoWallet(w http.ResponseWriter, r *http.Request) {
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
	a.ownWallet(w, r, claims, "/wallet/undo", map[string]any{"id": in.ID, "mail_to": claims.PrimaryEmail})
}

func readBody(w http.ResponseWriter, r *http.Request, in any) bool {
	if err := decodeJSON(r, in); err != nil {
		writeFailure(w, r, http.StatusBadRequest, "bad_request", err)
		return false
	}
	return true
}

func (a *API) ownWallet(w http.ResponseWriter, r *http.Request, claims *auth.Claims, part string, body any) {
	raw, err := json.Marshal(body)
	if err != nil {
		writeFault(w, r, err)
		return
	}
	a.toLedger(w, r, "/v1/earnings/"+claims.UserID().String()+part, bytes.NewReader(raw))
}
