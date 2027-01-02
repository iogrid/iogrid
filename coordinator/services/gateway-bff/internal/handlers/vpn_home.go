package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	commonv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/common/v1"
	providersv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/providers/v1"
	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/clients"
)

// The VPN through a person's own computer at home (docs/adr/0020). program-gateway has the devices and their
// passes, and decides; here it becomes known who asks.
//
//	GET    /api/v1/vpn/home               what the page shows
//	POST   /api/v1/vpn/home/devices       {"computer": "...", "name": "..."} -> 201 with the settings file, once
//	DELETE /api/v1/vpn/home/devices/{id}  204
//
// The file has a credential. It stands in that one answer, and in no address, no log and no cache.

// MountVPNHome puts them under /api/v1/vpn.
func (a *API) MountVPNHome(r chi.Router) {
	const home = "/home"
	r.Get(home, a.vpnHome)
	r.Post(home+"/devices", a.addVPNDevice)
	r.Delete(home+"/devices/{id}", a.endVPNDevice)
	r.Get("/own", a.vpnOwn)
	r.Post("/own/codes", a.newVPNCode)
	r.Delete("/own/devices/{id}", a.endVPNOwn)
	r.Get("/shares", a.vpnShares)
	r.Delete("/shares/{id}", a.endVPNShare)
}

// givesInternet: one that was added for other work never gives its internet away, so the page must not ask its owner
// for a yes.
func givesInternet(m *providersv1.Provider) bool {
	only := m.GetOnlyKinds()
	return only == nil || slices.Contains(only.GetKinds(), commonv1.WorkloadType_WORKLOAD_TYPE_BANDWIDTH) &&
		slices.Contains(only.GetKinds(), commonv1.WorkloadType_WORKLOAD_TYPE_PROGRAM)
}

// vpnComputer is one of the person's computers for the page.
type vpnComputer struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// System is mac, windows or linux; empty where nobody knows it.
	System string `json:"system"`
	// There: it has reported in within the last minutes.
	There bool `json:"there"`
	// Yes: its owner has said yes at it, and it lets a device out now.
	Yes bool `json:"yes"`
	// Offered: not in a country that forbids it. False as well where nobody knows the country. This is for the
	// words of the page: program-gateway looks by itself, also while a device is out.
	Offered bool `json:"offered"`
}

func (a *API) vpnHome(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	owner, ok := vpnCaller(w, r)
	if !ok {
		return
	}
	stopped := a.stoppedVPN(r.Context(), owner)
	if a.noVPN() {
		writeJSON(w, http.StatusOK, map[string]any{"on": false, "stopped": stopped})
		return
	}
	machines, ok := a.listOwnedProviders(w, r, owner)
	if !ok {
		return
	}
	query := url.Values{}
	for _, m := range machines {
		query.Add("computer", m.GetId().GetValue())
	}
	var is struct {
		On           bool            `json:"on"`
		NotOfferedIn []string        `json:"not_offered_in"`
		GBADay       int64           `json:"gb_a_day"`
		Lines        []string        `json:"lines"`
		Devices      json.RawMessage `json:"devices"`
	}
	if err := askService(r.Context(), a.Clients.ProgramsRaw, vpnPath(owner, "?"+query.Encode()), &is); err != nil {
		writeFault(w, r, err)
		return
	}
	computers := make([]vpnComputer, 0, len(machines))
	for _, m := range machines {
		if !givesInternet(m) {
			continue
		}
		id, country := m.GetId().GetValue(), countryOf(m)
		computers = append(computers, vpnComputer{
			ID: id, Name: vpnNameOf(m), System: vpnSystems[m.GetHostInfo().GetPlatform()], Yes: slices.Contains(is.Lines, id),
			There:   time.Since(m.GetLastSeenAt().AsTime()) < silentAfter,
			Offered: country != "" && !slices.Contains(is.NotOfferedIn, country),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"on": is.On, "not_offered_in": is.NotOfferedIn, "gb_a_day": is.GBADay, "computers": computers, "devices": is.Devices,
		"stopped": stopped,
	})
}

func (a *API) addVPNDevice(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	owner, ok := a.vpnChange(w, r)
	if !ok {
		return
	}
	var in struct {
		Computer string `json:"computer"`
		Name     string `json:"name"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeFailure(w, r, http.StatusBadRequest, "bad_request", err)
		return
	}
	id, ok := parseUUIDParam(w, in.Computer, "computer")
	if !ok {
		return
	}
	machines, ok := a.listOwnedProviders(w, r, owner)
	if !ok {
		return
	}
	at := slices.IndexFunc(machines, func(m *providersv1.Provider) bool { return m.GetId().GetValue() == id.String() })
	if at < 0 {
		writeError(w, http.StatusNotFound, "not_found", "there is no such computer in your account")
		return
	}
	a.passOnVPN(w, r, http.MethodPost, vpnPath(owner, "/devices"), map[string]string{
		"computer": id.String(), "computer_name": vpnNameOf(machines[at]), "name": in.Name,
	})
}

func (a *API) endVPNDevice(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	owner, ok := a.vpnChange(w, r)
	if !ok {
		return
	}
	id, ok := parseUUIDParam(w, chi.URLParam(r, "id"), "id")
	if !ok {
		return
	}
	a.passOnVPN(w, r, http.MethodDelete, vpnPath(owner, "/devices/"+id.String()), nil)
}

// passOnVPN gives the answer of program-gateway as it is.
func (a *API) passOnVPN(w http.ResponseWriter, r *http.Request, method, path string, body any) {
	resp, err := callService(r.Context(), a.Clients.ProgramsRaw, method, path, body)
	if err == nil && (resp.StatusCode == http.StatusUnauthorized || resp.StatusCode >= 500 && resp.StatusCode != http.StatusServiceUnavailable) {
		_ = resp.Body.Close()
		err = fmt.Errorf("program-gateway answered %s", resp.Status)
	}
	if err != nil {
		writeFault(w, r, err)
		return
	}
	defer func() { _ = resp.Body.Close() }()
	for _, name := range []string{"Content-Type", "Content-Disposition"} {
		if v := resp.Header.Get(name); v != "" {
			w.Header().Set(name, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}

// endVPN ends all devices of a person who leaves, on both ways: through our server at program-gateway, and directly at
// vpn-svc (docs/contracts/vpn-way-v1.md). Both take it also while their way is switched off, and more than once.
func (a *API) endVPN(ctx context.Context, owner string) error {
	direct := a.Clients.ProgramsRaw
	direct.BaseURL = a.VPNSvcBaseURL
	ways := []struct {
		at   clients.IdentityRawForwarder
		path string
	}{
		{a.Clients.ProgramsRaw, vpnPath(owner, "")},
		{direct, accountPath(owner, "")},
	}
	var failed error
	for _, way := range ways {
		if way.at.BaseURL == "" {
			continue // this installation has no such service
		}
		failed = errors.Join(failed, retry(ctx, func() error {
			resp, err := callService(ctx, way.at, http.MethodDelete, way.path, nil)
			if err != nil {
				return err
			}
			defer func() { _ = resp.Body.Close() }()
			if resp.StatusCode != http.StatusNoContent {
				return fmt.Errorf("%s answered %s", way.path, resp.Status)
			}
			return nil
		}))
	}
	return failed
}

// retry tries it three times.
func retry(ctx context.Context, try func() error) error {
	var err error
	for i := range 3 {
		if err = try(); err == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(time.Duration(i+1) * 200 * time.Millisecond):
		}
	}
	return err
}

func vpnCaller(w http.ResponseWriter, r *http.Request) (string, bool) {
	claims, ok := auth.FromContext(r.Context())
	// A login whose subject is no person would be the account of nobody, which all such logins would share.
	if !ok || claims.UserID() == uuid.Nil {
		writeError(w, http.StatusUnauthorized, "unauthenticated", "valid Bearer token required")
		return "", false
	}
	return claims.UserID().String(), true
}

// noVPN: this installation has no program-gateway.
func (a *API) noVPN() bool { return a.Clients.ProgramsRaw.BaseURL == "" }

func (a *API) vpnChange(w http.ResponseWriter, r *http.Request) (string, bool) {
	owner, ok := vpnCaller(w, r)
	if ok && a.noVPN() {
		writeError(w, http.StatusServiceUnavailable, "vpn_off", "the VPN through a person's own home is not open here")
		return "", false
	}
	return owner, ok
}

func vpnPath(owner, rest string) string {
	return "/internal/v1/owners/" + url.PathEscape(owner) + "/vpn" + rest
}

// silentAfter is when the website calls a computer silent (web/src/lib/machine.ts).
const silentAfter = 5 * time.Minute

var vpnSystems = map[providersv1.Platform]string{
	providersv1.Platform_PLATFORM_MACOS:   "mac",
	providersv1.Platform_PLATFORM_WINDOWS: "windows",
	providersv1.Platform_PLATFORM_LINUX:   "linux",
}

func countryOf(m *providersv1.Provider) string {
	return m.GetNetworkInfo().GetInferredRegion().GetCountryCode()
}

func vpnNameOf(m *providersv1.Provider) string {
	if name := m.GetDisplayName(); name != "" {
		return name
	}
	return "Your computer"
}
