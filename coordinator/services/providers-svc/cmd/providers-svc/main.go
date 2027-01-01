// Command providers-svc is the iogrid coordinator entrypoint for the providers-svc microservice.
//
// Provider registration, capability inventory, scheduling state, transparency dashboard backend.
//
// The binary boots a chi router on $LISTEN_ADDR (default :8080) with
// /healthz, /readyz, /metrics, and the service-specific routes mounted via
// internal/server. Structured logging (slog/JSON), OpenTelemetry tracing
// (OTLP/gRPC), and graceful shutdown on SIGINT/SIGTERM are wired up by the
// shared bootstrap package.
//
// Store selection
//
// When DATABASE_URL is set (production / cluster), we open a pgxpool, run
// embedded goose migrations, and use the Postgres-backed store. When it is
// empty we keep the in-memory store — unit tests and local dev have no DB
// dependency.
package main

import (
	"context"
	"errors"
	"log/slog"
	"os"

	"github.com/iogrid/iogrid/coordinator/services/providers-svc/internal/alerter"
	"github.com/iogrid/iogrid/coordinator/services/providers-svc/internal/ca"
	pdb "github.com/iogrid/iogrid/coordinator/services/providers-svc/internal/db"
	"github.com/iogrid/iogrid/coordinator/services/providers-svc/internal/geoip"
	"github.com/iogrid/iogrid/coordinator/services/providers-svc/internal/homeaddr"
	"github.com/iogrid/iogrid/coordinator/services/providers-svc/internal/mailnews"
	"github.com/iogrid/iogrid/coordinator/services/providers-svc/internal/server"
	"github.com/iogrid/iogrid/coordinator/services/providers-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/services/providers-svc/internal/transparency"
	"github.com/iogrid/iogrid/coordinator/shared/db"
	"github.com/iogrid/iogrid/coordinator/shared/health"
	"github.com/iogrid/iogrid/coordinator/shared/log"
	"github.com/iogrid/iogrid/coordinator/shared/otel"
	sharedserver "github.com/iogrid/iogrid/coordinator/shared/server"
	"github.com/iogrid/iogrid/coordinator/shared/settings"
	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
)

const (
	serviceName    = "providers-svc"
	serviceVersion = "0.0.1"
)

func main() {
	logger := log.Setup(serviceName)
	settings.LoadOrExit(logger)
	if len(os.Args) > 1 {
		os.Exit(command(os.Args[1:], os.Stdout, os.Stderr))
	}
	logger.Info("starting providers-svc",
		slog.String("version", serviceVersion),
	)

	ctx := context.Background()
	otelShutdown, err := otel.Setup(ctx, serviceName, serviceVersion)
	if err != nil {
		logger.Error("otel setup failed", slog.String("error", err.Error()))
		os.Exit(1)
	}
	defer func() {
		shutdownCtx, cancel := context.WithCancel(context.Background())
		defer cancel()
		_ = otelShutdown(shutdownCtx)
	}()

	hr := health.New()

	// --- Store selection --------------------------------------------------
	// DATABASE_URL set → Postgres-backed store + embedded migrations.
	// DATABASE_URL empty → in-memory store (unit tests, local dev).
	var st store.Store
	serviceToken := svcauth.FromEnv(logger)
	databaseURL := os.Getenv("DATABASE_URL")
	if databaseURL != "" {
		pool, err := db.Connect(ctx, db.Config{URL: databaseURL})
		if err != nil {
			logger.Error("db pool failed", slog.String("error", err.Error()))
			os.Exit(1)
		}
		defer pool.Close()
		hr.AddProbe("db", db.PingProbe(pool))

		logger.Info("running migrations", slog.String("backend", "postgres"))
		if err := pdb.Apply(ctx, databaseURL); err != nil {
			logger.Error("db migrations failed", slog.String("error", err.Error()))
			os.Exit(1)
		}
		st = store.NewPostgres(pool)
		if book, ok := st.(store.AddressBook); ok {
			go store.CleanAddresses(ctx, book, logger)
		}
		// Their owners get a mail about it when IOGRID_MAILS is on at identity-svc.
		go mailnews.Run(ctx, pool, os.Getenv("IDENTITY_SVC_URL"), serviceToken, logger)
		logger.Info("providers store ready", slog.String("store", "postgres"))
	} else {
		st = store.NewInMemory()
		logger.Warn("providers store ready", slog.String("store", "memory"),
			slog.String("impact", "paired daemons are LOST on pod restart; set DATABASE_URL for prod"))
	}

	internalCA, err := ca.NewInMemory()
	if err != nil {
		logger.Error("ca bootstrap failed", slog.String("error", err.Error()))
		os.Exit(1)
	}

	// --- GeoIP --------------------------------------------------------
	// #359: country/region columns on the providers row are populated
	// server-side from the observed source IP via a MaxMind-style .mmdb
	// city database. The init container under infra/k8s/base/
	// providers-svc downloads + ungzips the db-ip.com Lite IP-to-City
	// feed (CC BY 4.0) into the shared emptyDir and points us at it via
	// GEOIP_DB_PATH. When the path is unset / file missing we degrade
	// to a NoopLookuper — pairing still works, the geo columns simply
	// stay blank until the next pod rollout brings the .mmdb online.
	var geoLookuper geoip.Lookuper = geoip.NoopLookuper{}
	if path := os.Getenv("GEOIP_DB_PATH"); path != "" {
		l, gerr := geoip.New(path)
		switch {
		case gerr == nil:
			geoLookuper = l
			logger.Info("geoip database loaded", slog.String("path", path))
		case errors.Is(gerr, geoip.ErrUnavailable):
			logger.Warn("geoip database path empty — running with noop lookuper",
				slog.String("path", path))
		default:
			// File missing or unreadable: warn and continue with noop so
			// a misconfigured GEOIP_DB_PATH doesn't crash-loop the pod.
			logger.Warn("geoip database open failed — running with noop lookuper",
				slog.String("path", path),
				slog.String("error", gerr.Error()))
		}
	} else {
		logger.Warn("GEOIP_DB_PATH unset — running with noop lookuper; provider country/region will not populate")
	}
	// The networks, from the same place. Without the file no new computer counts as one in a home or in a data center.
	if path := os.Getenv("GEOIP_ASN_PATH"); path != "" {
		with, err := geoip.WithNetworks(geoLookuper, path)
		if err != nil {
			logger.Warn("the networks of addresses are not known", slog.String("error", err.Error()))
		} else {
			geoLookuper = with
		}
	}

	// Transparency bridge — subscribes to proxy-gateway's
	// "iogrid.audit.proxy.abuse_flagged" subject and projects every
	// blocked-by-antiabuse event into the providers-svc audit_events
	// table so the per-provider transparency feed surfaces the kill
	// switch firing in real time (issue #360). Failure to wire NATS
	// is non-fatal — the per-provider feed simply stays empty for
	// abuse events; the proxy-gateway's AUDIT stream remains the
	// legal-retention source of truth.
	bridgeCleanup, err := transparency.Start(ctx, &transparency.Bridge{Store: st, Logger: logger}, os.Getenv("NATS_URL"))
	if err != nil {
		logger.Warn("transparency abuse bridge: start returned error (continuing)",
			slog.String("error", err.Error()))
	}
	defer bridgeCleanup()

	// Periodic heartbeat-loss alerter (#479). Runs as a background
	// goroutine for the lifetime of the process; ctx is cancelled by
	// the shared-server graceful-shutdown path on SIGTERM and the
	// goroutine exits within one ScanInterval. Zero-valued Config →
	// 60s scan cadence + 5min staleness threshold, both well above
	// the iogridd 5s heartbeat cadence so transient network blips
	// don't trip false alerts.
	carrierNAT, err := homeaddr.ParseKnown(os.Getenv("CARRIER_NAT_ADDRESSES"))
	if err != nil {
		logger.Error("CARRIER_NAT_ADDRESSES", slog.String("error", err.Error()))
		os.Exit(1)
	}
	go alerter.New(st, logger, alerter.Config{CarrierNAT: carrierNAT}).Run(ctx)

	hr.MarkReady()

	if err := sharedserver.Run(ctx, sharedserver.Options{
		ServiceName: serviceName,
		Logger:      logger,
		Health:      hr,
		Mount: server.MountGuarded(server.Deps{
			Store:      st,
			CA:         internalCA,
			GeoIP:      geoLookuper,
			CarrierNAT: carrierNAT,
			Released:   released(),
			Log:        logger,
		}, serviceToken),
		LongLivedStreams: true,
		LargerBodies:     server.LargerBodies,
	}); err != nil {
		logger.Error("server exited with error", slog.String("error", err.Error()))
		os.Exit(1)
	}
}
