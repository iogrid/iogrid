// program-gateway passes requests on to customers' programs on other people's computers (docs/adr/0014 and
// 0015). A computer opens a line to it, and a customer's request goes down that line. It takes no orders:
// build-gateway does. Both are made of one module, come in one image and use one database, but run apart: a
// fault or a new version here touches no build and no phone.
//
//	LISTEN_ADDR                     default :8080
//	DATABASE_URL                    that of build-gateway
//	PROVIDERS_SVC_URL               where the public keys of the computers are
//	IOGRID_SERVICE_TOKEN            for the calls to the other services
//	BUILD_GATEWAY_STATIC_*          the API keys of the customers, as in build-gateway
//	PROGRAM_GATEWAY_LINE            on or off (default): the line and the door to a program, see line.go
//	PROGRAM_GATEWAY_AI              on or off (default): the door for AI, see ai.go
//	PROGRAM_GATEWAY_DIRECT          on or off (default): the direct way (docs/adr/0016). It needs the line, over which
//	                                everything goes that finds no direct way.
//	PROGRAM_GATEWAY_STUN            for it: which servers tell an end how the internet sees it, host:port with spaces
//	                                between. Without them it is the two that the program of the homes asks as well.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/directly"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/keys"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/line"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/programs"
	"github.com/iogrid/iogrid/coordinator/shared/db"
	"github.com/iogrid/iogrid/coordinator/shared/log"
	"github.com/iogrid/iogrid/coordinator/shared/otel"
	"github.com/iogrid/iogrid/coordinator/shared/providerauth"
	sharedserver "github.com/iogrid/iogrid/coordinator/shared/server"
	"github.com/iogrid/iogrid/coordinator/shared/settings"
	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
)

const serviceName = "program-gateway"

// parts is what the two files beside this one build from.
type parts struct {
	logger    *slog.Logger
	pool      *pgxpool.Pool
	customers auth.Validator
	computers providerauth.KeyFunc
	directory programs.Directory
}

func main() {
	logger := log.Setup(serviceName)
	settings.LoadOrExit(logger)
	if err := run(context.Background(), logger); err != nil {
		logger.Error("program-gateway stopped", slog.String("error", err.Error()))
		os.Exit(1)
	}
}

// inNoTrace are paths that no trace has. What stands below a program's address is its customer's. A trace also has the
// address of whoever comes, and that of an end is written down nowhere (docs/contracts/direct-v1.md, section 5).
var inNoTrace = []string{"/v1/programs/", directly.AIPath}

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
	lines, direct, door, err := buildLine(ctx, p)
	if err != nil {
		return fmt.Errorf("the line: %w", err)
	}
	routes := []func(chi.Router){door}
	if direct != nil {
		defer direct.Close()
		routes = append(routes, direct.Mount)
	}
	ai, err := buildAI(ctx, p, lines, direct)
	if err != nil {
		return fmt.Errorf("the door for AI: %w", err)
	}
	routes = append(routes, ai)
	// What the lines have to go to the next pod, and what a request that is open has to end. A handler hears of
	// the stop at once by sharedserver.UntilStop. The pod's terminationGracePeriodSeconds is a little more.
	var stay time.Duration
	if lines != nil {
		stay = line.MoveWithin
	}
	return sharedserver.Run(ctx, sharedserver.Options{
		ServiceName: serviceName, Logger: logger, LongLivedStreams: true, StayFor: stay, LargerBodies: largerBodies(),
		SecretPaths: inNoTrace,
		Mount: func(r chi.Router) {
			for _, mount := range routes {
				mount(r)
			}
		},
	})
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
	tables := programs.NewTables(pool)
	if err := errors.Join(tables.EnsureSchema(ctx), line.NewStore(pool).EnsureSchema(ctx)); err != nil {
		pool.Close()
		return parts{}, err
	}
	return parts{
		logger: logger, pool: pool, directory: tables,
		customers: keys.Validator(logger), computers: providerauth.RemoteKeys(providers, token),
	}, nil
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
