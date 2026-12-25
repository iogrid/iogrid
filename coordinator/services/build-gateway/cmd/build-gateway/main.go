// Command build-gateway is the iogrid coordinator entrypoint for the build-gateway microservice.
//
// Customer-facing gateway for builds of iPhone and Android apps: receives build jobs and
// schedules them to providers.
//
// The binary boots a chi router on $LISTEN_ADDR (default :8080) with
// /healthz, /readyz, /metrics, and the service-specific routes mounted via
// internal/server. Structured logging (slog/JSON), OpenTelemetry tracing
// (OTLP/gRPC), and graceful shutdown on SIGINT/SIGTERM are wired up by the
// shared bootstrap package.
//
// Environment variables:
//
//	LISTEN_ADDR                     bind address, default :8080
//	BUILD_GATEWAY_DISPATCH_TOKEN    shared secret required on internal
//	                                provider-side endpoints (artifact
//	                                upload, status callbacks). Without it
//	                                those endpoints refuse every call.
//	                                Also sent to workloads-svc, which takes
//	                                builds only with it.
//	IOGRID_SERVICE_TOKEN            sent to workloads-svc and providers-svc,
//	                                which refuse callers without it. gateway-bff
//	                                sends it to us for a signed-in customer.
//	PROVIDERS_SVC_URL               where to ask whether a Mac is trusted, and for the
//	                                wallet of its owner. Without it no app gets a link
//	                                for an iPhone.
//	BUILD_GATEWAY_STATIC_API_KEY    when set, registers this single key
//	                                in the in-memory validator. Stops
//	                                the gateway from being a wide-open
//	                                test fixture if the deployment is
//	                                missing a billing-svc wiring.
//	BUILD_GATEWAY_STATIC_WORKSPACE  workspace id paired with
//	                                BUILD_GATEWAY_STATIC_API_KEY.
//	BUILD_GATEWAY_STATIC_PLAN       plan (free / pro / enterprise),
//	                                default "free".
//	BUILD_GATEWAY_STATIC_API_KEYS   additional static keys so a dedicated
//	                                internal customer (e.g. iogrid's own
//	                                iOS-build dog-food) coexists with the
//	                                first key. One per line / ';'-separated;
//	                                each entry is key=workspace:user:plan
//	                                (user/plan optional). #806.
//	BUILD_GATEWAY_S3_ENDPOINT, _REGION, _BUCKET, _PATH_STYLE (default true),
//	_ACCESS_KEY_ID, _SECRET_ACCESS_KEY, _CA_FILE
//	                                the object store for sources and results.
//	                                Without it builds that need one are refused.
//	OBJECT_STORAGE_BINDING_DIR      the same as a folder with the files of the
//	                                platform's object-storage contract v1
//	                                (coordinator/shared/settings).
//	BUILD_GATEWAY_SECRETS_KEY       at least 32 random characters, to encrypt
//	                                customers' secrets with. Without it builds
//	                                with secrets are refused.
//	BUILD_GATEWAY_MAX_SOURCE_MB     limit of an uploaded source, default 300.
//	BUILD_GATEWAY_MAX_RESULT_MB     limit of one result, default 500.
//	BUILD_GATEWAY_MAX_BUILD_MB      limit of the results of one build together,
//	                                default 1000.
//	BUILD_GATEWAY_MAX_BUILD_FILES   the same as a number of files, default 50, which
//	                                is also the most that a Mac sends.
//	BUILD_GATEWAY_MAX_CUSTOMER_MB   limit of what is kept for one customer (API
//	                                keys of one workspace), default 2500.
//	BUILD_GATEWAY_MAX_STORED_MB     limit of all files of builds, default 5000. It
//	                                has to be below the quota of the bucket.
//	BUILD_GATEWAY_MAX_OPEN_BUILDS   how many builds of a customer may be under way
//	                                or in the queue, default 20.
//	BUILD_GATEWAY_MAX_LOG_READERS   how many connections of a customer may follow
//	                                a log, default 20.
//	BUILD_GATEWAY_MAX_LIST          the most builds in one list, default 100.
//	BUILD_GATEWAY_MAX_INSTALL_MB    limit of the files for iPhones of one customer,
//	                                default 1000. All customers together get half
//	                                of BUILD_GATEWAY_MAX_STORED_MB.
//	BUILD_GATEWAY_INSTALL_BASE_URL  the site with the page behind a link to install
//	                                an app, default https://iogrid.org. That page
//	                                may read what such a link is for.
//	BUILD_GATEWAY_PUBLIC_BASE_URL   this service as a phone reaches it, default
//	                                https://build.iogrid.org. An Android phone
//	                                fetches its app from there.
//	BUILD_GATEWAY_RETENTION_DAYS    how long results and logs are kept,
//	                                default 3.
//	BUILD_GATEWAY_ANDROID           on or off (default): whether builds for Android are
//	                                taken. On only when every pod of build-gateway,
//	                                workloads-svc and billing-svc knows them. Off
//	                                refuses new ones; those that we have go on.
//	WORKLOADS_SVC_URL               when set, the gateway dispatches builds
//	                                to workloads-svc over Connect-Go (the
//	                                REAL provider path) instead of the
//	                                in-memory test dispatcher.
//	DATABASE_URL                    when set, builds are persisted to
//	                                Postgres so they survive a pod restart;
//	                                empty keeps the in-memory store (unit
//	                                tests / local dev).
//	BUILD_GATEWAY_DEMOS, _DEMO_*    demos in the browser, see demos.go.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/providers/v1/providersv1connect"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/gridsettle"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/metering"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/providerwallet"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/server"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/store"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/webhook"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/workloadclient"

	"github.com/iogrid/iogrid/coordinator/shared/db"
	"github.com/iogrid/iogrid/coordinator/shared/health"
	"github.com/iogrid/iogrid/coordinator/shared/log"
	"github.com/iogrid/iogrid/coordinator/shared/natsconn"
	"github.com/iogrid/iogrid/coordinator/shared/otel"
	sharedserver "github.com/iogrid/iogrid/coordinator/shared/server"
	"github.com/iogrid/iogrid/coordinator/shared/settings"
	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
	"github.com/iogrid/iogrid/coordinator/shared/workload"
)

const (
	serviceName    = "build-gateway"
	serviceVersion = "0.0.1"
)

func main() {
	logger := log.Setup(serviceName)
	settings.LoadOrExit(logger)
	logger.Info("starting build-gateway",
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
	hr.MarkReady()

	// Wire dependencies. The defaults are for development; production sets
	// the environment variables above.

	// Store: Postgres when DATABASE_URL is set (builds survive pod
	// restarts), otherwise the in-memory default for unit tests / local dev.
	st, pool := buildStore(ctx, logger)

	// Dispatcher: the REAL Connect-Go client to workloads-svc when
	// WORKLOADS_SVC_URL is set, otherwise the in-memory test dispatcher.
	disp := buildDispatcher(logger)

	webhookDisp := webhook.NewAsyncDispatcher(ctx, logger, 4, 256)

	gridSettler := buildSettler(logger)
	// Wallet resolution (#718): identity-svc internal endpoint. Empty
	// IDENTITY_SVC_URL → Noop (builds settle to no wallet = no-op).
	var walletResolver gridsettle.WalletResolver = gridsettle.NoopWalletResolver{}
	if idURL := os.Getenv("IDENTITY_SVC_URL"); idURL != "" {
		walletResolver = &gridsettle.HTTPWalletResolver{
			IdentityURL: idURL,
			Token:       os.Getenv("IDENTITY_INTERNAL_TOKEN"),
		}
		logger.Info("grid wallet resolution enabled", slog.String("identity_svc", idURL))
	}

	// Provider payout-wallet resolution (#748): chain providers-svc GetProvider
	// (provider_id → owner_user_id) into the identity wallet resolver so a
	// finished build's settlement row says whose wallet earned it. Empty
	// PROVIDERS_SVC_URL → Noop (provider settles to no wallet).
	var providerWalletResolver gridsettle.ProviderWalletResolver = gridsettle.NoopProviderWalletResolver{}
	if provURL := os.Getenv("PROVIDERS_SVC_URL"); provURL != "" {
		providerWalletResolver = &providerwallet.Resolver{
			Providers: providersv1connect.NewProviderRegistrationServiceClient(serviceClient(), provURL),
			Wallets:   walletResolver,
		}
		logger.Info("grid provider payout-wallet resolution enabled", slog.String("providers_svc", provURL))
	}

	storage, limits, android := buildStorage(ctx, logger), buildLimits(logger), onOff(logger, "BUILD_GATEWAY_ANDROID")
	logger.Info("builds for Android", slog.Bool("on", android))
	svc := builds.NewService(builds.Options{
		Store:           st,
		Dispatcher:      disp,
		Storage:         storage,
		Sealer:          buildSealer(logger),
		Limits:          limits,
		Retention:       time.Duration(numberEnv(logger, "BUILD_GATEWAY_RETENTION_DAYS")) * 24 * time.Hour,
		Webhooks:        webhookDisp,
		GridSettle:      gridSettler,
		Wallets:         walletResolver,
		ProviderWallets: providerWalletResolver,
		Metering:        buildMeteringEmitter(logger),
		Logger:          logger,
		Android:         android,
	})

	// Build reconciler (#843) and stale-build reaper (#811): reads the state of
	// unfinished builds back from workloads-svc, repeats settlements that failed,
	// and fails a build stuck in queued/dispatched/running past the TTL so the
	// row stops leaking the slot forever. All of it is disabled with
	// BUILD_GATEWAY_REAP_INTERVAL=0; the TTL is
	// builds.DefaultStaleTTL (60m) unless BUILD_GATEWAY_STALE_TTL overrides it.
	startReaper(ctx, svc, logger)
	installs := buildInstalls(st, storage, svc, limits, logger)
	startPurge(ctx, svc, installs, logger)

	validator := buildValidator(logger)

	mount := server.New(server.Deps{
		Service:       svc,
		Callers:       workload.NewReceiver(workload.BuildGateway, logger),
		Validator:     validator,
		DispatchToken: os.Getenv("BUILD_GATEWAY_DISPATCH_TOKEN"),
		Logger:        logger,
		Installs:      installs,
		InstallBase:   installBase(logger),
		PublicBase:    publicBase(logger),
		ServiceToken:  strings.TrimSpace(os.Getenv(svcauth.EnvVar)),
	})
	mountDemos := buildDemos(ctx, logger, pool, svc, validator)

	err = sharedserver.Run(ctx, sharedserver.Options{
		ServiceName: serviceName,
		Logger:      logger,
		Health:      hr,
		Mount:       func(r chi.Router) { mountDemos(r); mount(r) },
		// Files and the live log take longer than the limits for a plain request;
		// internal/server sets its own.
		LongLivedStreams: true,
		LargerBodies:     server.LargerBodies,
		SecretPaths:      server.SecretPaths,
	})
	// A transfer that Run has cut off still tells the store and the count. Run takes 5 of the
	// 35 seconds that Kubernetes leaves (45, of which its hook takes 10).
	last, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	unfinished := svc.Wait(last)
	if installs != nil {
		unfinished = errors.Join(unfinished, installs.Close(last))
	}
	if unfinished != nil {
		logger.Warn("stopped in the middle; another pod cleans up", slog.String("error", unfinished.Error()))
	}
	if err != nil {
		logger.Error("server exited with error", slog.String("error", err.Error()))
		os.Exit(1)
	}
}

// startReaper launches the stale-build reaper goroutine (#811). It calls
// svc.ReapStale on a ticker, so status updates and settlements missed during a
// restart are caught up on (#843) and builds stuck in a non-terminal state past the
// TTL (a dead daemon, or a poll assignment never picked up) get failed instead
// of leaking the slot forever. Interval and TTL are env-tunable:
//
//	BUILD_GATEWAY_REAP_INTERVAL  how often to sweep, default 30s. "0" disables. At
//	                             most 2m, or no lease ever ends.
//	BUILD_GATEWAY_STALE_TTL      a build's max non-terminal age, default 60m
//	                             (builds.DefaultStaleTTL).
//
// The goroutine exits when ctx is cancelled (graceful shutdown).
func startReaper(ctx context.Context, svc *builds.Service, logger *slog.Logger) {
	interval := parseDurationEnv("BUILD_GATEWAY_REAP_INTERVAL", 30*time.Second)
	if interval <= 0 {
		logger.Info("stale-build reaper disabled (BUILD_GATEWAY_REAP_INTERVAL=0)")
		return
	}
	ttl := parseDurationEnv("BUILD_GATEWAY_STALE_TTL", builds.DefaultStaleTTL)
	logger.Info("stale-build reaper enabled",
		slog.String("interval", interval.String()),
		slog.String("ttl", ttl.String()))
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if _, err := svc.ReapStale(ctx, ttl); err != nil {
					logger.Warn("reap stale builds failed", slog.String("error", err.Error()))
				}
			}
		}
	}()
}

// parseDurationEnv reads a time.Duration from env, falling back to def on an
// unset or unparseable value. An explicit "0" parses to 0 (used to disable).
func parseDurationEnv(name string, def time.Duration) time.Duration {
	v := strings.TrimSpace(os.Getenv(name))
	if v == "" {
		return def
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return def
	}
	return d
}

// buildStore selects the persistence backend. DATABASE_URL set → Postgres
// (durable across pod restarts); empty → in-memory (unit tests / local dev).
// A Postgres connection failure is fatal: silently falling back to in-memory
// would lose builds on the next restart without anyone noticing.
// The pool is nil without a database.
func buildStore(ctx context.Context, logger *slog.Logger) (builds.Store, *pgxpool.Pool) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		logger.Warn("no DATABASE_URL set; using in-memory build store",
			slog.String("impact", "builds are LOST on pod restart; set DATABASE_URL for prod"))
		return store.NewInMemory(nil), nil
	}
	pool, err := db.Connect(ctx, db.Config{URL: dsn})
	if err != nil {
		logger.Error("postgres connect failed", slog.String("error", err.Error()))
		os.Exit(1)
	}
	pg := store.NewPostgres(pool, nil)
	if err := pg.EnsureSchema(ctx); err != nil {
		logger.Error("postgres schema ensure failed", slog.String("error", err.Error()))
		os.Exit(1)
	}
	logger.Info("postgres build store ready")
	return pg, pool
}

// buildSettler selects who records the $GRID of a finished build (#700/#712).
// BILLING_SVC_URL set → POST /v1/grid/build-end there; empty → nobody (dev).
func buildSettler(logger *slog.Logger) gridsettle.Settler {
	url := os.Getenv("BILLING_SVC_URL")
	if url == "" {
		return gridsettle.Noop{}
	}
	logger.Info("grid build settlement enabled", slog.String("billing_svc", url))
	return &gridsettle.HTTPSettler{BaseURL: url, Client: &http.Client{
		Timeout:   5 * time.Second,
		Transport: workload.Transport(nil, map[string]string{workload.BillingSvc: url}),
	}}
}

// buildDispatcher selects the workloads-svc dispatch backend.
// WORKLOADS_SVC_URL set → real Connect-Go client; empty → in-memory test
// dispatcher (which never reaches a provider — dev/test only).
func buildDispatcher(logger *slog.Logger) workloadclient.Dispatcher {
	url := os.Getenv("WORKLOADS_SVC_URL")
	if url == "" {
		logger.Warn("no WORKLOADS_SVC_URL set; using in-memory dispatcher",
			slog.String("impact", "builds are accepted but NEVER reach a Mac provider; set WORKLOADS_SVC_URL for prod"))
		return workloadclient.NewInMemory(nil)
	}
	logger.Info("dispatching builds to workloads-svc over Connect-Go",
		slog.String("workloads_svc_url", url))
	client := serviceClient()
	client.Transport = workloadclient.WithDispatchToken(os.Getenv("BUILD_GATEWAY_DISPATCH_TOKEN"),
		workload.Transport(client.Transport, map[string]string{workload.WorkloadsSvc: url}))
	return workloadclient.NewConnect(url, client)
}

// serviceClient is the HTTP client for calls to other coordinator services.
func serviceClient() *http.Client {
	return &http.Client{Timeout: 30 * time.Second, Transport: svcauth.Transport(os.Getenv(svcauth.EnvVar), nil)}
}

// failedPublisher refuses every event.
type failedPublisher struct{ err error }

func (p failedPublisher) Publish(context.Context, string, []byte) error { return p.err }

// buildMeteringEmitter selects the metering backend. NATS_URL set → publish
// per-build usage to the BILLING stream so billing-svc writes a
// provider-attributed usage_event (the row /provide earnings sums, #744);
// empty → in-memory (builds are never metered, earnings stay 0 — dev/test).
//
// With NATS_URL set, an event that was not stored is an error, also when NATS was
// away as the gateway started: the settlement of the build then stays due and is
// tried again (#843).
func buildMeteringEmitter(logger *slog.Logger) metering.Emitter {
	natsURL := os.Getenv("NATS_URL")
	if natsURL == "" {
		logger.Warn("no NATS_URL set; build metering events are NOT published",
			slog.String("impact", "finished builds never write a usage_event → /provide earnings stay 0 for builds; set NATS_URL for prod"))
		return metering.NewInMemory()
	}
	nc, err := natsconn.Open(natsURL, "build-gateway-metering", logger, natsconn.Billing)
	if err != nil {
		// Not NATS being away, but a NATS_URL that cannot be used at all.
		logger.Error("metering NATS setup failed; builds will NOT meter, and are tried again, until NATS_URL is corrected",
			slog.String("error", err.Error()))
		return &metering.NATSEmitter{Pub: failedPublisher{err: err}}
	}
	logger.Info("build metering → NATS enabled", slog.String("subject", metering.Subject))
	return &metering.NATSEmitter{Pub: nc}
}

// minAPIKey is how many characters a key should have at least.
const minAPIKey = 24

// buildValidator wires the API-key validator. Production substitutes a
// billing-svc Connect-Go client; until then, an env-driven static
// validator gives us working keys for smoke tests + the dog-food.
//
// Two env shapes are honoured, both populating the same static map:
//
//   - BUILD_GATEWAY_STATIC_API_KEY (+ _WORKSPACE / _USER / _PLAN) — the
//     original single-key form. Unchanged; existing deployments keep working.
//   - BUILD_GATEWAY_STATIC_API_KEYS — additional keys so a dedicated internal
//     customer (e.g. iogrid's own iOS-build dog-food, #806) can coexist with
//     the first key without evicting it. One key per line (or ';'-separated);
//     each line is `key=workspace_id:user_id:plan` (user_id/plan optional,
//     default to the same fallbacks as the singular form). This is the
//     operator-provisioning seam until billing-svc CreateApiKey is wired into
//     the validator — it lets us mint a distinct workspace-scoped key without
//     a code change per customer.
func buildValidator(logger *slog.Logger) auth.Validator {
	static := auth.NewStaticValidator()
	registered := 0
	checkLength := func(key, workspace string) {
		// Not refused: a customer has it already.
		if len(key) < minAPIKey {
			logger.Warn("an api key is so short that it can be guessed; give out another one",
				slog.String("workspace_id", workspace), slog.Int("shortest", minAPIKey))
		}
	}

	if key := os.Getenv("BUILD_GATEWAY_STATIC_API_KEY"); key != "" {
		ws := os.Getenv("BUILD_GATEWAY_STATIC_WORKSPACE")
		if ws == "" {
			ws = "default-workspace"
		}
		plan := os.Getenv("BUILD_GATEWAY_STATIC_PLAN")
		if plan == "" {
			plan = "free"
		}
		// UserID is the submitter the build is attributed to. Without it the
		// service skips wallet resolution (Submit: `userID != ""`), so $GRID
		// settlement no-ops — the static key must carry a real user for the
		// dog-food to settle (#718/#740).
		userID := os.Getenv("BUILD_GATEWAY_STATIC_USER")
		checkLength(key, ws)
		static.Add(key, auth.Identity{
			WorkspaceID: ws,
			UserID:      userID,
			Plan:        plan,
		})
		registered++
		logger.Info("static api key registered",
			slog.String("workspace_id", ws),
			slog.String("user_id", userID),
			slog.String("plan", plan),
		)
	}

	// Additional keys (multi-customer): one `key=workspace:user:plan` per line
	// or ';'-separated entry. The key value is NEVER logged — only the
	// workspace/user/plan it binds to.
	if extra := os.Getenv("BUILD_GATEWAY_STATIC_API_KEYS"); strings.TrimSpace(extra) != "" {
		for _, entry := range strings.FieldsFunc(extra, func(r rune) bool { return r == '\n' || r == ';' }) {
			entry = strings.TrimSpace(entry)
			if entry == "" {
				continue
			}
			eq := strings.IndexByte(entry, '=')
			if eq <= 0 {
				logger.Warn("BUILD_GATEWAY_STATIC_API_KEYS entry missing '=' (key=workspace:user:plan); skipped")
				continue
			}
			key := strings.TrimSpace(entry[:eq])
			spec := strings.TrimSpace(entry[eq+1:])
			parts := strings.SplitN(spec, ":", 3)
			ws := strings.TrimSpace(parts[0])
			if ws == "" {
				ws = "default-workspace"
			}
			userID := ""
			if len(parts) > 1 {
				userID = strings.TrimSpace(parts[1])
			}
			plan := "free"
			if len(parts) > 2 && strings.TrimSpace(parts[2]) != "" {
				plan = strings.TrimSpace(parts[2])
			}
			checkLength(key, ws)
			static.Add(key, auth.Identity{WorkspaceID: ws, UserID: userID, Plan: plan})
			registered++
			logger.Info("static api key registered (multi)",
				slog.String("workspace_id", ws),
				slog.String("user_id", userID),
				slog.String("plan", plan),
			)
		}
	}

	if registered == 0 {
		logger.Warn("no static api key configured; every customer request will 401 until billing-svc wiring lands")
	}
	return auth.NewCachingValidator(static, 0)
}
