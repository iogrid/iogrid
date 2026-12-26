package server

import (
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/grid"
	"github.com/iogrid/iogrid/coordinator/shared/workload"
)

// GridDeps bundles the collaborators of the /v1/grid routes. Wired up in main.go
// alongside the existing server.Deps.
type GridDeps struct {
	Meter *grid.SessionMeter
}

// mountGrid attaches the /v1/grid routes to the router. Called from server.Mount.
func mountGrid(r chi.Router, deps *GridDeps, callers *workload.Receiver) {
	if deps == nil {
		return
	}
	r.Post("/v1/grid/session-end", deps.handleSessionEnd)
	r.With(callers.From(workload.GatewayBFF)).Get("/v1/grid/balance", handleBalance)
}

// ── /v1/grid/balance ─────────────────────────────────────────────────
// gateway-bff asks for the customer's prepaid balance here (#632). There is
// none to show, and a zero would look like an empty wallet (#417): 503, for
// which the website shows "balance unavailable".
func handleBalance(w http.ResponseWriter, _ *http.Request) {
	writeErr(w, http.StatusServiceUnavailable, "balance unavailable")
}

// ── /v1/grid/session-end ────────────────────────────────────────────

func (g *GridDeps) handleSessionEnd(w http.ResponseWriter, r *http.Request) {
	if g.Meter == nil {
		writeErr(w, http.StatusServiceUnavailable, "grid meter disabled")
		return
	}
	var in grid.Input
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeFailure(w, r, http.StatusBadRequest, fmt.Errorf("invalid request: %w", err))
		return
	}
	row, err := g.Meter.Settle(r.Context(), in)
	if err != nil {
		writeFault(w, r, fmt.Errorf("grid: settle session %s: %w", in.SessionID, err))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id":              row.ID,
		"session_id":      row.SessionID,
		"consumed_atomic": row.ConsumedAtomic,
		"refund_atomic":   row.RefundAtomic,
		"provider_share":  row.ProviderShare,
		"iogrid_share":    row.IogridShare,
	})
}
