//go:build integration

package main

import (
	"context"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit/credittest"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/keys"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/s3artifact"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/store"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/workloadclient"
)

func parts(t *testing.T) programParts {
	t.Helper()
	dsn := os.Getenv("BUILD_GATEWAY_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("BUILD_GATEWAY_TEST_DATABASE_URL is not set")
	}
	pool, err := pgxpool.New(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	logger := slog.New(slog.DiscardHandler)
	return programParts{ctx: t.Context(), logger: logger, pool: pool, validator: keys.Validator(logger), builds: builds.NewService(builds.Options{
		Store: store.NewInMemory(time.Now), Dispatcher: workloadclient.NewInMemory(time.Now), Storage: s3artifact.NewInMemory(), Credit: credittest.New(),
	})}
}

// Who has said yes stands in an answered question. It goes after an hour, also when no program can ask any more.
func TestOldQuestionsGoAlsoWhileNobodyCanAsk(t *testing.T) {
	p := parts(t)
	t.Setenv("BUILD_GATEWAY_DEVICE", "off")
	buildDevice(p.ctx, p.logger, p.pool, p.builds, nil, nil) // makes the table
	if _, err := p.pool.Exec(t.Context(), `
INSERT INTO build_gateway_asks (code_hash, user_code, client, name, scope, state, user_id, ends_at, pause_s)
SELECT convert_to(code, 'UTF8'), code, 'a', 'A', 'ai', 'done', 'somebody', now() - ago::interval, 5
  FROM (VALUES ('OLD', '61 minutes'), ('YOUNG', '50 minutes')) x (code, ago)`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := p.pool.Exec(context.WithoutCancel(p.ctx), `DELETE FROM build_gateway_asks WHERE client = 'a'`); err != nil {
			t.Error(err)
		}
	})
	buildDevice(p.ctx, p.logger, p.pool, p.builds, nil, nil)
	left := ""
	for end := time.Now().Add(5 * time.Second); left != "YOUNG" && time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if err := p.pool.QueryRow(t.Context(), `SELECT string_agg(user_code, ' ') FROM build_gateway_asks WHERE client = 'a'`).Scan(&left); err != nil {
			t.Fatal(err)
		}
	}
	if left != "YOUNG" {
		t.Errorf("there are still: %s", left)
	}
}

// The page names the limit that holds, and no program gets a key that opens nothing.
func TestAKeyForProgramsIsAsGoodAsTheSettingsSay(t *testing.T) {
	p := parts(t)
	const invited = "7a1d6c9e-0000-4000-8000-000000000001"
	for name, value := range map[string]string{
		"BILLING_SVC_URL": "http://127.0.0.1:1", "WORKLOADS_SVC_URL": "http://127.0.0.1:1", "PROVIDERS_SVC_URL": "http://127.0.0.1:1",
		"BUILD_GATEWAY_DISPATCH_TOKEN": "queue", "BUILD_GATEWAY_SECRETS_KEY": strings.Repeat("k", 32),
		"BUILD_GATEWAY_PROGRAMS": "off", "BUILD_GATEWAY_PROGRAMS_FOR": invited, "BUILD_GATEWAY_PROGRAMS_GRID": "70",
	} {
		t.Setenv(name, value)
	}
	if _, _, off := buildPrograms(p); off != nil {
		t.Error("programs are off, and somebody can have a key for them")
	}
	t.Setenv("BUILD_GATEWAY_PROGRAMS", "on")
	_, _, on := buildPrograms(p)
	if on == nil || on.GridADay != "70" || !on.May(strings.ToUpper(invited)) || on.May("7a1d6c9e-0000-4000-8000-000000000002") {
		t.Errorf("a key for programs: %+v", on)
	}
	t.Setenv("BUILD_GATEWAY_PROGRAMS_GRID", "")
	if _, _, on := buildPrograms(p); on == nil || on.GridADay != "500" {
		t.Errorf("without a setting: %+v", on)
	}
}
