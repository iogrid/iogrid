package server

import (
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/install"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/testflight"
	sharedserver "github.com/iogrid/iogrid/coordinator/shared/server"
)

// The routes that take a finished app to TestFlight in the customer's own Apple account (ADR 0031). The key comes in with one
// request, and no answer ever has it.

// TestFlight is package testflight, for the routes.
type TestFlight interface {
	Key(ctx context.Context, workspaceID string) (*testflight.KeyInfo, error)
	SetKey(ctx context.Context, workspaceID, userID string, k *testflight.Key) (*testflight.KeyInfo, error)
	RemoveKey(ctx context.Context, workspaceID string) error
	Uploads(ctx context.Context, workspaceID, buildID string) ([]testflight.Upload, error)
	Send(ctx context.Context, workspaceID, userID, buildID, file string) (*testflight.Upload, error)
}

// keysPerMinute is how many keys one workspace may give in a minute: Apple is asked about each.
const keysPerMinute = 10

// caller says whose request it is: the workspace, and the person if one is known.
type caller func(*http.Request) (workspaceID, userID string)

func byAPIKey(r *http.Request) (string, string) {
	id, _ := auth.IdentityFrom(r.Context())
	return id.WorkspaceID, id.UserID
}

// signedInAs is for the routes of gateway-bff, which has checked who it is and what the person may do in the workspace.
func signedInAs(r *http.Request) (string, string) {
	return chi.URLParam(r, "workspace"), r.Header.Get("X-Iogrid-User-Id")
}

func (h *handlers) mountAppleKey(r chi.Router, limit func(http.Handler) http.Handler) {
	h.keys = &secretLimit{most: keysPerMinute, now: time.Now}
	r.Route("/v1/apple-key", func(r chi.Router) {
		r.Use(noStore, auth.Middleware(auth.WhileOpen(h.deps.Validator, h.deps.Service.Closed), writeError), h.needTestFlight, limit)
		h.keyRoutes(r, byAPIKey)
	})
	r.Route("/internal/v1/workspaces/{workspace}/apple-key", func(r chi.Router) {
		r.Use(noStore, h.serviceTokenMiddleware, h.needTestFlight, limit)
		h.keyRoutes(r, signedInAs)
	})
}

func (h *handlers) needTestFlight(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if h.deps.TestFlight == nil {
			writeError(w, http.StatusServiceUnavailable, "no_testflight", "this installation cannot send apps to TestFlight: it has no database, no object store or no key for secrets")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (h *handlers) keyRoutes(r chi.Router, who caller) {
	r.Get("/", func(w http.ResponseWriter, r *http.Request) {
		workspace, _ := who(r)
		k, err := h.deps.TestFlight.Key(r.Context(), workspace)
		h.answerKey(w, r, k, err)
	})
	r.Put("/", func(w http.ResponseWriter, r *http.Request) {
		workspace, user := who(r)
		if wait := h.keys.take(install.Hash(sha256.Sum256([]byte(workspace)))); wait > 0 {
			w.Header().Set("Retry-After", seconds(wait+time.Second))
			writeError(w, http.StatusTooManyRequests, "too_many_requests", "too many keys in a short time, try again in a minute")
			return
		}
		var body struct {
			KeyID      string `json:"key_id"`
			IssuerID   string `json:"issuer_id"`
			PrivateKey string `json:"private_key"`
		}
		if err := decodeJSON(r, &body); err != nil {
			bodyError(w, r, err)
			return
		}
		k, err := testflight.NewKey(body.KeyID, body.IssuerID, body.PrivateKey)
		if err != nil {
			h.testFlightError(w, r, err)
			return
		}
		info, err := h.deps.TestFlight.SetKey(r.Context(), workspace, user, k)
		h.answerKey(w, r, info, err)
	})
	r.Delete("/", func(w http.ResponseWriter, r *http.Request) {
		workspace, _ := who(r)
		if err := h.deps.TestFlight.RemoveKey(r.Context(), workspace); err != nil {
			h.testFlightError(w, r, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
}

// answerKey says which key is there, null for none.
func (h *handlers) answerKey(w http.ResponseWriter, r *http.Request, k *testflight.KeyInfo, err error) {
	if err != nil {
		h.testFlightError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]*testflight.KeyInfo{"key": k})
}

func (h *handlers) testFlightRoutes(r chi.Router, who caller) {
	r.Get("/{id}/testflight", func(w http.ResponseWriter, r *http.Request) {
		workspace, _ := who(r)
		uploads, err := h.deps.TestFlight.Uploads(r.Context(), workspace, chi.URLParam(r, "id"))
		if err != nil {
			h.testFlightError(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"uploads": append([]testflight.Upload{}, uploads...)})
	})
	r.Post("/{id}/testflight", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			// File names a result of the build. It may be left out if only one can be meant.
			File string `json:"file"`
		}
		if err := decodeJSON(r, &body); sharedserver.Late(err) {
			bodyError(w, r, err)
			return
		} else if err != nil && !errors.Is(err, io.EOF) {
			writeError(w, http.StatusBadRequest, "invalid_body", `the body may be empty or {"file": "<name of a result>"}`)
			return
		}
		workspace, user := who(r)
		u, err := h.deps.TestFlight.Send(r.Context(), workspace, user, chi.URLParam(r, "id"), body.File)
		if err != nil {
			h.testFlightError(w, r, err)
			return
		}
		status := http.StatusAccepted
		if u.EndedAt != nil { // it is there already
			status = http.StatusOK
		}
		writeJSON(w, status, u)
	})
}

// testFlightError answers with why nothing was sent, or no key was kept.
func (h *handlers) testFlightError(w http.ResponseWriter, r *http.Request, err error) {
	var no *testflight.Problem
	var wrong *testflight.WrongKey
	switch {
	case errors.As(err, &wrong):
		refuse(w, http.StatusBadRequest, "validation_failed", wrong.Field+" "+wrong.Message, wrong.Field)
	case errors.As(err, &no):
		status := http.StatusUnprocessableEntity
		switch no.Code {
		case testflight.NoKey, testflight.KeyChanged, testflight.NotFinished:
			status = http.StatusConflict
		case testflight.TooMany:
			w.Header().Set("Retry-After", "60")
			status = http.StatusTooManyRequests
		}
		writeError(w, status, no.Code, no.Message)
	case errors.Is(err, testflight.ErrAway):
		w.Header().Set("Retry-After", "30")
		writeError(w, http.StatusServiceUnavailable, "apple_away", "Apple does not answer right now, so we cannot see whether this key is good. We have not kept it. Try again in a minute.")
	default:
		h.serviceError(w, r, err)
	}
}
