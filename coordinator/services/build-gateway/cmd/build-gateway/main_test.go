package main

import (
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit/credittest"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/install"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/keys"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/metering"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/s3artifact"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/store"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/workloadclient"
)

// TestBuildValidator_SingleKey keeps the original single-key form working: a
// deployment that only sets BUILD_GATEWAY_STATIC_API_KEY (+ _WORKSPACE/_USER/
// _PLAN) must validate that one key unchanged.
func TestBuildValidator_SingleKey(t *testing.T) {
	t.Setenv("BUILD_GATEWAY_STATIC_API_KEY", "single-key")
	t.Setenv("BUILD_GATEWAY_STATIC_WORKSPACE", "ws-1")
	t.Setenv("BUILD_GATEWAY_STATIC_USER", "user-1")
	t.Setenv("BUILD_GATEWAY_STATIC_PLAN", "enterprise")
	t.Setenv("BUILD_GATEWAY_STATIC_API_KEYS", "")

	v := keys.Validator(slog.Default())

	id, err := v.Validate(context.Background(), "single-key")
	if err != nil {
		t.Fatalf("single key must validate: %v", err)
	}
	if id.WorkspaceID != "ws-1" || id.UserID != "user-1" || id.Plan != "enterprise" {
		t.Fatalf("identity mismatch: %+v", id)
	}
	if _, err := v.Validate(context.Background(), "nope"); err != auth.ErrInvalidKey {
		t.Fatalf("unknown key must 401, got %v", err)
	}
}

// The address alone was harmless before anything read it, and installations have it. It
// must not stop the service.
func TestBuildStorage_HalfOfItIsNone(t *testing.T) {
	for _, name := range []string{"BUILD_GATEWAY_S3_ENDPOINT", "BUILD_GATEWAY_S3_BUCKET"} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(name, "http://store:8333")
			if st := buildStorage(context.Background(), slog.Default()); st != nil {
				t.Errorf("a store: %v", st)
			}
		})
	}
}

func TestBuildLimits(t *testing.T) {
	if l := buildLimits(slog.Default()); l != (builds.Limits{}) {
		t.Errorf("nothing is set: %+v", l)
	}
	for name, value := range map[string]string{
		"SOURCE_MB": "1", "RESULT_MB": "2", "BUILD_MB": "3", "BUILD_FILES": "4", "CUSTOMER_MB": "5",
		"STORED_MB": "6", "OPEN_BUILDS": "7", "LOG_READERS": "8", "LIST": "9",
		"CUSTOMER_APPS_MB": "3", "STORED_APPS_MB": "4",
	} {
		t.Setenv("BUILD_GATEWAY_MAX_"+name, value)
	}
	want := builds.Limits{Source: 1 << 20, Result: 2 << 20, BuildBytes: 3 << 20, BuildFiles: 4, CustomerBytes: 5 << 20,
		StoredBytes: 6 << 20, OpenBuilds: 7, LogReaders: 8, List: 9, CustomerApps: 3 << 20, StoredApps: 4 << 20}
	if l := buildLimits(slog.Default()); l != want {
		t.Errorf("%+v, want %+v", l, want)
	}
	for _, l := range []builds.Limits{{Result: 3000 << 20}, {StoredBytes: 100 << 20}, {CustomerApps: 2001 << 20}, {StoredApps: 4501 << 20}} {
		if l.Check() == nil {
			t.Errorf("%+v fits", l)
		}
	}
}

// askedStore says which of those that delete has asked it.
type askedStore struct {
	builds.Store
	purge, sweep chan struct{}
}

func (s askedStore) ListExpired(context.Context, time.Time, int) ([]*builds.Build, error) {
	close(s.purge)
	return nil, nil
}

func (s askedStore) Unclaimed(context.Context, time.Time, int) ([]string, error) {
	close(s.sweep)
	return nil, nil
}

// askedInstalls is the same for the files for iPhones.
type askedInstalls struct {
	install.Store
	collect chan struct{}
}

func (s askedInstalls) Collect(context.Context, time.Time, int) ([]string, error) {
	close(s.collect)
	return nil, nil
}
func (askedInstalls) Drop(context.Context, time.Time) error   { return nil }
func (askedInstalls) Forget(context.Context, time.Time) error { return nil }

// Without one of them the store fills up, and nothing else says so.
func TestStartPurge_StartsAll(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	st := askedStore{store.NewInMemory(time.Now), make(chan struct{}), make(chan struct{})}
	files := askedInstalls{collect: make(chan struct{})}
	startPurge(ctx, builds.NewService(builds.Options{
		Store: st, Dispatcher: workloadclient.NewInMemory(time.Now), Storage: s3artifact.NewInMemory(), Credit: credittest.New(),
	}), install.New(install.Options{Store: files, Storage: s3artifact.NewInMemory()}), slog.Default())
	for name, asked := range map[string]chan struct{}{"Purge": st.purge, "Sweep": st.sweep, "Sweep of the files for iPhones": files.collect} {
		select {
		case <-asked:
		case <-time.After(5 * time.Second):
			t.Errorf("%s was not started", name)
		}
	}
}

// A key that can be guessed is a warning, without the key.
func TestBuildValidator_ShortKeys(t *testing.T) {
	long := strings.Repeat("k", 24)
	for given, warned := range map[[2]string]bool{
		{long, long + "2=ws-2"}: false, {"guess-me", ""}: true, {long, "guess-me=ws-2"}: true,
	} {
		t.Setenv("BUILD_GATEWAY_STATIC_API_KEY", given[0])
		t.Setenv("BUILD_GATEWAY_STATIC_API_KEYS", given[1])
		var out strings.Builder
		v := keys.Validator(slog.New(slog.NewTextHandler(&out, nil)))
		if _, err := v.Validate(context.Background(), given[0]); err != nil {
			t.Errorf("a key that customers have: %v", err)
		}
		if got := strings.Contains(out.String(), "can be guessed"); got != warned || strings.Contains(out.String(), "guess-me") {
			t.Errorf("warned %v, want %v: %s", got, warned, &out)
		}
	}
}

// TestBuildValidator_MultiKeyCoexists is the #806 dog-food seam: a dedicated
// internal key provisioned via BUILD_GATEWAY_STATIC_API_KEYS must validate
// alongside — not evict — the original single key.
func TestBuildValidator_MultiKeyCoexists(t *testing.T) {
	t.Setenv("BUILD_GATEWAY_STATIC_API_KEY", "ping-key")
	t.Setenv("BUILD_GATEWAY_STATIC_WORKSPACE", "ping-ws")
	t.Setenv("BUILD_GATEWAY_STATIC_USER", "ping-user")
	t.Setenv("BUILD_GATEWAY_STATIC_PLAN", "enterprise")
	// Two extra entries: one fully specified (newline-separated), one with
	// only a workspace (user/plan default).
	t.Setenv("BUILD_GATEWAY_STATIC_API_KEYS",
		"dogfood-key=iogrid-ws:iogrid-user:enterprise\nbare-key=bare-ws")

	v := keys.Validator(slog.Default())

	// Original key still valid.
	if id, err := v.Validate(context.Background(), "ping-key"); err != nil || id.WorkspaceID != "ping-ws" {
		t.Fatalf("original key must survive: id=%+v err=%v", id, err)
	}
	// Dedicated dog-food key valid with its own workspace/user/plan.
	id, err := v.Validate(context.Background(), "dogfood-key")
	if err != nil {
		t.Fatalf("dogfood key must validate: %v", err)
	}
	if id.WorkspaceID != "iogrid-ws" || id.UserID != "iogrid-user" || id.Plan != "enterprise" {
		t.Fatalf("dogfood identity mismatch: %+v", id)
	}
	// Bare entry: workspace only, defaults applied.
	bare, err := v.Validate(context.Background(), "bare-key")
	if err != nil {
		t.Fatalf("bare key must validate: %v", err)
	}
	if bare.WorkspaceID != "bare-ws" || bare.UserID != "" || bare.Plan != "free" {
		t.Fatalf("bare identity mismatch: %+v", bare)
	}
}

// TestBuildValidator_MultiKeyOnly proves the extra-keys env works even when the
// singular BUILD_GATEWAY_STATIC_API_KEY is unset (semicolon-separated form).
func TestBuildValidator_MultiKeyOnly(t *testing.T) {
	t.Setenv("BUILD_GATEWAY_STATIC_API_KEY", "")
	t.Setenv("BUILD_GATEWAY_STATIC_API_KEYS", "k1=ws1:u1:pro ; k2=ws2")

	v := keys.Validator(slog.Default())

	if id, err := v.Validate(context.Background(), "k1"); err != nil || id.WorkspaceID != "ws1" || id.Plan != "pro" {
		t.Fatalf("k1 mismatch: id=%+v err=%v", id, err)
	}
	if id, err := v.Validate(context.Background(), "k2"); err != nil || id.WorkspaceID != "ws2" || id.Plan != "free" {
		t.Fatalf("k2 mismatch: id=%+v err=%v", id, err)
	}
}

// #843: an event that was not stored must be an error, or its build is marked as
// settled without ever reaching the provider's earnings. That it gets through
// once NATS is there is tested with a real server in coordinator/tests/startup.
func TestBuildMeteringEmitter_NATSAway(t *testing.T) {
	t.Setenv("NATS_URL", "nats://127.0.0.1:1")
	em := buildMeteringEmitter(slog.Default())
	start := time.Now()
	if err := em.Emit(context.Background(), metering.Event{BuildID: "early"}); err == nil {
		t.Fatal("the event was accepted while NATS was away")
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("it took %s to find that out; a settlement has one minute for everything", d)
	}
}

// A NATS_URL that cannot be used at all must not pass for metering either.
func TestBuildMeteringEmitter_BadURL(t *testing.T) {
	t.Setenv("NATS_URL", "nats://bad host:4222")
	if err := buildMeteringEmitter(slog.Default()).Emit(context.Background(), metering.Event{BuildID: "b"}); err == nil {
		t.Fatal("the event was accepted")
	}
}
