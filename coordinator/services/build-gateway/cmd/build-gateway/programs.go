package main

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/programs"
)

// programParts is what the customers' programs need of the rest of the service.
type programParts struct {
	ctx       context.Context
	logger    *slog.Logger
	pool      *pgxpool.Pool // nil without a database
	validator auth.Validator
	ledger    *credit.Client
}

// buildPrograms returns the routes for a customer's own programs (docs/contracts/programs-v1.md). The requests
// to a program are not here: program-gateway passes them on.
//
//	BUILD_GATEWAY_PROGRAMS  on or off (default). Orders are taken only when this is on. It cannot be switched
//	                        on before somebody has written what is behind it.
func buildPrograms(p programParts) func(chi.Router) {
	if onOff(p.logger, "BUILD_GATEWAY_PROGRAMS") {
		refuse(p.logger, "BUILD_GATEWAY_PROGRAMS: this version takes no orders for programs")
	}
	return func(r chi.Router) {
		for _, path := range []string{"/v1/programs", "/v1/programs/{id}", "/v1/programs/{id}/logs"} {
			r.HandleFunc(path, func(w http.ResponseWriter, _ *http.Request) { programs.Off(w) })
		}
	}
}
