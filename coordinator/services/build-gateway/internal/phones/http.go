package phones

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/demos"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/server"
	"github.com/iogrid/iogrid/coordinator/shared/fault"
	sharedserver "github.com/iogrid/iogrid/coordinator/shared/server"
	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
	"github.com/iogrid/iogrid/coordinator/shared/workload"
)

// HTTP is what the routes need besides the Service. Without a Service they answer 503.
type HTTP struct {
	Service *Service
	// Token is what gateway-bff shows. It has checked that the person is a member of the workspace.
	Token   string
	Callers *workload.Receiver // counts who calls
	// Keys says whose key a program shows. nil: no key opens a phone here.
	Keys auth.Validator
	// Base is https://<host> under which a browser sends its file, and Origins are the websites whose pages may.
	Base    string
	Origins []string
}

const (
	inside = "/internal/v1/workspaces/{workspace}/phones"
	// appsPath is the one part for browsers.
	appsPath = "/v1/phones/apps/"
	// idle is how long a browser may stand still while it sends its file.
	idle = time.Minute
)

// Mount adds the routes, all of them for gateway-bff only:
//
//	GET    .../phones                   all phones of the workspace, the deleted ones too
//	POST   .../phones                   make one, with the app of a build or without any
//	GET    .../phones/apps              what one can be made with
//	POST   .../phones/apps              a permit to send an app from one's own device
//	GET    .../phones/{id}
//	PATCH  .../phones/{id}              another name, or another size for its next opening
//	DELETE .../phones/{id}              for 7 days it can be brought back
//	POST   .../phones/{id}/apps         one more app, or a new build of one that is there
//	DELETE .../phones/{id}/apps/{app}
//	POST   .../phones/{id}/open         201 with a new opening, 200 with the one that goes on; the key for the page
//	POST   .../phones/{id}/pause
//	POST   .../phones/{id}/tell         a mail to this person when it begins, while no connected Mac can run it
//	POST   .../phones/{id}/bring-back
//
// Those of the links that show an app to others are at mountLinks.
//
// And one for the browser of a person who has such a permit:
//
//	PUT    /v1/phones/apps/{id}
//
// And those for the machine of an opening, with the keys of docs/contracts/phones-v1:
//
//	POST   /v1/phones/{phone}/openings/{opening}/begin
//	GET    /v1/phones/{phone}/openings/{opening}/data
//	PUT    /v1/phones/{phone}/openings/{opening}/data
//	POST   /v1/phones/{phone}/openings/{opening}/done
//
// And those for a program with a key of the workspace, at mountKeys.
func (h HTTP) Mount(r chi.Router) {
	r.Route(appsPath+"{id}", func(r chi.Router) {
		r.Use(h.fromPage)
		r.Options("/", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
		r.With(sharedserver.IdleLimit(idle)).Put("/", h.take)
	})
	r.Route("/v1/phones/{phone}/openings/{opening}", h.machine)
	h.mountKeys(r)
	r.Route(inside, func(r chi.Router) {
		r.Use(h.guard, middleware.Timeout(time.Minute))
		r.Get("/", h.list)
		r.Post("/", h.make)
		r.Get("/apps", h.apps)
		r.Post("/apps", h.permit)
		r.Get("/{id}", h.about(func(r *http.Request, workspace, id string) (any, error) {
			return h.Service.Get(r.Context(), workspace, id)
		}))
		r.Patch("/{id}", h.change)
		r.Delete("/{id}", h.about(func(r *http.Request, workspace, id string) (any, error) {
			return nil, h.Service.Delete(r.Context(), workspace, id)
		}))
		r.Post("/{id}/apps", h.addApp)
		r.Delete("/{id}/apps/{app}", h.about(func(r *http.Request, workspace, id string) (any, error) {
			return h.Service.RemoveApp(r.Context(), workspace, id, chi.URLParam(r, "app"))
		}))
		r.Post("/{id}/open", h.open)
		r.Post("/{id}/pause", h.about(func(r *http.Request, workspace, id string) (any, error) {
			return nil, h.Service.Pause(r.Context(), workspace, id)
		}))
		r.Post("/{id}/tell", h.tell)
		r.Post("/{id}/bring-back", h.about(func(r *http.Request, workspace, id string) (any, error) {
			return h.Service.BringBack(r.Context(), workspace, id)
		}))
	})
	r.Route(insideLinks, func(r chi.Router) {
		r.Use(h.guard, middleware.Timeout(time.Minute))
		h.mountLinks(r)
	})
}

func (h HTTP) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store") // an answer can have the key of a phone
		if !svcauth.Allowed(r, h.Token) {
			svcauth.Refuse(w, h.Token)
			return
		}
		h.Callers.Count(r, workload.GatewayBFF)
		if h.Service == nil {
			writeError(w, http.StatusServiceUnavailable, "phones_unavailable", "phones in the browser are not set up here")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// about is a call about one phone. Without an answer it is 204.
func (h HTTP) about(call func(r *http.Request, workspace, id string) (any, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := chi.URLParam(r, "id")
		if !builds.IsID(id) {
			fail(w, r, ErrNoPhone)
			return
		}
		answer, err := call(r, workspaceOf(r), id)
		switch {
		case err != nil:
			fail(w, r, err)
		case answer == nil:
			w.WriteHeader(http.StatusNoContent)
		default:
			writeJSON(w, http.StatusOK, answer)
		}
	}
}

func (h HTTP) list(w http.ResponseWriter, r *http.Request) {
	workspace := chi.URLParam(r, "workspace")
	all, err := h.Service.List(r.Context(), workspace)
	if err != nil {
		fail(w, r, err)
		return
	}
	answer := map[string]any{
		"phones": all, "platforms": h.Service.Platforms(workspace),
		// The platforms whose data is kept when a phone is paused.
		"keeps_data": h.Service.platformsKept(),
		// The platforms whose phones have a home screen, and as many apps as their owner puts on them.
		"whole": platforms(h.Service.demos.Whole),
		// And those that can be made without any app. The page asks for one where this does not stand, as with a service from before.
		"without_app": platforms(h.Service.demos.Whole),
		// The sizes of each platform that has a choice, the smallest first. The page offers none where this does not stand.
		"sizes": demos.Sizes,
	}
	// The phones are there without billing-svc as well. Then the page says nothing about credit.
	if credit, err := h.Service.builds.Balance(r.Context(), workspace); err == nil {
		// It sets the cost of each phone in all, too.
		answer["new_phone"], answer["together"] = costs(all, h.Service.Platforms(workspace), credit, time.Now())
		answer["credit"] = credit
	}
	writeJSON(w, http.StatusOK, answer)
}

// permit answers how the browser of this person can send this file.
func (h HTTP) permit(w http.ResponseWriter, r *http.Request) {
	var body struct {
		FileName string `json:"file_name"`
		Bytes    int64  `json:"bytes"`
		User     string `json:"user"`
	}
	if !read(w, r, &body) {
		return
	}
	workspace, user := caller(r, body.User)
	u, err := h.Service.Permit(r.Context(), workspace, user, body.FileName, body.Bytes)
	if err != nil {
		fail(w, r, err)
		return
	}
	u.URL = h.Base + u.Path
	writeJSON(w, http.StatusCreated, u)
}

// fromPage lets the pages of our website read the answers, and refuses those of others. A permit is what
// counts: a caller without an Origin is no browser page.
func (h HTTP) fromPage(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Add("Vary", "Origin")
		if origin := r.Header.Get("Origin"); origin != "" {
			if !slices.Contains(h.Origins, origin) {
				writeError(w, http.StatusForbidden, "wrong_origin", "this website may not send apps")
				return
			}
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Access-Control-Allow-Methods", http.MethodPut)
			w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
			w.Header().Set("Access-Control-Max-Age", "600")
		}
		if h.Service == nil {
			writeError(w, http.StatusServiceUnavailable, "phones_unavailable", "phones in the browser are not set up here")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (h HTTP) take(w http.ResponseWriter, r *http.Request) {
	app, err := h.Service.Take(r.Context(), svcauth.Bearer(r.Header), chi.URLParam(r, "id"), r.ContentLength, r.Body)
	if err != nil {
		fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, app)
}

func (h HTTP) apps(w http.ResponseWriter, r *http.Request) {
	apps, err := h.Service.Apps(r.Context(), chi.URLParam(r, "workspace"))
	if err != nil {
		fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"apps": apps, "most_bytes": h.Service.demos.MostBytes()})
}

func (h HTTP) make(w http.ResponseWriter, r *http.Request) {
	var body NewPhone
	if !read(w, r, &body) {
		return
	}
	workspace, user := caller(r, body.User)
	body.User = user
	p, err := h.Service.Make(r.Context(), workspace, body)
	if err != nil {
		fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, p)
}

func (h HTTP) addApp(w http.ResponseWriter, r *http.Request) {
	var body NewApp
	if !read(w, r, &body) {
		return
	}
	h.about(func(r *http.Request, workspace, id string) (any, error) {
		return h.Service.AddApp(r.Context(), workspace, id, body)
	})(w, r)
}

func (h HTTP) change(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name string     `json:"name"`
		Size demos.Size `json:"size"`
	}
	if !read(w, r, &body) {
		return
	}
	h.about(func(r *http.Request, workspace, id string) (any, error) {
		return h.Service.Change(r.Context(), workspace, id, body.Name, body.Size)
	})(w, r)
}

func (h HTTP) tell(w http.ResponseWriter, r *http.Request) {
	var body struct {
		User uuid.UUID `json:"user"`
	}
	if !read(w, r, &body) {
		return
	}
	h.about(func(r *http.Request, workspace, id string) (any, error) {
		return nil, h.Service.Tell(r.Context(), workspace, id, body.User.String())
	})(w, r)
}

func (h HTTP) open(w http.ResponseWriter, r *http.Request) {
	var c Choice
	if r.ContentLength != 0 && !read(w, r, &c) { // most say nothing
		return
	}
	h.opens(w, r, c)
}

func (h HTTP) opens(w http.ResponseWriter, r *http.Request, c Choice) {
	h.about(func(r *http.Request, workspace, id string) (any, error) {
		d, fresh, err := h.Service.Open(r.Context(), workspace, id, c)
		if err != nil || !fresh {
			return d, err
		}
		writeJSON(w, http.StatusCreated, d)
		return nil, errAnswered
	})(w, r)
}

// errAnswered: the call has written its answer itself.
var errAnswered = errors.New("answered")

func fail(w http.ResponseWriter, r *http.Request, err error) {
	var no *demos.Refusal
	switch {
	case errors.Is(err, errAnswered):
	case errors.As(err, &no):
		status := demos.StatusOf(no)
		switch no {
		case ErrName, ErrBundle, ErrWrongFile, ErrHeader, ErrBody, ErrChecksum, ErrBrokeOff, ErrIdle:
			status = http.StatusBadRequest
		case ErrNoPermit, ErrKey:
			status = http.StatusUnauthorized
		case ErrIPhone, ErrAndroid:
			status = http.StatusForbidden
		case ErrNoData:
			status = http.StatusNotFound
		case ErrGone:
			status = http.StatusGone
		case ErrLength:
			status = http.StatusLengthRequired
		case ErrTooLarge:
			status = http.StatusRequestEntityTooLarge
		case ErrStoreFull, ErrStoreAway:
			status = http.StatusInsufficientStorage
		case ErrDataAway:
			status = http.StatusServiceUnavailable
		}
		if status == http.StatusServiceUnavailable || status == http.StatusTooManyRequests {
			w.Header().Set("Retry-After", "10")
		}
		writeError(w, status, no.Code, no.Text)
	default:
		server.Fail(w, r, err)
	}
}

// read takes the body of a call, or answers why it cannot be read.
func read(w http.ResponseWriter, r *http.Request, into any) bool {
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	err := d.Decode(into)
	if err == nil {
		return true
	}
	status, code := sharedserver.BodyStatus(err), "invalid_body"
	if status == http.StatusRequestTimeout {
		code = "late_body"
	}
	a := fault.Of(r, status, code, err)
	writeError(w, a.Status, a.Code, a.Message)
	return false
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]string{"error": code, "message": message})
}
