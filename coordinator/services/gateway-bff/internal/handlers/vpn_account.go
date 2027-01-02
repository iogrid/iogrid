package handlers

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	commonv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/common/v1"
	identityv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/identity/v1"
	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/auth"
	"github.com/iogrid/iogrid/coordinator/shared/fault"
)

// The devices that somebody has signed in, and the balance that all of them pay from
// (docs/contracts/account-app-v1.md). A device is a key of the scope vpn in the person's own workspace, and that is all
// that vpn-svc and billing-svc know of it.
//
//	POST   /api/v1/vpn/devices       {"name"}: 201 {"id","name","created_at","key","customer_id"}, the key this once
//	GET    /api/v1/vpn/devices       {"devices":[{"id","name","created_at"}]}
//	DELETE /api/v1/vpn/devices/{id}  204: its VPN goes off within about a minute
//	GET    /api/v1/vpn/balance       {"available","price_per_gb","gift"}, and "frozen" when we have stopped the account

const scopeVPN = "vpn"

// vpnDevice is a device as its owner sees it.
type vpnDevice struct {
	ID        uuid.UUID `json:"id"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"created_at"`
}

// vpnPurse is what an app shows of the balance. Amounts are text, in thousand-millionths of a GRID.
type vpnPurse struct {
	Available  string `json:"available"`
	PricePerGB string `json:"price_per_gb"`
	Gift       string `json:"gift"`
	Frozen     bool   `json:"frozen,omitempty"`
}

// MountVPNAccount adds the calls of an app in which somebody is signed in. often bounds how many keys one person makes.
func (a *API) MountVPNAccount(r chi.Router, often func(http.Handler) http.Handler) {
	r.With(often).Post("/devices", a.addVPNKey)
	r.Get("/devices", a.vpnKeys)
	r.Delete("/devices/{id}", a.endVPNKey)
	r.Get("/balance", a.vpnBalance)
}

func (a *API) addVPNKey(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name string `json:"name"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeFailure(w, r, http.StatusBadRequest, "invalid_argument", err)
		return
	}
	name := strings.TrimSpace(body.Name)
	if n := utf8.RuneCountInString(name); n < 1 || n > 60 || strings.ContainsFunc(name, unicode.IsControl) {
		writeError(w, http.StatusBadRequest, "invalid_argument", "A device has a name of 1 to 60 characters, in one line.")
		return
	}
	person, workspace, ok := a.vpnPayer(w, r)
	if !ok {
		return
	}
	if workspace == uuid.Nil {
		writeNoPayer(w)
		return
	}
	k, err := a.APIKeyStore.Create(r.Context(), workspace, person, NewKey{Label: name, Scope: scopeVPN})
	if err != nil {
		writeFault(w, r, err)
		return
	}
	if err := a.noteKey(r.Context(), madeKey{k.ID, workspace}, person); err != nil {
		writeTold(w, r, err)
		return
	}
	// The device has its key either way: whoever looks at the balance asks for the gift again.
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	if _, err := a.startVPN(ctx, person, workspace); err != nil {
		a.Logger.WarnContext(r.Context(), "a new device did not hear about the gift", slog.String("error", err.Error()))
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusCreated, struct {
		vpnDevice
		Key      string    `json:"key"`
		Customer uuid.UUID `json:"customer_id"`
	}{vpnDevice{k.ID, k.Label, k.CreatedAt}, k.Plaintext, workspace})
}

func (a *API) vpnKeys(w http.ResponseWriter, r *http.Request) {
	_, workspace, ok := a.vpnPayer(w, r)
	if !ok {
		return
	}
	devices, err := a.devicesOf(r.Context(), workspace)
	if err != nil {
		writeFault(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{"devices": devices})
}

func (a *API) endVPNKey(w http.ResponseWriter, r *http.Request) {
	id, ok := parseUUIDParam(w, chi.URLParam(r, "id"), "id")
	if !ok {
		return
	}
	_, workspace, ok := a.vpnPayer(w, r)
	if !ok {
		return
	}
	devices, err := a.devicesOf(r.Context(), workspace)
	if err != nil {
		writeFault(w, r, err)
		return
	}
	err = ErrAPIKeyNotFound
	if slices.ContainsFunc(devices, func(d vpnDevice) bool { return d.ID == id }) {
		err = a.APIKeyStore.End(r.Context(), id)
	}
	switch {
	case errors.Is(err, ErrAPIKeyNotFound):
		writeError(w, http.StatusNotFound, "not_found", "You have no such device, or it was signed out before.")
	case err != nil:
		writeFault(w, r, err)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

func (a *API) vpnBalance(w http.ResponseWriter, r *http.Request) {
	person, workspace, ok := a.vpnPayer(w, r)
	if !ok {
		return
	}
	if workspace == uuid.Nil {
		writeNoPayer(w)
		return
	}
	purse, err := a.startVPN(r.Context(), person, workspace)
	if err != nil {
		writeTold(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, purse)
}

// startVPN asks billing-svc for the gift of a person, which comes once however often it is asked for, and for the
// balance with it.
func (a *API) startVPN(ctx context.Context, person, workspace uuid.UUID) (vpnPurse, error) {
	var is vpnPurse
	err := tell(ctx, "billing-svc", a.Clients.BillingRaw, http.MethodPost, "/v1/credit/vpn-start",
		map[string]uuid.UUID{"workspace_id": workspace, "person": person}, &is)
	return is, err
}

// devicesOf lists the devices of a workspace, and none where there is no workspace.
func (a *API) devicesOf(ctx context.Context, workspace uuid.UUID) ([]vpnDevice, error) {
	devices := []vpnDevice{}
	if workspace == uuid.Nil {
		return devices, nil
	}
	keys, err := a.APIKeyStore.List(ctx, workspace)
	if err != nil {
		return nil, err
	}
	for _, k := range keys {
		if k.Scope == scopeVPN {
			devices = append(devices, vpnDevice{k.ID, k.Label, k.CreatedAt})
		}
	}
	return devices, nil
}

// vpnPayer names the person of the session and the workspace that their VPN is paid from: the oldest of their own, where
// what they earn goes too. It is uuid.Nil for somebody who owns none. It is never one of somebody else, in which they
// only work.
func (a *API) vpnPayer(w http.ResponseWriter, r *http.Request) (person, workspace uuid.UUID, ok bool) {
	claims, ok := auth.FromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthenticated", "valid Bearer token required")
		return uuid.Nil, uuid.Nil, false
	}
	if a.Workspaces == nil {
		writeFault(w, r, fault.Away("identity-svc is not configured"))
		return uuid.Nil, uuid.Nil, false
	}
	const most = 100 // of identity-svc, which begins with the newest
	all, err := a.Workspaces.ListWorkspaces(r.Context(), &identityv1.ListWorkspacesRequest{Page: &commonv1.PageRequest{PageSize: most}})
	if err != nil {
		writeUpstreamError(w, r, err)
		return uuid.Nil, uuid.Nil, false
	}
	if len(all.GetWorkspaces()) >= most {
		writeFault(w, r, errors.New("somebody is in more workspaces than identity-svc lists, so nobody knows which one is the oldest"))
		return uuid.Nil, uuid.Nil, false
	}
	person = claims.UserID()
	own := slices.DeleteFunc(slices.Clone(all.GetWorkspaces()), func(one *identityv1.Workspace) bool {
		return one.GetOwnerUserId().GetValue() != person.String()
	})
	if len(own) == 0 {
		return person, uuid.Nil, true
	}
	first := slices.MinFunc(own, func(x, y *identityv1.Workspace) int {
		return cmp.Or(x.GetCreatedAt().AsTime().Compare(y.GetCreatedAt().AsTime()), cmp.Compare(x.GetId().GetValue(), y.GetId().GetValue()))
	})
	if workspace, err = uuid.Parse(first.GetId().GetValue()); err != nil {
		writeFault(w, r, err)
		return uuid.Nil, uuid.Nil, false
	}
	return person, workspace, true
}

func writeNoPayer(w http.ResponseWriter) {
	writeError(w, http.StatusConflict, "no_workspace", "The VPN is paid from a workspace of your own, and you have none. Make one on iogrid.org, then try again.")
}
