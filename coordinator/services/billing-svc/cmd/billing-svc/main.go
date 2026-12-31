// Command billing-svc is the iogrid coordinator entrypoint for the
// billing-svc microservice.
//
// Customer subscriptions (Stripe), metering aggregation (NATS JetStream →
// Postgres), the $GRID record of sessions and builds, the credit that a
// workspace pays its iOS builds from and buys through Ping, quarterly 1099
// generation. Nothing in it pays out.
//
// The binary boots a chi router on $LISTEN_ADDR (default :8080) with
// /healthz, /readyz, /metrics, and the service-specific routes mounted
// via internal/server. Structured logging (slog/JSON), OpenTelemetry
// tracing (OTLP/gRPC), and graceful shutdown on SIGINT/SIGTERM are wired
// up by the shared bootstrap package.
package main

import (
	"context"
	"errors"
	"log/slog"
	netmail "net/mail"
	"os"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/config"
	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/grid"
	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/ledger"
	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/mailnews"
	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/metering"
	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/offramp"
	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/offramp/moonpay"
	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/offramp/sociable_cash"
	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/outside"
	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/ping"
	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/server"
	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/stripeapi"
	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/tax"
	"github.com/iogrid/iogrid/coordinator/shared/db"
	"github.com/iogrid/iogrid/coordinator/shared/health"
	"github.com/iogrid/iogrid/coordinator/shared/log"
	"github.com/iogrid/iogrid/coordinator/shared/mail"
	"github.com/iogrid/iogrid/coordinator/shared/natsconn"
	"github.com/iogrid/iogrid/coordinator/shared/otel"
	sharedserver "github.com/iogrid/iogrid/coordinator/shared/server"
	"github.com/iogrid/iogrid/coordinator/shared/settings"
	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
	"github.com/iogrid/iogrid/coordinator/shared/workload"
)

const (
	serviceName    = "billing-svc"
	serviceVersion = "0.1.0"
)

func main() {
	logger := log.Setup(serviceName)
	settings.LoadOrExit(logger)
	if len(os.Args) > 1 && os.Args[1] == "dead-letters" { // for a person; see docs/RUNBOOKS.md
		if err := natsconn.DeadLetterCommand(context.Background(), os.Getenv("NATS_URL"), os.Args[2:], os.Stdout); err != nil {
			logger.Error("dead-letters", slog.String("error", err.Error()))
			os.Exit(1)
		}
		return
	}
	logger.Info("starting billing-svc", slog.String("version", serviceVersion))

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

	cfg, err := config.Load()
	if err != nil {
		logger.Error("config load failed", slog.String("error", err.Error()))
		os.Exit(1)
	}

	// Postgres pool — shared infra package handles DSN + pooling.
	pool, err := db.Connect(ctx, db.Config{URL: cfg.DatabaseURL})
	if err != nil {
		logger.Error("db pool failed", slog.String("error", err.Error()))
		os.Exit(1)
	}
	defer pool.Close()

	// Apply embedded goose migrations before any handler can touch the
	// schema. Idempotent across pod restarts (goose_db_version).
	if err := db.MigrateUpFS(ctx, cfg.DatabaseURL, store.Migrations, "migrations"); err != nil {
		logger.Error("db migrations failed", slog.String("error", err.Error()))
		os.Exit(1)
	}
	logger.Info("db migrations applied", slog.String("dir", "migrations"))
	if err := store.GrantPayouts(ctx, pool); err != nil {
		logger.Error("the rights of payout-svc could not be set", slog.String("error", err.Error()))
		os.Exit(1)
	}

	st := store.New(pool)

	// Stripe — boots regardless of cfg.StripeEnabled so routes return
	// 503 with a clear message when the key is missing.
	stripeSvc := stripeapi.New(cfg, st)

	// Tax generator — always available; no external deps.
	taxGen := tax.New(st)

	// Off-ramp adapter registry. Per env OFFRAMP_PROVIDERS, register
	// each adapter we ship. Adapter construction may fail (missing
	// credentials) — we log and skip rather than crashing the service.
	offRampSvc := buildOffRampService(cfg, st, logger)

	// After 31 days nothing says any more which customer had which connection of the VPN.
	go st.ForgetConnectionsEveryHour(ctx, logger)

	// Metering consumer — only runs when NATS_URL configured.
	if cfg.NATSURL != "" {
		cons, err := metering.NewConsumer(cfg.NATSURL, st, ledger.New(pool, cfg.CreditLimits), cfg.EventTooLong, logger)
		if err != nil {
			logger.Error("metering consumer setup failed",
				slog.String("error", err.Error()))
		} else {
			defer cons.Close()
			go cons.Run(ctx)
		}
	} else {
		logger.Warn("NATS_URL not set — metering consumer disabled")
	}

	hr := health.New()
	hr.AddProbe("db", db.PingProbe(pool))
	hr.MarkReady()

	// $GRID grid-store + session-meter (#597).
	gridStore := grid.NewPostgresStore(pool)
	gridMetrics := grid.NewPromMetrics()
	gridDeps := &server.GridDeps{
		Meter: &grid.SessionMeter{St: gridStore, Metrics: gridMetrics},
	}

	deps := server.Deps{
		Store:   st,
		Stripe:  stripeSvc,
		Tax:     taxGen,
		OffRamp: offRampSvc,
		Grid:    gridDeps,
		Credit:  startCredit(ctx, cfg, pool, logger),
		Callers: workload.NewReceiver(workload.BillingSvc, logger),
	}

	if err := sharedserver.Run(ctx, sharedserver.Options{
		ServiceName:  serviceName,
		ListenAddr:   cfg.ListenAddr,
		Logger:       logger,
		Health:       hr,
		Mount:        server.Mount(deps),
		LargerBodies: server.LargerBodies,
	}); err != nil {
		logger.Error("server exited with error", slog.String("error", err.Error()))
		os.Exit(1)
	}
}

// startCredit starts the ledger and the shop at Ping, with what both do without being asked.
func startCredit(ctx context.Context, cfg *config.Config, pool *pgxpool.Pool, logger *slog.Logger) *server.CreditDeps {
	credit := ledger.New(pool, cfg.CreditLimits)
	serviceToken := svcauth.FromEnv(logger)
	credit.Credits(outside.New(cfg.IdentityURL, cfg.ProvidersURL, serviceToken))
	operators, owners := mails(cfg, logger)
	go credit.Watch(ctx, operators, owners, logger)
	// Those whom it concerns get a mail about it when IOGRID_MAILS is on at identity-svc.
	go mailnews.Run(ctx, pool, cfg.IdentityURL, serviceToken, logger)
	go credit.WatchAI(ctx, logger)
	switch {
	case cfg.ChainError != nil:
		logger.Error("money from our wallet is not checked against the chain", slog.String("error", cfg.ChainError.Error()))
	case cfg.Chain == nil:
		logger.Warn("money from our wallet is not checked against the chain: GRID_TOKEN_MINT_ADDRESS and IOGRID_GRID_WALLET are not set")
	}
	shop := ping.NewShop(cfg.Ping, credit, logger.With(slog.String("subsystem", "ping")))
	go shop.Run(ctx)
	return &server.CreditDeps{Ledger: credit, Chain: cfg.Chain, Ping: shop, ServiceToken: serviceToken, Logger: logger, VPNMonths: cfg.VPNMonths}
}

// mails returns what writes to the operators and what writes to an owner of Macs. Both are
// nil when the settings name no mail server, and the first one when they name nobody to
// write to: the alarms then stand on the first page of the admin console alone.
func mails(cfg *config.Config, logger *slog.Logger) (ledger.Mail, ledger.MailTo) {
	sender, err := mail.NewSMTP(cfg.SMTP)
	if err = errors.Join(cfg.SMTPError, err); err != nil {
		logger.Error("nobody gets a mail about an alarm or about his wallet", slog.String("error", err.Error()))
		return nil, nil
	}
	owners := func(ctx context.Context, to, subject, text string) error {
		return sender.Send(ctx, mail.Message{To: to, Subject: subject, TextBody: text})
	}
	if cfg.AlarmMailTo == "" {
		logger.Error("IOGRID_ALARM_MAIL_TO is not set: nobody gets a mail about an alarm")
		return nil, owners
	}
	to, err := netmail.ParseAddress(cfg.AlarmMailTo) // the operators may have written a name with it
	if err != nil {
		logger.Error("nobody gets a mail about an alarm: IOGRID_ALARM_MAIL_TO is not one e-mail address")
		return nil, owners
	}
	return func(ctx context.Context, subject, text string) error {
		return owners(ctx, to.Address, subject, text)
	}, owners
}

// buildOffRampService constructs the off-ramp adapter registry from
// configured env vars. Returns nil when no providers are registered;
// the routes layer responds 503 in that case.
//
// Adapter construction failures (e.g. MoonPay enabled but
// MOONPAY_API_KEY missing) are logged and the adapter is skipped — the
// rest of billing-svc continues to function so a misconfigured off-ramp
// doesn't break the Stripe paths.
func buildOffRampService(cfg *config.Config, st *store.Store, logger *slog.Logger) *offramp.Service {
	if len(cfg.OffRampProviders) == 0 {
		logger.Info("offramp: OFFRAMP_PROVIDERS empty — routes return 503")
		return nil
	}
	reg := offramp.NewRegistry()
	for _, name := range cfg.OffRampProviders {
		switch name {
		case moonpay.ProviderName:
			a, err := moonpay.New(moonpay.Config{
				APIKey:        cfg.MoonPayAPIKey,
				WebhookSecret: cfg.MoonPayWebhookSecret,
				BaseURL:       cfg.MoonPayBaseURL,
			})
			if err != nil {
				logger.Error("offramp: moonpay disabled", slog.String("error", err.Error()))
				continue
			}
			if err := reg.Register(a); err != nil {
				logger.Error("offramp: moonpay register failed", slog.String("error", err.Error()))
			}
		case sociable_cash.ProviderName:
			a, err := sociable_cash.New(sociable_cash.Config{
				WebhookSecret: cfg.CashWebhookSecret,
				BaseURL:       cfg.CashBaseURL,
			})
			if err != nil {
				logger.Error("offramp: sociable-cash disabled", slog.String("error", err.Error()))
				continue
			}
			if err := reg.Register(a); err != nil {
				logger.Error("offramp: sociable-cash register failed", slog.String("error", err.Error()))
			}
		default:
			logger.Warn("offramp: unknown provider in OFFRAMP_PROVIDERS",
				slog.String("provider", name))
		}
	}
	if len(reg.ListAvailable()) == 0 {
		logger.Warn("offramp: no adapters registered after parsing OFFRAMP_PROVIDERS")
		return nil
	}
	logger.Info("offramp: registry ready",
		slog.Int("providers", len(reg.ListAvailable())))
	return offramp.NewService(reg, st, logger)
}
