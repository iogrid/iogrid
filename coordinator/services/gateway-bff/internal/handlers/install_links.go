package handlers

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/shared/server"
)

// The links that install the app of a build on an iPhone (ADR 0005), for a person who is signed
// in. Every answer is that of build-gateway.
//
//	POST   /api/v1/customer/builds/{id}/install-links {"workspace_id": "...", "file": "<a result, if there are several>"}
//	GET    /api/v1/customer/builds/{id}/install-links?workspace_id=...
//	DELETE /api/v1/customer/builds/{id}/install-links?workspace_id=...&file=<a result, or all>
//	DELETE /api/v1/customer/builds/{id}/install-links/{link}?workspace_id=...

var buildID = regexp.MustCompile(`^[0-9a-f-]{1,36}$`)

// NoStore keeps every answer about links out of every cache: whoever has a link can install the
// app. The same for the builds, the phones, the programs and the keys, whose answers have secrets, and for the credit, which changes with every
// minute. It stands in front of the sign-in and of the limits, which refuse as well.
func NoStore(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/customer/credit") || strings.Contains(r.URL.Path, "/customer/phones") || strings.Contains(r.URL.Path, "/customer/links") || strings.Contains(r.URL.Path, "/customer/programs") || strings.Contains(r.URL.Path, "/customer/api-keys") || strings.Contains(r.URL.Path, "/customer/connect") || strings.Contains(r.URL.Path, "/customer/builds") || strings.HasSuffix(r.URL.Path, "/customer/apple-key") {
			w.Header().Set("Cache-Control", "no-store")
		}
		next.ServeHTTP(w, r)
	})
}

// CreateInstallLink makes a link: 201 with it, or 202 while the file is being made. The link
// stands in the body of the answer only, and it goes into no log here.
func (a *API) CreateInstallLink(w http.ResponseWriter, r *http.Request) {
	var in struct {
		WorkspaceID string `json:"workspace_id"`
		File        string `json:"file"`
	}
	if err := decodeJSON(r, &in); server.Late(err) {
		writeFailure(w, r, http.StatusRequestTimeout, "late_body", err)
		return
	} else if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", `the body must be {"workspace_id": "...", "file": "..."}; "file" may be left out`)
		return
	}
	body, _ := json.Marshal(map[string]string{"file": in.File})
	a.installLinks(w, r, in.WorkspaceID, "", body)
}

// InstallLinks lists the links for a build, or takes back all that a build has on iPhones.
func (a *API) InstallLinks(w http.ResponseWriter, r *http.Request) {
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid query")
		return
	}
	// All the rest goes on as it is: build-gateway refuses what it does not know, and a slip in
	// "file" must not become "all results".
	workspace, rest := query.Get("workspace_id"), ""
	if query.Del("workspace_id"); len(query) > 0 {
		rest = "?" + query.Encode()
	}
	a.installLinks(w, r, workspace, rest, nil)
}

// WithdrawInstallLink takes one link back, or ends the installation from it.
func (a *API) WithdrawInstallLink(w http.ResponseWriter, r *http.Request) {
	link := chi.URLParam(r, "link")
	if !buildID.MatchString(link) {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid id of a link")
		return
	}
	a.installLinks(w, r, r.URL.Query().Get("workspace_id"), "/"+link, nil)
}

// installLinks asks build-gateway about the links of one build.
func (a *API) installLinks(w http.ResponseWriter, r *http.Request, workspaceID, rest string, body []byte) {
	id := chi.URLParam(r, "id")
	if !buildID.MatchString(id) {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid id")
		return
	}
	a.toBuilds(w, r, workspaceID, "/builds/"+id+"/install-links"+rest, body)
}

// CustomerCredit is the credit of a workspace, for its members. It goes down with each minute
// that a build or a phone runs.
func (a *API) CustomerCredit(w http.ResponseWriter, r *http.Request) {
	a.toBuilds(w, r, r.URL.Query().Get("workspace_id"), "/credit", nil)
}

// toBuilds asks build-gateway about a workspace, if the person is a member of it. Every member may look;
// only an owner or admin makes, changes and ends something, whatever it is.
func (a *API) toBuilds(w http.ResponseWriter, r *http.Request, workspaceID, path string, body []byte) {
	a.toBuildsWith(w, r, workspaceID, path, body, nil)
}

// toBuildsWith is toBuilds with more headers for build-gateway.
func (a *API) toBuildsWith(w http.ResponseWriter, r *http.Request, workspaceID, path string, body []byte, with http.Header) {
	workspace, ok := parseUUIDParam(w, workspaceID, "workspace_id")
	if !ok {
		return
	}
	may := a.mayChange
	if r.Method == http.MethodGet {
		may = a.requireWorkspaceAccess
	}
	if !may(w, r, workspace) {
		return
	}
	fwd := a.Clients.BuildsRaw
	if fwd.BaseURL == "" || fwd.ServiceToken == "" || fwd.HTTPClient == nil {
		writeError(w, http.StatusServiceUnavailable, "build_gateway_unavailable", "build-gateway is not configured")
		return
	}
	req, err := http.NewRequestWithContext(r.Context(), r.Method,
		strings.TrimRight(fwd.BaseURL, "/")+"/internal/v1/workspaces/"+workspace.String()+path, bytes.NewReader(body))
	if err != nil {
		writeFault(w, r, err)
		return
	}
	for name, values := range with {
		req.Header[name] = values
	}
	req.Header.Set("Authorization", "Bearer "+fwd.ServiceToken)
	req.Header.Set("Content-Type", "application/json")
	resp, err := fwd.HTTPClient.Do(req)
	if err != nil {
		writeFault(w, r, err)
		return
	}
	defer func() { _ = resp.Body.Close() }()
	w.Header().Set("Content-Type", "application/json")
	if again := resp.Header.Get("Retry-After"); again != "" {
		w.Header().Set("Retry-After", again)
	}
	if run := resp.Header.Get("Iogrid-Run"); run != "" { // the log of a program: what a stranger's program wrote is never a page
		w.Header().Set("Iogrid-Run", run)
		w.Header().Set("Iogrid-Next", resp.Header.Get("Iogrid-Next"))
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("X-Content-Type-Options", "nosniff")
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}
