// Command vpn-svc is the iogrid coordinator entrypoint for VPN session management.
//
// Session ledger, ICE candidate tracking, provider-to-customer assignment,
// regional failover logic.
//
// The binary boots a chi router on $LISTEN_ADDR (default :8080) with
// /healthz, /readyz, /metrics, and the service-specific routes mounted via
// internal/server. Structured logging (slog/JSON), OpenTelemetry tracing
// (OTLP/gRPC), and graceful shutdown on SIGINT/SIGTERM are wired up by the
// shared bootstrap package.
package main

import (
	"context"
	"log/slog"
	"os"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	vdb "github.com/iogrid/iogrid/coordinator/services/vpn-svc/internal/db"
	"github.com/iogrid/iogrid/coordinator/services/vpn-svc/internal/earnings"
	"github.com/iogrid/iogrid/coordinator/services/vpn-svc/internal/ice"
	"github.com/iogrid/iogrid/coordinator/services/vpn-svc/internal/payment"
	"github.com/iogrid/iogrid/coordinator/services/vpn-svc/internal/server"
	"github.com/iogrid/iogrid/coordinator/services/vpn-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/db"
	"github.com/iogrid/iogrid/coordinator/shared/goal"
	"github.com/iogrid/iogrid/coordinator/shared/health"
	"github.com/iogrid/iogrid/coordinator/shared/log"
	"github.com/iogrid/iogrid/coordinator/shared/natsconn"
	"github.com/iogrid/iogrid/coordinator/shared/otel"
	"github.com/iogrid/iogrid/coordinator/shared/ownhome"
	"github.com/iogrid/iogrid/coordinator/shared/providerauth"
	sharedserver "github.com/iogrid/iogrid/coordinator/shared/server"
	"github.com/iogrid/iogrid/coordinator/shared/settings"
	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
)

const (
	serviceName    = "vpn-svc"
	serviceVersion = "0.1.0"
)

func main() {
	logger := log.Setup(serviceName)
	settings.LoadOrExit(logger)
	logger.Info("starting vpn-svc",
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
	var escrowStore payment.EscrowStore
	var pool *pgxpool.Pool
	databaseURL := os.Getenv("DATABASE_URL")
	if databaseURL != "" {
		if pool, err = db.Connect(ctx, db.Config{URL: databaseURL}); err != nil {
			logger.Error("db pool failed", slog.String("error", err.Error()))
			os.Exit(1)
		}
		defer pool.Close()
		hr.AddProbe("db", db.PingProbe(pool))

		logger.Info("running migrations", slog.String("backend", "postgres"))
		if err := vdb.Apply(ctx, databaseURL); err != nil {
			logger.Error("db migrations failed", slog.String("error", err.Error()))
			os.Exit(1)
		}
		st = store.NewPostgres(pool)
		escrowStore = store.NewPostgresEscrowStore(pool)
		logger.Info("vpn store ready", slog.String("store", "postgres"))
	} else {
		st = store.NewMemory()
		escrowStore = store.NewMemoryEscrowStore()
		logger.Warn("vpn store ready", slog.String("store", "memory"),
			slog.String("impact", "sessions are LOST on pod restart; set DATABASE_URL for prod"))
	}

	// The network addresses of a computer that no longer reports are not kept.
	go store.CleanCandidates(ctx, st, store.CandidatesEvery, logger)

	// --- STUN server setup (RFC 5389) ----------------------------------------
	stunAddr := os.Getenv("STUN_LISTEN_ADDR")
	if stunAddr == "" {
		stunAddr = ":3478" // Standard STUN port
	}
	stunServer, err := ice.NewSTUNServer(stunAddr, logger)
	if err != nil {
		logger.Error("stun server setup failed", slog.String("error", err.Error()))
		os.Exit(1)
	}

	// Start STUN server in background
	go func() {
		if err := stunServer.Start(); err != nil {
			logger.Error("stun server error", slog.String("error", err.Error()))
		}
	}()
	defer func() { _ = stunServer.Close() }()

	// --- API key validator (#531) ------------------------------------------
	// When BILLING_SVC_URL is set, every POST /v1/vpn/sessions must carry
	// a valid api_key (validated against billing-svc.ValidateApiKey at every
	// request). Unset = no customer can connect.
	//
	// PROVIDERS_SVC_URL is where the keys of paired daemons are looked up;
	// without it (or without IOGRID_SERVICE_TOKEN) no provider can connect.
	serviceToken := svcauth.FromEnv(logger)
	computers := providerauth.NewRemote(os.Getenv("PROVIDERS_SVC_URL"), serviceToken, providerauth.KindBandwidth)
	billingURL := os.Getenv("BILLING_SVC_URL")
	access := server.Access{ServiceToken: serviceToken, ProviderKeys: computers.Key, Held: computers.Held, HeldNow: computers.HeldNow, Uplink: computers.Uplink}
	exits, err := accounts(os.Getenv("VPN_EXITS_OF"))
	if err != nil {
		logger.Error("bad settings", slog.String("error", "VPN_EXITS_OF: "+err.Error()))
		os.Exit(1)
	}
	access.IsExit = server.NewExits(exits, ownhome.Computers(os.Getenv("PROVIDERS_SVC_URL"), serviceToken), logger).Has
	abuseURL := os.Getenv("ANTIABUSE_SVC_URL")
	access.BadHosts = server.NewBadHosts(abuseURL, logger)
	if abuseURL == "" {
		logger.Warn("ANTIABUSE_SVC_URL is not set: there is no list of bad hosts, so no home lets in a guest")
	}
	if pool != nil {
		counts, err := db.NewPool(ctx, db.Config{URL: databaseURL, MaxConns: store.TrafficConns})
		if err != nil {
			logger.Error("db pool of the traffic failed", slog.String("error", err.Error()))
			os.Exit(1)
		}
		defer counts.Close()
		traffic := store.NewTraffic(counts)
		access.Traffic = traffic
		access.Stops = store.NewStops(pool)
		access.NetworkStops = store.NewNetworkStops(pool)
		access.Eraser = store.NewEraser(pool)
		access.Kept = store.Kept(pool)
		go store.MixMonthsEveryDay(ctx, counts, logger)
		go store.ForgetEveryHour(ctx, counts, logger)
		go goal.Every(ctx, time.Minute, logger, "nobody sees how many addresses the exits have left", func(ctx context.Context) error {
			left, err := traffic.AddressesLeft(ctx)
			if err != nil {
				return err
			}
			server.NoteAddressesLeft(left)
			return nil
		})
		if billingURL != "" {
			raise := goal.Billing(billingURL, serviceToken)
			go traffic.Goal().Watch(ctx, logger, raise)
			// The first look comes after five minutes: by then every computer has spoken to this new pod.
			go goal.Every(ctx, 5*time.Minute, logger, "nobody hears whether the VPN has an exit", func(ctx context.Context) error {
				return traffic.TellOfExits(ctx, raise)
			})
		}
	}
	var validator server.APIKeyValidator
	if billingURL != "" {
		fromOneNetwork, inAnHour, err := newNumbers()
		if err != nil {
			logger.Error("the limit of new numbers cannot be read", slog.String("error", err.Error()))
			os.Exit(1)
		}
		// #690 D1: register-on-first-use decorator — a fresh install's
		// client-generated 16-digit account number self-registers (free
		// tier) on its first connect instead of 401ing forever.
		billing := server.NewBillingValidator(billingURL, nil)
		registers := server.NewConsumerRegisteringValidator(billing, billingURL, nil, fromOneNetwork, inAnHour)
		if access.NetworkStops != nil {
			registers.Stopped = access.NetworkStops.Has
		}
		validator, access.UsedUp = registers, registers.UsedUp
		if os.Getenv("IOGRID_VPN_MONTH_SOLD") != "true" {
			validator = server.MonthNotSold{Keys: validator}
			logger.Info("no month is sold, so the free share is counted and stops nobody")
		}
		// An account that was never used owns nothing to look at, so the
		// other routes do not register it.
		access.Customers = billing
		access.Balances = server.NewBillingBalances(billingURL, serviceToken)
		access.Months = server.NewBillingMonths(billingURL, serviceToken)
		access.Numbers = server.NewBillingNumbers(billingURL, serviceToken)
		logger.Info("api key validation enabled (consumer register-on-first-use)", slog.String("billing_url", billingURL))
	} else {
		logger.Error("BILLING_SVC_URL is not set: API keys cannot be checked",
			slog.String("impact", "every customer call is refused"))
	}

	// --- $GRID escrow (#596 / Track 5) -------------------------------------
	// Enabled when GRID_TOKEN_MINT_ADDRESS is set. SOLANA_RPC_URL defaults
	// to devnet; production sets it to a Helius-backed mainnet endpoint.
	// When the mint env is unset the escrow stays nil and all payment
	// routes return 503 (free-tier flow continues to work).
	var escrowDeps *server.EscrowDeps
	if mint := os.Getenv("GRID_TOKEN_MINT_ADDRESS"); mint != "" {
		rpcURL := os.Getenv("SOLANA_RPC_URL")
		if rpcURL == "" {
			rpcURL = "https://api.devnet.solana.com"
		}
		tokenProg := os.Getenv("GRID_TOKEN_PROGRAM_ID") // optional
		balances := payment.NewSolanaRPCBalance(rpcURL, mint, tokenProg)
		paySvc := &payment.Service{
			Store:    escrowStore,
			Balances: balances,
			Logger:   logger.With(slog.String("subsystem", "payment")),
		}
		escrowDeps = &server.EscrowDeps{
			Svc:          paySvc,
			SessionEnded: server.NewBillingForwarder(billingURL, logger),
			Logger:       logger.With(slog.String("subsystem", "escrow")),
		}
		logger.Info("$GRID escrow enabled",
			slog.String("mint", mint),
			slog.String("solana_rpc", settings.Host(rpcURL))) // the rest can hold an API key
	} else {
		logger.Warn("$GRID escrow DISABLED — set GRID_TOKEN_MINT_ADDRESS to enable",
			slog.String("impact", "payment_authorization in session requests is ignored; /heartbeat returns 503"))
	}

	// --- Earnings batcher (#547) -------------------------------------------
	// Periodic loop credits residential providers via the BILLING NATS
	// stream. NATS_URL empty → batcher disabled (dev/local mode), the
	// service still serves traffic but providers don't earn.
	if natsURL := os.Getenv("NATS_URL"); natsURL != "" {
		nc, err := natsconn.Open(natsURL, serviceName, logger, natsconn.Billing)
		if err != nil {
			logger.Error("nats setup failed", slog.String("error", err.Error()))
			os.Exit(1)
		}
		defer nc.Close()
		batcher, err := earnings.New(earnings.Config{
			Store:     st,
			Publisher: nc,
			Logger:    logger.With(slog.String("subsystem", "earnings")),
		})
		if err != nil {
			logger.Error("earnings batcher setup failed", slog.String("error", err.Error()))
			os.Exit(1)
		}
		go func() {
			if err := batcher.Run(ctx); err != nil && err != context.Canceled {
				logger.Warn("earnings batcher exited", slog.String("error", err.Error()))
			}
		}()
		logger.Info("earnings batcher started")
	} else {
		logger.Warn("earnings batcher DISABLED — set NATS_URL to enable",
			slog.String("impact", "providers earn nothing from VPN bytes"))
	}

	// --- The direct way between a person's own devices and their own computer (ADR 0024) ---
	direct, homes, err := buildDirect(pool, serviceToken, computers, logger)
	if err != nil {
		logger.Error("the direct way of the VPN cannot start", slog.String("error", err.Error()))
		os.Exit(1)
	}

	access.Homes, access.OwnHome = homes, os.Getenv("VPN_DIRECT") == "on"
	if access.Balances != nil {
		var over func(sessions []string)
		if homes != nil {
			over = homes.Over
		}
		go goal.Every(ctx, time.Minute, logger, "what signed-in devices have used of the VPN is not charged", func(ctx context.Context) error {
			return server.ChargeDevices(ctx, st, access.Balances, over)
		})
	}

	// --- HTTP server setup + run -------------------------------------------------
	hr.MarkReady()
	err = sharedserver.Run(ctx, sharedserver.Options{
		ServiceName: serviceName,
		Logger:      logger,
		Health:      hr,
		SecretPaths: untraced,
		Mount: func(r chi.Router) {
			if err := server.MountGuarded(r, st, logger, validator, escrowDeps, access); err != nil {
				logger.Error("server mount failed", slog.String("error", err.Error()))
				os.Exit(1)
			}
			direct(r)
		},
	})
	if err != nil {
		logger.Error("http server error", slog.String("error", err.Error()))
		os.Exit(1)
	}
}
