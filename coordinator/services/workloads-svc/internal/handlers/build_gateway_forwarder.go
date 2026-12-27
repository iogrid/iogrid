package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/dispatcher"
	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/fault"
	"github.com/iogrid/iogrid/coordinator/shared/workload"
)

// BuildGatewayForwarder pushes iOS-build status updates back to the
// build-gateway's internal callback API. The daemon reports build progress on
// the dispatch stream as WorkloadStatusUpdate frames; workloads-svc persists
// them (its own store) AND — for iOS builds — forwards them to the
// build-gateway so the customer-facing build record (status, exit code, SSE
// log tail) advances. Without this hop the build-gateway only ever knows
// "dispatched" and never "running"/"succeeded".
//
// The seam is the workload's "build_id" label, which the build-gateway stamps
// on every submission (see build-gateway workloadclient ConnectClient).
type BuildGatewayForwarder interface {
	// ForwardStatus POSTs a status transition to the build-gateway for the
	// given build id. providerID is the daemon that ran the attempt — the
	// gateway records it so a finished build can be metered to the right
	// provider's earnings (#744); "" when unknown. Best-effort: a forwarding
	// error is logged by the caller, never fails the daemon's stream.
	ForwardStatus(ctx context.Context, buildID, providerID, status, note string, exitCode int32) error
	// ForwardLogs POSTs one or more build-log lines to the build-gateway's
	// internal log endpoint for the given build id, so the customer's
	// `GET /v1/builds/{id}/logs` SSE tail shows them live (#763). stream is
	// "stdout" or "stderr". ErrBuildOver: the build has ended there.
	ForwardLogs(ctx context.Context, buildID, stream string, lines []string) error
	// ServeFile passes a file request of a Mac on to {base}/internal/v1/builds/
	// {id}/{file} and the answer back, both as a stream.
	ServeFile(w http.ResponseWriter, r *http.Request, from Attempt, file string)
}

// Attempt tells the build-gateway which of the Macs that had the build is meant.
type Attempt struct {
	BuildID, ProviderID, ID string
	Round                   int // see store.Workload.Round
}

// ErrBuildOver is returned when the build-gateway answers 409.
var ErrBuildOver = errors.New("the build has already ended")

// HTTPBuildGatewayForwarder is the production BuildGatewayForwarder: it POSTs
// to {baseURL}/internal/v1/builds/{id}/status with the shared dispatch token.
type HTTPBuildGatewayForwarder struct {
	// BaseURL is the build-gateway internal base (e.g.
	// "http://build-gateway.iogrid.svc.cluster.local:8080"). No trailing slash.
	BaseURL string
	// DispatchToken is the shared secret guarding the build-gateway internal
	// routes (X-Iogrid-Dispatch-Token). May be empty in dev.
	DispatchToken string
	client        *http.Client
	files         http.RoundTripper
}

// NewHTTPBuildGatewayForwarder wires a forwarder.
func NewHTTPBuildGatewayForwarder(baseURL, dispatchToken string) *HTTPBuildGatewayForwarder {
	to := map[string]string{workload.BuildGateway: baseURL}
	return &HTTPBuildGatewayForwarder{
		BaseURL:       strings.TrimRight(baseURL, "/"),
		DispatchToken: dispatchToken,
		client:        &http.Client{Timeout: 5 * time.Second, Transport: workload.Transport(nil, to)},
		files:         workload.Transport(fileTransport, to),
	}
}

// call does a short request to /internal/v1/builds/{id}/{what} and decodes the
// answer into out unless that is nil.
func (f *HTTPBuildGatewayForwarder) call(ctx context.Context, method, buildID, what string, in, out any) error {
	return f.callAt(ctx, method, f.url(buildID, what), what, in, out)
}

func (f *HTTPBuildGatewayForwarder) callAt(ctx context.Context, method, target, what string, in, out any) error {
	var body io.Reader
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		return fmt.Errorf("build-gateway %s: %w", what, err)
	}
	req.Header.Set("Content-Type", "application/json")
	if f.DispatchToken != "" {
		req.Header.Set("X-Iogrid-Dispatch-Token", f.DispatchToken)
	}
	resp, err := f.client.Do(req)
	if err != nil {
		return fmt.Errorf("build-gateway %s: %w", what, err)
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusConflict:
		return ErrBuildOver
	case resp.StatusCode == http.StatusNotFound:
		return dispatcher.ErrNoJob
	case resp.StatusCode >= 300:
		return fmt.Errorf("build-gateway %s: status %d", what, resp.StatusCode)
	case out == nil:
		return nil
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(out)
}

func (f *HTTPBuildGatewayForwarder) url(buildID, what string) string {
	return f.BaseURL + "/internal/v1/builds/" + url.PathEscape(buildID) + "/" + what
}

// Job is dispatcher.D.Job.
func (f *HTTPBuildGatewayForwarder) Job(ctx context.Context, buildID string) (map[string]json.RawMessage, error) {
	var job map[string]json.RawMessage
	err := f.call(ctx, http.MethodGet, buildID, "job", nil, &job)
	if errors.Is(err, ErrBuildOver) {
		err = store.ErrInvalidState
	}
	return job, err
}

// fileTransport has no limit for a request: a file may take long. The build-gateway
// cuts off a side that stands still.
var fileTransport = &http.Transport{
	DialContext:           (&net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
	MaxIdleConnsPerHost:   8,
	IdleConnTimeout:       90 * time.Second,
	ExpectContinueTimeout: 5 * time.Second,
}

// ServeFile implements BuildGatewayForwarder.
func (f *HTTPBuildGatewayForwarder) ServeFile(w http.ResponseWriter, r *http.Request, from Attempt, file string) {
	target, err := url.Parse(f.url(from.BuildID, file))
	if err != nil {
		http.Error(w, "bad file name", http.StatusBadRequest)
		return
	}
	proxy := &httputil.ReverseProxy{
		Transport: f.files,
		Rewrite: func(p *httputil.ProxyRequest) {
			p.Out.URL, p.Out.Host = target, target.Host
			// Only what a file needs. The credential of the Mac stays here.
			in := p.Out.Header
			p.Out.Header = http.Header{}
			for _, h := range []string{"Range", "If-Range", "X-Iogrid-Sha256"} {
				if v := in.Get(h); v != "" {
					p.Out.Header.Set(h, v)
				}
			}
			// The body only after a yes: a refusal then reaches the Mac at once.
			if p.Out.ContentLength != 0 {
				p.Out.Header.Set("Expect", "100-continue")
			}
			p.Out.Header.Set("X-Iogrid-Given-Back", strconv.Itoa(from.Round))
			p.Out.Header.Set("X-Iogrid-Provider-Id", from.ProviderID)
			p.Out.Header.Set("X-Iogrid-Attempt-Id", from.ID)
			if f.DispatchToken != "" {
				p.Out.Header.Set("X-Iogrid-Dispatch-Token", f.DispatchToken)
			}
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			w.Header().Set("Retry-After", "15")
			fault.Text(w, r, http.StatusInternalServerError, fmt.Errorf("file of build %s not passed on: %w", from.BuildID, err))
		},
	}
	proxy.ServeHTTP(w, r)
}

type buildGatewayStatusBody struct {
	Status     string `json:"status"`
	Note       string `json:"note,omitempty"`
	ExitCode   int32  `json:"exit_code,omitempty"`
	ProviderID string `json:"provider_id,omitempty"`
}

// ForwardStatus implements BuildGatewayForwarder.
func (f *HTTPBuildGatewayForwarder) ForwardStatus(ctx context.Context, buildID, providerID, status, note string, exitCode int32) error {
	return f.call(ctx, http.MethodPost, buildID, "status",
		buildGatewayStatusBody{Status: status, Note: note, ExitCode: exitCode, ProviderID: providerID}, nil)
}

type buildGatewayLogBody struct {
	Stream string   `json:"stream"`
	Text   string   `json:"text,omitempty"`
	Lines  []string `json:"lines,omitempty"`
}

// ForwardLogs implements BuildGatewayForwarder. Posts the lines as a single
// batch to {baseURL}/internal/v1/builds/{id}/logs.
func (f *HTTPBuildGatewayForwarder) ForwardLogs(ctx context.Context, buildID, stream string, lines []string) error {
	if len(lines) == 0 {
		return nil
	}
	if stream == "" {
		stream = "stdout"
	}
	return f.call(ctx, http.MethodPost, buildID, "logs", buildGatewayLogBody{Stream: stream, Lines: lines}, nil)
}

// buildIDFromWorkload returns the build-gateway build id stamped on the
// workload's labels at submission time, or "" if this isn't a gateway-
// originated iOS build.
func buildIDFromWorkload(w *store.Workload) string {
	if w == nil || w.Labels == nil {
		return ""
	}
	return w.Labels["build_id"]
}
