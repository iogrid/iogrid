// Package server holds the HTTP route definitions for the identity-svc
// microservice. It composes the bearer-token middleware over the
// per-feature handlers in internal/server/handlers.
//
// The Mount() function preserves the contract the shared bootstrap
// (coordinator/shared/server) expects: a single callback that decorates
// a chi.Router with all business endpoints. Health, readiness, and
// metrics are wired by the shared bootstrap before Mount fires.
package server

import (
	"context"

	"connectrpc.com/connect"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/identity/v1/identityv1connect"
	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/server/handlers"
	authmw "github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/server/middleware"
	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/tokens"
	"github.com/iogrid/iogrid/coordinator/shared/fault"
	"github.com/iogrid/iogrid/coordinator/shared/news"
	"github.com/iogrid/iogrid/coordinator/shared/workload"
)

// MountConfig bundles every collaborator the routes need. We pass the
// API + signer in rather than reach for globals.
type MountConfig struct {
	API       *handlers.API
	Workspace *handlers.WorkspaceHandler
	// Identity hosts the RemoveIdentifier RPC that the
	// /account/identifiers + /account/danger-zone surfaces depend on.
	// Optional so existing test wiring that constructs MountConfig
	// without it keeps compiling.
	Identity *handlers.IdentityHandler
	// Auth hosts AuthService.{ListSessions, RevokeSession} that back
	// /account/sessions (issue #322). Other AuthService RPCs (sign-in
	// flows, refresh, sign-out, step-up, SIWS) remain on the chi JSON
	// tree in handlers.go until they're migrated one-by-one. Optional
	// so existing test wiring without sessions keeps compiling.
	Auth   *handlers.AuthHandler
	Signer *tokens.Signer
	// ServiceToken guards the sign-in of the website. Empty refuses it.
	ServiceToken string
	// Callers counts which service names a user.
	Callers *workload.Receiver
}

// MountFunc returns the function the shared bootstrap will hand to its
// internal chi.Router. Decorates every request with bearer-token parsing
// so handlers can read the authed user from context.
func MountFunc(cfg MountConfig) func(r chi.Router) {
	var gone func(context.Context, uuid.UUID) (bool, error)
	if cfg.API != nil && cfg.API.Store != nil {
		gone = cfg.API.Store.Deleted
	}
	return func(r chi.Router) {
		// shared bootstrap mounts /healthz, /readyz, /metrics before
		// calling MountFunc, so we cannot `r.Use(...)` on the parent —
		// chi rejects middleware additions once routes are present.
		// Scope the bearer middleware to a Group sub-router instead.
		r.Group(func(r chi.Router) {
			r.Use(authmw.VerifyBearer(cfg.Signer, cfg.Callers, gone))
			// All four handler trees (API, Workspace, Identity, Auth)
			// share the /v1 prefix. chi.Mux allows Route("/v1", ...)
			// only once per parent — so own the /v1 here and mount
			// each handler's sub-paths inside via MountV1 /
			// MountXxxJSON.
			r.Route("/v1", func(r chi.Router) {
				cfg.API.MountV1(r)
				// The public keys for gateway-bff, which asks inside the cluster.
				r.Get("/.well-known/jwks.json", handlers.JWKS(cfg.Signer))
				if cfg.Workspace != nil {
					cfg.Workspace.MountWorkspaceJSON(r)
				}
				if cfg.Identity != nil {
					cfg.Identity.MountIdentityJSON(r)
				}
				if cfg.Auth != nil {
					cfg.Auth.MountSessionsJSON(r)
				}
			})
			// Connect-RPC handlers own their own absolute paths derived
			// from the proto package — outside /v1.
			faults := connect.WithInterceptors(fault.Interceptor())
			if cfg.Workspace != nil {
				path, hh := identityv1connect.NewWorkspaceServiceHandler(cfg.Workspace, faults)
				r.Mount(path, hh)
			}
			if cfg.Identity != nil {
				path, hh := identityv1connect.NewIdentityServiceHandler(cfg.Identity, faults)
				r.Mount(path, hh)
			}
			if cfg.Auth != nil {
				path, hh := identityv1connect.NewAuthServiceHandler(cfg.Auth, faults)
				r.Mount(path, hh)
			}
		})
		// Cluster-internal, NON-bearer endpoints (token-guarded). Added to
		// the parent OUTSIDE the bearer Group above — these are reached by
		// trusted services, not user sessions.
		r.Post("/internal/v1/users/sign-in", cfg.API.InternalSignIn(cfg.ServiceToken, cfg.Callers))
		r.Get("/internal/v1/users/{id}/workspace", cfg.API.InternalFirstWorkspace(cfg.ServiceToken, cfg.Callers))
		r.Get("/internal/v1/users/{id}/mailbox", cfg.API.InternalMailbox(cfg.ServiceToken, cfg.Callers))
		r.Post("/internal/v1/invited", cfg.API.InternalInvited(cfg.ServiceToken, cfg.Callers))
		r.Post("/internal/v1/sign-in-mails", cfg.API.InternalSignInMail(cfg.ServiceToken, cfg.Callers))
		r.Post("/internal/v1/sign-in-mails/leaves", cfg.API.InternalSignInMailLeaves(cfg.ServiceToken, cfg.Callers))
		r.Post("/internal/v1/sign-in-mails/failed", cfg.API.InternalSignInMailFailed(cfg.ServiceToken, cfg.Callers))
		r.Get("/internal/v1/sign-in-codes", cfg.API.InternalSignInCodes(cfg.ServiceToken, cfg.Callers))
		r.Post("/internal/v1/sign-in-codes", cfg.API.InternalAskForCode(cfg.ServiceToken, cfg.Callers))
		r.Post("/internal/v1/sign-in-codes/use", cfg.API.InternalUseCode(cfg.ServiceToken, cfg.Callers))
		r.Post("/internal/v1/wishes", cfg.API.InternalWish(cfg.ServiceToken, cfg.Callers))
		r.Get("/internal/v1/wishes", cfg.API.InternalWishes(cfg.ServiceToken, cfg.Callers))
		r.Post("/internal/v1/wishes/mine", cfg.API.InternalWaitsFor(cfg.ServiceToken, cfg.Callers))
		r.Post("/internal/v1/wishes/take-back", cfg.API.InternalTakeWishBack(cfg.ServiceToken, cfg.Callers))
		r.Post("/internal/v1/wishes/invite", cfg.API.InternalInvite(cfg.ServiceToken, cfg.Callers))
		r.Post("/internal/v1/wishes/forget", cfg.API.InternalForgetWishes(cfg.ServiceToken, cfg.Callers))
		r.Post(news.Path, cfg.API.InternalNews(cfg.ServiceToken, cfg.Callers))
		r.Post("/internal/v1/people/find", cfg.API.InternalFindPerson(cfg.ServiceToken, cfg.Callers))
		r.Get("/internal/v1/people/accounts", cfg.API.InternalAccounts(cfg.ServiceToken, cfg.Callers))
		cfg.API.MountLeaving(r, cfg.ServiceToken, cfg.Callers)
		cfg.API.MountKeys(r, cfg.ServiceToken, cfg.Callers)
		cfg.API.MountActs(r, cfg.ServiceToken, cfg.Callers)
		cfg.API.MountRequests(r, cfg.ServiceToken, cfg.Callers)
		cfg.API.MountMisuse(r, cfg.ServiceToken, cfg.Callers)
	}
}
