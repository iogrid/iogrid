package main

import (
	"context"
	"log/slog"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/demos"
)

// Demos in the browser (ADR 0006). Their settings:
//
//	BUILD_GATEWAY_DEMOS              on or off (default). Off also ends what runs.
//	DEMO_GATEWAY_TOKEN               what demo-gateway shows; the same value there.
//	BUILD_GATEWAY_DEMO_PAGE_URL      the page that a visitor opens (https://host/demo).
//	                                 Its website is the only one whose pages may start one.
//	BUILD_GATEWAY_DEMO_DEVICE_URL    where the machine connects to (wss://host).
//	BUILD_GATEWAY_DEMO_KIT           the file with the program for the machine, a tar.gz.
//	BUILD_GATEWAY_DEMO_ORDERS        demos with a machine at a time, default 1.
//	BUILD_GATEWAY_DEMO_OPEN          open demos in all, with those that wait, default 20.
//	BUILD_GATEWAY_DEMO_PER_WORKSPACE, _PER_WORKSPACE_DAY
//	                                 open ones, and starts in a day; default 2 and 100.
//	BUILD_GATEWAY_DEMO_PER_ADDRESS, _PER_ADDRESS_DAY
//	                                 the same for the address of a visitor; default 1 and
//	                                 20, -1 for no limit.
//	BUILD_GATEWAY_DEMO_LINK_DAYS, _LINK_STARTS, _LINKS_PER_BUILD
//	                                 of a link; default 7, 20 and 5.
//	BUILD_GATEWAY_DEMO_MINUTES, _IDLE_SECONDS, _START_MINUTES, _WAIT_MINUTES
//	                                 how long a demo lasts, without a touch, until its
//	                                 picture, and in the line; default 10, 120, 15 and 30.
//
// Demos need the database, the object store and the key for secrets.
func buildDemos(ctx context.Context, logger *slog.Logger, pool *pgxpool.Pool, svc *builds.Service, validator auth.Validator) func(chi.Router) {
	on := false
	switch v := strings.TrimSpace(os.Getenv("BUILD_GATEWAY_DEMOS")); v {
	case "", "off":
	case "on":
		on = true
	default:
		refuse(logger, "BUILD_GATEWAY_DEMOS must be on or off")
	}
	if pool == nil {
		if on {
			refuse(logger, "BUILD_GATEWAY_DEMOS needs DATABASE_URL")
		}
		return func(chi.Router) {}
	}
	page := os.Getenv("BUILD_GATEWAY_DEMO_PAGE_URL")
	o := demos.Options{
		Pool: pool, Builds: svc, Logger: logger, On: on,
		PageURL: page, DeviceURL: os.Getenv("BUILD_GATEWAY_DEMO_DEVICE_URL"),
		Limits: demos.Limits{
			Orders:       int(numberEnv(logger, "BUILD_GATEWAY_DEMO_ORDERS")),
			Open:         int(numberEnv(logger, "BUILD_GATEWAY_DEMO_OPEN")),
			OpenPerSpace: int(numberEnv(logger, "BUILD_GATEWAY_DEMO_PER_WORKSPACE")), DayPerSpace: int(numberEnv(logger, "BUILD_GATEWAY_DEMO_PER_WORKSPACE_DAY")),
			OpenPerAddress: numberOrNone(logger, "BUILD_GATEWAY_DEMO_PER_ADDRESS"), DayPerAddress: numberOrNone(logger, "BUILD_GATEWAY_DEMO_PER_ADDRESS_DAY"),
			LinkLife:   time.Duration(numberEnv(logger, "BUILD_GATEWAY_DEMO_LINK_DAYS")) * 24 * time.Hour,
			LinkStarts: int(numberEnv(logger, "BUILD_GATEWAY_DEMO_LINK_STARTS")), LinksPerBuild: int(numberEnv(logger, "BUILD_GATEWAY_DEMO_LINKS_PER_BUILD")),
			Run:         time.Duration(numberEnv(logger, "BUILD_GATEWAY_DEMO_MINUTES")) * time.Minute,
			Idle:        time.Duration(numberEnv(logger, "BUILD_GATEWAY_DEMO_IDLE_SECONDS")) * time.Second,
			StartWithin: time.Duration(numberEnv(logger, "BUILD_GATEWAY_DEMO_START_MINUTES")) * time.Minute,
			WaitFor:     time.Duration(numberEnv(logger, "BUILD_GATEWAY_DEMO_WAIT_MINUTES")) * time.Minute,
		},
	}
	token := os.Getenv("DEMO_GATEWAY_TOKEN")
	if on {
		if token == "" {
			refuse(logger, "BUILD_GATEWAY_DEMOS needs DEMO_GATEWAY_TOKEN")
		}
		var err error
		if o.Kit, err = os.ReadFile(os.Getenv("BUILD_GATEWAY_DEMO_KIT")); err != nil {
			refuse(logger, "BUILD_GATEWAY_DEMOS needs the file of BUILD_GATEWAY_DEMO_KIT: "+err.Error())
		}
	}
	d, err := demos.New(o)
	if err != nil {
		refuse(logger, err.Error())
	}
	if err := d.EnsureSchema(ctx); err != nil {
		refuse(logger, err.Error())
	}
	go d.Run(ctx) // also when they are off: what runs has to end
	logger.Info("demos in the browser", slog.Bool("on", on))
	h := demos.HTTP{Service: d, Validator: validator, Token: token}
	if u, err := url.Parse(page); err == nil && u.Host != "" {
		h.Origins = []string{u.Scheme + "://" + u.Host}
	}
	return h.Mount
}

func refuse(logger *slog.Logger, why string) {
	logger.Error("refusing to start: " + why)
	os.Exit(1)
}

// numberOrNone is numberEnv for a limit that can be left away with -1.
func numberOrNone(logger *slog.Logger, name string) int {
	if strings.TrimSpace(os.Getenv(name)) == strconv.Itoa(-1) {
		return -1
	}
	return int(numberEnv(logger, name))
}
