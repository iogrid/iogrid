package main

import (
	"errors"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/line"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/signinhelp"
)

// buildHelp returns the routes for an iPhone that asks the Mac of its own person for help with signing in. They take
// no API key: the Mac knows its iPhones.
func buildHelp(p parts, lines line.Lines) (func(chi.Router), error) {
	switch on, err := isOn("PROGRAM_GATEWAY_SIGN_IN_HELP"); {
	case err != nil:
		return nil, err
	case !on:
		return signinhelp.Off, nil
	case lines == nil:
		return nil, errors.New("PROGRAM_GATEWAY_SIGN_IN_HELP needs PROGRAM_GATEWAY_LINE: a Mac is asked on its line")
	}
	return signinhelp.New(p.logger, lines).Mount, nil
}
