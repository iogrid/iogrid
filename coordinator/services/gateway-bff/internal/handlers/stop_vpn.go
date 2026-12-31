package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	identityv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/identity/v1"
	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/auth"
)

// vpnStop is where vpn-svc says whether the VPN of a customer is stopped.
const vpnStop = "/v1/vpn/operator/stops/"

// StopVPN stops the VPN of one customer for an administrator, lifts that again, or says how it stands. His open connections
// end within two minutes, he gets no new one, and he reads the reason in the app and on the website:
//
//	GET /api/v1/admin/vpn/customers/{id}/stop
//	-> 200 {"stopped", "reason", "stopped_at", "stopped_by", "earlier": [{the same, "ended_at", "ended_by"}]}
//	PUT /api/v1/admin/vpn/customers/{id}/stop {"stopped": true, "reason": "..."}
//	-> 200 {"stopped": true, "before": false}; {"stopped": false} lifts it and needs no reason
//
// The VPN knows a customer by a workspace, an account, or the number of a phone without one: {id} is what it goes by.
func (a *API) StopVPN(w http.ResponseWriter, r *http.Request) {
	if !mustAdmin(w, r) {
		return
	}
	id, ok := parseUUIDParam(w, chi.URLParam(r, "id"), "id")
	if !ok {
		return
	}
	if a.Clients == nil || a.VPNSvcBaseURL == "" || !ready(a.at(a.VPNSvcBaseURL)) {
		writeError(w, http.StatusServiceUnavailable, "vpn_unavailable", "vpn-svc is not configured")
		return
	}
	if r.Method != http.MethodPut {
		passOn(w, r, a.at(a.VPNSvcBaseURL), "vpn-svc", http.MethodGet, vpnStop+id.String(), nil, nil)
		return
	}
	var in struct {
		Stopped *bool  `json:"stopped"`
		Reason  string `json:"reason"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeFailure(w, r, http.StatusBadRequest, "bad_request", err)
		return
	}
	if in.Stopped == nil || *in.Stopped && strings.TrimSpace(in.Reason) == "" {
		writeError(w, http.StatusBadRequest, "bad_request", `"stopped" (true or false) is needed, and to stop also a "reason"`)
		return
	}
	who, _ := auth.FromContext(r.Context())
	raw, _ := json.Marshal(map[string]any{"stopped": *in.Stopped, "reason": in.Reason, "by": who.UserID().String()})
	passOn(w, r, a.at(a.VPNSvcBaseURL), "vpn-svc", http.MethodPut, vpnStop+id.String(), nil, bytes.NewReader(raw))
}

// vpnStopped is why we have stopped the VPN of a person, as their page shows it.
type vpnStopped struct {
	Reason string    `json:"reason"`
	At     time.Time `json:"stopped_at"`
}

// stoppedVPN looks whether the VPN of a person or of one of their own workspaces is stopped. A workspace of somebody else
// in which they work is not theirs, and why it was stopped is nothing that they read. When nobody says, the page has
// nothing about it: it is vpn-svc that refuses, not the page.
func (a *API) stoppedVPN(ctx context.Context, owner string) *vpnStopped {
	if a.Clients == nil || a.VPNSvcBaseURL == "" || !ready(a.at(a.VPNSvcBaseURL)) {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	customers := []string{owner}
	if a.Workspaces != nil {
		all, err := a.Workspaces.ListWorkspaces(ctx, &identityv1.ListWorkspacesRequest{})
		if err != nil {
			a.Logger.WarnContext(ctx, "the page of the VPN does not know the workspaces of a person", slog.String("err", err.Error()))
		}
		for _, one := range all.GetWorkspaces() {
			if one.GetOwnerUserId().GetValue() == owner {
				customers = append(customers, one.GetId().GetValue())
			}
		}
	}
	for _, customer := range customers {
		var is struct {
			Stopped bool `json:"stopped"`
			vpnStopped
		}
		if err := askService(ctx, a.at(a.VPNSvcBaseURL), vpnStop+customer, &is); err != nil {
			a.Logger.WarnContext(ctx, "the page of the VPN does not know whether it is stopped", slog.String("err", err.Error()))
			return nil
		}
		if is.Stopped {
			return &is.vpnStopped
		}
	}
	return nil
}
