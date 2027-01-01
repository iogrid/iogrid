package handlers

import (
	"bytes"
	"encoding/json"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/auth"
)

// wish is what identity-svc takes: what somebody wants, or what an operator does about it.
type wish struct {
	Mail  string `json:"mail"`
	What  string `json:"what,omitempty"`
	Wants string `json:"wants,omitempty"`
	By    string `json:"by,omitempty"`
}

// Ask is somebody who wants an invitation. The answer is the same for every address, and nothing
// is mailed to it: a person reads the list and writes.
//
//	POST /api/v1/ask {"mail":"…", "wants":"phone"|"mac"|"both"|"vpn" or nothing}
//	202 for whomever; 400 this is not one address, or no such wish; 429 too many were asked for
func (a *API) Ask(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Mail  string `json:"mail"`
		Wants string `json:"wants"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeFailure(w, r, http.StatusBadRequest, "bad_request", err)
		return
	}
	a.toWishes(w, r, http.MethodPost, "", &wish{Mail: in.Mail, What: "invitation", Wants: in.Wants})
}

// TellMe is somebody who wants to hear when something opens. Who is signed in needs to name no
// address: it is the one of his login. The answers are those of Ask.
//
//	POST /api/v1/tell-me {"what":"vpn"|"small"|"box"|"gpu"|"home", "mail":"…"}
func (a *API) TellMe(w http.ResponseWriter, r *http.Request) {
	var in struct {
		What string `json:"what"`
		Mail string `json:"mail"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeFailure(w, r, http.StatusBadRequest, "bad_request", err)
		return
	}
	if c, ok := auth.FromContext(r.Context()); ok && in.Mail == "" {
		in.Mail = c.PrimaryEmail
	}
	a.toWishes(w, r, http.MethodPost, "", &wish{Mail: in.Mail, What: in.What})
}

// MyWishes is what the person who is signed in hears of on the day it opens, and how they take one back.
// The address is the one of the login and no other: nobody names one here.
//
//	GET    /api/v1/me/wishes        200 {"wishes":["box"]}
//	DELETE /api/v1/me/wishes/{what} 204, also when there was nothing; 400 no such wish
func (a *API) MyWishes(w http.ResponseWriter, r *http.Request) {
	c, ok := auth.FromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthenticated", "valid Bearer token required")
		return
	}
	if r.Method == http.MethodGet {
		a.toWishes(w, r, http.MethodPost, "/mine", &wish{Mail: c.PrimaryEmail})
		return
	}
	a.toWishes(w, r, http.MethodPost, "/take-back", &wish{Mail: c.PrimaryEmail, What: chi.URLParam(r, "what")})
}

// Wishes is for the operators: who has asked, and what they do about it. To invite mails nothing.
//
//	GET  /api/v1/admin/wishes         200 {"wishes":[{"mail", "what", "wants", "asked_at", "invited", "account"}], "all":12}
//	POST /api/v1/admin/wishes/invite  {"mail":"…"} 204: this address may sign in
//	POST /api/v1/admin/wishes/forget  {"mail":"…"} 204: what was left with it is deleted
func (a *API) Wishes(what string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !mustAdmin(w, r) {
			return
		}
		if r.Method == http.MethodGet {
			a.toWishes(w, r, http.MethodGet, what, nil)
			return
		}
		var in struct {
			Mail string `json:"mail"`
		}
		if err := decodeJSON(r, &in); err != nil {
			writeFailure(w, r, http.StatusBadRequest, "bad_request", err)
			return
		}
		admin, _ := auth.FromContext(r.Context())
		a.toWishes(w, r, http.MethodPost, what, &wish{Mail: in.Mail, By: admin.UserID().String()})
	}
}

// toWishes asks identity-svc, which keeps the list and its limits, and passes the answer back.
func (a *API) toWishes(w http.ResponseWriter, r *http.Request, method, path string, in *wish) {
	a.toIdentity(w, r, method, "/internal/v1/wishes"+path, in)
}

// toIdentity asks identity-svc something about an address, which stands in the body.
func (a *API) toIdentity(w http.ResponseWriter, r *http.Request, method, path string, in *wish) {
	if a.Clients == nil || a.Clients.IdentityRaw.BaseURL == "" || a.Clients.IdentityRaw.ServiceToken == "" || a.Clients.IdentityRaw.HTTPClient == nil {
		writeError(w, http.StatusServiceUnavailable, "identity_svc_unavailable", "identity-svc forwarder not configured")
		return
	}
	var body []byte
	if in != nil {
		var err error
		if body, err = json.Marshal(in); err != nil {
			writeFault(w, r, err)
			return
		}
	}
	// Where the person is, as the entry in front has written it down: identity-svc counts by it.
	from := http.Header{}
	if at := r.Header.Values("X-Forwarded-For"); len(at) > 0 {
		from["X-Forwarded-For"] = at
	}
	passOn(w, r, a.Clients.IdentityRaw, "identity-svc", method, path, from, bytes.NewReader(body))
}
