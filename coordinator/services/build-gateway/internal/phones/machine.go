package phones

import (
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	sharedserver "github.com/iogrid/iogrid/coordinator/shared/server"
	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
)

// The calls of the machine of an opening (docs/contracts/phones-v1). They are open to the internet: the key counts, which is
// for this phone and this opening only.

var (
	isOpening = regexp.MustCompile(`^[1-9][0-9]{0,17}$`).MatchString
	isRecipe  = regexp.MustCompile(`^[a-z]{1,20}-[1-9][0-9]{0,3}$`).MatchString
	isSystem  = regexp.MustCompile(`^[0-9]{1,4}(\.[0-9]{1,4}){0,3}$`).MatchString
	isSum     = regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString
)

func (h HTTP) machine(r chi.Router) {
	limit := middleware.Timeout(time.Minute)
	r.With(limit).Post("/begin", h.ofMachine(h.begin))
	r.With(sharedserver.IdleLimit(idle)).Get("/data", h.ofMachine(h.fetch))
	r.With(sharedserver.IdleLimit(idle)).Put("/data", h.ofMachine(h.save))
	r.With(limit).Post("/apps", h.ofMachine(h.came))
	r.With(limit).Post("/done", h.ofMachine(h.done))
}

// from is who calls.
type from struct {
	phone, key string
	opening    int64
}

func (h HTTP) ofMachine(call func(http.ResponseWriter, *http.Request, from) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if h.Service == nil || h.Service.files == nil {
			writeError(w, http.StatusServiceUnavailable, "phones_unavailable", "the data of phones is not kept here")
			return
		}
		who := from{phone: chi.URLParam(r, "phone"), key: svcauth.Bearer(r.Header)}
		number := chi.URLParam(r, "opening")
		if !builds.IsID(who.phone) || !isOpening(number) || who.key == "" {
			fail(w, r, ErrKey)
			return
		}
		who.opening, _ = strconv.ParseInt(number, 10, 64)
		if err := call(w, r, who); err != nil {
			fail(w, r, err)
		}
	}
}

// loosely reads a body and does not mind what it does not know: the program of a machine may be newer than this one.
func loosely(r *http.Request, into any) error {
	err := json.NewDecoder(r.Body).Decode(into)
	if err != nil && sharedserver.BodyStatus(err) == http.StatusBadRequest {
		return ErrBody
	}
	return err
}

func (h HTTP) begin(w http.ResponseWriter, r *http.Request, who from) error {
	var body struct {
		Key string `json:"key_sha256"`
	}
	if err := loosely(r, &body); err != nil {
		return err
	}
	if !isSum(body.Key) {
		return ErrBody
	}
	own, _ := hex.DecodeString(body.Key)
	answer, err := h.Service.Begin(r.Context(), who.phone, who.opening, who.key, own)
	if err == nil {
		writeJSON(w, http.StatusOK, answer)
	}
	return err
}

func (h HTTP) fetch(w http.ResponseWriter, r *http.Request, who from) error {
	p, data, err := h.Service.Fetch(r.Context(), who.phone, who.opening, who.key)
	if err != nil {
		return err
	}
	defer func() { _ = data.Close() }()
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.FormatInt(p.Size, 10))
	w.Header().Set("X-Iogrid-Sha256", p.SHA256)
	w.WriteHeader(http.StatusOK)
	// When it breaks off in the middle, the server sees that the length is not reached and cuts the connection.
	_, _ = io.Copy(w, data)
	return nil
}

func (h HTTP) save(w http.ResponseWriter, r *http.Request, who from) error {
	in := Incoming{
		Size: r.ContentLength, Recipe: r.Header.Get("X-Iogrid-Recipe"), System: r.Header.Get("X-Iogrid-Platform-Version"), Sum: r.Header.Get("X-Iogrid-Sha256"),
	}
	number := r.Header.Get("X-Iogrid-Save")
	switch {
	case in.Size < 0:
		return ErrLength
	case in.Size == 0, !isOpening(number), !isRecipe(in.Recipe), !isSystem(in.System), !isSum(in.Sum):
		return ErrHeader
	}
	in.Number, _ = strconv.ParseInt(number, 10, 64)
	version, err := h.Service.Save(r.Context(), who.phone, who.opening, who.key, in, r.Body)
	if err == nil {
		writeJSON(w, http.StatusOK, map[string]int64{"version": version})
	}
	return err
}

func (h HTTP) came(w http.ResponseWriter, r *http.Request, who from) error {
	var body struct {
		// Refused has the reason for each app that the phone did not take, by its package or CFBundleIdentifier.
		Refused map[string]string `json:"not_installed"`
	}
	if err := loosely(r, &body); err != nil {
		return err
	}
	err := h.Service.Came(r.Context(), who.phone, who.opening, who.key, body.Refused)
	if err == nil {
		w.WriteHeader(http.StatusNoContent)
	}
	return err
}

func (h HTTP) done(w http.ResponseWriter, r *http.Request, who from) error {
	var body struct {
		LastSave *int64 `json:"last_save"`
		Why      string `json:"why"`
		// Apps says what happened to an app, by its package or CFBundleIdentifier: "removed" or "not_installed".
		Apps map[string]string `json:"apps"`
	}
	if err := loosely(r, &body); err != nil {
		return err
	}
	if body.LastSave == nil {
		return ErrBody
	}
	err := h.Service.Done(r.Context(), who.phone, who.opening, who.key, *body.LastSave, body.Why, body.Apps)
	if err == nil {
		w.WriteHeader(http.StatusNoContent)
	}
	return err
}
