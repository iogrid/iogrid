package programs

import (
	"cmp"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/auth"
	"github.com/iogrid/iogrid/coordinator/shared/fault"
	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
	"github.com/iogrid/iogrid/coordinator/shared/workload"
)

// The routes of docs/contracts/programs-v1.md, section 2:
//
//	POST   /v1/programs             with the API key of a customer
//	GET    /v1/programs
//	GET    /v1/programs/{id}
//	DELETE /v1/programs/{id}
//	GET    /v1/programs/{id}/logs
//
// the same below /internal/v1/workspaces/{workspace} for gateway-bff, which has checked who asks and names him
// in X-Iogrid-User-Id, and for the queue:
//
//	GET    /internal/v1/programs/runs/{run}/job
//	POST   /internal/v1/programs/runs/{run}/status  something has changed: we ask the queue what
//	POST   /internal/v1/programs/runs/{run}/logs
const (
	outside = "/v1/programs"
	inside  = "/internal/v1/workspaces/{workspace}/programs"
	ofQueue = "/internal/v1/programs/runs/{run}"
)

// LargerBodies are the routes that take more than the usual size of a body: 64 KB of settings, which may be
// twice as long and more in JSON, and the log of a run as the queue passes it on.
var LargerBodies = map[string]int64{
	"POST " + outside:           maxOrder,
	"POST " + inside:            maxOrder,
	"POST " + ofQueue + "/logs": 6 << 20,
}

const maxOrder = 512 << 10

// HTTP is the routes. Without a Service every one of them says that programs are off.
type HTTP struct {
	Service   *Service
	Validator auth.Validator
	// ServiceToken is what our own services send, QueueToken what the queue sends.
	ServiceToken, QueueToken string
	Callers                  *workload.Receiver // counts who calls
}

var idForm = regexp.MustCompile(`^[0-9a-f]{32}$`)

// Mount attaches them.
func (h HTTP) Mount(r chi.Router) {
	limit := middleware.Timeout(time.Minute)
	r.Route(outside, func(r chi.Router) {
		r.Use(limit, h.noStore, h.on, auth.Middleware(h.Validator, func(w http.ResponseWriter, status int, code, message string) {
			if status == http.StatusUnauthorized { // a missing key too
				code = "invalid_api_key"
			}
			Refuse(w, status, code, message, "")
		}))
		h.routes(r, func(r *http.Request) Customer {
			id, _ := auth.IdentityFrom(r.Context())
			// As a name and not as the id of a key: billing-svc gives nothing more to an order whose key has ended,
			// and the programs of a team would stop when the person leaves who has connected something.
			return Customer{WorkspaceID: id.WorkspaceID, UserID: id.UserID, KeyName: "programs:" + id.KeyName}
		})
	})
	r.Route(inside, func(r chi.Router) {
		r.Use(limit, h.noStore, func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if !svcauth.Allowed(r, h.ServiceToken) {
					svcauth.Refuse(w, h.ServiceToken)
					return
				}
				h.Callers.Count(r, workload.GatewayBFF)
				next.ServeHTTP(w, r)
			})
		}, h.on)
		h.routes(r, func(r *http.Request) Customer {
			workspace := chi.URLParam(r, "workspace")
			return Customer{WorkspaceID: workspace, UserID: r.Header.Get("X-Iogrid-User-Id"), KeyName: "programs:" + workspace}
		})
	})
	r.Route(ofQueue, func(r chi.Router) {
		r.Use(limit, h.noStore, func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if !svcauth.Equal(r.Header.Get("X-Iogrid-Dispatch-Token"), h.QueueToken) {
					Refuse(w, http.StatusUnauthorized, "unauthorized", "the dispatch token is missing or wrong", "")
					return
				}
				h.Callers.Count(r, workload.WorkloadsSvc)
				next.ServeHTTP(w, r)
			})
		}, h.on)
		r.Get("/job", func(w http.ResponseWriter, r *http.Request) {
			job, err := h.Service.Job(r.Context(), chi.URLParam(r, "run"))
			h.answer(w, r, http.StatusOK, job, err)
		})
		r.Post("/status", func(w http.ResponseWriter, r *http.Request) {
			h.answer(w, r, http.StatusOK, struct{}{}, h.Service.poke(r.Context(), chi.URLParam(r, "run")))
		})
		r.Post("/logs", func(w http.ResponseWriter, r *http.Request) {
			var in struct {
				From *uint64 `json:"from"`
				Text string  `json:"text"`
			}
			if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
				h.badBody(w, r, err)
				return
			}
			h.answer(w, r, http.StatusOK, struct{}{}, h.Service.TakeLog(r.Context(), chi.URLParam(r, "run"), in.From, []byte(in.Text)))
		})
	})
}

// noStore: an answer can have the log of a program, or what is secret of it.
func (h HTTP) noStore(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

func (h HTTP) on(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if h.Service == nil {
			Off(w)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (h HTTP) routes(r chi.Router, who func(*http.Request) Customer) {
	r.Post("/", func(w http.ResponseWriter, r *http.Request) { h.order(w, r, who(r)) })
	r.Get("/", func(w http.ResponseWriter, r *http.Request) {
		all, err := h.Service.List(r.Context(), who(r).WorkspaceID)
		h.answer(w, r, http.StatusOK, map[string]any{"programs": all}, err)
	})
	one := func(do func(r *http.Request, workspace, id string) (*Program, error), status int) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			id := chi.URLParam(r, "id")
			if !idForm.MatchString(id) {
				h.answer(w, r, 0, nil, ErrNotFound)
				return
			}
			p, err := do(r, who(r).WorkspaceID, id)
			h.answer(w, r, status, p, err)
		}
	}
	r.Get("/{id}", one(func(r *http.Request, workspace, id string) (*Program, error) {
		return h.Service.Get(r.Context(), workspace, id)
	}, http.StatusOK))
	r.Delete("/{id}", one(func(r *http.Request, workspace, id string) (*Program, error) {
		return h.Service.Stop(r.Context(), workspace, id)
	}, http.StatusAccepted))
	r.Get("/{id}/logs", func(w http.ResponseWriter, r *http.Request) { h.logs(w, r, who(r).WorkspaceID) })
}

func (h HTTP) order(w http.ResponseWriter, r *http.Request, c Customer) {
	keys := r.Header.Values("Idempotency-Key")
	if len(keys) > 1 || len(keys) == 1 && (keys[0] == "" || len(keys[0]) > 200) {
		// It comes from a script whose variable is not set, and would not do what they rely on.
		Refuse(w, http.StatusBadRequest, "bad_order", "Idempotency-Key must be there once, with 1 to 200 characters, or be left out.", "Idempotency-Key")
		return
	}
	var o Order
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&o); err != nil {
		h.badBody(w, r, err)
		return
	}
	o.SettingNames = nil // only in an answer
	key := ""
	if len(keys) == 1 {
		key = keys[0]
	}
	p, fresh, err := h.Service.Order(r.Context(), c, key, o)
	status := http.StatusOK
	if fresh {
		status = http.StatusCreated
	}
	h.answer(w, r, status, p, err)
}

// badBody answers a body that is no order. The text of the error may have a value of a setting in it.
func (h HTTP) badBody(w http.ResponseWriter, r *http.Request, err error) {
	var large *http.MaxBytesError
	var kind *json.UnmarshalTypeError
	switch {
	case errors.As(err, &large):
		Refuse(w, http.StatusRequestEntityTooLarge, "bad_order", "The order is too long.", "")
	case errors.As(err, &kind) && kind.Field != "":
		Refuse(w, http.StatusBadRequest, "bad_order", "It has the wrong kind of value.", kind.Field)
	default:
		Refuse(w, http.StatusBadRequest, "bad_order", "This is no order in JSON, or it has a field that there is not.", "")
	}
}

// number reads a parameter of the address, otherwise what stands for none.
func number(r *http.Request, name string, otherwise, most int64) (int64, bool) {
	v := r.URL.Query().Get(name)
	n, err := strconv.ParseInt(cmp.Or(v, strconv.FormatInt(otherwise, 10)), 10, 64)
	return n, err == nil && n >= 0 && n <= most
}

func (h HTTP) logs(w http.ResponseWriter, r *http.Request, workspace string) {
	id := chi.URLParam(r, "id")
	copyNumber, ok1 := number(r, "copy", 1, MaxCopies)
	from, ok2 := number(r, "from", 0, 1<<62)
	wait, ok3 := number(r, "wait", 0, 20)
	if !ok1 || !ok2 || !ok3 {
		Refuse(w, http.StatusBadRequest, "bad_order", "copy, from and wait (at most 20 seconds) are numbers.", "")
		return
	}
	if !idForm.MatchString(id) {
		h.answer(w, r, 0, nil, ErrNotFound)
		return
	}
	log, err := h.Service.ReadLog(r.Context(), workspace, id, int(copyNumber), from, time.Duration(wait)*time.Second)
	if err != nil {
		h.answer(w, r, 0, nil, err)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Iogrid-Next", strconv.FormatInt(log.Next, 10))
	w.Header().Set("Iogrid-Run", log.RunID)
	_, _ = w.Write(log.Text)
}

func (h HTTP) answer(w http.ResponseWriter, r *http.Request, status int, body any, err error) {
	var no *Refusal
	var wrong *Fault
	switch {
	case err == nil:
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(body)
	case errors.As(err, &no):
		if no.Status == http.StatusServiceUnavailable || no.Status == http.StatusTooManyRequests {
			w.Header().Set("Retry-After", "10")
		}
		Refuse(w, no.Status, no.Code, no.Message, "")
	case errors.As(err, &wrong):
		Refuse(w, http.StatusBadRequest, "bad_order", wrong.Message, wrong.Field)
	case errors.Is(err, errOff):
		Off(w)
	case errors.Is(err, ErrNotFound):
		Refuse(w, http.StatusNotFound, "not_found", "There is no such program.", "")
	case errors.Is(err, ErrOver):
		Refuse(w, http.StatusConflict, "over", "This run is over.", "")
	default:
		a := fault.New(r, err, fault.TryAgain)
		Refuse(w, a.Status, a.Code, a.Message, "")
	}
}
