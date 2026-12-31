// Package server holds the HTTP route definitions for the workloads-svc microservice.
//
// Customer workload submission, scheduling, dispatch, retry/failover, result delivery.
//
// The Connect-Go handlers from the two pb services (WorkloadSubmission,
// WorkloadDispatch) are mounted under their canonical
// `/iogrid.workloads.v1.<svc>/` paths. The `/v1/` JSON envelope kept from
// the scaffolding stays in place for the gateway-bff service-discovery
// probe.
package server

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"time"

	"connectrpc.com/connect"
	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/workloads/v1/workloadsv1connect"
	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/dispatcher"
	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/handlers"
	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/fault"
	"github.com/iogrid/iogrid/coordinator/shared/kept"
	"github.com/iogrid/iogrid/coordinator/shared/providerauth"
	sharedserver "github.com/iogrid/iogrid/coordinator/shared/server"
	"github.com/iogrid/iogrid/coordinator/shared/workload"
)

// Deps bundles the injected dependencies so tests can swap them out.
type Deps struct {
	Store      store.Store
	Dispatcher *dispatcher.D
	Log        *slog.Logger
	// ProviderEndpointTemplate is the host:port advertised to the
	// proxy-gateway as the dial target for any connected daemon's
	// traffic — wired through to DispatchHandler.ProviderEndpointTemplate.
	// Empty == feature off (proxy-gateway uses its dev pool).
	ProviderEndpointTemplate string
	// BuildGateway passes status, log and files of iOS builds on to the
	// build-gateway's internal API. nil == not configured.
	BuildGateway handlers.BuildGatewayForwarder
	// ProgramLogs passes on what a customer's program has written. nil == not configured.
	ProgramLogs handlers.ProgramLogs
	// PollWait is how long a Mac waits for its answer while there is nothing new for it, see
	// dispatcher.Ask. 0: not at all.
	PollWait time.Duration
	// Callers counts who submits the iOS builds.
	Callers *workload.Receiver
	// keys are those of MountGuarded: a Dispatch stream asks for its own again and again.
	keys providerauth.KeyFunc
}

// LargerBodies are the routes that take more than the usual size of a body.
var LargerBodies = map[string]int64{
	"POST /v1/providers/{providerID}/assigned-workloads/{attemptID}/status":                     maxJSON,
	"POST /v1/providers/{providerID}/assigned-workloads/{attemptID}/logs":                       maxJSON,
	"PUT /v1/providers/{providerID}/assigned-workloads/{attemptID}/artifacts/{name}":            sharedserver.OwnSize, // build-gateway counts
	"PUT /v1/providers/{providerID}/assigned-workloads/{attemptID}/artifacts-on-failure/{name}": sharedserver.OwnSize, // build-gateway counts
	"PUT /v1/providers/{providerID}/assigned-workloads/{attemptID}/statement":                   maxJSON,
	// These count each message themselves: see limit in Mount.
	"POST /" + workloadsv1connect.WorkloadSubmissionServiceName + "/*": sharedserver.OwnSize,
	"POST /" + workloadsv1connect.WorkloadDispatchServiceName + "/*":   sharedserver.OwnSize,
}

// Mount attaches the workloads-svc routes onto the shared chi router. Called by main()
// after /healthz, /readyz, /metrics are already wired up by the shared
// bootstrap.
func Mount(deps Deps) func(chi.Router) {
	return func(r chi.Router) {
		r.Route("/v1", func(r chi.Router) {
			r.Get("/", indexHandler)
			// The calls of a Mac about its iOS builds (ADR 0003). It asks and is
			// never called: the edge drops what the service pushes (#705).
			idle := sharedserver.IdleLimit(time.Minute)
			r.Route("/providers/{providerID}/assigned-workloads", func(r chi.Router) {
				r.Get("/", assignedWorkloadsHandler(deps))
				r.Post("/{attemptID}/status", assignedWorkloadStatusHandler(deps))
				r.Post("/{attemptID}/logs", assignedWorkloadLogsHandler(deps))
				r.With(idle).Get("/{attemptID}/source", assignedWorkloadSourceHandler(deps))
				r.With(idle).Put("/{attemptID}/artifacts/{name}", assignedWorkloadArtifactHandler(deps, "artifacts"))
				r.With(idle).Put("/{attemptID}/artifacts-on-failure/{name}", assignedWorkloadArtifactHandler(deps, "artifacts-on-failure"))
				r.With(idle).Put("/{attemptID}/statement", assignedWorkloadStatementHandler(deps))
			})
		})

		r.Post("/internal/v1/providers/{providerID}/release", releaseHandler(deps))
		if closer, ok := deps.Store.(store.Closer); ok {
			r.Delete("/internal/v1/workspaces/{workspace}", CloseWorkspace(closer))
			r.Delete("/internal/v1/people/{person}", EndPerson(closer))
		}
		if keeper, ok := deps.Store.(kept.Keeper); ok {
			r.Post(kept.Path, keeper.Kept())
		}
		r.Post("/internal/v1/providers/{providerID}/switch-off", switchOffHandler(deps))
		r.Get("/internal/v1/macs", macsHandler(deps))
		if overseer, ok := deps.Store.(store.Overseer); ok {
			mountOverview(r, overseer)
		}

		sub := handlers.NewSubmissionHandler(deps.Store, deps.Dispatcher, deps.Log)
		disp := handlers.NewDispatchHandler(deps.Store, deps.Dispatcher, deps.Log)
		disp.ProviderEndpointTemplate = deps.ProviderEndpointTemplate
		disp.BuildGateway = deps.BuildGateway
		disp.Keys = deps.keys

		// Any paired machine may open the Dispatch stream, and a message is held in memory.
		limit := connect.WithReadMaxBytes(4 << 20)
		for _, mount := range []func() (string, http.Handler){
			func() (string, http.Handler) {
				return workloadsv1connect.NewWorkloadSubmissionServiceHandler(sub, limit, connect.WithInterceptors(fault.Interceptor(), onlyBuildGateway))
			},
			func() (string, http.Handler) {
				return workloadsv1connect.NewWorkloadDispatchServiceHandler(disp, limit, connect.WithInterceptors(fault.Interceptor(), ownFrames{deps.Store, deps.Log}))
			},
		} {
			path, h := mount()
			r.Mount(path, sharedserver.EndlessBody(h, workloadsv1connect.WorkloadDispatchServiceDispatchProcedure))
		}
	}
}

// indexHandler returns a stable JSON envelope identifying the service. Used
// by smoke tests and the gateway-bff service discovery probe.
func indexHandler(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]string{
		"service": "workloads-svc",
		"status":  "ok",
	})
}
