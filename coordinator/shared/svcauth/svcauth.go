// Package svcauth is the shared-token check for RPCs that only other
// coordinator services may call.
//
// The token is IOGRID_SERVICE_TOKEN, the secret the web plane, gateway-bff and
// identity-svc already share. A caller sends it as "Authorization: Bearer
// <token>". A service that has no token configured refuses every such call:
// there is no switch that turns the check off.
package svcauth

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"log/slog"
	"net/http"
	"os"
	"strings"
)

// EnvVar names the environment variable that holds the token.
const EnvVar = "IOGRID_SERVICE_TOKEN"

// FromEnv reads the token and logs an error when there is none.
func FromEnv(log *slog.Logger) string {
	t := strings.TrimSpace(os.Getenv(EnvVar))
	if t == "" {
		log.Error(EnvVar + " is not set: calls between coordinator services will be refused")
	}
	return t
}

// OutsideHeader is set by the edge on every request that came in through a public
// host, whatever the client sent. The service token does not count there: a copy
// of it is worth nothing without a place inside the cluster.
const OutsideHeader = "X-Iogrid-From-Outside"

// UserTokenHeader carries the access token of a user himself, beside the service token. The
// service token says which of us calls, and that service only names a user. This one proves
// that he is there: identity-svc has signed it, so it is worth the same wherever it comes from.
const UserTokenHeader = "X-Iogrid-User-Token"

// Bearer returns the credential of an "Authorization: Bearer" header, or "".
func Bearer(h http.Header) string {
	const scheme = "bearer "
	v := h.Get("Authorization")
	if len(v) < len(scheme) || !strings.EqualFold(v[:len(scheme)], scheme) {
		return ""
	}
	return strings.TrimSpace(v[len(scheme):])
}

// Equal compares a presented secret with the configured one in constant time.
// It is false when no secret is configured.
func Equal(got, want string) bool {
	g, w := sha256.Sum256([]byte(got)), sha256.Sum256([]byte(want))
	return want != "" && subtle.ConstantTimeCompare(g[:], w[:]) == 1
}

// Allowed reports whether the request carries the service token and comes from
// inside the cluster.
func Allowed(r *http.Request, token string) bool {
	return len(r.Header.Values(OutsideHeader)) == 0 && Equal(Bearer(r.Header), token)
}

// Refuse answers a call that lacks the service token.
func Refuse(w http.ResponseWriter, token string) {
	if token == "" {
		Error(w, http.StatusServiceUnavailable, "unavailable", EnvVar+" is not configured")
		return
	}
	Error(w, http.StatusUnauthorized, "unauthenticated", "not callable from outside the cluster")
}

// Error writes a JSON error in the shape Connect clients also understand.
func Error(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"code": code, "message": msg})
}

// Transport returns a RoundTripper that adds the service token to every request
// that carries no Authorization header yet. Use it only for clients that talk
// to coordinator services. base nil means http.DefaultTransport.
func Transport(token string, base http.RoundTripper) http.RoundTripper {
	if base == nil {
		base = http.DefaultTransport
	}
	return transport{token: token, base: base}
}

type transport struct {
	token string
	base  http.RoundTripper
}

func (t transport) RoundTrip(r *http.Request) (*http.Response, error) {
	if t.token != "" && r.Header.Get("Authorization") == "" {
		r = r.Clone(r.Context())
		r.Header.Set("Authorization", "Bearer "+t.token)
	}
	return t.base.RoundTrip(r)
}
