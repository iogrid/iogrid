package main

import (
	"context"
	"errors"
	"os"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/directly"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/door"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/line"
)

// buildLine returns the computers that are connected, and the routes for them (line.Path) and for the
// requests of customers to their programs. The lines are nil while PROGRAM_GATEWAY_LINE is off. At most one
// pod may have it on: a computer has one line, and only the pod that holds it reaches the computer.
//
// direct is nil while PROGRAM_GATEWAY_DIRECT is off: then everything goes over the lines, and the addresses of the
// direct way are not there.
func buildLine(_ context.Context, p parts) (lines line.Lines, direct *directly.Direct, routes func(chi.Router), err error) {
	on, err := isOn("PROGRAM_GATEWAY_LINE")
	if err != nil {
		return nil, nil, nil, err
	}
	switch directToo, err := isOn("PROGRAM_GATEWAY_DIRECT"); {
	case err != nil:
		return nil, nil, nil, err
	case directToo && !on:
		return nil, nil, nil, errors.New("PROGRAM_GATEWAY_DIRECT needs PROGRAM_GATEWAY_LINE: the two ends are introduced over it")
	case !on:
		return nil, nil, off(line.Path, "/v1/programs/{id}/http", "/v1/programs/{id}/http/*"), nil
	default:
		server, err := line.NewServer(p.logger, p.computers, line.NewStore(p.pool))
		if err != nil {
			return nil, nil, nil, err
		}
		lines = server
		if directToo {
			direct = directly.New(directly.Options{
				Logger: p.logger, Customers: p.customers, Directory: p.directory, Line: server,
				Stun: directly.Stun(os.Getenv("PROGRAM_GATEWAY_STUN")),
			})
			lines = direct.Lines()
		}
		toProgram := door.New(p.logger, p.customers, p.directory, lines)
		return lines, direct, func(r chi.Router) {
			r.Handle(line.Path, server)
			r.Handle("/v1/programs/{id}/http", toProgram)
			r.Handle("/v1/programs/{id}/http/*", toProgram)
		}, nil
	}
}
