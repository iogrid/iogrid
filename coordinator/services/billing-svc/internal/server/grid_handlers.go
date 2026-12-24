package server

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/grid"
	"github.com/iogrid/iogrid/coordinator/shared/workload"
)

// GridDeps bundles the collaborators of the /v1/grid routes. Wired up in main.go
// alongside the existing server.Deps.
type GridDeps struct {
	Meter *grid.SessionMeter
	// BuildMeter settles iOS-build provider earnings (#700/#707). nil
	// disables /v1/grid/build-end (returns 503).
	BuildMeter *grid.BuildMeter
	Logger     *slog.Logger
}

// mountGrid attaches the /v1/grid routes to the router. Called from server.Mount.
func mountGrid(r chi.Router, deps *GridDeps, callers *workload.Receiver) {
	if deps == nil {
		return
	}
	r.Post("/v1/grid/session-end", deps.handleSessionEnd)
	r.With(callers.From(workload.BuildGateway)).Post("/v1/grid/build-end", deps.handleBuildEnd)
	r.With(callers.From(workload.GatewayBFF)).Get("/v1/grid/balance", handleBalance)
}

// ── /v1/grid/build-end ──────────────────────────────────────────────
// Provider-earnings settlement for a completed iOS build. build-gateway
// POSTs the (build_id, attempt_id, customer_wallet, provider_*, escrowed,
// consumed) tuple on terminal build status; the BuildMeter writes the
// 85/15 split row. Nobody pays from these rows. Idempotent on
// (build_id, attempt_id).
func (g *GridDeps) handleBuildEnd(w http.ResponseWriter, r *http.Request) {
	if g.BuildMeter == nil {
		writeErr(w, http.StatusServiceUnavailable, "grid build meter disabled")
		return
	}
	var in grid.BuildInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid request: "+err.Error())
		return
	}
	row, err := g.BuildMeter.Settle(r.Context(), in)
	if err != nil {
		// Zero consumption is a benign no-settlement, not a 500.
		if errors.Is(err, grid.ErrNoBuildConsumption) {
			writeJSON(w, http.StatusOK, map[string]any{"settled": false, "reason": "no consumption"})
			return
		}
		if g.Logger != nil {
			g.Logger.Warn("grid: build settle failed",
				slog.String("build_id", in.BuildID.String()),
				slog.String("attempt_id", in.AttemptID.String()),
				slog.String("error", err.Error()))
		}
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id":              row.ID,
		"build_id":        row.BuildID,
		"attempt_id":      row.AttemptID,
		"consumed_atomic": row.ConsumedAtomic,
		"refund_atomic":   row.RefundAtomic,
		"provider_share":  row.ProviderShare,
		"iogrid_share":    row.IogridShare,
	})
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
		writeErr(w, http.StatusBadRequest, "invalid request: "+err.Error())
		return
	}
	row, err := g.Meter.Settle(r.Context(), in)
	if err != nil {
		if g.Logger != nil {
			g.Logger.Warn("grid: settle failed",
				slog.String("session_id", in.SessionID.String()),
				slog.String("error", err.Error()))
		}
		writeErr(w, http.StatusInternalServerError, err.Error())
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
