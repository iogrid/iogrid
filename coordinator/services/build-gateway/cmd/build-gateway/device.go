package main

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/device"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/mint"
	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
	"github.com/iogrid/iogrid/coordinator/shared/workload"
)

// buildDevice returns the routes with which a program gets a key of a workspace without anybody typing one
// (docs/adr/0023).
//
//	BUILD_GATEWAY_DEVICE  on or off (default). On needs DATABASE_URL, BILLING_SVC_URL and IDENTITY_SVC_URL. Off
//	                      leaves the routes out, and a program sees by the 404 that this way is not there.
//
// programs is from buildPrograms: nil while they are off, and then nobody gets a key for them.
func buildDevice(ctx context.Context, logger *slog.Logger, pool *pgxpool.Pool, svc *builds.Service, callers *workload.Receiver, programs *device.Programs) func(chi.Router) {
	on := onOff(logger, "BUILD_GATEWAY_DEVICE")
	if pool == nil {
		if on {
			refuse(logger, "BUILD_GATEWAY_DEVICE needs DATABASE_URL")
		}
		return func(chi.Router) {}
	}
	// Also while it is off: what somebody has answered before goes with them.
	tables := device.NewTables(pool)
	if err := tables.EnsureSchema(ctx); err != nil {
		refuse(logger, err.Error())
	}
	svc.EndsWith(tables.EndWorkspace)
	svc.EndsWithPerson(tables.EndPerson)
	go repeat(ctx, logger, time.Hour, "old questions of programs", func(ctx context.Context) error { return tables.Sweep(ctx, time.Now()) })
	if !on {
		return func(chi.Router) {}
	}
	token := strings.TrimSpace(os.Getenv(svcauth.EnvVar))
	maker, err := mint.New(os.Getenv("BILLING_SVC_URL"), os.Getenv("IDENTITY_SVC_URL"), token, logger)
	if err != nil {
		refuse(logger, "BUILD_GATEWAY_DEVICE: "+err.Error())
	}
	h := &device.HTTP{
		Service: device.New(tables, deviceKeys{maker}, programs, logger), Page: installBase(logger) + "/connect/app",
		ServiceToken: token, Callers: callers,
	}
	return h.Mount
}

// deviceKeys has its keys made by billing-svc.
type deviceKeys struct{ *mint.Maker }

// Mint says in the words of package device that somebody may give no key away any more.
func (k deviceKeys) Mint(ctx context.Context, workspaceID, userID, name, scope string) (string, error) {
	key, err := k.Maker.Mint(ctx, workspaceID, userID, name, scope)
	switch {
	case errors.Is(err, mint.ErrMayNot):
		return "", errors.Join(device.ErrNo, err)
	case errors.Is(err, mint.ErrMaybe):
		return "", errors.Join(device.ErrMaybe, err)
	}
	return key, err
}
