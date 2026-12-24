package server

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/workloads/v1/workloadsv1connect"
	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/dispatcher"
	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/handlers"
	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/providerauth"
	"github.com/iogrid/iogrid/coordinator/shared/workload"
	"github.com/iogrid/iogrid/coordinator/shared/workload/workloadtest"
)

// The table of docs/adr/0004-paying-for-builds.md, section 8.
func TestWhoCallsIsCounted(t *testing.T) {
	cluster := workloadtest.New(t)
	cluster.Setenv(t, workload.WorkloadsSvc)
	st := store.NewInMemory()
	r := chi.NewRouter()
	MountGuarded(Deps{
		Store: st, Dispatcher: dispatcher.New(st, nil), BuildGateway: &lockedForwarder{},
		Callers: workload.NewReceiver(workload.WorkloadsSvc, slog.New(slog.DiscardHandler)),
	}, svcToken, dspToken, func(context.Context, string) ([]byte, error) { return nil, providerauth.ErrInvalid })(r)

	call := func(procedure, dispatchToken string) func() *http.Request {
		return func() *http.Request {
			req := httptest.NewRequest("POST", procedure, strings.NewReader("{}"))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer "+svcToken)
			req.Header.Set("X-Iogrid-Dispatch-Token", dispatchToken)
			return req
		}
	}
	const submit = workloadsv1connect.WorkloadSubmissionServiceSubmitWorkloadProcedure
	// Refused for what is in the body (400), with a wrong secret for that (401).
	cluster.Door(t, workload.WorkloadsSvc, r, call(submit, dspToken), "Authorization", workload.BuildGateway)
	// What is no build comes from others too, which have no dispatch token.
	cluster.NoDoor(t, workload.WorkloadsSvc, r, call(submit, ""))
	cluster.NoDoor(t, workload.WorkloadsSvc, r, call(workloadsv1connect.WorkloadSubmissionServiceListWorkloadsProcedure, dspToken))
}

// The calls about a build to build-gateway, files too, say who makes them, and
// what the Mac sends in that header does not go on.
func TestForwarderShowsWhoItIs(t *testing.T) {
	cluster := workloadtest.New(t)
	var got []string
	gateway := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		got = append(got, r.Header.Get(workload.Header))
	}))
	defer gateway.Close()
	for _, shown := range []bool{true, false} {
		if shown {
			cluster.Setenv(t, workload.WorkloadsSvc, workload.BuildGateway)
		} else {
			t.Setenv(workload.DirVar, t.TempDir())
		}
		got = nil
		fwd := handlers.NewHTTPBuildGatewayForwarder(gateway.URL, dspToken)
		if err := fwd.ForwardStatus(t.Context(), "b1", provA, "succeeded", "", 0); err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest("GET", "/", nil)
		req.Header.Set(workload.Header, "from-the-mac")
		fwd.ServeFile(httptest.NewRecorder(), req, handlers.Attempt{BuildID: "b1", ProviderID: provA, ID: attA}, "source")
		if len(got) != 2 {
			t.Fatalf("%d calls", len(got))
		}
		for i, token := range got {
			if token == "from-the-mac" || (token != "") != shown {
				t.Errorf("call %d, a token is there: %v; sent: %v", i, shown, token != "")
			}
		}
	}
}
