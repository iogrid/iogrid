package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/clients"
)

// AskForBuildCheck stores that the owner of a Mac asks ioGrid to check it, so that it may get
// private apps and phones (docs/RUNBOOKS.md 7.4), and which text for owners he accepts with that:
//
//	POST /api/v1/provide/machines/{id}/build-check {"terms": "2026-12-26"}
//	-> 204, also if he has asked before
//
// An administrator answers with PUT /api/v1/admin/providers/{id}/build-trust.
func (a *API) AskForBuildCheck(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Terms string `json:"terms"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeFailure(w, r, http.StatusBadRequest, "bad_request", err)
		return
	}
	if _, ok := a.changeOwnMachine(w, r, "/build-check", map[string]string{"terms_version": in.Terms}); ok {
		w.WriteHeader(http.StatusNoContent)
	}
}

// RemoveMachine takes a machine out of the account of its owner:
//
//	DELETE /api/v1/provide/machines/{id}
//	-> 204, also if it is removed already
//
// What it has earned stays his. From the answer of providers-svc on nobody lets it in any more;
// workloads-svc then ends what runs there. If that call fails, the machine's next poll does the
// same, so the removal stands.
func (a *API) RemoveMachine(w http.ResponseWriter, r *http.Request) {
	id, ok := a.changeOwnMachine(w, r, "/removal", map[string]string{})
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 5*time.Second)
	defer cancel()
	resp, err := callService(ctx, a.Clients.WorkloadsRaw, http.MethodPost, "/internal/v1/providers/"+id+"/release", nil)
	if err == nil {
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusNoContent {
			err = fmt.Errorf("workloads-svc answered %s", resp.Status)
		}
	}
	if err != nil {
		a.Logger.WarnContext(ctx, "what runs on a removed machine ends with its next poll",
			slog.String("provider_id", id), slog.String("error", err.Error()))
	}
	w.WriteHeader(http.StatusNoContent)
}

// changeOwnMachine sends what a person wants of the machine in the path to providers-svc, which
// holds "by" against its owner. Unless that has worked it answers the request itself.
func (a *API) changeOwnMachine(w http.ResponseWriter, r *http.Request, what string, body map[string]string) (id string, ok bool) {
	claims, ok := auth.FromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthenticated", "valid Bearer token required")
		return "", false
	}
	machine, ok := parseUUIDParam(w, chi.URLParam(r, "id"), "id")
	if !ok {
		return "", false
	}
	body["by"] = claims.UserID().String()
	resp, err := callService(r.Context(), a.Clients.ProvidersRaw, http.MethodPost, "/internal/v1/providers/"+machine.String()+what, body)
	if err != nil {
		writeFault(w, r, err)
		return "", false
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusNoContent {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
		return "", false
	}
	return machine.String(), true
}

// macSays is what a Mac said about builds and phones when it last asked for some.
type macSays struct {
	// CannotBuild is empty when it can take one now. "preparing: " comes first when that passes
	// by itself, for example while it makes its image.
	CannotBuild string `json:"cannot_build"`
}

// macsOf asks workloads-svc what the Macs of an owner say, by their id. It returns nil when it
// does not answer: the page says the rest without it.
func (a *API) macsOf(ctx context.Context, owner string) map[string]macSays {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var out struct {
		Macs []struct {
			ProviderID string `json:"provider_id"`
			macSays
		} `json:"macs"`
	}
	resp, err := callService(ctx, a.Clients.WorkloadsRaw, http.MethodGet, "/internal/v1/macs?owner="+url.QueryEscape(owner), nil)
	if err == nil {
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusOK {
			err = fmt.Errorf("workloads-svc answered %s", resp.Status)
		} else {
			err = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out)
		}
	}
	if err != nil {
		a.Logger.WarnContext(ctx, "not known what the Macs of an owner say", slog.String("error", err.Error()))
		return nil
	}
	macs := make(map[string]macSays, len(out.Macs))
	for _, m := range out.Macs {
		macs[m.ProviderID] = m.macSays
	}
	return macs
}

// callService sends a JSON request to an internal route of another service.
func callService(ctx context.Context, to clients.IdentityRawForwarder, method, path string, body any) (*http.Response, error) {
	if to.BaseURL == "" || to.ServiceToken == "" || to.HTTPClient == nil {
		return nil, errors.New("the service is not configured")
	}
	var raw []byte
	if body != nil {
		var err error
		if raw, err = json.Marshal(body); err != nil {
			return nil, err
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(to.BaseURL, "/")+path, bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+to.ServiceToken)
	req.Header.Set("Content-Type", "application/json")
	return to.HTTPClient.Do(req)
}
