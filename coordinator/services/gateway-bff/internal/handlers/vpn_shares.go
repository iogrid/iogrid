package handlers

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/shared/fault"
)

// "Share my internet" (docs/adr/0033): what the owner of a computer sees of it on the website, and the no from there.
// A yes is said at the computer alone, so there is no route for one.
//
//	GET    /api/v1/vpn/shares       {"on","computers","month"}
//	DELETE /api/v1/vpn/shares/{id}  204: this computer is there for nobody else any more

// vpnShares is what vpn-svc knows of an account (docs/contracts/vpn-way-v1.md, section 7).
type vpnShares struct {
	Homes []struct {
		ID     string `json:"id"`
		Takes  int    `json:"takes"`
		Guests int    `json:"guests"`
		Waits  string `json:"waits"`
	} `json:"homes"`
	NotOfferedIn []string `json:"not_offered_in"`
	Minutes      int      `json:"minutes"`
	NeedsMinutes int      `json:"needs_minutes"`
	Days         int      `json:"days"`
	Enough       bool     `json:"enough"`
}

// sharesComputer is one computer that can be shared. State is on, waits or off; off is also what nobody knows, of a
// computer that is not there.
type sharesComputer struct {
	ID      string `json:"id"`
	Offered bool   `json:"offered"`
	State   string `json:"state"`
	Waits   string `json:"waits,omitempty"`
	Takes   int    `json:"takes"`
	Guests  int    `json:"guests"`
}

// sharesOf asks vpn-svc; nil: homes are no places of the VPN here.
func (a *API) sharesOf(ctx context.Context, owner string) (*vpnShares, error) {
	is := new(vpnShares)
	if on, err := a.askVPN(ctx, owner, "/shared", is); err != nil || !on {
		return nil, err
	}
	return is, nil
}

// askVPN asks vpn-svc about an account. It is false where the service is missing or has this switched off.
func (a *API) askVPN(ctx context.Context, owner, rest string, out any) (bool, error) {
	if a.VPNSvcBaseURL == "" {
		return false, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	resp, err := callService(ctx, a.at(a.VPNSvcBaseURL), http.MethodGet, accountPath(owner, rest), nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = resp.Body.Close() }()
	switch resp.StatusCode {
	case http.StatusOK:
		return true, json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(out)
	case http.StatusNotFound:
		return false, nil
	}
	return false, fault.Away("vpn-svc answered " + resp.Status)
}

// monthForNothing: the home of this person has been a place of the VPN for long enough in the last days, so that a month
// of the VPN may cost nothing. While nobody knows, it costs what it costs.
func (a *API) monthForNothing(ctx context.Context, owner string) bool {
	is, err := a.sharesOf(ctx, owner)
	if err != nil {
		a.Logger.WarnContext(ctx, "whether a home is shared is not known: the month is not for nothing", slog.String("err", err.Error()))
	}
	return err == nil && is != nil && is.Enough
}

func accountPath(owner, rest string) string {
	return "/internal/v1/vpn/accounts/" + url.PathEscape(owner) + rest
}

func (a *API) vpnShares(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	owner, ok := vpnCaller(w, r)
	if !ok {
		return
	}
	is, err := a.sharesOf(r.Context(), owner)
	if err != nil {
		writeFault(w, r, err)
		return
	}
	if is == nil {
		writeJSON(w, http.StatusOK, map[string]any{"on": false})
		return
	}
	machines, ok := a.listOwnedProviders(w, r, owner)
	if !ok {
		return
	}
	computers := []sharesComputer{}
	for _, m := range machines {
		if !givesInternet(m) {
			continue
		}
		country := countryOf(m)
		c := sharesComputer{ID: m.GetId().GetValue(), State: "off", Offered: country != "" && !slices.Contains(is.NotOfferedIn, country)}
		for _, home := range is.Homes {
			if home.ID != c.ID {
				continue
			}
			c.Takes, c.Guests, c.Waits, c.State = home.Takes, home.Guests, home.Waits, "on"
			if home.Takes == 0 {
				c.State = "waits"
			}
		}
		computers = append(computers, c)
	}
	writeJSON(w, http.StatusOK, map[string]any{"on": true, "computers": computers, "month": map[string]any{
		"minutes": is.Minutes, "needs_minutes": is.NeedsMinutes, "days": is.Days, "enough": is.Enough,
	}})
}

func (a *API) endVPNShare(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	owner, ok := vpnCaller(w, r)
	if !ok {
		return
	}
	id, ok := parseUUIDParam(w, chi.URLParam(r, "id"), "id")
	if !ok {
		return
	}
	if a.VPNSvcBaseURL == "" {
		writeError(w, http.StatusNotFound, "not_found", "no computer is shared here")
		return
	}
	resp, err := callService(r.Context(), a.at(a.VPNSvcBaseURL), http.MethodDelete, accountPath(owner, "/homes/"+id.String()+"/guests"), nil)
	if err != nil {
		writeFault(w, r, err)
		return
	}
	defer func() { _ = resp.Body.Close() }()
	switch resp.StatusCode {
	case http.StatusNoContent:
		w.WriteHeader(http.StatusNoContent)
	case http.StatusNotFound:
		writeError(w, http.StatusNotFound, "not_found", "there is no such computer in your account")
	default:
		writeFault(w, r, fault.Away("vpn-svc answered "+resp.Status))
	}
}
