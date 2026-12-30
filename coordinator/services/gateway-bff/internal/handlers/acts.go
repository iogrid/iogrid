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
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5/middleware"
	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/clients"
	"github.com/iogrid/iogrid/coordinator/shared/fault"
)

// oneLook is how long the same look of the same administrator counts as one: an open page asks again every few seconds.
const oneLook = 10 * time.Minute

// kept are the fields of a call that the log of acts keeps with their value. Of any other field it keeps the name:
// an address of a person must not get in there, it could never be taken out again.
var kept = map[string]bool{
	"id": true, "workspace_id": true, "amount": true, "frozen": true, "transaction": true, "looked": true, "sent_back": true,
	"transfers": true, "stopped": true, "reason": true, // ledgerCall
	"trusted": true,                                                                                               // BuildTrust
	"version": true, "way": true, "share": true, "machines": true, "every_system": true, "due": true, "now": true, // Programs
}

// Acts writes down what an administrator does, before it happens: every act, and every look but those at sums. What
// cannot be written down does not happen.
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
			act, by := actOf(r), who.UserID().String()
			isLook := r.Method == http.MethodGet || r.Method == http.MethodHead
			if isLook && (onlySums(r) || looks.lately(by+" "+act, time.Now())) {
				next.ServeHTTP(w, r)
				return
			}
			said, err := saidIn(r)
			if err != nil {
				writeFailure(w, r, http.StatusBadRequest, "bad_request", err)
				return
			}
			id, err := a.beginAct(r.Context(), by, act, said)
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
				if err := a.endAct(ctx, id, status); err != nil {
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

// Network shows the VPN: which computers carry it, who uses it over which of them, and how much goes through.
//
//	GET /api/v1/admin/network                                                    computers and customers
//	GET /api/v1/admin/network/connections[?open=yes&customer=&machine=&before=]
//	GET /api/v1/admin/network/traffic[?days=]
func (a *API) Network(what string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !mustAdmin(w, r) {
			return
		}
		if a.Clients == nil || a.VPNSvcBaseURL == "" || !ready(a.at(a.VPNSvcBaseURL)) {
			writeError(w, http.StatusServiceUnavailable, "vpn_unavailable", "vpn-svc is not configured")
			return
		}
		passOn(w, r, a.at(a.VPNSvcBaseURL), "vpn-svc", http.MethodGet, "/v1/vpn/operator/"+what+asIs(r), nil, nil)
	}
}

// Work shows everything that computers do for others besides the VPN.
//
//	GET /api/v1/admin/work/offers                                        what each computer does
//	GET /api/v1/admin/work/orders[?open=yes&customer=&machine=&before=]
//	GET /api/v1/admin/work/days[?days=]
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

func ready(to clients.IdentityRawForwarder) bool {
	return to.BaseURL != "" && to.ServiceToken != "" && to.HTTPClient != nil
}

func asIs(r *http.Request) string {
	if q := r.URL.Query().Encode(); q != "" {
		return "?" + q
	}
	return ""
}

// actOf names a call like "POST /credit/grants", with the person or the computer that a look is about.
func actOf(r *http.Request) string {
	_, path, _ := strings.Cut(r.URL.Path, "/admin")
	act := r.Method + " " + path
	for _, name := range []string{"customer", "machine"} {
		if id, err := uuid.Parse(r.URL.Query().Get(name)); err == nil {
			act += " " + name + "=" + id.String()
		}
	}
	if len(act) > 300 {
		act = act[:300]
	}
	return act
}

// sums are the pages that are open all day and tell about nobody in particular. A look at any other page is written
// down, also at one that comes later.
var sums = map[string]bool{
	"/abuse-queue": true, "/alarms": true, "/programs": true, "/credit": true, "/credit/money": true, "/credit/receipts": true,
	"/network": true, "/network/traffic": true, "/work/offers": true, "/work/days": true,
}

func onlySums(r *http.Request) bool {
	_, path, _ := strings.Cut(r.URL.Path, "/admin")
	return sums[strings.TrimSuffix(path, "/")]
}

// saidIn reads what the log keeps of the body, and puts the body back.
func saidIn(r *http.Request) (map[string]any, error) {
	said := map[string]any{}
	if r.Body == nil || r.Method == http.MethodGet || r.Method == http.MethodHead {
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
	var body map[string]any
	if json.Unmarshal(raw, &body) != nil {
		return said, nil // whoever handles the call says so
	}
	for _, name := range slices.Sorted(maps.Keys(body)) {
		if len(said) == 20 {
			break
		}
		switch value := body[name]; {
		case !kept[name]:
			said[short(name)] = "(not kept)"
		default:
			if s, err := json.Marshal(value); err != nil || len(s) > 600 {
				value = short(fmt.Sprint(value))
			}
			said[name] = value
		}
	}
	return said, nil
}

func short(s string) string {
	if all := []rune(s); len(all) > 120 {
		return string(all[:120]) + "…"
	}
	return s
}

func (a *API) beginAct(ctx context.Context, by, act string, said map[string]any) (int64, error) {
	var out struct {
		ID int64 `json:"id"`
	}
	err := a.tellActs(ctx, "/internal/v1/acts", map[string]any{"by": by, "act": act, "said": said}, http.StatusCreated, &out)
	return out.ID, err
}

func (a *API) endAct(ctx context.Context, id int64, status int) error {
	return a.tellActs(ctx, fmt.Sprintf("/internal/v1/acts/%d/end", id), map[string]int{"status": status}, http.StatusNoContent, nil)
}

func (a *API) tellActs(ctx context.Context, path string, in any, want int, out any) error {
	if a.Clients == nil || !ready(a.Clients.IdentityRaw) {
		return errors.New("identity-svc is not configured")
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
