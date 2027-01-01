package server

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/providers/v1/providersv1connect"
	"github.com/iogrid/iogrid/coordinator/services/providers-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/fault"
	"github.com/iogrid/iogrid/coordinator/shared/kept"
	"github.com/iogrid/iogrid/coordinator/shared/providerauth"
	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
)

// ownRe is what a program tells and asks about its own machine.
var ownRe = regexp.MustCompile(`^/api/v1/providers/([^/]+)/(?:capabilities|program|ai)$`)

// MountGuarded is Mount with access control in front; main uses only this one.
//
//   - Pairing is open to anybody who has a pairing token.
//   - Anybody may ask for the address he is seen under himself.
//   - A daemon's own calls (capability report, its version, its AI, heartbeat stream) need
//     that provider's credential.
//   - Everything else is for coordinator services and needs the service token.
//     That includes every route added later.
func MountGuarded(deps Deps, serviceToken string) func(chi.Router) {
	keys := storedKeys(deps.Store)
	guard := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			path := r.URL.Path
			own := ownRe.FindStringSubmatch(path)
			switch {
			case r.URL.RawPath != "":
				// chi routes on RawPath, the rules below read Path.
				svcauth.Error(w, http.StatusBadRequest, "invalid_argument", "bad path")
				return
			case path == "/api/v1/providers/pair", path == "/api/v1/providers/address":
			case own != nil || path == providersv1connect.SchedulingServiceStreamHeartbeatsProcedure:
				id, ok := providerauth.Authenticate(w, r, keys)
				if !ok {
					heardOldKey(r, deps)
					return
				}
				if own != nil && own[1] != id {
					svcauth.Error(w, http.StatusForbidden, "permission_denied", "not your provider")
					return
				}
				r = r.WithContext(providerauth.WithProvider(r.Context(), id))
			case !svcauth.Allowed(r, serviceToken):
				svcauth.Refuse(w, serviceToken)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
	return func(r chi.Router) {
		r.Group(func(r chi.Router) {
			r.Use(guard)
			Mount(deps)(r)
			r.Get("/internal/v1/providers/{id}/build-trust", getBuildTrust(deps.Store))
			r.Put("/internal/v1/providers/{id}/build-trust", putBuildTrust(deps.Store))
			r.Put("/internal/v1/providers/{id}/stop", stopProvider(deps.Store))
			r.Post("/internal/v1/providers/{id}/build-check", askForCheck(deps.Store))
			r.Post("/internal/v1/providers/{id}/removal", removeProvider(deps.Store))
			r.Post("/internal/v1/providers/{id}/other-computer", otherComputer(deps.Store))
			if leaver, ok := deps.Store.(store.Leaver); ok {
				r.Delete("/internal/v1/owners/{owner}", EndOwner(leaver))
			}
			if book, ok := deps.Store.(store.AddressBook); ok {
				r.Post("/internal/v1/addresses", hadAddress(book))
			}
			if keeper, ok := deps.Store.(kept.Keeper); ok {
				r.Post(kept.Path, keeper.Kept())
			}
			r.Post("/internal/v1/providers/{id}/pause", pauseProvider(deps.Store))
			r.Get("/internal/v1/owners/{user}/terms", getTerms(deps.Store))
			r.Post("/internal/v1/owners/{user}/terms", answerTerms(deps.Store))
			r.Post("/api/v1/providers/{id}/program", tellVersion(deps.Store))
			r.Post("/internal/v1/providers/{id}/program", ownerProgram(deps.Store))
			r.Post("/api/v1/providers/{id}/ai", tellAI(deps.Store))
			r.Get("/api/v1/providers/{id}/ai", askListeners(deps.Store))
			r.Get("/internal/v1/programs", programs(deps.Store))
			r.Post("/internal/v1/programs/orders", orderProgram(deps.Store, deps.Released, deps.Log))
			// The other services check provider credentials with this key.
			r.Get("/internal/v1/providers/{id}/public-key", func(w http.ResponseWriter, r *http.Request) {
				p, err := deps.Store.GetProvider(r.Context(), chi.URLParam(r, "id"))
				switch {
				// Whoever does not know that there are limits would let a limited one do everything.
				case errors.Is(err, store.ErrNotFound) || err == nil && (len(p.PublicKey) == 0 || p.Stopped() ||
					p.OnlyKinds != nil && r.Header.Get(providerauth.KnowsLimits) == ""):
					svcauth.Error(w, http.StatusNotFound, "not_found", "no such active provider")
					return
				case err != nil:
					a := fault.New(r, err, fault.TryAgain)
					svcauth.Error(w, a.Status, a.Code, a.Message)
					return
				}
				answer := providerauth.PublicKey{PublicKey: p.PublicKey, Held: p.Rests(), Limits: true, OnlyKinds: p.OnlyKinds}
				if book, ok := deps.Store.(store.AddressBook); ok {
					// No computer is kept out because this cannot be read.
					if uplinks, err := book.Uplinks(r.Context(), p.ID); err != nil {
						deps.Log.Warn("the uplink of a computer was not read", slog.String("error", err.Error()))
					} else if u, ok := uplinks[p.ID]; ok {
						answer.Uplink = &u
					}
				}
				w.Header().Set("Content-Type", "application/json")
				if p.Removed() {
					w.WriteHeader(http.StatusGone) // for providerauth.RemoteLeavers alone
				}
				_ = json.NewEncoder(w).Encode(answer)
			})
		})
	}
}

// heardOldKey is for a credential that was refused. When a program made it that had this machine before it was set up
// again, there are two computers: the one that was set up has the entry, and this one had it before. Its owner reads
// that on his page. The program gets nothing for it but the refusal.
func heardOldKey(r *http.Request, deps Deps) {
	now := time.Now()
	if deps.Now != nil {
		now = deps.Now()
	}
	id := providerauth.SignedBy(svcauth.Bearer(r.Header), func(id string) [][]byte {
		p, err := deps.Store.GetProvider(r.Context(), id)
		if err != nil || p.Removed() || p.Stopped() {
			return nil
		}
		return p.KeysBefore(now)
	})
	if id == "" {
		return
	}
	if err := deps.Store.OldKeySeen(r.Context(), id); err != nil {
		deps.Log.Warn("a second computer is not written down", slog.String("provider_id", id), slog.String("error", err.Error()))
	}
}

// storedKeys reads the key a daemon was paired with. A suspended, deactivated
// or removed provider has none.
func storedKeys(st store.Store) providerauth.KeyFunc {
	return func(ctx context.Context, id string) ([]byte, error) {
		p, err := st.GetProvider(ctx, id)
		if errors.Is(err, store.ErrNotFound) {
			return nil, providerauth.ErrInvalid
		}
		if err != nil {
			return nil, err
		}
		if len(p.PublicKey) == 0 || p.Stopped() || p.Removed() {
			return nil, providerauth.ErrInvalid
		}
		return p.PublicKey, nil
	}
}
