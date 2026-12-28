package handlers

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/auth"
)

// The team of a workspace: identity-svc keeps it and decides who may do what (its team.go). Here
// lies only what more than one service has to do with it, the API keys.

// Invitations passes on what a team has asked people for, and what a person was asked for:
//
//	GET    /api/v1/workspaces/{id}/invitations               200 {"invitations":[{"id","address","role","asked_at"}], "opens"}
//	POST   /api/v1/workspaces/{id}/invitations               {"user_email", "role"} 201; nothing is mailed to anybody
//	                                                         "opens" false: only whom ioGrid has invited can sign in with it
//	DELETE /api/v1/workspaces/{id}/invitations/{invitation}  204 it is taken back
//	GET    /api/v1/invitations                               200 {"invitations":[{"id","workspace","role","from","asked_at"}]}
//	POST   /api/v1/invitations/{invitation}                  204 yes, I join
//	DELETE /api/v1/invitations/{invitation}                  204 no
func (a *API) Invitations(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.FromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthenticated", "valid Bearer token required")
		return
	}
	path := "/v1"
	for _, part := range [][2]string{{"id", "/workspaces/"}, {"", "/invitations"}, {"invitation", "/"}} {
		name, before := part[0], part[1]
		if name == "" {
			path += before
			continue
		}
		if chi.URLParam(r, name) == "" {
			continue
		}
		id, ok := parseUUIDParam(w, chi.URLParam(r, name), name)
		if !ok {
			return
		}
		path += before + id.String()
	}
	to := a.Clients.IdentityRaw
	if to.BaseURL == "" || to.ServiceToken == "" || to.HTTPClient == nil {
		writeError(w, http.StatusServiceUnavailable, "identity_svc_unavailable", "identity-svc forwarder not configured")
		return
	}
	passOn(w, r, to, "identity-svc", r.Method, path, http.Header{auth.ServiceUserIDHeader: {claims.UserID().String()}}, r.Body)
}

// madeKey is an API key and the workspace that it is for, as identity-svc writes them.
type madeKey struct {
	ID          uuid.UUID `json:"id"`
	WorkspaceID uuid.UUID `json:"workspace_id"`
}

// keyTime is for the keys of somebody who has just gone. The rest is done by the next round.
const keyTime = 10 * time.Second

// noteKey writes down who has made a key, so that it ends when its maker goes. A key that nobody
// could be found for later ends at once: its text has not left this service yet.
func (a *API) noteKey(ctx context.Context, key madeKey, maker uuid.UUID) error {
	err := tell(ctx, "identity-svc", a.Clients.IdentityRaw, http.MethodPost, "/internal/v1/keys", struct {
		madeKey
		Maker uuid.UUID `json:"maker"`
	}{key, maker}, nil)
	if err == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), keyTime)
	defer cancel()
	if end := a.APIKeyStore.End(ctx, key.ID); end != nil && !errors.Is(end, ErrAPIKeyNotFound) {
		a.Logger.Error("a key that nobody has seen did not end", slog.String("key_id", key.ID.String()), slog.String("error", end.Error()))
	}
	return err
}

// endKeys ends the keys whose makers are in the team no more, or only look now: of this workspace,
// or with uuid.Nil of all. It can be called again, and by several at once. nil says that there is none
// left: identity-svc names some at a time, so it is asked until it names none that is new.
func (a *API) endKeys(ctx context.Context, workspace uuid.UUID) error {
	path := "/internal/v1/keys/to-end"
	if workspace != uuid.Nil {
		path += "?workspace=" + url.QueryEscape(workspace.String())
	}
	tried := map[uuid.UUID]bool{}
	var failed error
	for {
		var out struct {
			Keys []madeKey `json:"keys"`
		}
		if err := tell(ctx, "identity-svc", a.Clients.IdentityRaw, http.MethodGet, path, nil, &out); err != nil {
			return errors.Join(failed, err)
		}
		before := len(tried)
		for _, key := range out.Keys {
			if tried[key.ID] {
				continue
			}
			tried[key.ID] = true
			err := a.APIKeyStore.End(ctx, key.ID)
			if err == nil || errors.Is(err, ErrAPIKeyNotFound) {
				err = tell(ctx, "identity-svc", a.Clients.IdentityRaw, http.MethodDelete, "/internal/v1/keys/"+key.ID.String(), nil, nil)
			}
			if err != nil {
				failed = fmt.Errorf("key %s: %w", key.ID, err) // the last one says enough, and the others end all the same
			}
		}
		if len(tried) == before {
			return failed
		}
	}
}

// endKeysNow is endKeys right after somebody has gone or was given a lower role. It says whether all
// of it is done; what is not, the next round does within minutes.
func (a *API) endKeysNow(r *http.Request, workspace uuid.UUID) bool {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), keyTime)
	defer cancel()
	err := a.endKeys(ctx, workspace)
	if err != nil {
		a.Logger.Warn("keys of somebody who has gone end with the next round",
			slog.String("workspace_id", workspace.String()), slog.String("error", err.Error()))
	}
	return err == nil
}
