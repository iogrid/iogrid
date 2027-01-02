// Command antiabuse-svc is the iogrid coordinator entrypoint for the antiabuse-svc microservice.
//
// Pre-flight filtering (CSAM, fraud, port restrictions, rate limits), abuse detection.
//
// The binary boots a chi router on $LISTEN_ADDR (default :8080) with
// /healthz, /readyz, /metrics, and the Connect-RPC AbuseFilterService
// mounted at /iogrid.antiabuse.v1.AbuseFilterService/. Structured
// logging (slog/JSON), OpenTelemetry tracing (OTLP/gRPC), and graceful
// shutdown on SIGINT/SIGTERM are wired up by the shared bootstrap.
package main

import (
	"context"
	"database/sql"
	"log/slog"
	"os"

	"github.com/go-chi/chi/v5"
	"github.com/redis/go-redis/v9"

	"github.com/iogrid/iogrid/coordinator/services/antiabuse-svc/internal/audit"
	"github.com/iogrid/iogrid/coordinator/services/antiabuse-svc/internal/config"
	"github.com/iogrid/iogrid/coordinator/services/antiabuse-svc/internal/domains"
	"github.com/iogrid/iogrid/coordinator/services/antiabuse-svc/internal/filters"
	"github.com/iogrid/iogrid/coordinator/services/antiabuse-svc/internal/filters/destroylist"
	"github.com/iogrid/iogrid/coordinator/services/antiabuse-svc/internal/filters/gsb"
	"github.com/iogrid/iogrid/coordinator/services/antiabuse-svc/internal/filters/phishtank"
	"github.com/iogrid/iogrid/coordinator/services/antiabuse-svc/internal/filters/photodna"
	"github.com/iogrid/iogrid/coordinator/services/antiabuse-svc/internal/guests"
	"github.com/iogrid/iogrid/coordinator/services/antiabuse-svc/internal/handler"
	"github.com/iogrid/iogrid/coordinator/services/antiabuse-svc/internal/ports"
	"github.com/iogrid/iogrid/coordinator/services/antiabuse-svc/internal/ratelimit"
	"github.com/iogrid/iogrid/coordinator/services/antiabuse-svc/internal/registry"
	"github.com/iogrid/iogrid/coordinator/services/antiabuse-svc/internal/server"
	shareddb "github.com/iogrid/iogrid/coordinator/shared/db"
	"github.com/iogrid/iogrid/coordinator/shared/health"
	"github.com/iogrid/iogrid/coordinator/shared/log"
	"github.com/iogrid/iogrid/coordinator/shared/otel"
	sharedserver "github.com/iogrid/iogrid/coordinator/shared/server"
	"github.com/iogrid/iogrid/coordinator/shared/settings"
)

const (
	serviceName    = "antiabuse-svc"
	serviceVersion = "0.0.1"
)

func main() {
	logger := log.Setup(serviceName)
	settings.LoadOrExit(logger)
	logger.Info("starting antiabuse-svc",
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

	cfg := config.Load()
	svc, badHosts, cleanup := build(cfg, logger)
	defer cleanup()

	hr := health.New()
	hr.MarkReady()

	if err := sharedserver.Run(ctx, sharedserver.Options{
		ServiceName: serviceName,
		Logger:      logger,
		Health:      hr,
		Mount: func(r chi.Router) {
			server.Mount(r, svc, badHosts.Handle)
		},
	}); err != nil {
		logger.Error("server exited with error", slog.String("error", err.Error()))
		os.Exit(1)
	}
}

// build composes every dependency into the handler.Service and returns
// a cleanup func that releases background resources (NATS, Redis,
// feed-refresh goroutines). The lists are for the guests in somebody's home.
func build(cfg config.Config, logger *slog.Logger) (*handler.Service, *guests.Lists, func()) {
	cleanups := []func(){}
	addCleanup := func(f func()) { cleanups = append(cleanups, f) }

	// Redis (optional).
	var rdb *redis.Client
	if cfg.RedisURL != "" {
		opt, err := redis.ParseURL(cfg.RedisURL)
		if err != nil {
			logger.Warn("REDIS_URL is not a valid address; using in-memory rate limiter")
		} else {
			rdb = redis.NewClient(opt)
			addCleanup(func() { _ = rdb.Close() })
		}
	}

	// Audit emitter (NATS or slog fallback).
	auditEmitter, err := audit.New(audit.Options{
		NATSURL:       cfg.NATSURL,
		Logger:        logger,
		RetentionDays: cfg.AuditRetentionDays,
	})
	if err != nil {
		logger.Warn("audit emitter init failed", slog.String("error", err.Error()))
	}
	if auditEmitter != nil {
		addCleanup(auditEmitter.Close)
	}

	// Optional Postgres mirror — only opened when DSN is set so the
	// dev-mode boot stays zero-dependency.
	var auditDB *sql.DB
	if cfg.AuditPostgresDSN != "" {
		db, err := shareddb.OpenSQL(cfg.AuditPostgresDSN)
		if err != nil {
			logger.Warn("AUDIT_POSTGRES_DSN open failed; skipping mirror",
				slog.String("error", err.Error()))
		} else {
			auditDB = db
			addCleanup(func() { _ = db.Close() })
		}
	}

	// Background retention pruner — enforces the 90-day TTL on the
	// Postgres mirror (batched DELETE) every 24h.
	pruneCtx, pruneCancel := context.WithCancel(context.Background())
	addCleanup(pruneCancel)
	audit.NewPruner(audit.PrunerOptions{
		RetentionDays: cfg.AuditRetentionDays,
		DB:            auditDB,
		Logger:        logger,
	}).Start(pruneCtx)

	open, not := filters.OpenedBy(cfg.AllowDomains)
	if len(not) > 0 {
		logger.Warn("some entries of ALLOW_DOMAINS open nothing: each has to be a domain of its own", slog.Any("entries", not))
	}
	logger.Info("the lists of bad addresses", slog.Bool("phishtank", cfg.PhishTankOn), slog.Bool("destroylist", cfg.DestroylistOn),
		slog.Any("never_closed", open))
	if !cfg.PhishTankOn || !cfg.DestroylistOn {
		logger.Warn("a list of bad addresses is switched off: customers are checked without it, and no home lets in a guest")
	}

	// Reputation backends. Each one Start()s its own refresh goroutine.
	ptCtx, ptCancel := context.WithCancel(context.Background())
	addCleanup(ptCancel)
	pt := phishtank.New(phishtank.Options{
		APIKey:  cfg.PhishTankAPIKey,
		Refresh: cfg.PhishTankRefresh,
		Open:    open,
	})
	if !cfg.PhishTankOn {
		pt.Disable()
	}
	if cfg.PhishTankAPIKey == "" {
		logger.Warn("PHISHTANK_API_KEY unset; using public unauthenticated feed",
			slog.String("impact", "about 25 downloads a day for one address"))
	}
	pt.Start(ptCtx)

	dlCtx, dlCancel := context.WithCancel(context.Background())
	addCleanup(dlCancel)
	dl := destroylist.New(destroylist.Options{Open: open})
	if !cfg.DestroylistOn {
		dl.Disable()
	}
	dl.Start(dlCtx)

	gs := gsb.New(gsb.Options{APIKey: cfg.GSBAPIKey, ClientID: "iogrid", ClientVersion: serviceVersion})
	if !gs.Enabled() {
		logger.Warn("GSB_API_KEY unset; Google Safe Browsing lookups disabled")
	}

	pd := photodna.New(photodna.Options{
		APIKey:         cfg.PhotoDNAAPIKey,
		Logger:         logger,
		AllowUnscanned: cfg.PhotoDNAAllowUnscanned,
	})
	if !pd.Enabled() {
		failMode := "fail CLOSED to REVIEW (permitted but flagged for audit review)"
		if cfg.PhotoDNAAllowUnscanned {
			failMode = "fail OPEN to ALLOW (PHOTODNA_ALLOW_UNSCANNED=true)"
		}
		logger.Warn("PHOTODNA_API_KEY unset; NCMEC PhotoDNA in stub mode",
			slog.String("impact", failMode),
			slog.String("action", "complete NCMEC partnership and set PHOTODNA_API_KEY before Phase 1 onboarding"))
	} else {
		// Weekly refresh of NCMEC's published hash list into the
		// in-memory bloom filter. No-op in stub mode.
		pdCtx, pdCancel := context.WithCancel(context.Background())
		addCleanup(pdCancel)
		photodna.NewRefresher(pd, photodna.RefresherOptions{
			Interval: cfg.PhotoDNABloomRefresh,
			Logger:   logger,
		}).Start(pdCtx)
	}

	orch := filters.NewOrchestrator(pt, dl, gs, pd)

	limiter := ratelimit.New(ratelimit.Config{
		DefaultCustomerRate:   cfg.DefaultCustomerRPS,
		PremiumCustomerRate:   cfg.PremiumCustomerRPS,
		HighValueProviderRate: cfg.HighValueProviderRPS,
		HighValueTargets:      cfg.HighValueTargets,
	}, rdb)

	domainPolicy := domains.NewDefaultPolicy()
	if len(cfg.BlockDomains) > 0 {
		domainPolicy.LoadBlocked(cfg.BlockDomains)
		logger.Info("loaded operator deny-list from BLOCK_DOMAINS",
			slog.Int("count", domainPolicy.BlockedCount()))
	}
	closed, others := domainPolicy.Blocked()
	if len(others) > 0 {
		logger.Warn("some patterns of BLOCK_DOMAINS do not hold for the guests in a home: only a domain and *.domain do",
			slog.Any("patterns", others))
	}

	// No real SBOM / vulnerability scanner is wired yet (osv-scanner /
	// Trivy is a follow-on). Scanner stays nil; when REQUIRE_IMAGE_SCANNER
	// is set the handler fails CLOSED to REVIEW rather than silently
	// allowing unscanned images.
	logger.Warn("no container-image vulnerability scanner configured; registry allowlist only",
		slog.Bool("require_image_scanner", cfg.RequireImageScanner),
		slog.String("impact", func() string {
			if cfg.RequireImageScanner {
				return "container images fail CLOSED to REVIEW (image_scan_unavailable)"
			}
			return "container images governed by registry allowlist only"
		}()),
		slog.String("action", "wire osv-scanner / Trivy and set a real handler.Service.Scanner"))

	svc := &handler.Service{
		Domains:             domainPolicy,
		Ports:               ports.NewDefaultPolicy(),
		Limiter:             limiter,
		Reputation:          orch,
		Registry:            registry.NewDefaultPolicy(),
		Scanner:             nil, // no real scanner yet (osv-scanner/Trivy follow-on)
		RequireImageScanner: cfg.RequireImageScanner,
		Audit:               auditEmitter,
	}
	cleanup := func() {
		for i := len(cleanups) - 1; i >= 0; i-- {
			cleanups[i]()
		}
	}
	return svc, &guests.Lists{Sources: []guests.Feed{pt, dl}, Closed: closed}, cleanup
}
