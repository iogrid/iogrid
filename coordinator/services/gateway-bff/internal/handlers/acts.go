package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/clients"
	"github.com/iogrid/iogrid/coordinator/shared/fault"
)

// oneLook is how long the same look of the same administrator counts as one: an open page asks again every few seconds.
const oneLook = time.Hour

// kept are the fields that a call of an administrator may have, and whether the log keeps the value. Of the others it
// says only that they were there: an address of a person or a sentence about him must not get in, it could never be taken
// out again. (Why something was done stands with the thing itself, at the service that did it.)
//
// A call with any other field is refused, so whoever adds one decides here what the log says about it.
var kept = map[string]bool{
	"id": true, "workspace_id": true, "amount": true, "frozen": true, "transaction": true, "looked": true, "sent_back": true,
	"transfers": true, "stopped": true, "sender": false, "reason": false, "by": false, // ledgerCall
	// BuildTrust; "stopped" and "reason" are of StopComputer too
	"trusted": true, "looked_at": true,
	"version": true, "way": true, "share": true, "machines": true, "every_system": true, "due": true, "now": true, "insist": true, "what": false, // Programs
	"mail": false, "wants": false, // Wishes, FindPerson
	"kind": true, "arrived": true, "gives_up": true, "how": true, // RequestsOf and what stands beside it
	"happened": true, "port": true, "order": true, "address": false, "says": false, // NoteMisuse: a home has the address
	"network": false, "for": true, "why": true, // Network: the address may be one of a home too
}

// plain is what a kept value or a part of a path looks like: a number, an id, a version, a time. No sentence, no address.
var (
	plain  = regexp.MustCompile(`^[A-Za-z0-9._:+-]{1,120}$`)
	partID = regexp.MustCompile(`^[0-9a-fA-F-]{1,36}$`)
)

const notKept = "(not kept)"

// Acts writes down what an administrator does, before it happens: every act, and every look but those at sums. What
// cannot be written down does not happen. The same look counts once an hour.
//
// It stands behind auth.RequireRole("ADMIN").
func (a *API) Acts() func(http.Handler) http.Handler {
	looks := looked{at: map[string]time.Time{}}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			who, ok := auth.FromContext(r.Context())
			if !ok {
				writeError(w, http.StatusUnauthorized, "unauthenticated", "valid Bearer token required")
				return
			}
			route, act, ids, err := actOf(r)
			if err != nil {
				writeError(w, http.StatusBadRequest, "bad_request", "invalid id")
				return
			}
			if route == "" { // there is no such call, so nothing happens
				next.ServeHTTP(w, r)
				return
			}
			by := who.UserID().String()
			isLook := r.Method == http.MethodGet || r.Method == http.MethodHead || route == listOfComputers
			if isLook && (sums[route] || looks.lately(by+" "+act, time.Now())) {
				next.ServeHTTP(w, r)
				return
			}
			said := map[string]any{}
			if !isLook {
				if said, err = saidIn(r); err != nil {
					writeFailure(w, r, http.StatusBadRequest, "bad_request", err)
					return
				}
			}
			// How the thing stands belongs to the log too. A look changes nothing.
			change := r.Method + " " + route
			before := a.stands(r.Context(), change, ids, said)
			id, err := a.beginAct(r.Context(), by, act, said, before)
			if err != nil {
				writeFault(w, r, fmt.Errorf("%s by %s could not be written down, so it was not done: %w", act, by, err))
				return
			}
			if isLook {
				looks.now(by+" "+act, time.Now())
			}
			out := middleware.NewWrapResponseWriter(w, r.ProtoMajor)
			ended := func(status int) {
				// The page may be closed by now. How it ended is written down all the same.
				ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 5*time.Second)
				defer cancel()
				var after map[string]any
				if before != nil && status < http.StatusBadRequest {
					after = a.stands(ctx, change, ids, said)
				}
				if err := a.endAct(ctx, id, status, after); err != nil {
					a.Logger.ErrorContext(ctx, "how an act ended could not be written down", slog.Int64("id", id),
						slog.Int("status", status), slog.String("err", err.Error()))
				}
			}
			defer func() {
				if fault := recover(); fault != nil {
					ended(http.StatusInternalServerError)
					panic(fault)
				}
				status := out.Status()
				if status == 0 {
					status = http.StatusOK
				}
				ended(status)
			}()
			next.ServeHTTP(out, r)
		})
	}
}

// OfIdentity shows a list that identity-svc keeps for the operators.
//
//	GET /api/v1/admin/acts[?before=<id>]                what they have done, the newest on top
//	GET /api/v1/admin/people/accounts[?before=<time>]   the customers, the newest on top
func (a *API) OfIdentity(path string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !mustAdmin(w, r) {
			return
		}
		if a.Clients == nil || !ready(a.Clients.IdentityRaw) {
			writeError(w, http.StatusServiceUnavailable, "identity_svc_unavailable", "identity-svc forwarder not configured")
			return
		}
		passOn(w, r, a.Clients.IdentityRaw, "identity-svc", http.MethodGet, path+asIs(r), nil, nil)
	}
}

// Computers names all computers, also those that their owners have removed. It passes the question on as it is.
//
//	POST /api/v1/admin/providers/list {"page": {"pageSize": 200}}
func (a *API) Computers(w http.ResponseWriter, r *http.Request) {
	if !mustAdmin(w, r) {
		return
	}
	if a.Clients == nil || !ready(a.Clients.ProvidersRaw) {
		writeError(w, http.StatusServiceUnavailable, "providers_svc_unavailable", "providers-svc is not configured")
		return
	}
	who, _ := auth.FromContext(r.Context())
	passOn(w, r, a.Clients.ProvidersRaw, "providers-svc", http.MethodPost, "/iogrid.providers.v1.ProviderRegistrationService/ListProviders",
		http.Header{auth.ServiceUserIDHeader: {who.UserID().String()}, auth.ServiceUserRolesHeader: {"ADMIN"}}, http.MaxBytesReader(w, r.Body, 1<<16))
}

// Network shows the VPN: which computers carry it, who uses it over which of them, and how much goes through.
//
//	GET /api/v1/admin/network                                                    computers and customers
//	GET /api/v1/admin/network/connections[?open=yes&customer=&machine=&before=]
//	GET /api/v1/admin/network/traffic[?days=]
//	GET /api/v1/admin/network/health                                             how many connections worked, and how fast
//	GET /api/v1/admin/network/used-up                                            the networks that very many new numbers came from, and those that are stopped
//	PUT /api/v1/admin/network/stops {"network", "stopped", "for", "why"}          no new free numbers from a network, or again (vpn-svc, MountNetworkStop)
func (a *API) Network(what string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !mustAdmin(w, r) {
			return
		}
		if a.Clients == nil || a.VPNSvcBaseURL == "" || !ready(a.at(a.VPNSvcBaseURL)) {
			writeError(w, http.StatusServiceUnavailable, "vpn_unavailable", "vpn-svc is not configured")
			return
		}
		passOn(w, r, a.at(a.VPNSvcBaseURL), "vpn-svc", r.Method, "/v1/vpn/operator/"+what+asIs(r), nil, r.Body)
	}
}

// Work shows everything that computers do for others besides the VPN.
//
//	GET /api/v1/admin/work/offers                                        what each computer does
//	GET /api/v1/admin/work/orders[?open=yes&customer=&machine=&before=]
//	GET /api/v1/admin/work/days[?days=]
//	GET /api/v1/admin/work/health                                        how many builds worked, and how fast
func (a *API) Work(what string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !mustAdmin(w, r) {
			return
		}
		if a.Clients == nil || !ready(a.Clients.WorkloadsRaw) {
			writeError(w, http.StatusServiceUnavailable, "workloads_unavailable", "workloads-svc is not configured")
			return
		}
		passOn(w, r, a.Clients.WorkloadsRaw, "workloads-svc", http.MethodGet, "/internal/v1/operator/"+what+asIs(r), nil, nil)
	}
}

// AIHealth shows how many calls for AI were answered, and how fast, against the goals.
//
//	GET /api/v1/admin/ai/health
func (a *API) AIHealth(w http.ResponseWriter, r *http.Request) {
	if !mustAdmin(w, r) {
		return
	}
	if a.Clients == nil || !ready(a.Clients.ProgramsRaw) {
		writeError(w, http.StatusServiceUnavailable, "programs_unavailable", "program-gateway is not configured")
		return
	}
	passOn(w, r, a.Clients.ProgramsRaw, "program-gateway", http.MethodGet, "/internal/v1/ai/health", nil, nil)
}

func ready(to clients.IdentityRawForwarder) bool {
	return to.BaseURL != "" && to.ServiceToken != "" && to.HTTPClient != nil
}

func asIs(r *http.Request) string {
	if q := r.URL.Query().Encode(); q != "" {
		return "?" + q
	}
	return ""
}

// actOf gives the route of a call below /api/v1, and its name for the log: "POST /credit/grants", with the person or the
// computer that a look is about. The name is made from the route and not from the path as it came. An id stands in it in
// one form only, whichever of its forms was asked with, and what cannot be an id is an error: the log would not say whom
// it was about, and two people would count as the same look.
func actOf(r *http.Request) (route, act string, ids map[string]string, err error) {
	here, found := chi.RouteContext(r.Context()), chi.NewRouteContext()
	if here == nil || here.Routes == nil || !here.Routes.Match(found, r.Method, r.URL.Path) {
		return "", "", nil, nil
	}
	ids = map[string]string{}
	route = strings.TrimPrefix(strings.TrimPrefix(found.RoutePattern(), "/api/v1"), "/admin")
	act = r.Method + " " + route
	for i, name := range found.URLParams.Keys {
		if name == "*" { // the rest of the path, for the router below; the pattern has it
			continue
		}
		value := found.URLParams.Values[i]
		if id, err := uuid.Parse(value); err == nil {
			value = id.String()
		} else if !partID.MatchString(value) {
			return "", "", nil, errors.New("invalid id")
		}
		ids[name] = value
		act = strings.Replace(act, "{"+name+"}", value, 1)
	}
	for _, name := range []string{"customer", "machine"} {
		if id, err := uuid.Parse(r.URL.Query().Get(name)); err == nil {
			act += " " + name + "=" + id.String()
		}
	}
	return route, act, ids, nil
}

// listOfComputers is asked with POST and changes nothing (Computers).
const listOfComputers = "/providers/list"

// sums are the looks that tell about nobody in particular, and the alarms, which have to be there also when the log is
// not. A look at anything else is written down, also at what comes later.
var sums = map[string]bool{"/alarms": true, "/network/traffic": true, "/network/health": true, "/work/days": true, "/work/health": true, "/ai/health": true}

// saidIn reads what the log keeps of the body, and puts the body back. A body that could mean something else to whoever
// handles the call than it does to the log is refused: a second value behind the first, a field that comes twice, or one
// written in another way (Go takes "Amount" for "amount").
func saidIn(r *http.Request) (map[string]any, error) {
	said := map[string]any{}
	if r.Body == nil {
		return said, nil
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<20+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > 1<<20 {
		return nil, errors.New("the call is too long")
	}
	r.Body = io.NopCloser(bytes.NewReader(raw))
	if len(bytes.TrimSpace(raw)) == 0 {
		return said, nil
	}
	all := json.NewDecoder(bytes.NewReader(raw))
	all.UseNumber()
	if start, err := all.Token(); err != nil || start != json.Delim('{') {
		return nil, errNoObject
	}
	for all.More() {
		token, err := all.Token()
		name, ok := token.(string)
		if err != nil || !ok {
			return nil, errNoObject
		}
		var value any
		if err := all.Decode(&value); err != nil {
			return nil, errNoObject
		}
		keep, known := kept[name]
		_, twice := said[name]
		if !known || twice || value == nil {
			return nil, errors.New("the call has a field that does not belong to it, has one twice or leaves one empty")
		}
		said[name] = notKept
		if keep {
			if said[name], ok = asKept(value); !ok {
				return nil, errors.New("the call has a value that cannot be written down")
			}
		}
	}
	if _, err := all.Token(); err != nil { // the end of the object
		return nil, errNoObject
	}
	if _, err := all.Token(); !errors.Is(err, io.EOF) {
		return nil, errNoObject
	}
	return said, nil
}

var errNoObject = errors.New("the call is not one JSON object and nothing else")

// asKept is a value as the log keeps it, and whether it can keep it.
func asKept(value any) (any, bool) {
	switch v := value.(type) {
	case bool, json.Number:
		return v, true
	case string:
		return v, v == "" || plain.MatchString(v)
	case []any:
		if len(v) > 50 {
			return fmt.Sprintf("%d of them", len(v)), true
		}
		for _, one := range v {
			if s, ok := one.(string); !ok || !plain.MatchString(s) {
				return nil, false
			}
		}
		return v, true
	}
	return nil, false
}

func (a *API) beginAct(ctx context.Context, by, act string, said, before map[string]any) (int64, error) {
	var out struct {
		ID int64 `json:"id"`
	}
	in := map[string]any{"by": by, "act": act, "said": said}
	if before != nil {
		in["before"] = before
	}
	err := a.tellActs(ctx, "/internal/v1/acts", in, http.StatusCreated, &out)
	return out.ID, err
}

func (a *API) endAct(ctx context.Context, id int64, status int, after map[string]any) error {
	in := map[string]any{"status": status}
	if after != nil {
		in["after"] = after
	}
	return a.tellActs(ctx, fmt.Sprintf("/internal/v1/acts/%d/end", id), in, http.StatusNoContent, nil)
}

func (a *API) tellActs(ctx context.Context, path string, in any, want int, out any) error {
	if a.Clients == nil || !ready(a.Clients.IdentityRaw) {
		return fault.Away("identity-svc is not configured")
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	resp, err := callService(ctx, a.Clients.IdentityRaw, http.MethodPost, path, in)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != want {
		return fault.Away(fmt.Sprintf("identity-svc answers %d", resp.StatusCode))
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// looked remembers the looks of the last minutes.
type looked struct {
	mu sync.Mutex
	at map[string]time.Time
}

func (l *looked) lately(what string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	at, ok := l.at[what]
	return ok && now.Sub(at) < oneLook
}

func (l *looked) now(what string, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	maps.DeleteFunc(l.at, func(_ string, at time.Time) bool { return now.Sub(at) >= oneLook })
	l.at[what] = now
}
