// Package server is the HTTP surface of the build-gateway microservice.
//
// Customer-facing gateway for builds of iPhone and Android apps: receives build
// jobs, schedules them to providers, exposes status / logs / artifacts. Mounted
// on :8080 in front of build.iogrid.org.
//
// Routes:
//
//	POST   /v1/builds                        submit a new build
//	GET    /v1/builds                        list recent builds for caller's workspace
//	GET    /v1/builds/{id}[?wait=60]         status, place in the queue, results, errors; with wait when the status changes
//	PUT    /v1/builds/{id}/source            send the source of a build with "source": "upload"
//	GET    /v1/builds/{id}/logs              SSE stream of stdout/stderr; ?format=text&tail=300: the last lines, as text
//	DELETE /v1/builds/{id}                   cancel a build
//	DELETE /v1/builds/{id}/lease             the build goes on without its customer
//	GET    /v1/builds/{id}/artifacts/{name}  download a result
//	GET    /v1/builds/{id}/artifacts-on-failure/{name}  download a file of a failed build
//	POST   /v1/builds/{id}/install-links     make a link that installs the app on an iPhone
//	GET    /v1/builds/{id}/install-links     what became of the links
//	DELETE /v1/builds/{id}/install-links[/{link}]  take all of them back, or one
//	POST   /v1/builds/{id}/testflight        send the app to TestFlight in the customer's own Apple account
//	GET    /v1/builds/{id}/testflight        how far that is, and what Apple says
//	GET, PUT, DELETE /v1/apple-key           the customer's key for that (testflight.go, ADR 0031)
//	GET    /v1/xcode-versions                discovery — approved Xcode toolchains
//
//	POST   /v1/install-links/lookup          what such a link is for
//	POST   /v1/installs                      use it up, for the key of an installation
//	GET    /v1/installs/current              what the iPhone has, for that key (installs.go, ADR 0005)
//	DELETE /v1/installs/current              the app is not on the iPhone any more
//	POST   /v1/installs/events               it was installed or renewed
//	GET    /v1/installs/current/app          the file, for that key
//	GET    /v1/installs/current/rights       what the app was built for, for that key
//
// All of the first group but the last require a customer API key. The routes under /internal/v1 take
// the dispatch token (dispatchTokenMiddleware); workloads-svc calls them, also on
// behalf of the Macs. Those under /internal/v1/workspaces and /people take the token of gateway-bff:
//
//	DELETE /internal/v1/workspaces/{workspace}  its owner deletes his account (close_workspace.go)
//	DELETE /internal/v1/people/{person}         and what they have begun in the workspaces of others
//	POST   /internal/v1/people/kept             what is kept about somebody who asks (package kept)
//
// docs/adr/0003-ios-build-delivery.md is the contract, and
// docs/contracts/builds-v1 what Android adds to it.
package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/archive"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/install"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/store"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/workloadclient"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/xcode"
	"github.com/iogrid/iogrid/coordinator/shared/fault"
	"github.com/iogrid/iogrid/coordinator/shared/kept"
	sharedserver "github.com/iogrid/iogrid/coordinator/shared/server"
	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
	"github.com/iogrid/iogrid/coordinator/shared/workload"
)

// Deps bundles the runtime dependencies the handlers need. Pre-wired
// instances are passed in by main(); tests pass synthetic ones.
type Deps struct {
	Service       *builds.Service
	Callers       *workload.Receiver // counts who calls the internal routes
	Validator     auth.Validator
	DispatchToken string // shared-secret guarding internal/artifacts
	Logger        *slog.Logger

	// Programs returns the customers' programs that run on these computers of an owner. nil while they are off.
	Programs func(ctx context.Context, owner string, computers []string) ([]builds.Running, error)

	// Kept says what is kept about one person. nil: there is no database, and nothing stays.
	Kept http.HandlerFunc

	// Installs brings apps to phones. Without it those routes answer 503.
	Installs *install.Service
	// TestFlight sends apps to Apple. Without it those routes answer 503.
	TestFlight TestFlight
	// InstallBase is https://<host> of the page behind a link, and PublicBase that of this
	// service, as a phone reaches it.
	InstallBase, PublicBase string
	// ServiceToken is what other services of ours send (svcauth).
	ServiceToken string
}

// New builds a Mount function bound to deps. The returned function is what
// gets handed to sharedserver.Run via Options.Mount.
func New(deps Deps) func(r chi.Router) {
	if deps.Logger == nil {
		deps.Logger = slog.Default()
	}
	h := &handlers{deps: deps}
	return h.mount
}

// Mount is the simple zero-deps variant kept for backwards compatibility
// with the build-gateway scaffold. It serves only the stub index handler;
// production wiring uses New() above.
func Mount(r chi.Router) {
	r.Route("/v1", func(r chi.Router) {
		r.Get("/", indexHandler)
	})
}

// indexHandler returns a stable JSON envelope identifying the service.
func indexHandler(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{
		"service": "build-gateway",
		"status":  "stub",
	})
}

// --- handler struct ---------------------------------------------------------

type handlers struct {
	deps  Deps
	often *secretLimit
	keys  *secretLimit // how often one workspace may have a key tried at Apple
}

// LargerBodies are the routes that take more than the usual size of a body.
var LargerBodies = map[string]int64{
	"POST /v1/builds":                                          maxJSON,
	"POST /internal/v1/builds/{id}/status":                     maxInternalJSON,
	"POST /internal/v1/builds/{id}/logs":                       maxInternalJSON,
	"PUT /v1/builds/{id}/source":                               sharedserver.OwnSize, // builds.Limits
	"PUT /v1/builds/{id}/signed/{result}":                      sharedserver.OwnSize, // install.TakeSigned
	"PUT /internal/v1/builds/{id}/artifacts/{name}":            sharedserver.OwnSize, // builds.Limits
	"PUT /internal/v1/builds/{id}/artifacts-on-failure/{name}": sharedserver.OwnSize, // builds.Limits
	"PUT /internal/v1/builds/{id}/statement":                   maxJSON,
	"PUT /v1/phones/apps/{id}":                                 sharedserver.OwnSize, // phones.Take
	"PUT /v1/phones/{phone}/openings/{opening}/data":           sharedserver.OwnSize, // phones.Save
}

func (h *handlers) mount(r chi.Router) {
	r.Get("/v1/xcode-versions", h.listXcodeVersions)
	idle := sharedserver.IdleLimit(idleLimit)
	// The server itself limits only the time of a body (LongLivedStreams), because files
	// and the live log need nothing else: see files.go.
	limit := middleware.Timeout(time.Minute)

	// Customer-facing subtree under /v1/builds — wraps the auth middleware.
	r.Route("/v1/builds", func(r chi.Router) {
		r.Use(noStoreForLinks, auth.Middleware(auth.WhileOpen(h.deps.Validator, h.deps.Service.Closed), writeError))
		r.With(limit).Post("/", h.submitBuild)
		r.With(limit).Get("/", h.listBuilds)
		r.With(limit).Get("/credit", func(w http.ResponseWriter, r *http.Request) {
			id, _ := auth.IdentityFrom(r.Context())
			h.balance(w, r, id.WorkspaceID)
		})
		r.Group(func(r chi.Router) {
			r.Use(onlyIDs, h.noPhones)
			r.With(middleware.Timeout(maxWait+15*time.Second)).Get("/{id}", h.getBuild)
			r.With(limit).Delete("/{id}", h.cancelBuild)
			r.With(limit).Delete("/{id}/lease", h.endLease)
			r.With(idle).Put("/{id}/source", h.putSource)
			r.With(h.needInstalls, idle).Put("/{id}/signed/{result}", h.putSigned)
			r.With(idle).Get("/{id}/logs", h.getLogs)
			r.With(idle).Get("/{id}/artifacts/{name}", h.getArtifact(h.deps.Service.OpenResult))
			r.With(idle).Get("/{id}/artifacts-on-failure/{name}", h.getArtifact(h.deps.Service.OpenOnFailure))
		})
		// Without noPhones: a phone has no results, so there is no link to it, and nothing here reaches its machine.
		// These routes read the whole body before they ask the database.
		r.Group(func(r chi.Router) {
			r.Use(onlyIDs)
			h.linkRoutes(r.With(h.needInstalls, limit), makerWaits, func(r *http.Request) string {
				id, _ := auth.IdentityFrom(r.Context())
				return id.WorkspaceID
			})
		})
		h.testFlightRoutes(r.With(onlyIDs, h.noPhones, h.needTestFlight, limit), byAPIKey)
	})
	h.mountInstalls(r, limit, idle)
	h.mountAppleKey(r, limit)
	r.With(noStore, h.serviceTokenMiddleware, limit).Delete("/internal/v1/workspaces/{workspace}", h.closeWorkspace)
	r.With(noStore, h.serviceTokenMiddleware, limit).Delete("/internal/v1/people/{person}", h.endPerson)
	if h.deps.Kept != nil {
		r.With(noStore, h.serviceTokenMiddleware, limit).Post(kept.Path, h.deps.Kept)
	}

	// Internal provider/runner-facing subtree — dispatch-token guarded, NEVER
	// a customer API key. This is the path the daemon's build progress reaches
	// the gateway:
	//   - workloads-svc forwards each WorkloadStatusUpdate to .../status
	//   - the runner streams stdout/stderr lines to .../logs
	//   - the runner pings .../heartbeat for liveness
	//   - workloads-svc fetches .../job for the Mac that gets the build, and passes
	//     .../source, .../artifacts/{name}, .../artifacts-on-failure/{name} and .../statement
	//     on between the Mac and us
	r.Route("/internal/v1/builds", func(r chi.Router) {
		r.Use(h.dispatchTokenMiddleware)
		r.Group(func(r chi.Router) {
			r.Use(onlyIDs)
			r.With(limit).Post("/{id}/status", h.internalUpdateStatus)
			r.With(limit).Post("/{id}/logs", h.internalAppendLog)
			r.With(limit).Post("/{id}/heartbeat", h.internalHeartbeat)
			r.With(limit).Get("/{id}/job", h.internalJob)
			r.With(idle).Get("/{id}/source", h.internalSource)
			r.With(idle).Put("/{id}/artifacts/{name}", h.internalPutArtifact(h.deps.Service.PutResult))
			// A path of its own and no mark on the other one: a service in between that is older
			// would drop the mark, and the file would be a result.
			r.With(idle).Put("/{id}/artifacts-on-failure/{name}", h.internalPutArtifact(h.deps.Service.PutOnFailure))
			r.With(limit).Put("/{id}/statement", h.internalPutStatement)
		})
	})

	// Bare /v1/ root: surface-area introspection for service-discovery
	// probes and the stub envelope that the scaffold tests already pin.
	r.Get("/v1", indexHandler)
	r.Get("/v1/", indexHandler)
}

// --- POST /internal/v1/builds/{id}/status (internal) ------------------------

type internalStatusBody struct {
	// Status is the new build status (queued|dispatched|running|succeeded|
	// failed|timed_out|cancelled|rejected).
	Status string `json:"status"`
	// Note is a human-readable status detail propagated to the customer.
	Note string `json:"note,omitempty"`
	// ExitCode is the provider process exit code (0 on success), where
	// applicable.
	ExitCode int32 `json:"exit_code,omitempty"`
	// ProviderID is the daemon that ran the attempt (set by workloads-svc).
	// Recorded so a finished build meters to the right provider (#744).
	ProviderID string `json:"provider_id,omitempty"`
}

func (h *handlers) internalUpdateStatus(w http.ResponseWriter, r *http.Request) {
	buildID := chi.URLParam(r, "id")
	var body internalStatusBody
	if err := decodeJSON(r, &body); err != nil {
		bodyError(w, r, err)
		return
	}
	if body.Status == "" {
		writeError(w, http.StatusBadRequest, "missing_status", "status required")
		return
	}
	updated, err := h.deps.Service.UpdateStatus(r.Context(), buildID, builds.Status(body.Status), body.Note, body.ProviderID, body.ExitCode)
	if err != nil {
		h.serviceError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

// --- POST /internal/v1/builds/{id}/logs (internal) --------------------------

type internalLogBody struct {
	// Stream is "stdout" or "stderr".
	Stream string `json:"stream"`
	// Text is the single log line (no trailing newline required).
	Text string `json:"text"`
	// Lines, when set, batches multiple lines in one POST (each appended in
	// order). Text is appended first if both are set.
	Lines []string `json:"lines,omitempty"`
}

func (h *handlers) internalAppendLog(w http.ResponseWriter, r *http.Request) {
	buildID := chi.URLParam(r, "id")
	var body internalLogBody
	if err := decodeJSON(r, &body); err != nil {
		bodyError(w, r, err)
		return
	}
	lines := body.Lines
	if body.Text != "" {
		lines = append([]string{body.Text}, lines...)
	}
	lastSeq, err := h.deps.Service.AppendLog(r.Context(), buildID, body.Stream, lines)
	if err != nil {
		h.serviceError(w, r, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{
		"build_id": buildID,
		"seq":      lastSeq,
	})
}

// --- POST /internal/v1/builds/{id}/heartbeat (internal) ---------------------

func (h *handlers) internalHeartbeat(w http.ResponseWriter, r *http.Request) {
	buildID := chi.URLParam(r, "id")
	b, err := h.deps.Service.Heartbeat(r.Context(), buildID)
	if err != nil {
		h.serviceError(w, r, err)
		return
	}
	// The runner consults `status` to detect a server-side cancel.
	writeJSON(w, http.StatusOK, map[string]any{
		"build_id": b.ID,
		"status":   b.Status,
	})
}

// --- POST /v1/builds --------------------------------------------------------

type submitBody struct {
	Platform      string            `json:"platform,omitempty"`
	Source        string            `json:"source,omitempty"`
	GitURL        string            `json:"git_url"`
	GitRef        string            `json:"git_ref"`
	XcodeVersion  string            `json:"xcode_version,omitempty"`
	BuildCommand  string            `json:"build_command"`
	SigningTeamID string            `json:"signing_team_id,omitempty"`
	EnvVars       map[string]string `json:"env_vars,omitempty"`
	Secrets       map[string]string `json:"secrets,omitempty"`
	ArtifactPaths []string          `json:"artifact_paths,omitempty"`
	OnFailure     []string          `json:"artifact_paths_on_failure,omitempty"`
	TimeoutSecs   int               `json:"timeout_secs,omitempty"`
	LeaseSecs     int               `json:"lease_secs,omitempty"`
	Nonce         string            `json:"nonce,omitempty"`
	WebhookURL    string            `json:"webhook_url,omitempty"`
	WebhookSecret string            `json:"webhook_secret,omitempty"`
}

type submitResponse struct {
	BuildID   string        `json:"build_id"`
	Status    builds.Status `json:"status"`
	StatusURL string        `json:"status_url"`
	LogsURL   string        `json:"logs_url"`
	SourceURL string        `json:"source_url,omitempty"`
	Build     *builds.View  `json:"build"`
	// RoomLeft and Warning are what builds.Service.RoomLeft says.
	RoomLeft *int64 `json:"room_left_bytes,omitempty"`
	Warning  string `json:"warning,omitempty"`
}

func (h *handlers) submitBuild(w http.ResponseWriter, r *http.Request) {
	id, ok := auth.IdentityFrom(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "no_identity", "identity missing")
		return
	}
	key, err := idempotencyKey(r)
	if err != nil {
		h.serviceError(w, r, err)
		return
	}
	var body submitBody
	if err := decodeJSON(r, &body); err != nil {
		bodyError(w, r, err)
		return
	}
	// Premium-tier gate on webhooks — only "pro" and "enterprise" plans
	// may register a webhook target.
	if body.WebhookURL != "" && id.Plan != "pro" && id.Plan != "enterprise" {
		refuse(w, http.StatusForbidden, "plan_required",
			"webhooks require a pro or enterprise plan", "webhook_url")
		return
	}
	req := builds.SubmitRequest{
		Platform:      body.Platform,
		Source:        body.Source,
		GitURL:        body.GitURL,
		GitRef:        body.GitRef,
		XcodeVersion:  body.XcodeVersion,
		BuildCommand:  body.BuildCommand,
		SigningTeamID: body.SigningTeamID,
		EnvVars:       body.EnvVars,
		Secrets:       body.Secrets,
		ArtifactPaths: body.ArtifactPaths,
		TimeoutSecs:   body.TimeoutSecs,
		LeaseSecs:     body.LeaseSecs,
		Nonce:         body.Nonce,
		WebhookURL:    body.WebhookURL,
		WebhookSecret: body.WebhookSecret,
		Key:           key,
		APIKey:        id.KeyName,

		ArtifactPathsOnFailure: body.OnFailure,
	}
	b, err := h.deps.Service.Submit(r.Context(), id.WorkspaceID, id.UserID, id.Plan, req)
	if err != nil {
		h.serviceError(w, r, err)
		return
	}
	view := h.deps.Service.Views(r.Context(), b)[0]
	resp := submitResponse{
		BuildID:   b.ID,
		Status:    view.Status,
		StatusURL: fmt.Sprintf("/v1/builds/%s", b.ID),
		LogsURL:   fmt.Sprintf("/v1/builds/%s/logs", b.ID),
		Build:     view,
	}
	if b.Status == builds.StatusAwaitingSource {
		resp.SourceURL = fmt.Sprintf("/v1/builds/%s/source", b.ID)
	}
	if left, warning, err := h.deps.Service.RoomLeft(r.Context(), b); err == nil {
		resp.RoomLeft, resp.Warning = &left, warning
	} else {
		h.deps.Logger.Warn("room for results not known", slog.String("build_id", b.ID), slog.String("error", err.Error()))
	}
	writeJSON(w, http.StatusAccepted, resp)
}

// idempotencyKey returns the key of an order, "" if it has none. An empty one is refused:
// it comes from a script whose variable is not set, and would not do what they rely on.
func idempotencyKey(r *http.Request) (string, error) {
	keys := r.Header.Values("Idempotency-Key")
	if len(keys) == 0 {
		return "", nil
	}
	if len(keys) > 1 || keys[0] == "" {
		return "", &builds.ErrValidation{Field: "Idempotency-Key", Message: "must be there once and not be empty, or be left out"}
	}
	return keys[0], nil
}

// --- GET /v1/builds (list) --------------------------------------------------

type listResponse struct {
	Builds []*builds.View `json:"builds"`
	Count  int            `json:"count"`
}

// balance answers GET /v1/builds/credit and what gateway-bff asks for a signed-in person.
func (h *handlers) balance(w http.ResponseWriter, r *http.Request, workspace string) {
	b, err := h.deps.Service.Balance(r.Context(), workspace)
	if err != nil {
		h.serviceError(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, b)
}

func (h *handlers) listBuilds(w http.ResponseWriter, r *http.Request) {
	id, _ := auth.IdentityFrom(r.Context())
	f := builds.ListFilter{WorkspaceID: id.WorkspaceID}
	if s := r.URL.Query().Get("status"); s != "" {
		f.Status = builds.Status(s)
	}
	if limStr := r.URL.Query().Get("limit"); limStr != "" {
		if n, err := strconv.Atoi(limStr); err == nil && n > 0 {
			f.Limit = n
		}
	}
	bs, err := h.deps.Service.List(r.Context(), f)
	if err != nil {
		h.serviceError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, listResponse{Builds: h.deps.Service.Views(r.Context(), bs...), Count: len(bs)})
}

// --- GET /v1/builds/{id} ----------------------------------------------------

const (
	maxWait = time.Minute
	// waitPoll is how often a request that waits looks at the build.
	waitPoll = time.Second
)

// getBuild answers at once, or with ?wait=<seconds> when the status changes, at the latest after that
// time. A build that has ended is never waited for.
func (h *handlers) getBuild(w http.ResponseWriter, r *http.Request) {
	id, _ := auth.IdentityFrom(r.Context())
	wait, err := wholeNumber(r, "wait", 1, int(maxWait/time.Second), 0)
	if err != nil {
		h.serviceError(w, r, err)
		return
	}
	b, err := h.deps.Service.Ask(r.Context(), id.WorkspaceID, chi.URLParam(r, "id"))
	if err == nil && wait > 0 && !b.Status.Terminal() {
		b, err = h.changed(r.Context(), b, time.Duration(wait)*time.Second)
	}
	if err != nil {
		h.serviceError(w, r, err)
		return
	}
	h.writeBuild(w, r, http.StatusOK, b)
}

// changed returns b as soon as the customer reads another status than now, or when wait is over or
// this service stops. It asks the store, so that it does not matter which replica hears of the change.
func (h *handlers) changed(ctx context.Context, b *builds.Build, wait time.Duration) (*builds.Build, error) {
	done, err := h.deps.Service.Follow(b.WorkspaceID)
	if err != nil {
		return nil, err
	}
	defer done()
	ctx, stop := sharedserver.UntilStop(ctx)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	// Whether it still waits in the queue only workloads-svc knows.
	status := func() builds.Status { return h.deps.Service.Views(ctx, b)[0].Status }
	tick := time.NewTicker(waitPoll)
	defer tick.Stop()
	for before := status(); ; {
		select {
		case <-ctx.Done():
			return b, nil
		case <-tick.C:
		}
		// Unlike an open log this is a sign of the customer: it ends within the minute.
		if next, err := h.deps.Service.Ask(ctx, b.WorkspaceID, b.ID); err == nil {
			b = next
		}
		if status() != before {
			return b, nil
		}
	}
}

// wholeNumber reads a number of the query. It returns otherwise if that is not there.
func wholeNumber(r *http.Request, name string, least, most, otherwise int) (int, error) {
	q := r.URL.Query()
	if !q.Has(name) {
		return otherwise, nil
	}
	n, err := strconv.Atoi(q.Get(name))
	if err != nil || n < least || n > most {
		return 0, &builds.ErrValidation{Field: name, Message: fmt.Sprintf("must be a whole number from %d to %d", least, most)}
	}
	return n, nil
}

// --- DELETE /v1/builds/{id} -------------------------------------------------

func (h *handlers) cancelBuild(w http.ResponseWriter, r *http.Request) {
	id, _ := auth.IdentityFrom(r.Context())
	buildID := chi.URLParam(r, "id")
	reason := r.URL.Query().Get("reason")
	if reason == "" {
		reason = "customer_requested"
	}
	b, err := h.deps.Service.Cancel(r.Context(), id.WorkspaceID, buildID, reason)
	if err != nil {
		h.serviceError(w, r, err)
		return
	}
	h.writeBuild(w, r, http.StatusAccepted, b)
}

// --- DELETE /v1/builds/{id}/lease --------------------------------------------

func (h *handlers) endLease(w http.ResponseWriter, r *http.Request) {
	id, _ := auth.IdentityFrom(r.Context())
	b, err := h.deps.Service.EndLease(r.Context(), id.WorkspaceID, chi.URLParam(r, "id"))
	if err != nil {
		h.serviceError(w, r, err)
		return
	}
	h.writeBuild(w, r, http.StatusOK, b)
}

// --- GET /v1/xcode-versions -------------------------------------------------

func (h *handlers) listXcodeVersions(w http.ResponseWriter, _ *http.Request) {
	forNone := []string{}
	for _, one := range xcode.ForNone() {
		forNone = append(forNone, one.Version)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"versions": xcode.Approved(),
		"default":  xcode.DefaultVersion,
		// What a build gets that asks for the default, or another one of any_of: the one that its
		// Mac has.
		"resolves_to": xcode.Latest,
		"any_of":      forNone,
	})
}

// --- dispatch token guard ---------------------------------------------------

// dispatchTokenMiddleware gates internal endpoints. workloads-svc reaches
// these with the dispatch token configured at deploy time
// (BUILD_GATEWAY_DISPATCH_TOKEN). A final status posted here is recorded as the
// provider's share, so a gateway without a token refuses every such call.
func (h *handlers) dispatchTokenMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if h.deps.DispatchToken == "" {
			writeError(w, http.StatusServiceUnavailable, "no_dispatch_token",
				"BUILD_GATEWAY_DISPATCH_TOKEN is not configured")
			return
		}
		if !svcauth.Equal(r.Header.Get("X-Iogrid-Dispatch-Token"), h.deps.DispatchToken) {
			writeError(w, http.StatusUnauthorized, "bad_dispatch_token",
				"missing or invalid X-Iogrid-Dispatch-Token")
			return
		}
		h.deps.Callers.Count(r, workload.WorkloadsSvc)
		next.ServeHTTP(w, r)
	})
}

// onlyIDs answers for every {id} that no build can have, so nothing is asked of the
// database for it.
func onlyIDs(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !builds.IsID(chi.URLParam(r, "id")) {
			notFound(w)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// noPhones: the opening of a phone of "My phones" is no build for a key. A person may be signed in on that phone, and whoever cancels its
// machine here ends it without a last save. A key has its own phones at /v1/phones (ADR 0013).
func (h *handlers) noPhones(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, _ := auth.IdentityFrom(r.Context())
		// The limits of the routes begin behind this, and some of them have none.
		ask, cancel := context.WithTimeout(r.Context(), time.Minute)
		b, err := h.deps.Service.Get(ask, id.WorkspaceID, chi.URLParam(r, "id"))
		cancel()
		switch {
		case err != nil: // nobody knows what it is
			h.serviceError(w, r, err)
		case b.OpensPhone():
			notFound(w)
		default:
			next.ServeHTTP(w, r)
		}
	})
}

// --- helpers ----------------------------------------------------------------

// writeJSON serialises v as JSON with the given status code.
func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// writeError emits a stable error envelope. All gateway errors share this
// shape so customer-side clients can branch on `code`.
func writeError(w http.ResponseWriter, status int, code, message string) {
	refuse(w, status, code, message, "")
}

// refuse is writeError for a request with one thing in it that is wrong: field is its name
// in the body, or that of the header.
func refuse(w http.ResponseWriter, status int, code, message, field string) {
	body := map[string]string{"error": code, "message": message}
	if field != "" {
		body["field"] = field
	}
	writeJSON(w, status, body)
}

// fieldOf returns the name of the field that decodeJSON did not accept, "" if it was
// something else.
func fieldOf(err error) string {
	var wrong *json.UnmarshalTypeError
	if errors.As(err, &wrong) {
		return wrong.Field
	}
	// encoding/json has no type for this one.
	quoted, _ := strings.CutPrefix(err.Error(), "json: unknown field ")
	name, _ := strconv.Unquote(quoted)
	return name
}

// bodyError answers a request whose body cannot be read. The command asks again after a 408,
// and takes a 400 as the last word.
func bodyError(w http.ResponseWriter, r *http.Request, err error) {
	status, code := sharedserver.BodyStatus(err), "invalid_body"
	switch status {
	case http.StatusRequestTimeout:
		code = "late_body"
	case http.StatusRequestEntityTooLarge:
		code = "too_large"
	}
	a := fault.Of(r, status, code, err)
	refuse(w, a.Status, a.Code, a.Message, fieldOf(err))
}

func notFound(w http.ResponseWriter) {
	writeError(w, http.StatusNotFound, "not_found", "build not found")
}

// writeBuild answers with b as the customer sees it.
func (h *handlers) writeBuild(w http.ResponseWriter, r *http.Request, status int, b *builds.Build) {
	v := h.deps.Service.Views(r.Context(), b)[0]
	returned := v.Artifacts
	if v.Status != builds.StatusSucceeded {
		returned = v.ArtifactsOnFailure
	}
	if v.Status.Terminal() && len(returned) > 0 && v.Statement == nil {
		v.StatementNote = "the " + b.Host() + " has not signed what it returned; if its program can do that and has reported the end of the build, the log says why"
	}
	writeJSON(w, status, v)
}

// serviceError translates Service-layer errors into HTTP responses.
func (h *handlers) serviceError(w http.ResponseWriter, r *http.Request, err error) { Fail(w, r, err) }

// Fail answers with an error of builds.Service, for the routes of other packages too.
func Fail(w http.ResponseWriter, r *http.Request, err error) {
	var ve *builds.ErrValidation
	var problem *archive.Problem
	var no *credit.Refusal
	switch {
	case errors.As(err, &no):
		noCredit(w, no)
	case errors.Is(err, builds.ErrBillingUnavailable):
		w.Header().Set("Retry-After", "10")
		writeError(w, http.StatusServiceUnavailable, "billing_unavailable", builds.ErrBillingUnavailable.Error())
	case errors.As(err, &ve):
		refuse(w, http.StatusBadRequest, "validation_failed", ve.Error(), ve.Field)
	case errors.Is(err, builds.ErrKeyReused):
		refuse(w, http.StatusUnprocessableEntity, "idempotency_key_reused", err.Error(), "Idempotency-Key")
	case errors.As(err, &problem):
		writeError(w, http.StatusUnprocessableEntity, problem.Code, problem.Error())
	case errors.Is(err, store.ErrNotFound):
		notFound(w)
	case errors.Is(err, builds.ErrWorkspaceClosed): // while this request was on its way
		writeError(w, http.StatusGone, "workspace_closed", "this workspace is closed, its owner has deleted the account")
	case errors.Is(err, builds.ErrNoSuchFile):
		writeError(w, http.StatusNotFound, "no_such_file", err.Error())
	case errors.Is(err, builds.ErrInvalidTransition):
		writeError(w, http.StatusConflict, "invalid_transition", err.Error())
	case errors.Is(err, builds.ErrOtherSource):
		writeError(w, http.StatusConflict, "other_source", err.Error())
	case errors.Is(err, workloadclient.ErrAlreadyTerminal):
		writeError(w, http.StatusConflict, "already_terminal", "build already terminal")
	case errors.Is(err, builds.ErrTooLarge):
		writeError(w, http.StatusRequestEntityTooLarge, "too_large", err.Error())
	case errors.Is(err, builds.ErrTooMuchStored):
		writeError(w, http.StatusRequestEntityTooLarge, "too_much_stored", err.Error())
	case errors.Is(err, builds.ErrStoreFull):
		writeError(w, http.StatusInsufficientStorage, "store_full", err.Error())
	case errors.Is(err, builds.ErrStoreAway):
		// 507 as well for a file that comes in: no proxy on the way says that, so the Mac
		// knows whose word it is. One that goes out may be asked for again.
		status := http.StatusInsufficientStorage
		if r.Method == http.MethodGet {
			status = http.StatusServiceUnavailable
			w.Header().Set("Retry-After", "10")
		}
		writeError(w, status, "store_unavailable", err.Error())
	case errors.Is(err, builds.ErrTooManyBuilds):
		w.Header().Set("Retry-After", "30")
		writeError(w, http.StatusTooManyRequests, "too_many_builds", err.Error())
	case errors.Is(err, builds.ErrTooManyReaders):
		w.Header().Set("Retry-After", "30")
		writeError(w, http.StatusTooManyRequests, "too_many_log_readers", err.Error())
	case errors.Is(err, builds.ErrChecksum):
		writeError(w, http.StatusBadRequest, "checksum_mismatch", err.Error())
	case errors.Is(err, builds.ErrBrokenOff):
		writeError(w, http.StatusBadRequest, "transfer_broke_off", err.Error())
	case errors.Is(err, builds.ErrPlatformOff):
		writeError(w, http.StatusServiceUnavailable, "platform_off", err.Error())
	case errors.Is(err, builds.ErrNoObjectStore):
		writeError(w, http.StatusServiceUnavailable, "no_object_store", err.Error())
	case errors.Is(err, builds.ErrNoSecretsKey):
		writeError(w, http.StatusServiceUnavailable, "no_secrets_key", err.Error())
	case errors.Is(err, builds.ErrBusy):
		w.Header().Set("Retry-After", "10")
		writeError(w, http.StatusServiceUnavailable, "busy", err.Error())
	default:
		a := fault.New(r, err, fault.TryAgain)
		code := "internal_error"
		if a.Code == fault.Unavailable {
			code = a.Code
			w.Header().Set("Retry-After", "10")
		}
		writeError(w, a.Status, code, a.Message)
	}
}

// noCredit answers an order that got no credit. The numbers are whole numbers of
// 0.000000001 GRID, as strings, because JSON readers round such large ones.
func noCredit(w http.ResponseWriter, no *credit.Refusal) {
	body := map[string]string{"error": no.Code}
	status := http.StatusForbidden
	switch no.Code {
	case credit.Insufficient:
		status = http.StatusPaymentRequired
		body["needed"] = strconv.FormatInt(int64(no.Needed), 10)
		body["available"] = strconv.FormatInt(int64(no.Available), 10)
		body["message"] = fmt.Sprintf("not enough credit: this build reserves %s, the most it can cost within its timeout_secs, and your workspace has %s. "+
			"Add credit, or order it with a smaller timeout_secs", no.Needed, no.Available)
	case credit.TryLater:
		status = http.StatusTooManyRequests
		w.Header().Set("Retry-After", strconv.Itoa(max(1, int(no.RetryAfter/time.Second))))
		body["reason"], body["message"] = no.Reason, no.Message
	case credit.DailyLimit:
		status = http.StatusTooManyRequests
		w.Header().Set("Retry-After", "3600") // what was charged leaves the 24 hours one build after the other
		body["message"] = no.Message
	case credit.Frozen:
		body["message"] = "the credit of your workspace is frozen, so it cannot order builds; write to support"
	default:
		body["message"] = no.Message
	}
	writeJSON(w, status, body)
}

const (
	// maxJSON is for an order, 256 KB of variables and secrets, which are longer in JSON; and
	// for a statement.
	maxJSON = 1 << 20
	// maxInternalJSON is what workloads-svc takes from a Mac. JSON written by Go is longer
	// than what came: it has six bytes for each <, > and &.
	maxInternalJSON = 4 << 20
)

func decodeJSON(r *http.Request, into any) error {
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	return dec.Decode(into)
}

// writeSSE emits a single LogLine as an SSE event. The Seq is used as the
// SSE `id:` so reconnecting clients can resume via Last-Event-ID.
func writeSSE(w io.Writer, line builds.LogLine) error {
	payload, err := json.Marshal(line) // has no line break
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "id: %d\nevent: log\ndata: %s\n\n", line.Seq, payload)
	return err
}
