package phones

import (
	"fmt"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/demos"
)

// The phones of a program (ADR 0013). It shows a key of the workspace, as for a build, and has the phones that were made with one: all of
// Service.OfKeys, and nothing else. The one who made the key counts as the person at the phone, as with a build.

const (
	// A phone that a program has opened pauses when nothing has touched it for keyIdle, or for what the program says up to mostKeyIdle:
	// few machines run phones for everybody, and a program that has ended does not close its phone. A page warns half a minute before.
	keyIdle      = 10 * time.Minute
	leastKeyIdle = time.Minute
	mostKeyIdle  = 2 * time.Hour
)

// ErrIdle is for a program that wants to keep a phone that it does not use.
var ErrIdle = &demos.Refusal{Code: "wrong_idle", Text: fmt.Sprintf("idle_seconds must be from %d to %d: after so long without a touch the phone pauses, and nothing is lost by that",
	int(leastKeyIdle.Seconds()), int(mostKeyIdle.Seconds()))}

// mountKeys adds the routes for programs:
//
//	GET    /v1/phones               the phones that were made with a key of this workspace, and which platforms it may have; with
//	                                ?cost=1 also what each costs, and has cost today
//	POST   /v1/phones               make one, with an app or without any
//	POST   /v1/phones/apps          a permit to send an app from this computer, which goes to PUT /v1/phones/apps/{id}
//	GET    /v1/phones/{id}
//	DELETE /v1/phones/{id}          for 7 days a person can bring it back on the website
//	POST   /v1/phones/{id}/apps     one more app, or a new build of one that is there
//	POST   /v1/phones/{id}/open     201 with a new opening, 200 with the one that goes on; the key for /v1/demos/{demo}/view
//	POST   /v1/phones/{id}/pause
func (h HTTP) mountKeys(r chi.Router) {
	if h.Keys == nil {
		return
	}
	if h.Service != nil {
		h.Service = h.Service.OfKeys()
	}
	r.Group(func(r chi.Router) {
		r.Use(h.withKey, middleware.Timeout(time.Minute))
		r.Get("/v1/phones", h.listOfKeys)
		r.Post("/v1/phones", h.make)
		r.Post("/v1/phones/apps", h.permit)
		r.Get("/v1/phones/{id}", h.about(func(r *http.Request, workspace, id string) (any, error) {
			return h.Service.Get(r.Context(), workspace, id)
		}))
		r.Delete("/v1/phones/{id}", h.about(func(r *http.Request, workspace, id string) (any, error) {
			return nil, h.Service.Delete(r.Context(), workspace, id)
		}))
		r.Post("/v1/phones/{id}/apps", h.addApp)
		r.Post("/v1/phones/{id}/open", h.openWithKey)
		r.Post("/v1/phones/{id}/pause", h.about(func(r *http.Request, workspace, id string) (any, error) {
			return nil, h.Service.Pause(r.Context(), workspace, id)
		}))
	})
}

// withKey lets a program in that shows a key.
func (h HTTP) withKey(next http.Handler) http.Handler {
	known := auth.Middleware(h.Keys, writeError)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if h.Service == nil {
			writeError(w, http.StatusServiceUnavailable, "phones_unavailable", "phones in the browser are not set up here")
			return
		}
		next.ServeHTTP(w, r)
	}))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store") // an answer can have the key of a phone
		known.ServeHTTP(w, r)
	})
}

// caller is whose phones a call is about, and who makes it: what gateway-bff says, which has asked who is signed in, or for a program its
// key, whatever its body says.
func caller(r *http.Request, said string) (workspace, user string) {
	if id, ok := auth.IdentityFrom(r.Context()); ok {
		return id.WorkspaceID, id.UserID
	}
	return chi.URLParam(r, "workspace"), said
}

func workspaceOf(r *http.Request) string {
	workspace, _ := caller(r, "")
	return workspace
}

func (h HTTP) listOfKeys(w http.ResponseWriter, r *http.Request) {
	workspace := workspaceOf(r)
	all, err := h.Service.List(r.Context(), workspace)
	if err != nil {
		fail(w, r, err)
		return
	}
	if r.URL.Query().Get("cost") == "1" {
		// The phones are there without billing-svc as well. Then nothing is said about their cost.
		if credit, err := h.Service.builds.Balance(r.Context(), workspace); err == nil {
			costs(all, nil, credit, time.Now())
			if err := h.Service.costsToday(r.Context(), workspace, all, credit); err != nil {
				fail(w, r, err)
				return
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"phones": all, "platforms": h.Service.Platforms(workspace), "sizes": demos.Sizes})
}

func (h HTTP) openWithKey(w http.ResponseWriter, r *http.Request) {
	var body struct {
		// Now: see Choice.
		Now         bool `json:"now"`
		IdleSeconds *int `json:"idle_seconds"`
	}
	if r.ContentLength != 0 && !read(w, r, &body) {
		return
	}
	c := Choice{Now: body.Now, IdleSeconds: int(keyIdle.Seconds())}
	if body.IdleSeconds != nil {
		c.IdleSeconds = *body.IdleSeconds
	}
	if c.IdleSeconds < int(leastKeyIdle.Seconds()) || c.IdleSeconds > int(mostKeyIdle.Seconds()) {
		fail(w, r, ErrIdle)
		return
	}
	_, c.User = caller(r, "")
	h.opens(w, r, c)
}
