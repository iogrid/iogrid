package demos

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/fault"
	sharedserver "github.com/iogrid/iogrid/coordinator/shared/server"
	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
)

// HTTP is what the routes need besides the Service.
type HTTP struct {
	Service   *Service
	Validator auth.Validator
	// Origins are the websites whose pages may call as a visitor.
	Origins []string
	// Token is what demo-gateway shows for Hold. Without one every such call is refused.
	Token string
}

// Mount adds the routes:
//
//	POST   /v1/builds/{id}/demo-links         make a link (API key)
//	GET    /v1/builds/{id}/demo-links         the links of a build (API key)
//	PUT    /v1/builds/{id}/demo-links/{link}  give one other limits (API key)
//	DELETE /v1/builds/{id}/demo-links/{link}  end one (API key)
//	GET    /v1/demos                          the phones of a workspace that have not ended (API key)
//	DELETE /v1/demos/{id}                     end one of them (API key)
//	POST   /v1/demos                          start a demo (the reference of a link)
//	POST   /v1/demos/{id}/state               where it stands (the key of its visitor)
//	POST   /internal/v1/demos/{id}/hold       demo-gateway only
func (h HTTP) Mount(r chi.Router) {
	limit := middleware.Timeout(time.Minute)
	r.Group(func(r chi.Router) {
		r.Use(limit, auth.Middleware(auth.WhileOpen(h.Validator, h.Service.builds.Closed), writeError), onlyText)
		r.Post("/v1/builds/{id}/demo-links", h.createLink)
		r.Get("/v1/builds/{id}/demo-links", h.listLinks)
		r.Put("/v1/builds/{id}/demo-links/{link}", h.setLimits)
		r.Delete("/v1/builds/{id}/demo-links/{link}", h.endLink)
		r.Get("/v1/demos", h.listPhones)
		r.Delete("/v1/demos/{id}", h.endPhone)
	})
	r.Group(func(r chi.Router) {
		r.Use(limit, h.fromPage, onlyText)
		for path, call := range map[string]http.HandlerFunc{"/v1/demos": h.start, "/v1/demos/{id}/state": h.state} {
			r.Post(path, call)
			r.Options(path, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
		}
	})
	r.With(limit).Post("/internal/v1/demos/{id}/hold", h.hold)
}

// onlyText answers for an id that no database takes for a text: nobody has it.
func onlyText(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for _, name := range []string{"id", "link"} {
			if v := chi.URLParam(r, name); !utf8.ValidString(v) || strings.ContainsRune(v, 0) {
				writeError(w, http.StatusNotFound, "not_found", "there is nothing with this id")
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (h HTTP) createLink(w http.ResponseWriter, r *http.Request) {
	id, _ := auth.IdentityFrom(r.Context())
	var body struct {
		Artifact string `json:"artifact"`
		Size     Size   `json:"size"`
		OwnLimits
	}
	if err := decode(r, &body); err != nil && !errors.Is(err, io.EOF) { // the body may be left out
		bodyError(w, r, err)
		return
	}
	l, err := h.Service.CreateLink(r.Context(), id, chi.URLParam(r, "id"), body.Artifact, body.Size, body.OwnLimits)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, l)
}

func (h HTTP) listLinks(w http.ResponseWriter, r *http.Request) {
	id, _ := auth.IdentityFrom(r.Context())
	links, err := h.Service.Links(r.Context(), id.WorkspaceID, chi.URLParam(r, "id"))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"demo_links": links})
}

func (h HTTP) setLimits(w http.ResponseWriter, r *http.Request) {
	id, _ := auth.IdentityFrom(r.Context())
	var own OwnLimits
	if err := decode(r, &own); err != nil {
		bodyError(w, r, err)
		return
	}
	l, err := h.Service.SetLimits(r.Context(), id.WorkspaceID, chi.URLParam(r, "id"), chi.URLParam(r, "link"), own)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, l)
}

func (h HTTP) endLink(w http.ResponseWriter, r *http.Request) {
	id, _ := auth.IdentityFrom(r.Context())
	if err := h.Service.EndLink(r.Context(), id.WorkspaceID, chi.URLParam(r, "id"), chi.URLParam(r, "link")); err != nil {
		h.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h HTTP) listPhones(w http.ResponseWriter, r *http.Request) {
	id, _ := auth.IdentityFrom(r.Context())
	phones, err := h.Service.Phones(r.Context(), id.WorkspaceID)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"demos": phones})
}

func (h HTTP) endPhone(w http.ResponseWriter, r *http.Request) {
	id, _ := auth.IdentityFrom(r.Context())
	if err := h.Service.EndPhone(r.Context(), id.WorkspaceID, chi.URLParam(r, "id")); err != nil {
		h.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// fromPage lets the pages of our website read the answers, and refuses those of others. A
// caller without an Origin is no browser page.
func (h HTTP) fromPage(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Add("Vary", "Origin")
		if origin := r.Header.Get("Origin"); origin != "" {
			if !slices.Contains(h.Origins, origin) {
				writeError(w, http.StatusForbidden, "wrong_origin", "this website may not start demos")
				return
			}
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Access-Control-Allow-Methods", "POST")
			w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
			w.Header().Set("Access-Control-Expose-Headers", "Retry-After")
			w.Header().Set("Access-Control-Max-Age", "600")
		}
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

func (h HTTP) start(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Reference string `json:"reference"`
	}
	if err := decode(r, &body); err != nil {
		bodyError(w, r, err)
		return
	}
	d, err := h.Service.Start(r.Context(), body.Reference)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, d)
}

func (h HTTP) state(w http.ResponseWriter, r *http.Request) {
	st, err := h.Service.StateFor(r.Context(), chi.URLParam(r, "id"), svcauth.Bearer(r.Header))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	w.Header().Set("Retry-After", "2")
	writeJSON(w, http.StatusOK, st)
}

func (h HTTP) hold(w http.ResponseWriter, r *http.Request) {
	if !svcauth.Allowed(r, h.Token) {
		if h.Token == "" {
			writeError(w, http.StatusServiceUnavailable, "no_token", "DEMO_GATEWAY_TOKEN is not configured")
			return
		}
		writeError(w, http.StatusUnauthorized, "bad_token", "missing or invalid token")
		return
	}
	var req HoldRequest
	if err := decode(r, &req); err != nil {
		bodyError(w, r, err)
		return
	}
	a, err := h.Service.Hold(r.Context(), chi.URLParam(r, "id"), req)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, a)
}

var statusOf = map[*Refusal]int{
	errOwnLimits: http.StatusBadRequest, ErrSize: http.StatusBadRequest, ErrOneSize: http.StatusBadRequest,
	ErrOff: http.StatusServiceUnavailable, ErrBusy: http.StatusServiceUnavailable,
	ErrNoLink: http.StatusNotFound, ErrNoDemo: http.StatusNotFound,
	ErrLinkExpired: http.StatusGone, ErrNoStart: http.StatusGone, ErrLinkUsedUp: http.StatusGone, ErrAppGone: http.StatusGone, ErrOver: http.StatusGone,
	ErrWorkspace: http.StatusTooManyRequests, ErrManyStarts: http.StatusTooManyRequests, ErrOneLink: http.StatusTooManyRequests,
	ErrNoApp: http.StatusUnprocessableEntity, ErrTooLarge: http.StatusUnprocessableEntity,
	ErrRealIPhone: http.StatusUnprocessableEntity, ErrWrongProcessor: http.StatusUnprocessableEntity, ErrNeedsNewer: http.StatusUnprocessableEntity,
}

// StatusOf is the status of the answer with a Refusal. All those that are not in statusOf are 409.
func StatusOf(no *Refusal) int {
	if no.Code == ErrNoSuchApp.Code {
		return http.StatusNotFound
	}
	for known, status := range statusOf {
		if known.Code == no.Code {
			return status
		}
	}
	return http.StatusConflict
}

// fail answers with the code of a Refusal.
func (h HTTP) fail(w http.ResponseWriter, r *http.Request, err error) {
	var no *Refusal
	switch {
	case errors.As(err, &no):
		status := StatusOf(no)
		if status == http.StatusServiceUnavailable || status == http.StatusTooManyRequests {
			w.Header().Set("Retry-After", "60")
		}
		writeError(w, status, no.Code, no.Text)
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", "build not found")
	default:
		a := fault.New(r, err, fault.TryAgain)
		code := "internal_error" // as the other routes of this service say it
		if a.Code == fault.Unavailable {
			code = a.Code
			w.Header().Set("Retry-After", "10")
		}
		writeError(w, a.Status, code, a.Message)
	}
}

func decode(r *http.Request, into any) error {
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	return d.Decode(into)
}

// bodyError answers a call whose body cannot be read. After a 408 the same call can be tried again.
func bodyError(w http.ResponseWriter, r *http.Request, err error) {
	if sharedserver.Late(err) {
		a := fault.Of(r, http.StatusRequestTimeout, "late_body", err)
		writeError(w, a.Status, a.Code, a.Message)
		return
	}
	writeError(w, http.StatusBadRequest, "invalid_body", "the body is not the expected JSON")
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]string{"error": code, "message": message})
}
