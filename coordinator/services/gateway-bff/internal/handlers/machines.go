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

	providersv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/providers/v1"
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
	if _, ok := a.changeOwnMachine(w, r, a.Clients.ProvidersRaw, "/build-check", map[string]any{"terms_version": in.Terms}); ok {
		w.WriteHeader(http.StatusNoContent)
	}
}

// AnswerTerms stores what an owner says to a version of the terms for owners, for all machines of this owner:
//
//	POST /api/v1/provide/terms {"version": "2026-12-28", "yes": true}
//	-> 204, also if the same was said before
//
// The website asks once for each version. Without a yes to the one that names programs and AI none of others
// comes to these machines, and nothing else changes; a no after a yes ends what runs there.
func (a *API) AnswerTerms(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.FromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthenticated", "valid Bearer token required")
		return
	}
	var in struct {
		Version string `json:"version"`
		Yes     *bool  `json:"yes"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeFailure(w, r, http.StatusBadRequest, "bad_request", err)
		return
	}
	if a.changed(w, r, a.Clients.ProvidersRaw, "/internal/v1/owners/"+claims.UserID().String()+"/terms", map[string]any{"version": in.Version, "yes": in.Yes}) {
		w.WriteHeader(http.StatusNoContent)
	}
}

// ownerTerms are the newest versions of the terms for owners that somebody has said yes to, and has answered
// at all. Both are dates, or empty.
type ownerTerms struct {
	Accepted string `json:"accepted"`
	Answered string `json:"answered"`
}

// termsOf asks providers-svc for them. It returns nil when that does not answer, or is from before this question: then
// the page asks nothing.
func (a *API) termsOf(ctx context.Context, owner string) *ownerTerms {
	var out ownerTerms
	if err := askService(ctx, a.Clients.ProvidersRaw, "/internal/v1/owners/"+url.PathEscape(owner)+"/terms", &out); err != nil {
		a.Logger.WarnContext(ctx, "not known which terms an owner has accepted", slog.String("error", err.Error()))
		return nil
	}
	return &out
}

// SwitchOff switches off what the owner of a Mac lets it do for others:
//
//	POST /api/v1/provide/machines/{id}/switch-off {"platforms": ["ios"]}    ios, android
//	-> 204; the Mac does it as soon as nothing of a customer runs there
//
// There is no route that switches something on: only the Mac itself can (ADR 0011).
func (a *API) SwitchOff(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Platforms []string `json:"platforms"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeFailure(w, r, http.StatusBadRequest, "bad_request", err)
		return
	}
	if _, ok := a.changeOwnMachine(w, r, a.Clients.WorkloadsRaw, "/switch-off", map[string]any{"platforms": in.Platforms}); ok {
		w.WriteHeader(http.StatusNoContent)
	}
}

// PauseMachine lets a machine take nothing new, or go on:
//
//	POST /api/v1/provide/machines/{id}/pause {"on": true}
//	-> 204; the machine hears it within seconds, and what runs there goes to its end
//
// {"on": false} ends only a pause from here. One that its owner has made at the machine itself ends
// only there.
func (a *API) PauseMachine(w http.ResponseWriter, r *http.Request) {
	var in struct {
		On *bool `json:"on"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeFailure(w, r, http.StatusBadRequest, "bad_request", err)
		return
	}
	if in.On == nil {
		writeError(w, http.StatusBadRequest, "bad_request", `"on" is needed: true or false`)
		return
	}
	if _, ok := a.changeOwnMachine(w, r, a.Clients.ProvidersRaw, "/pause", map[string]any{"on": *in.On}); ok {
		w.WriteHeader(http.StatusNoContent)
	}
}

// RemoveMachine takes a machine out of the account of its owner:
//
//	DELETE /api/v1/provide/machines/{id}
//	-> 204, also if it is removed already
//
// With ?same_as=<id> it is his yes to the question of the page whether that one is this machine, set up again: that
// one gets the name.
//
// What it has earned stays his. From the answer of providers-svc on nobody lets it in any more;
// workloads-svc then ends what runs there. If that call fails, the machine's next poll does the
// same, so the removal stands.
func (a *API) RemoveMachine(w http.ResponseWriter, r *http.Request) {
	body := map[string]any{}
	if r.URL.Query().Has("same_as") {
		same, ok := parseUUIDParam(w, r.URL.Query().Get("same_as"), "same_as")
		if !ok {
			return
		}
		body["same_as"] = same.String()
	}
	if id, ok := a.changeOwnMachine(w, r, a.Clients.ProvidersRaw, "/removal", body); ok {
		a.endWhatRuns(r, id)
		w.WriteHeader(http.StatusNoContent)
	}
}

// RemoveComputer does so for an administrator, with a machine that is gone for good:
//
//	POST /api/v1/admin/providers/{id}/removal
//	-> 204, also if it is removed already
//
// Who did it stands in the log of the administrators (Acts). Its owner can add the machine again.
func (a *API) RemoveComputer(w http.ResponseWriter, r *http.Request) {
	if !mustAdmin(w, r) {
		return
	}
	machine, ok := parseUUIDParam(w, chi.URLParam(r, "id"), "id")
	if !ok {
		return
	}
	// providers-svc removes a machine for its owner, so it is asked first who that is.
	path := "/internal/v1/providers/" + machine.String()
	resp, err := callService(r.Context(), a.Clients.ProvidersRaw, http.MethodGet, path+"/build-trust", nil)
	if err != nil {
		writeFault(w, r, err)
		return
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
		return
	}
	var it struct {
		Owner string `json:"owner_user_id"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&it); err != nil {
		writeFault(w, r, fmt.Errorf("whose machine it is: %w", err))
		return
	}
	if a.changed(w, r, a.Clients.ProvidersRaw, path+"/removal", map[string]any{"by": it.Owner}) {
		a.endWhatRuns(r, machine.String())
		w.WriteHeader(http.StatusNoContent)
	}
}

// endWhatRuns ends the work on a machine that was removed. If the call fails, the next poll of the machine does it.
func (a *API) endWhatRuns(r *http.Request, id string) {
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
}

// OtherComputer is the no to that question, so the page does not ask again:
//
//	POST /api/v1/provide/machines/{id}/other-computer
//	-> 204, also if nobody asks
func (a *API) OtherComputer(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.changeOwnMachine(w, r, a.Clients.ProvidersRaw, "/other-computer", map[string]any{}); ok {
		w.WriteHeader(http.StatusNoContent)
	}
}

// changeOwnMachine sends what a person wants of the machine in the path to the service that keeps
// it, which holds "by" against its owner. Unless that has worked it answers the request itself.
func (a *API) changeOwnMachine(w http.ResponseWriter, r *http.Request, to clients.IdentityRawForwarder, what string, body map[string]any) (id string, ok bool) {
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
	if !a.changed(w, r, to, "/internal/v1/providers/"+machine.String()+what, body) {
		return "", false
	}
	return machine.String(), true
}

// changed sends a change to the service that keeps it. Unless that has worked it answers the request itself.
func (a *API) changed(w http.ResponseWriter, r *http.Request, to clients.IdentityRawForwarder, path string, body any) bool {
	resp, err := callService(r.Context(), to, http.MethodPost, path, body)
	if err != nil {
		writeFault(w, r, err)
		return false
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusNoContent {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
		return false
	}
	return true
}

// macSays is what a Mac said about builds and phones when it last asked for some.
type macSays struct {
	// CannotBuild is empty when it can take one now. "preparing: " comes first when that passes
	// by itself, for example while it makes its image.
	CannotBuild string `json:"cannot_build"`
	// CannotFetch says why it cannot get another image than it has.
	CannotFetch string `json:"cannot_fetch,omitempty"`
	// Renews: its owner has changed what it does, and it takes that over when nothing runs there.
	Renews bool `json:"renews,omitempty"`
	// Hears: he can switch that off here. Not for an older program, nor for a Mac that he has set
	// up by hand to build without a virtual machine.
	Hears bool `json:"hears,omitempty"`
}

// macsOf asks workloads-svc what the Macs of an owner say, by their id. It returns nil when it
// does not answer: the page says the rest without it.
func (a *API) macsOf(ctx context.Context, owner string) map[string]macSays {
	var out struct {
		Macs []struct {
			ProviderID string `json:"provider_id"`
			macSays
		} `json:"macs"`
	}
	if err := askService(ctx, a.Clients.WorkloadsRaw, "/internal/v1/macs?owner="+url.QueryEscape(owner), &out); err != nil {
		a.Logger.WarnContext(ctx, "not known what the Macs of an owner say", slog.String("error", err.Error()))
		return nil
	}
	macs := make(map[string]macSays, len(out.Macs))
	for _, m := range out.Macs {
		macs[m.ProviderID] = m.macSays
	}
	return macs
}

// running is a build, a phone or a program that runs on a computer now. build-gateway counts it as it
// charges it. Its owner reads neither who ordered it nor what it is, so nothing else is passed on.
type running struct {
	BuildID    string `json:"build_id"`
	ProviderID string `json:"provider_id"`
	Phone      bool   `json:"phone"`
	Program    bool   `json:"program,omitempty"`
	Minutes    int    `json:"minutes"`
	// Charged is what the customer pays for it so far, in the unit of the ledger.
	Charged string `json:"charged"`
	// Own: the owner ordered it himself and earns nothing.
	Own bool `json:"own"`
}

// runningOn asks build-gateway what runs on the machines of an owner. It returns nil when that does
// not answer, or is from before this question: the page says the rest without it.
func (a *API) runningOn(ctx context.Context, owner string, machines []*providersv1.Provider) []running {
	ids := url.Values{}
	for _, m := range machines {
		ids.Add("provider", m.GetId().GetValue())
	}
	out := struct {
		Running []running `json:"running"`
	}{}
	if err := askService(ctx, a.Clients.BuildsRaw, "/internal/v1/owners/"+url.PathEscape(owner)+"/running?"+ids.Encode(), &out); err != nil {
		a.Logger.WarnContext(ctx, "not known what runs on the Macs of an owner", slog.String("error", err.Error()))
		return nil
	}
	return out.Running
}

// askService reads the JSON of an internal route that a page can do without, so it waits two seconds
// at most.
func askService(ctx context.Context, to clients.IdentityRawForwarder, path string, out any) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	resp, err := callService(ctx, to, http.MethodGet, path, nil)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("the service answered %s", resp.Status)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(out)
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
