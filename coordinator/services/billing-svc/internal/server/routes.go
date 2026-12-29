// Package server holds the HTTP route definitions for the billing-svc microservice.
//
// Customer subscriptions (Stripe), the $GRID record of sessions and builds,
// off-ramp, tax reports, and the Connect services. No route pays out.
//
// The route surface is JSON-over-HTTP; gRPC bindings come from the
// shared proto package and will be wired in a follow-up. All write
// endpoints expect bearer auth verified upstream by gateway-bff.
package server

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"connectrpc.com/connect"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/billing/v1/billingv1connect"
	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/offramp"
	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/stripeapi"
	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/tax"
	"github.com/iogrid/iogrid/coordinator/shared/fault"
	sharedserver "github.com/iogrid/iogrid/coordinator/shared/server"
	"github.com/iogrid/iogrid/coordinator/shared/workload"
)

// Deps is the bundle of collaborators the routes need. main.go builds
// this and passes it to Mount.
type Deps struct {
	Store   *store.Store
	Stripe  *stripeapi.Service
	Tax     *tax.Generator
	OffRamp *offramp.Service
	// Grid is the $GRID collaborator (Track 5 / #597). nil disables the
	// /v1/grid routes.
	Grid *GridDeps
	// Credit is the ledger. nil disables the /v1/credit and /v1/alarms routes.
	Credit *CreditDeps
	// Callers counts who makes the calls that only one service has.
	Callers *workload.Receiver
}

// LargerBodies are the webhooks. The partner decides how long an event is.
var LargerBodies = map[string]int64{
	"POST /v1/stripe/webhook":                 1 << 20,
	"POST /v1/offramp/webhook/{providerName}": 1 << 20,
	"POST /v1/credit/ping/events":             1 << 20,
}

// Mount attaches the billing-svc routes onto the shared chi router.
// Called by main() after /healthz, /readyz, /metrics are already wired
// up by the shared bootstrap.
func Mount(d Deps) func(chi.Router) {
	return func(r chi.Router) {
		h := &handlers{deps: d}
		r.Route("/v1", func(r chi.Router) {
			r.Get("/", h.index)

			// Customer-side
			r.Route("/subscriptions", func(r chi.Router) {
				r.Get("/{workspaceID}", h.getSubscription)
				r.Post("/{workspaceID}/checkout", h.createCheckoutSession)
				r.Post("/{workspaceID}/portal", h.createPortalSession)
				r.Get("/{workspaceID}/invoices", h.listInvoices)
			})

			// Stripe webhook — single endpoint, signature-validated.
			r.Post("/stripe/webhook", h.stripeWebhook)

			// Tax reports
			r.Post("/tax/{userID}/generate", h.taxGenerate)

			// Off-ramp adapter surface (issue #167 / #169 / #170).
			// gateway-bff calls /v1/offramp/start to mint a redirect URL;
			// partners POST to /v1/offramp/webhook/{provider_name} to
			// report status transitions.
			r.Route("/offramp", func(r chi.Router) {
				r.Get("/providers", h.listOffRampProviders)
				r.Post("/start", h.startOffRamp)
				r.Get("/status/{requestID}", h.getOffRampStatus)
				r.Post("/webhook/{providerName}", h.offRampWebhook)
			})
		})

		// Connect-RPC: ApiKeyService — proxy-gateway + build-gateway
		// call ValidateApiKey on the hot path; gateway-bff calls
		// Create/List/Revoke on behalf of authenticated users.
		faults := connect.WithInterceptors(fault.Interceptor())
		apiKeys := NewApiKeyHandler(d.Store)
		path, hh := billingv1connect.NewApiKeyServiceHandler(apiKeys, faults)
		r.Mount(path, countKeyCalls(d.Callers, hh))

		// Connect-RPC: EarningsService — what one machine earned, for
		// GET /api/v1/admin/providers/{id}/earnings, and the payout
		// method. An owner's earnings are at /v1/earnings.
		earnings := NewEarningsHandler(d.Store)
		ePath, eh := billingv1connect.NewEarningsServiceHandler(earnings, faults)
		r.Mount(ePath, eh)

		// Connect-RPC: SubscriptionService — GetSubscription backs
		// /api/v1/vpn/account (#802) and ListUsage backs the customer
		// /usage surface (#675); both were CodeUnimplemented → web saw a
		// 501 (masked as "$0.00" / a billing-page console error) until
		// they landed. Checkout/portal bind to stripeapi (#686);
		// invoices/cancel remain Unimplemented via the embedded stub
		// until Stripe wiring lands.
		subs := NewSubscriptionHandler(d.Store, d.Stripe)
		sPath, sh := billingv1connect.NewSubscriptionServiceHandler(subs, faults)
		r.Mount(sPath, sh)

		// $GRID — session-end (#597). Mounted
		// as flat /v1/grid/* (not nested under the /v1 Route block above
		// because the call sequence already established the sub-router;
		// the helper attaches via the outer r).
		mountGrid(r, d.Grid)
		mountCredit(r, d.Credit, d.Callers)
		MountLeaving(r, d.Store, d.Credit, d.Callers)
	}
}

// countKeyCalls counts what only gateway-bff does with the keys of customers, and build-gateway, which
// makes one for a program that a person has said yes to, and ends it when it is not whole. The other calls
// of ApiKeyService come from the services that check a key.
func countKeyCalls(callers *workload.Receiver, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case billingv1connect.ApiKeyServiceCreateApiKeyProcedure, billingv1connect.ApiKeyServiceRevokeApiKeyProcedure:
			callers.Count(r, workload.GatewayBFF, workload.BuildGateway)
		case billingv1connect.ApiKeyServiceListApiKeysProcedure:
			callers.Count(r, workload.GatewayBFF)
		}
		next.ServeHTTP(w, r)
	})
}

// MountStub is a backwards-compatible Mount used by main_test.go's earlier
// scaffolding. It mounts a no-op JSON envelope.
func MountStub(r chi.Router) {
	r.Route("/v1", func(r chi.Router) {
		r.Get("/", indexHandler)
	})
}

func indexHandler(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{
		"service": "billing-svc",
		"status":  "stub",
	})
}

// ── handler set ─────────────────────────────────────────────────────

type handlers struct {
	deps Deps
}

func (h *handlers) index(w http.ResponseWriter, _ *http.Request) {
	stripeEnabled := h.deps.Stripe != nil
	writeJSON(w, http.StatusOK, map[string]any{
		"service":        "billing-svc",
		"status":         "ok",
		"stripe_enabled": stripeEnabled,
	})
}

// ── subscriptions ───────────────────────────────────────────────────

func (h *handlers) getSubscription(w http.ResponseWriter, r *http.Request) {
	workspaceID, err := uuid.Parse(chi.URLParam(r, "workspaceID"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid workspace id")
		return
	}
	sub, err := h.deps.Store.GetSubscriptionByWorkspace(r.Context(), workspaceID)
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "no subscription")
		return
	}
	if err != nil {
		writeFault(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, sub)
}

type checkoutReq struct {
	Tier       string `json:"tier"`
	SuccessURL string `json:"success_url"`
	CancelURL  string `json:"cancel_url"`
}

func (h *handlers) createCheckoutSession(w http.ResponseWriter, r *http.Request) {
	workspaceID, err := uuid.Parse(chi.URLParam(r, "workspaceID"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid workspace id")
		return
	}
	var req checkoutReq
	if err := decodeJSON(r.Body, &req); err != nil {
		writeFailure(w, r, http.StatusBadRequest, err)
		return
	}
	if h.deps.Stripe == nil {
		writeErr(w, http.StatusServiceUnavailable, "stripe disabled")
		return
	}
	url, err := h.deps.Stripe.CreateCheckoutSession(r.Context(), workspaceID, req.Tier, req.SuccessURL, req.CancelURL)
	if err != nil {
		if stripeapi.IsStripeDisabled(err) {
			writeErr(w, http.StatusServiceUnavailable, "stripe disabled")
			return
		}
		writeFault(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"checkout_url": url})
}

type portalReq struct {
	ReturnURL string `json:"return_url"`
}

func (h *handlers) createPortalSession(w http.ResponseWriter, r *http.Request) {
	workspaceID, err := uuid.Parse(chi.URLParam(r, "workspaceID"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid workspace id")
		return
	}
	var req portalReq
	if err := decodeJSON(r.Body, &req); err != nil {
		writeFailure(w, r, http.StatusBadRequest, err)
		return
	}
	if h.deps.Stripe == nil {
		writeErr(w, http.StatusServiceUnavailable, "stripe disabled")
		return
	}
	url, err := h.deps.Stripe.CreatePortalSession(r.Context(), workspaceID, req.ReturnURL)
	if err != nil {
		writeFault(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"portal_url": url})
}

func (h *handlers) listInvoices(w http.ResponseWriter, r *http.Request) {
	workspaceID, err := uuid.Parse(chi.URLParam(r, "workspaceID"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid workspace id")
		return
	}
	limit := intParam(r, "limit", 25)
	offset := intParam(r, "offset", 0)
	invs, err := h.deps.Store.ListInvoicesByWorkspace(r.Context(), workspaceID, limit, offset)
	if err != nil {
		writeFault(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"invoices": invs})
}

// ── webhook ─────────────────────────────────────────────────────────

// stripeWebhook reads the raw request body, validates the Stripe-Signature
// header against STRIPE_WEBHOOK_SECRET, and dispatches to the typed handler.
func (h *handlers) stripeWebhook(w http.ResponseWriter, r *http.Request) {
	if h.deps.Stripe == nil {
		writeErr(w, http.StatusServiceUnavailable, "stripe disabled")
		return
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		writeFailure(w, r, sharedserver.BodyStatus(err), err)
		return
	}
	if err := h.deps.Stripe.HandleWebhook(r.Context(), body, r.Header.Get("Stripe-Signature")); err != nil {
		writeFailure(w, r, http.StatusBadRequest, err)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// ── tax ─────────────────────────────────────────────────────────────

type taxReq struct {
	Year       int   `json:"year"`
	Quarter    int   `json:"quarter"`
	CashCents  int64 `json:"cash_cents"`
	TokenCents int64 `json:"token_cents"`
}

func (h *handlers) taxGenerate(w http.ResponseWriter, r *http.Request) {
	userID, err := uuid.Parse(chi.URLParam(r, "userID"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid user id")
		return
	}
	var req taxReq
	if err := decodeJSON(r.Body, &req); err != nil {
		writeFailure(w, r, http.StatusBadRequest, err)
		return
	}
	if h.deps.Tax == nil {
		writeErr(w, http.StatusServiceUnavailable, "tax module disabled")
		return
	}
	rows, err := h.deps.Tax.GenerateAndPersist(r.Context(), userID, tax.Period{Year: req.Year, Quarter: req.Quarter}, req.CashCents, req.TokenCents)
	if err != nil {
		writeFault(w, r, err)
		return
	}
	out := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		out = append(out, map[string]any{
			"form_type":   row.FormType,
			"year":        row.TaxYear,
			"quarter":     row.Quarter,
			"cash_cents":  row.CashCents,
			"token_cents": row.TokenCents,
			"pdf_bytes":   len(row.PDFBytes),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"reports": out})
}

// ── helpers ─────────────────────────────────────────────────────────

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

// writeFailure answers r when err came of it. status is for an error about what the caller
// has sent. package fault says which one that is, and what the others become.
func writeFailure(w http.ResponseWriter, r *http.Request, status int, err error) {
	a := fault.Of(r, status, "", err)
	writeErr(w, a.Status, a.Message)
}

// writeFault answers r when err came of it and is not about what the caller has sent.
func writeFault(w http.ResponseWriter, r *http.Request, err error) {
	a := fault.New(r, err, fault.TryAgain)
	writeErr(w, a.Status, a.Message)
}

func decodeJSON(r io.Reader, dst any) error {
	dec := json.NewDecoder(r)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	return nil
}

func intParam(r *http.Request, name string, def int) int {
	v := r.URL.Query().Get(name)
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return def
	}
	return n
}

// statusFromTier is exported (lowercase) so the test layer can verify
// the small mapping table without importing it from the proto-gen.
var statusFromTier = map[string]string{
	"PAYG":       "active",
	"STARTER":    "active",
	"GROWTH":     "active",
	"ENTERPRISE": "active",
}

// SanitizeTier folds the proto enum tail to the env-var key form.
func SanitizeTier(s string) string {
	return strings.TrimPrefix(strings.ToUpper(s), "SUBSCRIPTION_TIER_")
}
