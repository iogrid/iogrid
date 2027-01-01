package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/auth"
)

// Somebody has told us that ioGrid was misused, and one of us has read their mail:
//
//	GET  /api/v1/admin/misuse[?open=yes|&before=]                 all reports, without the words and the exit of any
//	POST /api/v1/admin/misuse                                     201 {"id"}
//	     {"arrived":"2026-12-31", "happened":"<time>", "address":"203.0.113.9", "port":443, "order":"<id>", "mail":"…", "says":"…"}
//	GET  /api/v1/admin/misuse/{id}                                one, with its steps
//	GET  /api/v1/admin/misuse/{id}/exit                           200 misuseExit: which computer that was, and who used it
//	POST /api/v1/admin/misuse/{id}/computers/{machine}/stop       204 {"reason"}, which its owner reads; 409 has_ended
//	POST /api/v1/admin/misuse/{id}/customers/{workspace}/stop     204 {"reason"}: the balance
//	POST /api/v1/admin/misuse/{id}/vpn/{customer}/stop            204 {"reason"}, which the customer reads
//	POST /api/v1/admin/misuse/{id}/end                            204 {"how":"answered|nothing", "reason"}; 409 has_ended
//	POST /api/v1/admin/misuse/{id}/forget                         204 who told us is not in it any more
//
// The register is in identity-svc. A computer is stopped as StopComputer does it, a balance as /credit/accounts/{id}/freeze and
// a VPN as StopVPN; there is no other way to stop any of them. Each can be done twice, so when the register did not take the
// step the same call makes up for it.

const (
	// aroundIt is how far from the time of a report we look: people say about when it was.
	aroundIt = time.Hour
	// exitKept is how long vpn-svc knows whose a connection was, and providers-svc an address that a computer had.
	exitKept = 30 * 24 * time.Hour
	// exitsMost is how many computers with the same address are looked at. A home has one address for all of its computers.
	exitsMost = 10
	// reasonMost is what providers-svc shows an owner.
	reasonMost = 300
)

// misuseReport is a report as far as this service needs it.
type misuseReport struct {
	ID       uuid.UUID  `json:"id"`
	Happened time.Time  `json:"happened_at"`
	Address  string     `json:"address"`
	Order    *uuid.UUID `json:"order"`
	Ended    *time.Time `json:"ended_at"`
}

// misuseExit is what we know about a report by ourselves.
type misuseExit struct {
	From time.Time `json:"from"`
	To   time.Time `json:"to"`
	// Forgotten says that this is longer ago than we keep whose a connection was.
	Forgotten bool `json:"forgotten"`
	// Computers had the address of the report at that time. More says that there are others.
	Computers []exitComputer `json:"computers"`
	More      bool           `json:"more"`
	// ProxyUnsure says that some of this time is from before workloads-svc wrote down when a connection of the proxy
	// ended: whoever had one can be missing.
	ProxyUnsure bool `json:"proxy_unsure,omitempty"`
	// Order is the one that the report names, as workloads-svc shows it to an operator.
	Order json.RawMessage `json:"order,omitempty"`
}

type exitComputer struct {
	ID       uuid.UUID  `json:"provider_id"`
	Address  string     `json:"address"`
	Since    *time.Time `json:"since,omitempty"` // empty: since before we wrote it down
	Until    *time.Time `json:"until,omitempty"`
	LastSeen time.Time  `json:"last_seen"`
	Removed  bool       `json:"removed"`
	// Who went over it or had it do something at that time. More says that a list has only the newest.
	Connections []json.RawMessage `json:"connections"`
	Orders      []json.RawMessage `json:"orders"`
	More        bool              `json:"more"`
}

// aboutMisuse is the report of the path, and who asks. Without its {id} it is about all of them.
func (a *API) aboutMisuse(w http.ResponseWriter, r *http.Request) (one misuseReport, by string, ok bool) {
	if !mustAdmin(w, r) {
		return one, "", false
	}
	if a.Clients == nil || !ready(a.Clients.IdentityRaw) {
		writeError(w, http.StatusServiceUnavailable, "identity_svc_unavailable", "identity-svc is not configured")
		return one, "", false
	}
	who, _ := auth.FromContext(r.Context())
	by = who.UserID().String()
	raw := chi.URLParam(r, "id")
	if raw == "" {
		return one, by, true
	}
	id, ok := parseUUIDParam(w, raw, "id")
	if !ok {
		return one, by, false
	}
	if err := a.tellMisuse(r.Context(), http.MethodGet, "/"+id.String(), nil, &one); err != nil {
		writeTold(w, r, err)
		return one, by, false
	}
	return one, by, true
}

func (a *API) tellMisuse(ctx context.Context, method, what string, in, out any) error {
	return tell(ctx, "identity-svc", a.Clients.IdentityRaw, method, "/internal/v1/misuse"+what, in, out)
}

// NoteMisuse writes a report down.
func (a *API) NoteMisuse(w http.ResponseWriter, r *http.Request) {
	_, by, ok := a.aboutMisuse(w, r)
	if !ok {
		return
	}
	var in struct {
		Arrived  string     `json:"arrived"`
		Happened time.Time  `json:"happened"`
		Address  string     `json:"address,omitempty"`
		Port     int        `json:"port,omitempty"`
		Order    *uuid.UUID `json:"order,omitempty"`
		Mail     string     `json:"mail,omitempty"`
		Says     string     `json:"says"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeFailure(w, r, http.StatusBadRequest, "bad_request", err)
		return
	}
	var out json.RawMessage
	if err := a.tellMisuse(r.Context(), http.MethodPost, "", map[string]any{"arrived": in.Arrived, "happened": in.Happened, "address": in.Address,
		"port": in.Port, "order": in.Order, "mail": in.Mail, "says": in.Says, "by": by}, &out); err != nil {
		writeTold(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, out)
}

// OneMisuse shows a report.
func (a *API) OneMisuse(w http.ResponseWriter, r *http.Request) {
	if !mustAdmin(w, r) {
		return
	}
	if id, ok := parseUUIDParam(w, chi.URLParam(r, "id"), "id"); ok {
		a.OfIdentity("/internal/v1/misuse/"+id.String())(w, r)
	}
}

// MisuseExit finds the computer that had the exit of a report at that time, and who used it. A service that does not answer
// spoils the whole answer: a list that is not whole would point at somebody else.
func (a *API) MisuseExit(w http.ResponseWriter, r *http.Request) {
	one, _, ok := a.aboutMisuse(w, r)
	if !ok {
		return
	}
	out, err := a.exitOf(r.Context(), one)
	if err != nil {
		writeTold(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *API) exitOf(ctx context.Context, one misuseReport) (misuseExit, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	out := misuseExit{From: one.Happened.Add(-aroundIt).UTC(), To: one.Happened.Add(aroundIt).UTC(), Computers: []exitComputer{}}
	out.Forgotten = time.Since(out.From) > exitKept
	if one.Order != nil {
		var said struct {
			Orders []json.RawMessage `json:"orders"`
		}
		if err := tell(ctx, "workloads-svc", a.Clients.WorkloadsRaw, http.MethodGet, "/internal/v1/operator/orders?order="+one.Order.String(), nil, &said); err != nil {
			return out, err
		}
		if len(said.Orders) > 0 {
			out.Order = said.Orders[0]
		}
	}
	if one.Address == "" {
		return out, nil
	}
	var had struct {
		Computers []exitComputer `json:"computers"`
	}
	if err := tell(ctx, "providers-svc", a.Clients.ProvidersRaw, http.MethodPost, "/internal/v1/addresses",
		map[string]any{"address": one.Address, "from": out.From, "to": out.To}, &had); err != nil {
		return out, err
	}
	if out.More = len(had.Computers) > exitsMost; out.More {
		had.Computers = had.Computers[:exitsMost]
	}
	for _, c := range had.Computers {
		// Not its whole time: who used it before it had this address, or after, has nothing to do with the report.
		from, to := out.From, out.To
		if c.Since != nil && c.Since.After(from) {
			from = *c.Since
		}
		if c.Until != nil && c.Until.Before(to) {
			to = *c.Until
		}
		then := "?" + url.Values{"machine": {c.ID.String()}, "since": {from.Format(time.RFC3339Nano)}, "before": {to.Format(time.RFC3339Nano)}}.Encode()
		var vpn struct {
			Connections []json.RawMessage `json:"connections"`
			More        bool              `json:"more"`
		}
		if err := tell(ctx, "vpn-svc", a.at(a.VPNSvcBaseURL), http.MethodGet, "/v1/vpn/operator/connections"+then, nil, &vpn); err != nil {
			return out, err
		}
		var work struct {
			Orders     []json.RawMessage `json:"orders"`
			More       bool              `json:"more"`
			KnownSince *time.Time        `json:"connections_known_since"`
		}
		if err := tell(ctx, "workloads-svc", a.Clients.WorkloadsRaw, http.MethodGet, "/internal/v1/operator/orders"+then, nil, &work); err != nil {
			return out, err
		}
		if work.KnownSince == nil || work.KnownSince.After(from) {
			out.ProxyUnsure = true
		}
		c.Connections, c.Orders, c.More = append([]json.RawMessage{}, vpn.Connections...), append([]json.RawMessage{}, work.Orders...), vpn.More || work.More
		out.Computers = append(out.Computers, c)
	}
	return out, nil
}

// reasonOf reads the reason of a call.
func reasonOf(w http.ResponseWriter, r *http.Request) (string, bool) {
	var in struct {
		Reason string `json:"reason"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeFailure(w, r, http.StatusBadRequest, "bad_request", err)
		return "", false
	}
	if in.Reason = strings.TrimSpace(in.Reason); in.Reason == "" || utf8.RuneCountInString(in.Reason) > reasonMost {
		writeError(w, http.StatusBadRequest, "bad_request", `a "reason" of up to 300 letters is needed`)
		return "", false
	}
	return in.Reason, true
}

// stopFor stops somebody because of a report, and writes the step into it.
func (a *API) stopFor(param, step string, stop func(ctx context.Context, id, by, reason string) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		one, by, ok := a.aboutMisuse(w, r)
		if !ok {
			return
		}
		id, ok := parseUUIDParam(w, chi.URLParam(r, param), param)
		if !ok {
			return
		}
		reason, ok := reasonOf(w, r)
		if !ok {
			return
		}
		if one.Ended != nil {
			writeError(w, http.StatusConflict, "has_ended", "this report has ended")
			return
		}
		if err := stop(r.Context(), id.String(), by, reason); err != nil {
			writeTold(w, r, err)
			return
		}
		if err := a.tellMisuse(r.Context(), http.MethodPost, "/"+one.ID.String()+"/steps",
			map[string]string{step: id.String(), "note": reason, "by": by}, nil); err != nil {
			writeTold(w, r, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

// StopComputerFor lets the computer of a report get nothing new.
func (a *API) StopComputerFor() http.HandlerFunc {
	return a.stopFor("machine", "machine", func(ctx context.Context, id, by, reason string) error {
		return tell(ctx, "providers-svc", a.Clients.ProvidersRaw, http.MethodPut, "/internal/v1/providers/"+id+"/stop",
			map[string]any{"stopped": true, "reason": reason, "by": by}, nil)
	})
}

// StopCustomerFor stops the balance of the customer of a report.
func (a *API) StopCustomerFor() http.HandlerFunc {
	return a.stopFor("workspace", "customer", func(ctx context.Context, id, by, reason string) error {
		return tell(ctx, "billing-svc", a.Clients.BillingRaw, http.MethodPost, "/v1/credit/accounts/"+id+"/freeze",
			map[string]any{"frozen": true, "reason": reason, "by": by}, nil)
	})
}

// StopVPNFor stops the VPN of the customer of a report.
func (a *API) StopVPNFor() http.HandlerFunc {
	return a.stopFor("customer", "vpn", func(ctx context.Context, id, by, reason string) error {
		return tell(ctx, "vpn-svc", a.at(a.VPNSvcBaseURL), http.MethodPut, vpnStop+id, map[string]any{"stopped": true, "reason": reason, "by": by}, nil)
	})
}

// EndMisuse ends a report.
func (a *API) EndMisuse(w http.ResponseWriter, r *http.Request) {
	one, by, ok := a.aboutMisuse(w, r)
	if !ok {
		return
	}
	var in struct {
		How    string `json:"how"`
		Reason string `json:"reason"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeFailure(w, r, http.StatusBadRequest, "bad_request", err)
		return
	}
	a.saidOfMisuse(w, r, one, "/end", map[string]string{"how": in.How, "note": in.Reason, "by": by})
}

// ForgetWhoTold takes who told us, and their words, out of a report.
func (a *API) ForgetWhoTold(w http.ResponseWriter, r *http.Request) {
	if one, by, ok := a.aboutMisuse(w, r); ok {
		a.saidOfMisuse(w, r, one, "/forget", map[string]string{"by": by})
	}
}

func (a *API) saidOfMisuse(w http.ResponseWriter, r *http.Request, one misuseReport, what string, in any) {
	if err := a.tellMisuse(r.Context(), http.MethodPost, "/"+one.ID.String()+what, in, nil); err != nil {
		writeTold(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
