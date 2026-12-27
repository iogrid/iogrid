package main

import (
	"context"
	"errors"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/line"
)

// buildLine returns the computers that are connected, and the routes for them (line.Path) and for the
// requests of customers to their programs. The lines are nil while PROGRAM_GATEWAY_LINE is off.
func buildLine(_ context.Context, _ parts) (line.Lines, func(chi.Router), error) {
	switch on, err := isOn("PROGRAM_GATEWAY_LINE"); {
	case err != nil:
		return nil, nil, err
	case on:
		return nil, nil, errors.New("PROGRAM_GATEWAY_LINE: this version has no line")
	}
	return nil, off(line.Path, "/v1/programs/{id}/http", "/v1/programs/{id}/http/*"), nil
}
