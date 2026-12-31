package handlers

import (
	"encoding/json"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/auth"
	"github.com/iogrid/iogrid/coordinator/shared/server"
)

// The phones in the browser that belong to a workspace (ADR 0008), for a person who is signed in. Every answer is
// that of build-gateway.
//
//	GET    /api/v1/customer/phones?workspace_id=...
//	POST   /api/v1/customer/phones {"workspace_id": "...", "build_id": "...", "artifact": "...", "name": "...", "temporary": false}
//	       or without an app: {"workspace_id": "...", "platform": "android", "size": "normal", "name": "...", "temporary": false}
//	GET    /api/v1/customer/phones/apps?workspace_id=...
//	POST   /api/v1/customer/phones/apps {"workspace_id": "...", "file_name": "...", "bytes": 1}
//	GET    /api/v1/customer/phones/{id}?workspace_id=...
//	PATCH  /api/v1/customer/phones/{id}?workspace_id=... {"name": "..."} or {"size": "tablet"}
//	DELETE /api/v1/customer/phones/{id}?workspace_id=...
//	POST   /api/v1/customer/phones/{id}/apps?workspace_id=... {"build_id": "...", "artifact": "..."}
//	DELETE /api/v1/customer/phones/{id}/apps/{app}?workspace_id=...
//	POST   /api/v1/customer/phones/{id}/open?workspace_id=... {"version": 7, "now": true}, or nothing
//	POST   /api/v1/customer/phones/{id}/pause?workspace_id=...
//	POST   /api/v1/customer/phones/{id}/tell?workspace_id=...
//	POST   /api/v1/customer/phones/{id}/bring-back?workspace_id=...

// Phones lists the phones of a workspace.
func (a *API) Phones(w http.ResponseWriter, r *http.Request) { a.phones(w, r, "") }

// PhoneApps lists what a phone can be made with.
func (a *API) PhoneApps(w http.ResponseWriter, r *http.Request) { a.phones(w, r, "/apps") }

func (a *API) phones(w http.ResponseWriter, r *http.Request, rest string) {
	a.asSpender(w, r, r.URL.Query().Get("workspace_id"), "/phones"+rest, nil)
}

// MakePhone makes a phone. Who is signed in is its maker, whatever the body says.
func (a *API) MakePhone(w http.ResponseWriter, r *http.Request) {
	var in struct {
		WorkspaceID string `json:"workspace_id"`
		BuildID     string `json:"build_id"`
		Artifact    string `json:"artifact"`
		Platform    string `json:"platform"`
		Size        string `json:"size"`
		Name        string `json:"name"`
		Temporary   bool   `json:"temporary"`
	}
	if !phoneBody(w, r, &in) {
		return
	}
	about := map[string]any{
		"build_id": in.BuildID, "artifact": in.Artifact, "name": in.Name, "temporary": in.Temporary, "user": signedIn(r)}
	// A build-gateway from before does not know these two, and refuses a body with them.
	if in.Platform != "" {
		about["platform"] = in.Platform
	}
	if in.Size != "" {
		about["size"] = in.Size
	}
	body, _ := json.Marshal(about)
	a.asSpender(w, r, in.WorkspaceID, "/phones", body)
}

// SendPhoneApp gives the browser of a person a permit to send one file with an app straight to build-gateway.
func (a *API) SendPhoneApp(w http.ResponseWriter, r *http.Request) {
	var in struct {
		WorkspaceID string `json:"workspace_id"`
		FileName    string `json:"file_name"`
		Bytes       int64  `json:"bytes"`
	}
	if !phoneBody(w, r, &in) {
		return
	}
	body, _ := json.Marshal(map[string]any{"file_name": in.FileName, "bytes": in.Bytes, "user": signedIn(r)})
	a.asSpender(w, r, in.WorkspaceID, "/phones/apps", body)
}

// Phone is one phone: its state, or its deletion.
func (a *API) Phone(w http.ResponseWriter, r *http.Request) { a.onePhone(w, r, "", nil) }

// ChangePhone gives it another name, or another size for the next time that it opens.
func (a *API) ChangePhone(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name string `json:"name,omitempty"`
		Size string `json:"size,omitempty"`
	}
	if !phoneBody(w, r, &in) {
		return
	}
	body, _ := json.Marshal(in)
	a.onePhone(w, r, "", body)
}

// AddPhoneApp puts one more app on it, or a newer build of one that it has.
func (a *API) AddPhoneApp(w http.ResponseWriter, r *http.Request) {
	var in struct {
		BuildID  string `json:"build_id"`
		Artifact string `json:"artifact"`
	}
	if !phoneBody(w, r, &in) {
		return
	}
	body, _ := json.Marshal(in)
	a.onePhone(w, r, "/apps", body)
}

// RemovePhoneApp takes an app off it, with what is saved of it.
func (a *API) RemovePhoneApp(w http.ResponseWriter, r *http.Request) {
	app := chi.URLParam(r, "app")
	if !buildID.MatchString(app) {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid id")
		return
	}
	a.onePhone(w, r, "/apps/"+app, nil)
}

// OpenPhone opens it, with the version of its data that he has chosen, and without waiting for a Mac that may still save.
// Most choose nothing. Who is signed in opens it, whatever the body says: on a Mac of his own it costs nothing.
func (a *API) OpenPhone(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Version int64 `json:"version"`
		Now     bool  `json:"now"`
	}
	if r.ContentLength != 0 && !phoneBody(w, r, &in) {
		return
	}
	body, _ := json.Marshal(map[string]any{"version": in.Version, "now": in.Now, "user": signedIn(r)})
	a.onePhone(w, r, "/open", body)
}

// TellPhone lets whoever is signed in have a mail when the phone begins, for which no computer is connected now.
func (a *API) TellPhone(w http.ResponseWriter, r *http.Request) {
	body, _ := json.Marshal(map[string]any{"user": signedIn(r)})
	a.onePhone(w, r, "/tell", body)
}

// PhoneStep is one of the things that a phone can be told: pause or bring-back.
func (a *API) PhoneStep(step string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) { a.onePhone(w, r, "/"+step, nil) }
}

func (a *API) onePhone(w http.ResponseWriter, r *http.Request, rest string, body []byte) {
	id := chi.URLParam(r, "id")
	if !buildID.MatchString(id) {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid id")
		return
	}
	a.asSpender(w, r, r.URL.Query().Get("workspace_id"), "/phones/"+id+rest, body)
}

// asSpender passes the call on, for an owner or admin only where it is more than a look: a phone spends the tokens of
// the workspace, and the same people buy them.
func (a *API) asSpender(w http.ResponseWriter, r *http.Request, workspaceID, path string, body []byte) {
	a.inWorkspace(w, r, workspaceID, path, body, "only an owner or admin of the workspace uses its phones")
}

func signedIn(r *http.Request) string {
	claims, _ := auth.FromContext(r.Context())
	return claims.UserID().String()
}

func phoneBody(w http.ResponseWriter, r *http.Request, into any) bool {
	err := decodeJSON(r, into)
	switch {
	case err == nil:
		return true
	case server.Late(err):
		writeFailure(w, r, http.StatusRequestTimeout, "late_body", err)
	default:
		writeError(w, http.StatusBadRequest, "bad_request", "the body is not the expected JSON")
	}
	return false
}
