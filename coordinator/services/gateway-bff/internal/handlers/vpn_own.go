package handlers

import (
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/auth"
	"github.com/iogrid/iogrid/coordinator/shared/fault"
)

// The ioGrid app of a phone through its owner's own computer at home, straight to it (docs/adr/0024). vpn-svc has the
// devices and brings the two together (docs/contracts/vpn-way-v1.md); here it becomes known who asks.
//
//	GET    /api/v1/vpn/own               {"on","computers","devices","not_offered_in"}
//	POST   /api/v1/vpn/own/codes         201 {"code","expires_at"}: the next phone joins with it, once. The one before is over.
//	                                     403 sign_in_again when the sign-in is not of the last minutes
//	DELETE /api/v1/vpn/own/devices/{id}  204
//
// Whoever has the code goes out through this home. It stands in that one answer, and in no address, no log and no cache.

func (a *API) vpnOwn(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	owner, ok := vpnCaller(w, r)
	if !ok {
		return
	}
	var is struct {
		// Homes are the computers that are here and whose owner has said yes at them.
		Homes []struct {
			ID string `json:"id"`
		} `json:"homes"`
		NotOfferedIn []string        `json:"not_offered_in"`
		Devices      json.RawMessage `json:"devices"`
	}
	on, err := a.askVPN(r.Context(), owner, "/devices", &is)
	if err != nil {
		writeFault(w, r, err)
		return
	}
	if !on {
		writeJSON(w, http.StatusOK, map[string]any{"on": false})
		return
	}
	machines, ok := a.listOwnedProviders(w, r, owner)
	if !ok {
		return
	}
	computers := []vpnComputer{}
	for _, m := range machines {
		if !givesInternet(m) {
			continue
		}
		c := vpnComputer{ID: m.GetId().GetValue(), Name: vpnNameOf(m), System: vpnSystems[m.GetHostInfo().GetPlatform()]}
		for _, home := range is.Homes {
			c.Yes = c.Yes || home.ID == c.ID
		}
		c.There = c.Yes || time.Since(m.GetLastSeenAt().AsTime()) < silentAfter
		country := countryOf(m)
		c.Offered = country != "" && !slices.Contains(is.NotOfferedIn, country)
		computers = append(computers, c)
	}
	writeJSON(w, http.StatusOK, map[string]any{"on": true, "computers": computers, "devices": is.Devices, "not_offered_in": is.NotOfferedIn})
}

// newVPNCode wants a sign-in of the last minutes: a device that has joined stays, so a minute at somebody's open browser
// must not be enough for one.
func (a *API) newVPNCode(w http.ResponseWriter, r *http.Request) {
	if claims, ok := auth.FromContext(r.Context()); ok && !claims.SignedInNow(time.Now()) {
		w.Header().Set("Cache-Control", "no-store")
		writeError(w, http.StatusForbidden, "sign_in_again",
			"Sign in again first, with the mail that we send you: whoever has the code goes into the internet through your home, so it is there only in the first five minutes after that.")
		return
	}
	a.changeOwn(w, r, http.MethodPost, "/device-codes", http.StatusCreated)
}

func (a *API) endVPNOwn(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	id, ok := parseUUIDParam(w, chi.URLParam(r, "id"), "id")
	if ok {
		a.changeOwn(w, r, http.MethodDelete, "/devices/"+id.String(), http.StatusNoContent)
	}
}

// changeOwn passes it on, and the answer back when it is the one that means done.
func (a *API) changeOwn(w http.ResponseWriter, r *http.Request, method, rest string, done int) {
	w.Header().Set("Cache-Control", "no-store")
	owner, ok := vpnCaller(w, r)
	if !ok {
		return
	}
	if a.VPNSvcBaseURL == "" {
		writeError(w, http.StatusNotFound, "not_found", "the way through one's own home is not open here")
		return
	}
	resp, err := callService(r.Context(), a.at(a.VPNSvcBaseURL), method, accountPath(owner, rest), nil)
	if err != nil {
		writeFault(w, r, err)
		return
	}
	defer func() { _ = resp.Body.Close() }()
	switch resp.StatusCode {
	case done:
		if done != http.StatusNoContent {
			w.Header().Set("Content-Type", "application/json")
		}
		w.WriteHeader(done)
		_, _ = io.Copy(w, io.LimitReader(resp.Body, 1<<16))
	case http.StatusNotFound:
		writeError(w, http.StatusNotFound, "not_found", "there is no such device in your account")
	default:
		writeFault(w, r, fault.Away("vpn-svc answered "+resp.Status))
	}
}
