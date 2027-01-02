package main

import (
	"cmp"
	"context"
	"log/slog"
	"maps"
	"os"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/device"
	passes "github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/direct"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/programs"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/server"
	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
	"github.com/iogrid/iogrid/coordinator/shared/workload"
)

// programParts is what the customers' programs need of the rest of the service.
type programParts struct {
	ctx       context.Context
	logger    *slog.Logger
	pool      *pgxpool.Pool // nil without a database
	builds    *builds.Service
	validator auth.Validator
	ledger    *credit.Client
	callers   *workload.Receiver
}

// buildPrograms returns the routes for a customer's own programs (docs/contracts/programs-v1.md). The requests
// to a program are not here: program-gateway passes them on. Both take the keys that the operator gives out, and
// those from the website that are good for programs.
//
//	BUILD_GATEWAY_PROGRAMS           on or off (default). Orders are taken only when this is on. It needs
//	                                 DATABASE_URL, WORKLOADS_SVC_URL, PROVIDERS_SVC_URL and
//	                                 BUILD_GATEWAY_SECRETS_KEY, and workloads-svc and billing-svc that know
//	                                 programs. Off leaves those that run alone: stop them before.
//	BUILD_GATEWAY_PROGRAMS_FOR       who may order beside _OURS: the ids of workspaces, separated by commas.
//	                                 Their programs run on checked computers only, whatever an order says.
//	                                 "everybody" opens it to every workspace, and to unchecked computers.
//	                                 Without it nobody else may.
//	BUILD_GATEWAY_PROGRAMS_RUNS      copies of programs of a workspace at the same time, default 20.
//	BUILD_GATEWAY_PROGRAMS_PER_HOUR  orders of a workspace in an hour, default 60.
//	BUILD_GATEWAY_PROGRAMS_GRID      what the programs of a workspace may cost in a day, in GRID, default 500.
//	                                 The page /connect/app names it before a yes.
//	BUILD_GATEWAY_PROGRAMS_OURS      the workspaces of ioGrid's own programs, separated by commas. They go
//	                                 first, have no limits and cost nothing. Without it there are none.
//
// The second answer is what of them runs on some computers, and the third what a key for them is good for. Both are
// nil while they are off.
func buildPrograms(p programParts) (func(chi.Router), func(context.Context, string, []string) ([]builds.Running, error), *device.Programs) {
	billing := os.Getenv("BILLING_SVC_URL") // buildCredit has refused to start without it
	h := programs.HTTP{
		Validator:    auth.Customers(p.validator, billing, "programs", toBilling(), p.builds.Closed),
		ServiceToken: strings.TrimSpace(os.Getenv(svcauth.EnvVar)),
		QueueToken:   os.Getenv("BUILD_GATEWAY_DISPATCH_TOKEN"),
		Callers:      p.callers,
	}
	if p.pool != nil { // the passes to computers are program-gateway's, and settled there
		given := passes.NewTable(p.pool)
		p.builds.EndsWith(given.EndWorkspace)
		p.builds.EndsWithPerson(given.EndPerson)
	}
	if !onOff(p.logger, "BUILD_GATEWAY_PROGRAMS") {
		if p.pool != nil { // what ran before goes with its workspace all the same, and holds back whoever has ordered it
			tables := programs.NewTables(p.pool)
			if err := tables.EnsureAll(p.ctx); err != nil {
				refuse(p.logger, err.Error())
			}
			p.builds.EndsWith(tables.EndWorkspace)
			p.builds.EndsWithPerson(tables.EndPerson)
		}
		return h.Mount, nil, nil // which says that they are off
	}
	queue, ok := buildDispatcher(p.logger).(programs.Queue)
	providers := os.Getenv("PROVIDERS_SVC_URL")
	if p.pool == nil || !ok || providers == "" || h.QueueToken == "" {
		refuse(p.logger, "BUILD_GATEWAY_PROGRAMS needs DATABASE_URL, WORKLOADS_SVC_URL, PROVIDERS_SVC_URL and BUILD_GATEWAY_DISPATCH_TOKEN")
	}
	var ours []string
	if list := os.Getenv("BUILD_GATEWAY_PROGRAMS_OURS"); strings.TrimSpace(list) != "" {
		var err error
		if ours, err = workspaces(list, ""); err != nil {
			refuse(p.logger, "BUILD_GATEWAY_PROGRAMS_OURS: "+err.Error())
		}
	}
	var invited []string
	everybody := false
	switch list := strings.TrimSpace(os.Getenv("BUILD_GATEWAY_PROGRAMS_FOR")); list {
	case "":
	case "everybody":
		everybody = true
	default:
		var err error
		if invited, err = workspaces(list, ""); err != nil {
			refuse(p.logger, "BUILD_GATEWAY_PROGRAMS_FOR: "+err.Error())
		}
	}
	usual := programs.UsualLimits
	s, err := programs.New(p.ctx, programs.Options{
		Pool: p.pool, Queue: queue, Ledger: p.ledger, Images: programs.NewRegistry(), Owner: ownerOf(providers, os.Getenv(svcauth.EnvVar)),
		Key: os.Getenv("BUILD_GATEWAY_SECRETS_KEY"), Ours: ours, Invited: invited, Everybody: everybody, Base: publicBase(p.logger), Logger: p.logger,
		Limits: programs.Limits{
			Runs:    cmp.Or(int(numberEnv(p.logger, "BUILD_GATEWAY_PROGRAMS_RUNS")), usual.Runs),
			PerHour: cmp.Or(int(numberEnv(p.logger, "BUILD_GATEWAY_PROGRAMS_PER_HOUR")), usual.PerHour),
			PerDay:  cmp.Or(credit.Amount(numberEnv(p.logger, "BUILD_GATEWAY_PROGRAMS_GRID"))*credit.Grid, usual.PerDay),
		},
	})
	if err != nil {
		refuse(p.logger, "BUILD_GATEWAY_PROGRAMS: "+err.Error())
	}
	maps.Copy(server.LargerBodies, programs.LargerBodies)
	p.builds.EndsWith(s.EndWorkspace)
	p.builds.EndsWithPerson(s.EndPerson)
	go s.Run(p.ctx)
	p.logger.InfoContext(p.ctx, "customers' programs", "ours", len(ours), "invited", len(invited), "everybody", everybody)
	h.Service = s
	return h.Mount, s.RunningOn, &device.Programs{May: s.MayOrder, GridADay: strings.TrimSuffix(s.Limits.PerDay.String(), " GRID")}
}
