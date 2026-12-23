package workloadclient

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
)

func TestSubmitSendsBothTokens(t *testing.T) {
	var service, dispatch string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		service, dispatch = svcauth.Bearer(r.Header), r.Header.Get("X-Iogrid-Dispatch-Token")
		w.Header().Set("Content-Type", "application/proto")
	}))
	defer srv.Close()
	client := &http.Client{Transport: WithDispatchToken("dispatch", svcauth.Transport("service", nil))}
	_, _ = NewConnect(srv.URL, client).Submit(context.Background(), SubmitRequest{BuildID: "b", GitURL: "https://example.org/x.git"})
	if service != "service" || dispatch != "dispatch" {
		t.Errorf("sent service token %q, dispatch token %q", service, dispatch)
	}
}
