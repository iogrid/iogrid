package device

import (
	"encoding/json"
	"errors"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"github.com/iogrid/iogrid/coordinator/shared/fault"
	"github.com/iogrid/iogrid/coordinator/shared/server"
	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
	"github.com/iogrid/iogrid/coordinator/shared/workload"
)

// The routes of docs/contracts/device-v1.md. For programs, without a key:
//
//	POST /v1/device/code
//	POST /v1/device/token
//
// and for gateway-bff, which has found out who asks and that they may spend the balance of the workspace. The code
// stands in the body, because an address is written down in more places:
//
//	POST /internal/v1/device/look    {"code": "WDJB-MJHT"}
//	POST /internal/v1/device/answer  {"code": "WDJB-MJHT", "yes": true, "workspace_id": "...", "user_id": "..."}

// HTTP is the routes.
type HTTP struct {
	Service *Service
	// Page is where a person answers, "https://iogrid.org/connect/app".
	Page string
	// ServiceToken is what our own services send.
	ServiceToken string
	Callers      *workload.Receiver // counts who calls

	limit   limiter
	unknown server.UnknownCallers
}

const grantType = "urn:ietf:params:oauth:grant-type:device_code"

// How many questions one caller, and all whose address we do not know together, may begin in ten minutes.
const (
	mostOfOne     = 20
	mostOfUnknown = 400
)

// Mount attaches them.
func (h *HTTP) Mount(r chi.Router) {
	limit := middleware.Timeout(30 * time.Second)
	r.With(limit, noStore).Post("/v1/device/code", h.code)
	r.With(limit, noStore).Post("/v1/device/token", h.token)
	r.Route("/internal/v1/device", func(r chi.Router) {
		r.Use(limit, noStore, func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if !svcauth.Allowed(r, h.ServiceToken) {
					svcauth.Refuse(w, h.ServiceToken)
					return
				}
				h.Callers.Count(r, workload.GatewayBFF)
				next.ServeHTTP(w, r)
			})
		})
		r.Post("/look", h.look)
		r.Post("/answer", h.answer)
	})
}

func noStore(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

func (h *HTTP) code(w http.ResponseWriter, r *http.Request) {
	who, most := server.Caller(server.ClientIP(r.Header, r.RemoteAddr)), mostOfOne
	if who == "" {
		most = mostOfUnknown
		h.unknown.Seen(h.Service.logger, r.RemoteAddr)
	}
	if !h.limit.allow(who, most, time.Now()) {
		w.Header().Set("Retry-After", "600")
		no(w, http.StatusTooManyRequests, "temporarily_unavailable", "Too many programs have asked from there. Try it again in ten minutes.")
		return
	}
	in, err := params(r)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	asked, err := h.Service.Ask(r.Context(), in("client_id"), in("client_name"), in("scope"))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	reply(w, map[string]any{
		"device_code":               asked.Device,
		"user_code":                 asked.Code,
		"verification_uri":          h.Page,
		"verification_uri_complete": h.Page + "?" + url.Values{"code": {asked.Code}}.Encode(),
		"expires_in":                int(lasts / time.Second),
		"interval":                  int(pause / time.Second),
	})
}

func (h *HTTP) token(w http.ResponseWriter, r *http.Request) {
	in, err := params(r)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	if in("grant_type") != grantType {
		no(w, http.StatusBadRequest, "unsupported_grant_type", "grant_type must be "+grantType+".")
		return
	}
	if in("device_code") == "" || in("client_id") == "" {
		h.fail(w, r, ErrRequest)
		return
	}
	key, err := h.Service.Token(r.Context(), in("client_id"), in("device_code"))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	reply(w, map[string]string{"access_token": key, "token_type": "Bearer"})
}

// params reads a form, as RFC 8628 has it, or JSON. Fields that nobody knows are left out, as the RFC wants it.
func params(r *http.Request) (func(name string) string, error) {
	kind, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if kind == "application/x-www-form-urlencoded" {
		if err := r.ParseForm(); err != nil {
			return nil, errors.Join(ErrRequest, err)
		}
		return r.PostForm.Get, nil
	}
	var in map[string]any
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		return nil, errors.Join(ErrRequest, err)
	}
	return func(name string) string {
		text, _ := in[name].(string)
		return text
	}, nil
}

// fail answers a program.
func (h *HTTP) fail(w http.ResponseWriter, r *http.Request, err error) {
	if said, ok := errors.AsType[refusal](err); ok {
		no(w, http.StatusBadRequest, string(said), sentences[said])
		return
	}
	if errors.Is(err, ErrFull) {
		w.Header().Set("Retry-After", "60")
		no(w, http.StatusServiceUnavailable, "temporarily_unavailable", "Too many programs ask at this moment. Try it again in a minute.")
		return
	}
	a := fault.New(r, err, fault.TryAgain)
	word := "server_error"
	if a.Status == http.StatusServiceUnavailable {
		word = "temporarily_unavailable"
	}
	no(w, a.Status, word, a.Message)
}

var sentences = map[refusal]string{
	ErrPending: "Nobody has answered yet.",
	ErrHurry:   "Ask less often: wait 5 seconds longer from now on.",
	ErrNo:      "The person has said no.",
	ErrLate:    "The time for an answer is over. Begin again.",
	ErrGrant:   "There is no such code, or its key was handed out.",
	ErrScope:   "scope must be one of these: " + strings.Join(Scopes, ", ") + ". A key is for one thing.",
	ErrRequest: "client_id (small letters, digits, -), client_name (1 to 40 letters), scope, and for a key grant_type and device_code must be there.",
}

func no(w http.ResponseWriter, status int, word, text string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": word, "error_description": text})
}

func reply(w http.ResponseWriter, body any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(body)
}

func (h *HTTP) look(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Code string `json:"code"`
	}
	if json.NewDecoder(r.Body).Decode(&in) != nil {
		svcauth.Error(w, http.StatusBadRequest, "bad_request", "the body must be JSON")
		return
	}
	ask, err := h.Service.Look(r.Context(), in.Code)
	if err != nil {
		h.toldPerson(w, r, err)
		return
	}
	reply(w, ask)
}

func (h *HTTP) answer(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Code        string `json:"code"`
		Yes         bool   `json:"yes"`
		WorkspaceID string `json:"workspace_id"`
		UserID      string `json:"user_id"`
	}
	if json.NewDecoder(r.Body).Decode(&in) != nil || in.Yes && (in.WorkspaceID == "" || in.UserID == "") {
		svcauth.Error(w, http.StatusBadRequest, "bad_request", "a yes needs a workspace and a person")
		return
	}
	if err := h.Service.Say(r.Context(), in.Code, Answer{Yes: in.Yes, WorkspaceID: in.WorkspaceID, UserID: in.UserID}); err != nil {
		h.toldPerson(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// toldPerson answers gateway-bff, which passes a refusal on to the page.
func (h *HTTP) toldPerson(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, ErrCode) {
		svcauth.Error(w, http.StatusNotFound, "code_unknown", "nobody waits with this code")
		return
	}
	a := fault.New(r, err, fault.TryAgain)
	svcauth.Error(w, a.Status, a.Code, a.Message)
}

// limiter counts the questions of each caller in ten minutes. Each pod counts for itself; Service has the limit
// for all of them together.
type limiter struct {
	mu    sync.Mutex
	until time.Time
	count map[string]int
}

func (l *limiter) allow(who string, most int, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !now.Before(l.until) {
		l.until, l.count = now.Add(10*time.Minute), map[string]int{}
	}
	if l.count[who] >= most {
		return false
	}
	l.count[who]++
	return true
}
