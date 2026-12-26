// earnings.go: what a provider earned, and the older payout-method surface (#324):
//
//	GET  /api/v1/provide/earnings          → the ledger of billing-svc
//	GET  /api/v1/provide/earnings/builds   → the ledger of billing-svc
//	GET  /api/v1/provide/earnings/choice   → the ledger of billing-svc
//	PUT  /api/v1/provide/earnings/choice   → the ledger of billing-svc
//	GET  /api/v1/provide/payout-method     → billing-svc.GetPayoutMethod
//	PUT  /api/v1/provide/payout-method     → billing-svc.SetPayoutMethod
//
// The payout-method routes are user-scoped (NOT provider-scoped) — a
// user with multiple daemons receives one consolidated election —
// because billing-svc's payout_methods table primary-keys on user_id.
package handlers

import (
	"net/http"
	"strings"

	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/auth"

	billingv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/billing/v1"
	commonv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/common/v1"
)

// Earnings passes on what the signed-in user earned with his Macs, as the ledger has it
// (ADR 0009). The owner is the login and nothing else: a request cannot name another one.
//
//	GET /api/v1/provide/earnings                            the sums and his payouts
//	GET /api/v1/provide/earnings/builds?state=&payout=&before=
//	GET /api/v1/provide/earnings/choice                     where they go: his balance or his wallet
func (a *API) Earnings(part string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		claims, ok := auth.FromContext(r.Context())
		if !ok {
			writeError(w, http.StatusUnauthorized, "unauthenticated", "valid Bearer token required")
			return
		}
		a.toLedger(w, r, "/v1/earnings/"+claims.UserID().String()+part, nil)
	}
}

// ChooseEarnings changes where they go from now on. It needs no new sign-in: both places are his
// own, and the wallet is the one that he has proven.
//
//	PUT /api/v1/provide/earnings/choice {"goes_to": "balance"} or "wallet"
func (a *API) ChooseEarnings(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.FromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthenticated", "valid Bearer token required")
		return
	}
	var in struct {
		GoesTo string `json:"goes_to"`
	}
	if !readBody(w, r, &in) {
		return
	}
	a.ownWallet(w, r, claims, "/choice", map[string]any{"goes_to": in.GoesTo})
}

// GetProviderPayoutMethod returns the caller's saved election.
//
//	GET /api/v1/provide/payout-method
func (a *API) GetProviderPayoutMethod(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.FromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthenticated", "valid Bearer token required")
		return
	}
	if a.Clients == nil || a.Clients.BillingEarnings == nil {
		writeError(w, http.StatusServiceUnavailable, "earnings_client_unwired",
			"billing-svc Earnings client not configured")
		return
	}
	uid := claims.UserID().String()
	resp, err := a.Clients.BillingEarnings.GetPayoutMethod(r.Context(), &billingv1.GetPayoutMethodRequest{
		UserId: &commonv1.UUID{Value: uid},
	})
	if err != nil {
		writeUpstreamError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// payoutMethodBody mirrors the JSON the web client sends.
//
// `kind` is the proto enum tail (UNSPECIFIED | CASH_USDC | FREE_VPN |
// CHARITY); destination_address and charity_id are required only for the
// kind that uses them — billing-svc enforces that, the BFF just forwards.
type payoutMethodBody struct {
	Kind               string `json:"kind"`
	DestinationAddress string `json:"destination_address,omitempty"`
	CharityID          string `json:"charity_id,omitempty"`
}

// SetProviderPayoutMethod persists the election. The path is PUT
// (NOT POST) because the underlying storage is upsert-keyed-by-user_id;
// PUT signals idempotent replacement to API consumers.
//
//	PUT /api/v1/provide/payout-method  { kind, destination_address?, charity_id? }
func (a *API) SetProviderPayoutMethod(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.FromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthenticated", "valid Bearer token required")
		return
	}
	if a.Clients == nil || a.Clients.BillingEarnings == nil {
		writeError(w, http.StatusServiceUnavailable, "earnings_client_unwired",
			"billing-svc Earnings client not configured")
		return
	}
	var body payoutMethodBody
	if err := decodeJSON(r, &body); err != nil {
		writeFailure(w, r, http.StatusBadRequest, "bad_request", err)
		return
	}
	kind, ok := parsePayoutMethodKind(body.Kind)
	if !ok {
		writeError(w, http.StatusBadRequest, "bad_request", "unknown payout method kind")
		return
	}
	uid := claims.UserID().String()
	resp, err := a.Clients.BillingEarnings.SetPayoutMethod(r.Context(), &billingv1.SetPayoutMethodRequest{
		UserId:             &commonv1.UUID{Value: uid},
		Kind:               kind,
		DestinationAddress: strings.TrimSpace(body.DestinationAddress),
		CharityId:          strings.TrimSpace(body.CharityID),
	})
	if err != nil {
		writeUpstreamError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// parsePayoutMethodKind maps the JSON string to the proto enum.
// Accepts both the bare form ("CASH_USDC") and the fully-qualified
// form ("PAYOUT_METHOD_KIND_CASH_USDC") so the web client can send
// whichever it prefers. Empty string defaults to UNSPECIFIED (user is
// reverting to "hold $GRID").
func parsePayoutMethodKind(s string) (billingv1.PayoutMethodKind, bool) {
	v := strings.ToUpper(strings.TrimSpace(s))
	v = strings.TrimPrefix(v, "PAYOUT_METHOD_KIND_")
	switch v {
	case "", "UNSPECIFIED":
		return billingv1.PayoutMethodKind_PAYOUT_METHOD_KIND_UNSPECIFIED, true
	case "CASH_USDC", "CASH":
		return billingv1.PayoutMethodKind_PAYOUT_METHOD_KIND_CASH_USDC, true
	case "FREE_VPN", "VPN":
		return billingv1.PayoutMethodKind_PAYOUT_METHOD_KIND_FREE_VPN, true
	case "CHARITY":
		return billingv1.PayoutMethodKind_PAYOUT_METHOD_KIND_CHARITY, true
	default:
		return billingv1.PayoutMethodKind_PAYOUT_METHOD_KIND_UNSPECIFIED, false
	}
}
