package handlers

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/go-chi/chi/v5"
)

// The page of one build, for a person who is signed in: its film and pictures, and the way of its app to TestFlight in the
// customer's own Apple account (ADR 0031). Every answer is that of build-gateway.
//
//	GET    /api/v1/customer/builds/{id}?workspace_id=...
//	GET    /api/v1/customer/builds/{id}/shown/{name}?workspace_id=...
//	GET    /api/v1/customer/builds/{id}/testflight?workspace_id=...
//	POST   /api/v1/customer/builds/{id}/testflight {"workspace_id": "...", "file": "<a result, if there are several>"}
//	GET    /api/v1/customer/apple-key?workspace_id=...
//	PUT    /api/v1/customer/apple-key {"workspace_id": "...", "key_id": "...", "issuer_id": "<of a team key>", "private_key": "<the .p8>"}
//	DELETE /api/v1/customer/apple-key?workspace_id=...
//
// Every member looks. Only an owner or admin sends an app and has to do with the key.

const notWithTheKey = "only an owner or admin of the workspace gives its Apple key or deletes it"

// OneBuild says what became of a build, and which film and pictures it has brought back.
func (a *API) OneBuild(w http.ResponseWriter, r *http.Request) {
	if id, ok := ofBuild(w, r); ok {
		a.inWorkspace(w, r, r.URL.Query().Get("workspace_id"), "/builds/"+id, nil, "")
	}
}

// BuildUploads says how far the app of a build is on its way to TestFlight.
func (a *API) BuildUploads(w http.ResponseWriter, r *http.Request) {
	if id, ok := ofBuild(w, r); ok {
		a.inWorkspace(w, r, r.URL.Query().Get("workspace_id"), "/builds/"+id+"/testflight", nil, "")
	}
}

// SendToTestFlight sends it, for the person who is signed in.
func (a *API) SendToTestFlight(w http.ResponseWriter, r *http.Request) {
	var in struct {
		WorkspaceID string `json:"workspace_id"`
		File        string `json:"file"`
	}
	id, ok := ofBuild(w, r)
	if !ok || !phoneBody(w, r, &in) || !a.memberMay(w, r, in.WorkspaceID, "only an owner or admin of the workspace sends its apps to TestFlight") {
		return
	}
	body, _ := json.Marshal(map[string]string{"file": in.File})
	a.toBuildsWith(w, r, in.WorkspaceID, "/builds/"+id+"/testflight", body, http.Header{"X-Iogrid-User-Id": {signedIn(r)}})
}

// AppleKey says which key a workspace has, never the key itself, or deletes it.
func (a *API) AppleKey(w http.ResponseWriter, r *http.Request) {
	a.inWorkspace(w, r, r.URL.Query().Get("workspace_id"), "/apple-key", nil, notWithTheKey)
}

// SetAppleKey takes a key. It goes on to build-gateway, which seals it, and is kept and written down nowhere here.
func (a *API) SetAppleKey(w http.ResponseWriter, r *http.Request) {
	var in struct {
		WorkspaceID string `json:"workspace_id"`
		KeyID       string `json:"key_id"`
		IssuerID    string `json:"issuer_id"`
		PrivateKey  string `json:"private_key"`
	}
	if !phoneBody(w, r, &in) || !a.memberMay(w, r, in.WorkspaceID, notWithTheKey) {
		return
	}
	body, _ := json.Marshal(map[string]string{"key_id": in.KeyID, "issuer_id": in.IssuerID, "private_key": in.PrivateKey})
	a.toBuildsWith(w, r, in.WorkspaceID, "/apple-key", body, http.Header{"X-Iogrid-User-Id": {signedIn(r)}})
}

func ofBuild(w http.ResponseWriter, r *http.Request) (string, bool) {
	id := chi.URLParam(r, "id")
	if !buildID.MatchString(id) {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid id")
		return "", false
	}
	return id, true
}

// resultName is the rule of build-gateway for the name of a result.
var resultName = regexp.MustCompile(`^[A-Za-z0-9_+-][A-Za-z0-9._+-]{0,127}$`)

// BuildShown passes a film or a picture on. A browser asks for a film part by part, so it may be longer than one request may take.
func (a *API) BuildShown(w http.ResponseWriter, r *http.Request) {
	id, ok := ofBuild(w, r)
	if !ok {
		return
	}
	name, _ := url.PathUnescape(chi.URLParam(r, "name"))
	if !resultName.MatchString(name) {
		writeError(w, http.StatusNotFound, "no_such_file", "there is no such file")
		return
	}
	workspace := r.URL.Query().Get("workspace_id")
	if !a.memberMay(w, r, workspace, "") {
		return
	}
	fwd := a.Clients.BuildsRaw
	if fwd.BaseURL == "" || fwd.ServiceToken == "" || fwd.HTTPClient == nil {
		writeError(w, http.StatusServiceUnavailable, "build_gateway_unavailable", "build-gateway is not configured")
		return
	}
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet,
		strings.TrimRight(fwd.BaseURL, "/")+"/internal/v1/workspaces/"+workspace+"/builds/"+id+"/shown/"+name, nil)
	if err != nil {
		writeFault(w, r, err)
		return
	}
	for _, h := range []string{"Range", "If-Range", "If-None-Match"} {
		if v := r.Header.Get(h); v != "" {
			req.Header.Set(h, v)
		}
	}
	req.Header.Set("Authorization", "Bearer "+fwd.ServiceToken)
	client := *fwd.HTTPClient
	client.Timeout = 0 // it is for answers of a few lines; the request has a limit of its own
	resp, err := client.Do(req)
	if err != nil {
		writeFault(w, r, err)
		return
	}
	defer func() { _ = resp.Body.Close() }()
	back := []string{"Content-Type", "Content-Length", "Retry-After"}
	switch resp.StatusCode {
	case http.StatusOK, http.StatusPartialContent:
		if t := resp.Header.Get("Content-Type"); t != "video/mp4" && t != "image/png" { // a build has made the file: never a page of our website
			writeError(w, http.StatusBadGateway, "not_shown", "this is neither a film nor a picture")
			return
		}
		fallthrough
	case http.StatusNotModified, http.StatusRequestedRangeNotSatisfiable:
		back = append(back, "Content-Range", "Accept-Ranges", "Content-Disposition", "ETag")
		w.Header().Set("Cache-Control", "private, no-cache") // it may be kept, but not shown again without asking here
	}
	for _, h := range back {
		if v := resp.Header.Get(h); v != "" {
			w.Header().Set(h, v)
		}
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}
