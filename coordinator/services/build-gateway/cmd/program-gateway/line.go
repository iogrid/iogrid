package main

import (
	"context"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/door"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/line"
)

// buildLine returns the computers that are connected, and the routes for them (line.Path) and for the
// requests of customers to their programs. The lines are nil while PROGRAM_GATEWAY_LINE is off. At most one
// pod may have it on: a computer has one line, and only the pod that holds it reaches the computer. Until ctx ends
// this pod also asks the programs whether they answer.
func buildLine(ctx context.Context, p parts) (line.Lines, func(chi.Router), error) {
	switch on, err := isOn("PROGRAM_GATEWAY_LINE"); {
	case err != nil:
		return nil, nil, err
	case !on:
		return nil, off(line.Path, "/v1/programs/{id}/http", "/v1/programs/{id}/http/*"), nil
	}
	customers, err := p.customers("programs")
	if err != nil {
		return nil, nil, err
	}
	lines, err := line.NewServer(p.logger, p.computers, line.NewStore(p.pool))
	if err != nil {
		return nil, nil, err
	}
	toProgram := door.New(p.logger, customers, p.tables, lines)
	toProgram.Asker = door.NewAsker(p.logger, p.tables, lines)
	go toProgram.Asker.Run(ctx)
	return lines, func(r chi.Router) {
		r.Handle(line.Path, lines)
		r.Handle("/v1/programs/{id}/http", toProgram)
		r.Handle("/v1/programs/{id}/http/*", toProgram)
	}, nil
}
