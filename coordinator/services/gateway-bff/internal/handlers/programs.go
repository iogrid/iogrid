package handlers

import (
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/shared/server"
)

// The programs of a workspace on other people's computers (docs/contracts/programs-v1.md), for a person who is signed in.
// Bodies and answers are those of build-gateway, 503 programs_off too. The values of the settings go through here once, with
// the order, and into no log.
//
//	GET    /api/v1/customer/programs?workspace_id=...
//	POST   /api/v1/customer/programs?workspace_id=...            the order, with an Idempotency-Key
//	GET    /api/v1/customer/programs/{id}?workspace_id=...
//	DELETE /api/v1/customer/programs/{id}?workspace_id=...
//	GET    /api/v1/customer/programs/{id}/logs?workspace_id=...&copy=1&from=0

var (
	programID   = regexp.MustCompile(`^[0-9a-f]{32}$`)
	smallNumber = regexp.MustCompile(`^[0-9]{1,15}$`)
)

// ListPrograms lists them.
func (a *API) ListPrograms(w http.ResponseWriter, r *http.Request) { a.programs(w, r, "", nil) }

// StartProgram orders one.
func (a *API) StartProgram(w http.ResponseWriter, r *http.Request) {
	order, err := io.ReadAll(r.Body) // server.BodySize limits it
	if err != nil {
		if server.Late(err) {
			writeFailure(w, r, http.StatusRequestTimeout, "late_body", err)
			return
		}
		writeError(w, http.StatusBadRequest, "bad_request", "the order cannot be read")
		return
	}
	a.programs(w, r, "", order)
}

// OneProgram shows one, and with DELETE stops it.
func (a *API) OneProgram(w http.ResponseWriter, r *http.Request) { a.programs(w, r, "", nil) }

// ProgramLog is what one copy has written. It does not wait for something new: a page asks again.
func (a *API) ProgramLog(w http.ResponseWriter, r *http.Request) {
	in, out := r.URL.Query(), url.Values{}
	for _, name := range []string{"copy", "from"} {
		switch v := in.Get(name); {
		case smallNumber.MatchString(v):
			out.Set(name, v)
		case v != "":
			writeError(w, http.StatusBadRequest, "bad_request", name+" must be a number")
			return
		}
	}
	rest := "/logs"
	if len(out) > 0 {
		rest += "?" + out.Encode()
	}
	a.programs(w, r, rest, nil)
}

// programs passes a call on. Every member may look. Only an owner or admin starts and stops, because the workspace pays.
func (a *API) programs(w http.ResponseWriter, r *http.Request, rest string, body []byte) {
	workspaceID := r.URL.Query().Get("workspace_id")
	if !a.memberMay(w, r, workspaceID, "only an owner or admin of the workspace starts and stops its programs") {
		return
	}
	path := "/programs"
	if id := chi.URLParam(r, "id"); id != "" {
		if !programID.MatchString(id) {
			writeError(w, http.StatusNotFound, "not_found", "there is no such program")
			return
		}
		path += "/" + id
	}
	with := http.Header{"X-Iogrid-User-Id": {signedIn(r)}}
	if key := strings.TrimSpace(r.Header.Get("Idempotency-Key")); key != "" {
		with.Set("Idempotency-Key", key)
	}
	a.toBuildsWith(w, r, workspaceID, path+rest, body, with)
}
