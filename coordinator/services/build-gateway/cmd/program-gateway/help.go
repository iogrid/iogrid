package main

import (
	"context"
	"errors"
	"log/slog"
	"os"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/line"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/signinhelp"
)

// The settings for the iPhones that may find a Mac by themselves (docs/contracts/sign-in-help-find-v1.md, section 3). A
// wrong value takes no ticket, or no pass: all speech and all lines of the computers run through this program, so it
// starts all the same. Without any ticket or key no iPhone finds a Mac by itself.
const (
	// findTickets are the tickets: `<SHA-256 in hex>=<how many iPhones>,<until>`, several with spaces between them, and
	// until as in 2027-01-31T18:00:00Z.
	findTickets = "SIGN_IN_HELP_FIND_TICKETS"
	// findPassKeys are the public keys that sign the passes: one, or two with a space between them while they change.
	findPassKeys = "SIGN_IN_HELP_FIND_PASS_KEYS"
	// findSeatsADay is how many iPhones that nobody knows a day takes with a pass. 100 without it.
	findSeatsADay = "SIGN_IN_HELP_FIND_SEATS_A_DAY"
)

func readPasses(logger *slog.Logger) (passes signinhelp.Passes) {
	wrong := func(setting string, err error) {
		logger.Error("no pass for a Mac is taken: a setting is wrong", slog.String("setting", setting), slog.String("error", err.Error()))
		passes.Keys = nil
	}
	var err error
	if passes.Keys, err = signinhelp.ReadPassKeys(os.Getenv(findPassKeys)); err != nil {
		wrong(findPassKeys, err)
	}
	if passes.NewSeats, err = signinhelp.ReadNewSeats(os.Getenv(findSeatsADay)); err != nil {
		wrong(findSeatsADay, err)
	}
	return passes
}

// keepSeats runs also where the help or the passes are switched off: what stands there from before goes all the same.
func keepSeats(ctx context.Context, p parts, newInADay int) {
	signinhelp.NewStore(p.pool).Keep(ctx, p.logger, newInADay, alarms())
}

// alarms puts an alarm before the administrators: billing-svc has them all.
func alarms() func(ctx context.Context, kind, reference, text string) error {
	billing := os.Getenv("BILLING_SVC_URL")
	ledger, err := credit.New(billing, toBilling(billing))
	if err != nil {
		return func(context.Context, string, string, string) error { return err }
	}
	return ledger.Alarm
}

// buildHelp returns the routes for an iPhone that asks the Mac of its own person for help with signing in, or looks for
// one. They take no API key: the Mac knows its iPhones.
func buildHelp(p parts, lines line.Lines, passes signinhelp.Passes) (func(chi.Router), error) {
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
		p.logger.Error("no ticket for a Mac is taken: a setting is wrong", slog.String("setting", findTickets), slog.String("error", err.Error()))
	}
	return signinhelp.New(p.logger, lines, tickets, passes, signinhelp.NewStore(p.pool)).Mount, nil
}
