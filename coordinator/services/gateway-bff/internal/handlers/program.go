package handlers

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/url"

	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/auth"
)

// WantProgram stores what an owner wants of a new version of iogridd for his machine
// (docs/adr/0012):
//
//	POST /api/v1/provide/machines/{id}/program {"version": "0.1.8"}    get this one now
//	POST /api/v1/provide/machines/{id}/program {"always": true}        get each one by itself
//	-> 204; the machine hears it within a minute, and changes when its last customer has ended
//
// A machine takes only a version that ioGrid wants there, so an unknown one does nothing.
func (a *API) WantProgram(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Version *string `json:"version,omitempty"`
		Always  *bool   `json:"always,omitempty"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeFailure(w, r, http.StatusBadRequest, "bad_request", err)
		return
	}
	body := map[string]any{}
	if in.Version != nil {
		body["version"] = *in.Version
	}
	if in.Always != nil {
		body["always"] = *in.Always
	}
	if _, ok := a.changeOwnMachine(w, r, a.Clients.ProvidersRaw, "/program", body); ok {
		w.WriteHeader(http.StatusNoContent)
	}
}

// programsOf asks providers-svc which versions the machines of an owner have, by their id. It
// returns nil when it does not answer: the page says the rest without it.
func (a *API) programsOf(ctx context.Context, owner string) map[string]json.RawMessage {
	var out struct {
		Machines []json.RawMessage `json:"machines"`
	}
	if err := askService(ctx, a.Clients.ProvidersRaw, "/internal/v1/programs?owner="+url.QueryEscape(owner), &out); err != nil {
		a.Logger.WarnContext(ctx, "not known which versions the machines of an owner have", slog.String("error", err.Error()))
		return nil
	}
	programs := make(map[string]json.RawMessage, len(out.Machines))
	for _, m := range out.Machines {
		var id struct {
			ProviderID string `json:"provider_id"`
		}
		if err := json.Unmarshal(m, &id); err == nil {
			programs[id.ProviderID] = m
		}
	}
	return programs
}

// Programs shows an administrator which version each machine has and what is ordered, and takes a
// new order from him (docs/RUNBOOKS.md 11):
//
//	GET  /api/v1/admin/programs
//	POST /api/v1/admin/programs/orders {"version": "0.1.8", "way": "offer", "share": 10, "what": "...", "reason": "..."}
//
// providers-svc checks the order and stores it with his user id.
func (a *API) Programs(w http.ResponseWriter, r *http.Request) {
	if !mustAdmin(w, r) {
		return
	}
	path, body := "/internal/v1/programs", map[string]any(nil)
	if r.Method == http.MethodPost {
		if err := decodeJSON(r, &body); err != nil || body == nil {
			writeError(w, http.StatusBadRequest, "bad_request", "an order is needed")
			return
		}
		admin, _ := auth.FromContext(r.Context())
		path, body["by"] = path+"/orders", admin.UserID().String()
	}
	var sent any
	if body != nil {
		sent = body
	}
	resp, err := callService(r.Context(), a.Clients.ProvidersRaw, r.Method, path, sent)
	if err != nil {
		writeFault(w, r, err)
		return
	}
	defer func() { _ = resp.Body.Close() }()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}
