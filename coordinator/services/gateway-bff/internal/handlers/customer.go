package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/sse"

	billingv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/billing/v1"
	commonv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/common/v1"
	workloadsv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/workloads/v1"
)

// CreateAPIKey issues a fresh customer API key. The plaintext is
// returned ONCE — clients must persist it client-side, the server will
// never reveal it again.
//
//	POST /api/v1/customer/api-keys
//	  { workspace_id, label, scope, daily_limit }
//	-> 201 { id, workspace_id, label, prefix, scope, daily_limit, created_at, plaintext }
//
// scope is empty, or "builds" for a key that orders builds, reads the balance and makes links to install what was built,
// and does nothing else. Such a key may have a daily_limit, a text with nano-GRID. A key for programs, or for the AI
// alone, a program asks for itself (/connect/app).
func (a *API) CreateAPIKey(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.FromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthenticated", "valid Bearer token required")
		return
	}
	var body struct {
		WorkspaceID string `json:"workspace_id"`
		Label       string `json:"label"`
		Scope       string `json:"scope"`
		DailyLimit  *int64 `json:"daily_limit,string"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeFailure(w, r, http.StatusBadRequest, "bad_request", err)
		return
	}
	wsID, ok := parseUUIDParam(w, body.WorkspaceID, "workspace_id")
	if !ok {
		return
	}
	if body.Scope != "" && body.Scope != "builds" {
		writeError(w, http.StatusBadRequest, "bad_request", "scope is empty or builds")
		return
	}
	var limit int64
	if body.DailyLimit != nil {
		// billing-svc cannot tell a limit of 0 from none: a key that is to spend nothing would spend everything.
		if limit = *body.DailyLimit; limit <= 0 || body.Scope == "" {
			writeError(w, http.StatusBadRequest, "bad_request", "daily_limit is above 0, and only a key for builds has one. Without it the key has no limit")
			return
		}
	}
	if !a.mayChange(w, r, wsID) {
		return
	}
	k, err := a.APIKeyStore.Create(r.Context(), wsID, claims.UserID(), NewKey{body.Label, body.Scope, limit})
	if err != nil {
		writeFault(w, r, err)
		return
	}
	if err := a.noteKey(r.Context(), madeKey{k.ID, wsID}, claims.UserID()); err != nil {
		writeTold(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, k)
}

// ListAPIKeys returns every key for a workspace (plaintexts stripped). "no_maker" marks one from before
// ioGrid wrote down who makes a key: it does not end when its maker goes. The devices that the owner has signed in for the
// VPN are not among them: a team sees the keys of its work, and not what its owner has at home.
//
//	GET /api/v1/customer/api-keys?workspace_id=<UUID>
func (a *API) ListAPIKeys(w http.ResponseWriter, r *http.Request) {
	if _, ok := auth.FromContext(r.Context()); !ok {
		writeError(w, http.StatusUnauthorized, "unauthenticated", "valid Bearer token required")
		return
	}
	wsID, ok := parseUUIDParam(w, r.URL.Query().Get("workspace_id"), "workspace_id")
	if !ok {
		return
	}
	if !a.requireWorkspaceAccess(w, r, wsID) { // #688 IDOR guard
		return
	}
	keys, err := a.APIKeyStore.List(r.Context(), wsID)
	if err != nil {
		writeFault(w, r, err)
		return
	}
	keys = slices.DeleteFunc(keys, func(k APIKey) bool { return k.Scope == scopeVPN })
	var made struct {
		Keys []uuid.UUID `json:"keys"`
	}
	if err := tell(r.Context(), "identity-svc", a.Clients.IdentityRaw, http.MethodGet, "/internal/v1/keys/made?workspace="+wsID.String(), nil, &made); err != nil {
		a.Logger.Warn("nobody could tell which keys have a maker", slog.String("workspace_id", wsID.String()), slog.String("error", err.Error()))
	} else {
		for i, k := range keys {
			keys[i].NoMaker = !slices.Contains(made.Keys, k.ID)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"keys": keys})
}

// DeleteAPIKey revokes a key by id.
//
//	DELETE /api/v1/customer/api-keys/{id}?workspace_id=<UUID>
func (a *API) DeleteAPIKey(w http.ResponseWriter, r *http.Request) {
	if _, ok := auth.FromContext(r.Context()); !ok {
		writeError(w, http.StatusUnauthorized, "unauthenticated", "valid Bearer token required")
		return
	}
	id, ok := parseUUIDParam(w, chi.URLParam(r, "id"), "id")
	if !ok {
		return
	}
	wsID, ok := parseUUIDParam(w, r.URL.Query().Get("workspace_id"), "workspace_id")
	if !ok {
		return
	}
	if !a.mayChange(w, r, wsID) {
		return
	}
	if err := a.APIKeyStore.Delete(r.Context(), wsID, id); err != nil {
		if errors.Is(err, ErrAPIKeyNotFound) {
			writeError(w, http.StatusNotFound, "not_found", "api key not found")
			return
		}
		writeFault(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// usageRow is the /customer/usage wire shape the web client consumes
// (web/src/lib/types.ts UsageRow). billing-svc's proto UsageRecord is
// {type, quantity, cost, recorded_at}; the web reads
// {workloadType, bytes, computeMillicpuSeconds, costMicros, bucketStart}.
// Passing the raw proto through writeJSON emitted `usage[]` with the wrong
// per-record fields, so the usage page rendered empty (#635). We remap
// here: per the proto comment, `quantity` is bytes for BANDWIDTH and
// seconds for compute workloads, so it's split by type. A build's quantity is
// its minutes; what they cost is not in here but in the ledger. (computeMillicpu‑
// Seconds carries the metered seconds; true millicpu weighting needs the
// rate card and is out of scope here.)
type usageRow struct {
	WorkloadType           int32  `json:"workloadType"`
	Bytes                  string `json:"bytes"`
	ComputeMillicpuSeconds string `json:"computeMillicpuSeconds"`
	BuildMinutes           string `json:"buildMinutes"`
	CostMicros             string `json:"costMicros"`
	BucketStart            string `json:"bucketStart"`
}

type usageListResponse struct {
	Rows []usageRow `json:"rows"`
}

func usageRecordsToRows(records []*billingv1.UsageRecord) []usageRow {
	rows := make([]usageRow, 0, len(records))
	for _, u := range records {
		var bytes, compute, minutes uint64
		switch u.GetType() {
		case commonv1.WorkloadType_WORKLOAD_TYPE_BANDWIDTH:
			bytes = u.GetQuantity()
		case commonv1.WorkloadType_WORKLOAD_TYPE_DOCKER,
			commonv1.WorkloadType_WORKLOAD_TYPE_GPU:
			compute = u.GetQuantity()
		case commonv1.WorkloadType_WORKLOAD_TYPE_IOS_BUILD,
			commonv1.WorkloadType_WORKLOAD_TYPE_ANDROID_BUILD:
			minutes = u.GetQuantity()
		}
		bucket := ""
		if ts := u.GetRecordedAt(); ts != nil {
			bucket = ts.AsTime().UTC().Format(time.RFC3339)
		}
		rows = append(rows, usageRow{
			WorkloadType:           int32(u.GetType()),
			Bytes:                  strconv.FormatUint(bytes, 10),
			ComputeMillicpuSeconds: strconv.FormatUint(compute, 10),
			BuildMinutes:           strconv.FormatUint(minutes, 10),
			CostMicros:             strconv.FormatInt(u.GetCost().GetMicros(), 10),
			BucketStart:            bucket,
		})
	}
	return rows
}

// GetCustomerUsage returns metering aggregates from billing-svc.
//
//	GET /api/v1/customer/usage?workspace_id=<UUID>&start=<ISO>&end=<ISO>
func (a *API) GetCustomerUsage(w http.ResponseWriter, r *http.Request) {
	if _, ok := auth.FromContext(r.Context()); !ok {
		writeError(w, http.StatusUnauthorized, "unauthenticated", "valid Bearer token required")
		return
	}
	wsID, ok := parseUUIDParam(w, r.URL.Query().Get("workspace_id"), "workspace_id")
	if !ok {
		return
	}
	if !a.requireWorkspaceAccess(w, r, wsID) { // #688 IDOR guard
		return
	}
	req := &billingv1.ListUsageRequest{
		WorkspaceId: &commonv1.UUID{Value: wsID.String()},
		Page:        &commonv1.PageRequest{PageSize: 100},
	}
	if window := parseTimeWindow(r); window != nil {
		req.Window = window
	}
	resp, err := a.Clients.Billing.ListUsage(r.Context(), req)
	if err != nil {
		writeUpstreamError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, usageListResponse{Rows: usageRecordsToRows(resp.GetUsage())})
}

// reservedLabel reports whether a workload label is the platform's own.
// workloads-svc reports a provider's result for the build named in "build_id",
// and build-gateway and proxy-gateway read the others as its answers. A
// customer who could set them could end somebody else's build.
func reservedLabel(key string) bool {
	return key == "build_id" || strings.HasPrefix(key, "dispatched_") || strings.HasPrefix(key, "result_")
}

// SubmitWorkload forwards a customer workload submission. The id of the
// workload and of the submitting user are always ours: workloads-svc answers a
// known id with the workload it already has, whoever it belongs to. An iOS
// build is refused: it enters only through build-gateway.
//
//	POST /api/v1/customer/workloads
//	  { workload: { ...full Workload payload... } }
func (a *API) SubmitWorkload(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.FromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthenticated", "valid Bearer token required")
		return
	}
	// The web client sends proto3-JSON (enum-as-STRING, e.g.
	// "WORKLOAD_TYPE_BANDWIDTH", camelCase keys). Decoding the proto with
	// stdlib encoding/json fails on the enum string ("cannot unmarshal
	// string into ... WorkloadType") — every UI submission 400'd. Decode
	// the envelope, then protojson the workload (the #630/#633 rule:
	// protojson on BOTH directions of any proto the web touches). #683.
	var body struct {
		Workload json.RawMessage `json:"workload"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeFailure(w, r, http.StatusBadRequest, "bad_request", err)
		return
	}
	if len(body.Workload) == 0 || string(body.Workload) == "null" {
		writeError(w, http.StatusBadRequest, "bad_request", "workload required")
		return
	}
	workload := &workloadsv1.Workload{}
	if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(body.Workload, workload); err != nil {
		writeFailure(w, r, http.StatusBadRequest, "bad_request", fmt.Errorf("workload: %w", err))
		return
	}
	isBuild := slices.Contains([]commonv1.WorkloadType{
		commonv1.WorkloadType_WORKLOAD_TYPE_IOS_BUILD, commonv1.WorkloadType_WORKLOAD_TYPE_ANDROID_BUILD}, workload.GetType())
	if isBuild || workload.GetIosBuild() != nil || workload.GetAndroidBuild() != nil {
		writeError(w, http.StatusBadRequest, "bad_request",
			"builds of iPhone and Android apps are submitted to https://build.iogrid.org: POST /v1/builds with an API key")
		return
	}
	wsID, ok := parseUUIDParam(w, workload.GetWorkspaceId().GetValue(), "workload.workspace_id")
	if !ok {
		return
	}
	if !a.mayChange(w, r, wsID) {
		return
	}
	for key := range workload.GetLabels() {
		if reservedLabel(key) {
			writeError(w, http.StatusBadRequest, "bad_request", "workload.labels: "+strconv.Quote(key)+" is reserved")
			return
		}
	}
	workload.Id = &commonv1.UUID{Value: uuid.NewString()}
	workload.WorkspaceId = &commonv1.UUID{Value: wsID.String()}
	workload.SubmittedByUserId = &commonv1.UUID{Value: claims.UserID().String()}
	resp, err := a.Clients.Workloads.SubmitWorkload(r.Context(), &workloadsv1.SubmitWorkloadRequest{
		Workload: workload,
	})
	if err != nil {
		writeUpstreamError(w, r, err)
		return
	}
	// Which provider got it, and with what token, is for the platform only.
	maps.DeleteFunc(resp.GetWorkload().GetLabels(), func(key, _ string) bool { return reservedLabel(key) })
	// proto3-JSON out too: stdlib would emit snake_case ("workload_id"),
	// and the panel reads `res.workloadId` — the row showed "(pending)"
	// forever even when the submit succeeded.
	writeProtoJSON(w, http.StatusCreated, resp)
}

// ListWorkloads returns the workspace's submitted workloads so the
// customer dashboard can show dispatches across sessions/devices (before
// this, the UI only kept a browser-local "recent" list and a customer's
// workloads vanished on refresh — found by the authenticated UAT, #677).
//
// The response is a PLAIN JSON shape, not raw protos: stdlib
// encoding/json on generated protos emits snake_case keys + enum ints
// that the web client can't consume (the #630 bug class).
//
//	GET /api/v1/customer/workloads?workspace_id=<UUID>
//	-> 200 { workloads: [ { id, type, status, submittedAt } ... ] }
func (a *API) ListWorkloads(w http.ResponseWriter, r *http.Request) {
	if _, ok := auth.FromContext(r.Context()); !ok {
		writeError(w, http.StatusUnauthorized, "unauthenticated", "valid Bearer token required")
		return
	}
	wsID, ok := parseUUIDParam(w, r.URL.Query().Get("workspace_id"), "workspace_id")
	if !ok {
		return
	}
	if !a.requireWorkspaceAccess(w, r, wsID) { // #688 IDOR guard
		return
	}
	resp, err := a.Clients.Workloads.ListWorkloads(r.Context(), &workloadsv1.ListWorkloadsRequest{
		WorkspaceId: &commonv1.UUID{Value: wsID.String()},
		Page:        &commonv1.PageRequest{PageSize: 50},
	})
	if err != nil {
		writeUpstreamError(w, r, err)
		return
	}
	out := make([]map[string]any, 0, len(resp.GetWorkloads()))
	for _, wl := range resp.GetWorkloads() {
		row := map[string]any{
			"id":     wl.GetId().GetValue(),
			"type":   wl.GetType().String(),
			"status": wl.GetStatus(),
		}
		if ts := wl.GetSubmittedAt(); ts != nil {
			row["submittedAt"] = ts.AsTime().UTC().Format(time.RFC3339)
		}
		out = append(out, row)
	}
	writeJSON(w, http.StatusOK, map[string]any{"workloads": out})
}

// StreamWorkloadEvents pushes per-workload status updates as SSE.
//
//	GET /api/v1/customer/workloads/{id}/events  (SSE)
func (a *API) StreamWorkloadEvents(w http.ResponseWriter, r *http.Request) {
	if _, ok := auth.FromContext(r.Context()); !ok {
		writeError(w, http.StatusUnauthorized, "unauthenticated", "valid Bearer token required")
		return
	}
	id, ok := parseUUIDParam(w, chi.URLParam(r, "id"), "id")
	if !ok {
		return
	}
	got, err := a.Clients.Workloads.GetWorkload(r.Context(), &workloadsv1.GetWorkloadRequest{
		Id: &commonv1.UUID{Value: id.String()},
	})
	if err != nil {
		writeUpstreamError(w, r, err)
		return
	}
	wsID, err := uuid.Parse(got.GetWorkload().GetWorkspaceId().GetValue())
	if err != nil {
		writeError(w, http.StatusNotFound, "not_found", "workload not found")
		return
	}
	if !a.requireWorkspaceAccess(w, r, wsID) { // #688 IDOR guard
		return
	}
	sse.Handler(sse.ProducerFunc(func(ctx context.Context, lastEventID string, emit func(sse.Event) error) error {
		stream, err := a.Clients.Workloads.StreamWorkloadEvents(ctx, &workloadsv1.StreamWorkloadEventsRequest{
			Id: &commonv1.UUID{Value: id.String()},
		})
		if err != nil {
			return err
		}
		defer stream.Close()
		for stream.Receive() {
			ev := stream.Msg()
			if ev == nil {
				continue
			}
			if err := emit(sse.Event{
				Kind:     "workload_event",
				DataJSON: ev,
			}); err != nil {
				return err
			}
		}
		return stream.Err()
	}), 15*time.Second).ServeHTTP(w, r)
}

// ListCustomerVPNSessions proxies to vpn-svc /v1/vpn/customers/{customer_id}/sessions.
//
// Customer ID is taken from the authenticated session — NOT from any
// wire param — so a user can only see their own sessions even if they
// craft a URL with someone else's customer_id.
//
//	GET /api/v1/customer/vpn/sessions
//
// Refs #541.
func (a *API) ListCustomerVPNSessions(w http.ResponseWriter, r *http.Request) {
	authCtx, ok := auth.FromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthenticated", "valid Bearer token required")
		return
	}
	customerID := authCtx.UserID().String()
	if customerID == "" || customerID == "00000000-0000-0000-0000-000000000000" {
		writeError(w, http.StatusInternalServerError, "no_customer_id", "auth context missing user id")
		return
	}
	if a.VPNSvcBaseURL == "" {
		// vpn-svc URL not wired — return an empty list so the web UI
		// renders the "no sessions" empty state instead of an error toast.
		writeJSON(w, http.StatusOK, map[string]any{
			"customer_id": customerID,
			"sessions":    []any{},
			"count":       0,
		})
		return
	}
	url := a.VPNSvcBaseURL + "/v1/vpn/customers/" + customerID + "/sessions"
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, url, nil)
	if err != nil {
		writeFault(w, r, err)
		return
	}
	if a.Clients != nil {
		req.Header.Set("Authorization", "Bearer "+a.Clients.IdentityRaw.ServiceToken)
	}
	client := a.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		writeFault(w, r, err)
		return
	}
	defer resp.Body.Close()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}
