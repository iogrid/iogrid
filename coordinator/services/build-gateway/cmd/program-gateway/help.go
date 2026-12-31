package main

import (
	"errors"
	"log/slog"
	"os"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/line"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/signinhelp"
)

// findTickets names the setting with the tickets of the iPhones that may find a Mac by themselves
// (docs/contracts/sign-in-help-find-v1.md, section 3): `<SHA-256 in hex>=<how many iPhones>,<until>`, several with
// spaces between them, and until as in 2027-01-31T18:00:00Z. Without one no iPhone finds a Mac by itself, and a wrong
// value is none: all speech and all lines of the computers run through this program, so it starts all the same.
const findTickets = "SIGN_IN_HELP_FIND_TICKETS"

// buildHelp returns the routes for an iPhone that asks the Mac of its own person for help with signing in, or looks for
// one. They take no API key: the Mac knows its iPhones.
func buildHelp(p parts, lines line.Lines) (func(chi.Router), error) {
	switch on, err := isOn("PROGRAM_GATEWAY_SIGN_IN_HELP"); {
	case err != nil:
		return nil, err
	case !on:
		return signinhelp.Off, nil
	case lines == nil:
		return nil, errors.New("PROGRAM_GATEWAY_SIGN_IN_HELP needs PROGRAM_GATEWAY_LINE: a Mac is asked on its line")
	}
	tickets, err := signinhelp.ReadTickets(os.Getenv(findTickets))
	if err != nil {
		p.logger.Error("no iPhone finds a Mac by itself: a setting is wrong", slog.String("setting", findTickets), slog.String("error", err.Error()))
	}
	return signinhelp.New(p.logger, lines, tickets, signinhelp.NewStore(p.pool)).Mount, nil
}
