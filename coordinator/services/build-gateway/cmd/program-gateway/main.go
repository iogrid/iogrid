// program-gateway passes requests on to customers' programs on other people's computers (docs/adr/0014 and
// 0015). A computer opens a line to it, and a customer's request goes down that line. It takes no orders:
// build-gateway does. Both are made of one module, come in one image and use one database, but run apart: a
// fault or a new version here touches no build and no phone.
//
//	LISTEN_ADDR                     default :8080
//	DATABASE_URL                    that of build-gateway
//	PROVIDERS_SVC_URL               where the public keys of the computers are
//	IOGRID_SERVICE_TOKEN            for the calls to the other services
//	BUILD_GATEWAY_STATIC_*          the API keys that the operator gives out, as in build-gateway
//	BILLING_SVC_URL                 the API keys that customers make on the website, and the ledger. The line and
//	                                the door for AI need it
//	PROGRAM_GATEWAY_LINE            on or off (default): the line and the door to a program, see line.go
//	PROGRAM_GATEWAY_AI              on or off (default): the door for AI, see ai.go
//	PROGRAM_GATEWAY_DIRECT          on or off (default): passes straight to a computer, see direct.go
//	PROGRAM_GATEWAY_VPN             on or off (default): the door for the owner's own devices, see vpn.go
//	PROGRAM_GATEWAY_SIGN_IN_HELP    on or off (default): an iPhone asks the Mac of its own person, see help.go
//	SIGN_IN_HELP_FIND_TICKETS       the tickets with which an iPhone may find a Mac by itself, see help.go. Empty (default) or wrong: none
//	SIGN_IN_HELP_FIND_PASS_KEYS     the public keys of the passes that do the same. Empty (default) or wrong: no pass is taken
//	SIGN_IN_HELP_FIND_SEATS_A_DAY   how many iPhones that nobody knows a day takes with a pass, default 100
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/ai"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/direct"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/keys"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/line"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/programs"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/signinhelp"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/db"
	"github.com/iogrid/iogrid/coordinator/shared/kept"
	"github.com/iogrid/iogrid/coordinator/shared/log"
	"github.com/iogrid/iogrid/coordinator/shared/otel"
	"github.com/iogrid/iogrid/coordinator/shared/providerauth"
	sharedserver "github.com/iogrid/iogrid/coordinator/shared/server"
	"github.com/iogrid/iogrid/coordinator/shared/settings"
	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
	"github.com/iogrid/iogrid/coordinator/shared/workload"
)

const serviceName = "program-gateway"

// parts is what the files beside this one build from.
type parts struct {
	logger *slog.Logger
	pool   *pgxpool.Pool
	// settings are the keys that the operator gives out, and closed says which workspace is over. customers has
	// the keys from the website beside them.
	settings  auth.Validator
	closed    func(ctx context.Context, id string) (bool, error)
	computers *providerauth.Remote
	tables    *programs.Tables
	tally     *ai.Tally
	passes    *direct.Table
}

func main() {
	logger := log.Setup(serviceName)
	settings.LoadOrExit(logger)
	if err := run(context.Background(), logger); err != nil {
		logger.Error("program-gateway stopped", slog.String("error", err.Error()))
		os.Exit(1)
	}
}

func run(ctx context.Context, logger *slog.Logger) error {
	stopTraces, err := otel.Setup(ctx, serviceName, "0.0.1")
	if err != nil {
		return err
	}
	defer func() { _ = stopTraces(context.WithoutCancel(ctx)) }()

	p, err := connect(ctx, logger)
	if err != nil {
		return err
	}
	defer p.pool.Close()
	ctx, cancel := context.WithCancel(ctx) // what goes on by itself ends before the database is closed
	defer cancel()
	lines, door, err := buildLine(ctx, p)
	if err != nil {
		return fmt.Errorf("the line: %w", err)
	}
	forAI, doorForAI, err := buildAI(ctx, p, lines)
	if err != nil {
		return fmt.Errorf("the door for AI: %w", err)
	}
	straight, err := buildDirect(ctx, p, doorForAI)
	if err != nil {
		return fmt.Errorf("the direct way: %w", err)
	}
	vpn, err := buildVPN(ctx, p, lines)
	if err != nil {
		return fmt.Errorf("the door for own devices: %w", err)
	}
	passes := readPasses(p.logger)
	help, err := buildHelp(p, lines, passes)
	if err != nil {
		return fmt.Errorf("the help with signing in: %w", err)
	}
	go keepSeats(ctx, p, passes.NewSeats)
	go p.tally.Keep(ctx, p.logger, alarms())
	// What the lines have to go to the next pod, and what a request that is open has to end. A handler hears of
	// the stop at once by sharedserver.UntilStop. The pod's terminationGracePeriodSeconds is a little more.
	var stay time.Duration
	if lines != nil {
		stay = line.MoveWithin
	}
	err = sharedserver.Run(ctx, sharedserver.Options{
		ServiceName: serviceName, Logger: logger, LongLivedStreams: true, StayFor: stay, LargerBodies: largerBodies(),
		// What stands below a program's address is its customer's and in no trace. And nothing says which Mac helps
		// whom with signing in.
		SecretPaths: []string{"/v1/programs/", "/v1/sign-in-help/"},
		Mount: func(r chi.Router) {
			door(r)
			forAI(r)
			straight(r)
			vpn(r)
			help(r)
			mountKept(r, p.pool)
			mountTally(r, p.tally)
		},
	})
	return errors.Join(err, p.tally.Write(ctx)) // what the last seconds had
}

// mountKept says what is kept about one person. build-gateway has the same tables and the same door: this one is asked where
// an installation has no build-gateway.
func mountKept(r chi.Router, pool *pgxpool.Pool) {
	token, answer := os.Getenv(svcauth.EnvVar), store.KeptBy(pool)
	r.Post(kept.Path, func(w http.ResponseWriter, r *http.Request) {
		if !svcauth.Allowed(r, token) {
			svcauth.Refuse(w, token)
			return
		}
		answer(w, r)
	})
}

// mountTally says how the answers of the AI do, also while they are switched off: what was counted before is still there.
func mountTally(r chi.Router, t *ai.Tally) {
	r.Get("/internal/v1/ai/health", t.Health(os.Getenv(svcauth.EnvVar)))
}

// largerBodies are the routes whose body may be larger than a plain one.
func largerBodies() map[string]int64 {
	larger := map[string]int64{
		"POST /v1/ai/chat/completions": maxBody,
		// 25 MB of sound, as others take it, and what is around it.
		"POST /v1/ai/audio/transcriptions": 26 << 20,
	}
	// What a customer sends to his own program is no matter of ours, whatever its form. The door counts.
	for _, method := range []string{"GET", "HEAD", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"} {
		larger[method+" /v1/programs/{id}/http"] = sharedserver.OwnSize
		larger[method+" /v1/programs/{id}/http/*"] = sharedserver.OwnSize
	}
	maps.Copy(larger, signinhelp.LargerBodies)
	return larger
}

// maxBody is the most that a request to a program or to the door for AI has, and an answer.
const maxBody = 8 << 20

func connect(ctx context.Context, logger *slog.Logger) (parts, error) {
	dsn, providers := os.Getenv("DATABASE_URL"), os.Getenv("PROVIDERS_SVC_URL")
	token := strings.TrimSpace(os.Getenv(svcauth.EnvVar))
	if dsn == "" || providers == "" || token == "" {
		return parts{}, errors.New("DATABASE_URL, PROVIDERS_SVC_URL and " + svcauth.EnvVar + " must be set")
	}
	pool, err := db.Connect(ctx, db.Config{URL: dsn})
	if err != nil {
		return parts{}, err
	}
	tables, tally, passes := programs.NewTables(pool), ai.NewTally(pool), direct.NewTable(pool)
	if err := errors.Join(tables.EnsureSchema(ctx), line.NewStore(pool).EnsureSchema(ctx),
		signinhelp.NewStore(pool).EnsureSchema(ctx), tally.EnsureSchema(ctx), store.EnsureClosed(ctx, pool), passes.EnsureSchema(ctx)); err != nil {
		pool.Close()
		return parts{}, err
	}
	return parts{
		logger: logger, pool: pool, tables: tables, tally: tally, passes: passes, closed: store.Closed(pool), settings: keys.Validator(logger),
		computers: providerauth.NewRemote(providers, token, providerauth.KindProgram),
	}, nil
}

// customers says whose key it is, for the door that scope is the name of.
func (p parts) customers(scope string) (auth.Validator, error) {
	billing := os.Getenv("BILLING_SVC_URL")
	if billing == "" {
		return nil, errors.New("BILLING_SVC_URL must be set: it knows the keys that customers make on the website")
	}
	return auth.Customers(p.settings, billing, scope, toBilling(billing), p.closed), nil
}

// toBilling shows billing-svc who asks.
func toBilling(url string) http.RoundTripper {
	return svcauth.Transport(os.Getenv(svcauth.EnvVar), workload.Transport(nil, map[string]string{workload.BillingSvc: url}))
}

// off are the routes of something that is not switched on: each of them says so.
func off(paths ...string) func(chi.Router) {
	return func(r chi.Router) {
		for _, path := range paths {
			r.HandleFunc(path, func(w http.ResponseWriter, _ *http.Request) { programs.Off(w) })
		}
	}
}

// isOn reads a switch.
func isOn(name string) (bool, error) {
	switch v := os.Getenv(name); v {
	case "on":
		return true, nil
	case "", "off":
		return false, nil
	default:
		return false, fmt.Errorf("%s=%q is neither on nor off", name, v)
	}
}
