package handlers

import (
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/auth"

	abusev1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/antiabuse/v1"
	billingv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/billing/v1"
	commonv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/common/v1"
)

// ListAbuseQueue returns the active anti-abuse filter rules, which the abuse
// team uses to audit what the platform is blocking. antiabuse-svc keeps no
// queue of flagged events.
//
//	GET /api/v1/admin/abuse-queue
//	-> 200 { rules: [...], ruleset_hash }
//
// Gated by RequireRole("ADMIN") in the router.
func (a *API) ListAbuseQueue(w http.ResponseWriter, r *http.Request) {
	resp, err := a.Clients.Antiabuse.ListFilters(r.Context(), &abusev1.ListFiltersRequest{})
	if err != nil {
		writeUpstreamError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// GetAdminProviderEarnings returns the billing-svc earnings headline
// (lifetime / last_30d / last_7d / pending + settled on-chain $GRID +
// settled-build count) for ANY provider, by path UUID. This is the
// operator surface: unlike /provide/earnings/summary it is NOT gated on
// ownership (the caller is staff, not the provider's owner) — the gate
// is RequireRole("ADMIN") at the router plus the mustAdmin re-check
// here (defence-in-depth, fail-closed).
//
// Why this exists (#758): the founder is the platform operator and his
// own account owns a DIFFERENT provider than the one that ran the real
// iOS builds — so /provide/earnings legitimately shows $0 for him, and
// there was previously NO UI path to see another provider's settled
// $GRID. The admin /providers list calls this per row to surface the
// real on-chain earnings (e.g. Hatice's provider 808ce330 = 11.05 $GRID
// across 14 settled builds).
//
//	GET /api/v1/admin/providers/{id}/earnings
//	-> 200 { summary: { totalEarned, settledGrid, settledBuilds, ... } }
//
// Reuses billing-svc.EarningsService.GetEarningsSummary — the SAME RPC
// the owner-scoped surface uses — so the operator and the provider see
// an identical number for the same provider (no parallel computation to
// drift). protojson so the web/admin protobuf-shaped client reads
// camelCase Money fields (#633).
func (a *API) GetAdminProviderEarnings(w http.ResponseWriter, r *http.Request) {
	if !mustAdmin(w, r) {
		return
	}
	if a.Clients == nil || a.Clients.BillingEarnings == nil {
		writeError(w, http.StatusServiceUnavailable, "earnings_client_unwired",
			"billing-svc Earnings client not configured")
		return
	}
	pid, ok := parseUUIDParam(w, chi.URLParam(r, "id"), "id")
	if !ok {
		return
	}
	resp, err := a.Clients.BillingEarnings.GetEarningsSummary(r.Context(), &billingv1.GetEarningsSummaryRequest{
		ProviderId: &commonv1.UUID{Value: pid.String()},
	})
	if err != nil {
		writeUpstreamError(w, err)
		return
	}
	writeProtoJSON(w, http.StatusOK, resp)
}

// StreamAdminProviderAudit is the live transparency feed of any provider, for
// the staff console. The feed of the website, /provide/audit/stream, shows a
// person only the providers they own.
//
//	GET /api/v1/admin/providers/{id}/audit/stream  (SSE)
func (a *API) StreamAdminProviderAudit(w http.ResponseWriter, r *http.Request) {
	if !mustAdmin(w, r) {
		return
	}
	pid, ok := parseUUIDParam(w, chi.URLParam(r, "id"), "id")
	if !ok {
		return
	}
	a.streamAudit(w, r, pid.String())
}

// mustAdmin is defence-in-depth: even though RequireRole("ADMIN")
// already gates the routes, we re-check the claim from inside each
// admin handler so a route-misconfiguration mistake fails closed.
func mustAdmin(w http.ResponseWriter, r *http.Request) bool {
	c, ok := auth.FromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthenticated", "valid Bearer token required")
		return false
	}
	if !c.IsAdmin() {
		writeError(w, http.StatusForbidden, "forbidden", "admin role required")
		return false
	}
	return true
}
