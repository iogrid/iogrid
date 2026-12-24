//go:build integration

package install_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/archive/apptest"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/install"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/s3artifact"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/store"
)

// slowStore takes a file only when it is told to.
type slowStore struct {
	*s3artifact.InMemory
	begun chan string // gets the key of each
	goOn  chan struct{}
	atEnd func() // when it has the file, and before it says so
}

func (s *slowStore) Put(ctx context.Context, key, contentType string, body io.Reader) error {
	s.begun <- key
	select {
	case <-s.goOn:
		defer s.atEnd()
		return s.InMemory.Put(ctx, key, contentType, body)
	case <-ctx.Done():
		return ctx.Err()
	}
}

// oneApp is a build with an app, and what a Service needs beside it.
type oneApp struct{ app []byte }

func (o oneApp) Get(_ context.Context, workspaceID, id string) (*builds.Build, error) {
	began := time.Now()
	return &builds.Build{ID: id, WorkspaceID: workspaceID, Status: builds.StatusSucceeded, StartedAt: &began,
		Job: builds.Job{Artifacts: []builds.Artifact{{Name: "Demo.xcarchive.zip", SizeBytes: int64(len(o.app)), SHA256: fmt.Sprintf("%x", sha256.Sum256(o.app)), ProviderID: "a-mac"}}}}, nil
}

func (o oneApp) OpenResult(context.Context, string, string, string) (*builds.Artifact, io.ReadSeekCloser, error) {
	return nil, struct {
		io.ReadSeeker
		io.Closer
	}{bytes.NewReader(o.app), io.NopCloser(nil)}, nil
}

func TestMaking_ALongWork(t *testing.T) {
	t.Cleanup(install.SetTouchEvery(20 * time.Millisecond)) // after the replicas have ended
	dsn := os.Getenv("BUILD_GATEWAY_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("BUILD_GATEWAY_TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	var ahead atomic.Int64
	now := func() time.Time { return time.Now().Add(time.Duration(ahead.Load())) }
	st := store.NewPostgres(pool, now)
	if err := st.EnsureSchema(ctx); err != nil {
		t.Fatal(err)
	}
	files := &slowStore{s3artifact.NewInMemory(), make(chan string, 9), make(chan struct{}, 9), func() {}}
	replica := func() *install.Service {
		s := install.New(install.Options{Store: st, Builds: oneApp{apptest.Archive("Demo", "org.example.demo", "1", nil)}, Storage: files, Now: now,
			TrustedSince: func(context.Context, string) (time.Time, error) { return time.Unix(1, 0), nil }, Logger: slog.New(slog.DiscardHandler)})
		t.Cleanup(func() { _ = s.Close(ctx) })
		return s
	}
	one, two := replica(), replica()
	n := 0
	newBuild := func() string { n++; return fmt.Sprintf("build-%d-%d", time.Now().UnixNano(), n) }
	begin := func(maker string) (build string) {
		t.Helper()
		build = newBuild()
		if _, err := one.NewLink(ctx, maker, build, "", 0); !errors.Is(err, install.ErrMaking) {
			t.Fatal(err)
		}
		<-files.begun
		return build
	}
	state := func(build string) (s string) {
		t.Helper()
		_ = pool.QueryRow(ctx, `SELECT state FROM build_gateway_install_files WHERE build_id = $1`, build).Scan(&s)
		return s
	}

	// It takes 20 minutes, and the other replica cleans up all the while.
	build := begin("ada")
	for range 5 {
		ahead.Add(int64(4 * time.Minute))
		time.Sleep(150 * time.Millisecond) // it says that it is alive
		if err := two.Sweep(ctx); err != nil {
			t.Fatal(err)
		}
		if s := state(build); s != "making" {
			t.Fatalf("after a while it is %q", s)
		}
	}
	files.goOn <- struct{}{}
	if _, err := two.NewLink(ctx, "ada", build, "", 10*time.Second); err != nil {
		t.Errorf("a long work: %v", err)
	}

	// The replica is stopped in the middle. The other one can begin at once.
	build = begin("ada")
	began := time.Now()
	if err := one.Close(ctx); err != nil || time.Since(began) > 2*time.Second {
		t.Errorf("the end took %s: %v", time.Since(began), err)
	}
	if s := state(build); s != "gone" {
		t.Errorf("after the end it is %q", s)
	}
	files.goOn <- struct{}{}
	if _, err := two.NewLink(ctx, "ada", build, "", 10*time.Second); err != nil {
		t.Errorf("the other replica: %v", err)
	}
	<-files.begun

	// The others took it for dead. It gives the work up and leaves nothing.
	one = replica()
	build = begin("ada")
	if _, err := pool.Exec(ctx, `UPDATE build_gateway_install_files SET state = 'gone' WHERE build_id = $1`, build); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(5 * time.Second); !one.Idle() && time.Now().Before(deadline); {
		time.Sleep(10 * time.Millisecond)
	}
	if !one.Idle() {
		t.Error("it goes on with what nobody waits for")
	}
	if err := two.Sweep(ctx); err != nil {
		t.Fatal(err)
	}
	if s := state(build); s != "" {
		t.Errorf("the row is still there: %q", s)
	}
	if n := len(files.Keys("installs/")); n != 1 {
		t.Errorf("%d files, want the newest one that is ready", n)
	}

	// The same just when the file is there.
	files.atEnd = func() {
		if _, err := pool.Exec(ctx, `UPDATE build_gateway_install_files SET state = 'gone' WHERE state = 'making'`); err != nil {
			t.Error(err)
		}
	}
	build = begin("ada")
	files.goOn <- struct{}{}
	for deadline := time.Now().Add(5 * time.Second); !one.Idle() && time.Now().Before(deadline); {
		time.Sleep(10 * time.Millisecond)
	}
	if n, s := len(files.Keys("installs/")), state(build); n != 1 || s != "gone" {
		t.Errorf("%d files, want the newest one that is ready; the late one is %q", n, s)
	}

	// Each file takes memory, so a replica makes two at a time. The others wait for their turn,
	// and that is by maker: whoever asks again and again is behind those who came in between.
	files.atEnd = func() {}
	taken := func() (rows int) { // of bob, and of joe those with room
		t.Helper()
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM build_gateway_install_files WHERE workspace_id = 'bob' OR workspace_id = 'joe' AND bytes <> 0`).Scan(&rows); err != nil {
			t.Fatal(err)
		}
		return rows
	}
	before := taken()
	bob := begin("bob")
	begin("eve")
	waits := map[string]string{}
	ask := func(maker string) {
		t.Helper()
		waits[maker] = newBuild()
		if _, err := one.NewLink(ctx, maker, waits[maker], "", 0); !errors.Is(err, install.ErrMaking) {
			t.Fatalf("%s: %v", maker, err)
		}
		time.Sleep(50 * time.Millisecond) // it stands in the line
	}
	ask("joe")
	ask("kim")
	for range 3 {
		if _, err := one.NewLink(ctx, "bob", newBuild(), "", 0); !errors.Is(err, install.ErrBusy) {
			t.Errorf("a second one of a maker: %v", err)
		}
	}
	if rows := taken() - before; rows != 1 {
		t.Errorf("who waits or is refused has taken room: %d rows", rows)
	}
	// Whoever began first ends first here.
	for _, maker := range []string{"joe", "kim", "bob"} {
		files.goOn <- struct{}{}
		key := <-files.begun
		var got string
		if err := pool.QueryRow(ctx, `SELECT workspace_id FROM build_gateway_install_files WHERE id = $1`, strings.Split(key, "/")[1]).Scan(&got); err != nil || got != maker {
			t.Errorf("the next one is of %q, not of %s, %v", got, maker, err)
		}
		if maker == "joe" {
			if _, err := one.NewLink(ctx, "bob", bob, "", 10*time.Second); err != nil {
				t.Errorf("the first one: %v", err)
			}
			ask("bob") // and kim waits already
		}
	}
	files.goOn <- struct{}{}
	files.goOn <- struct{}{}
	for maker, build := range waits {
		if _, err := two.NewLink(ctx, maker, build, "", 10*time.Second); err != nil {
			t.Errorf("%s: %v", maker, err)
		}
	}

	// Its maker takes it back while it is being made, and somebody waits for it.
	there := len(files.Keys("installs/"))
	build = begin("dan")
	answer := make(chan error, 1)
	go func() { _, err := two.NewLink(ctx, "dan", build, "", 10*time.Second); answer <- err }()
	time.Sleep(50 * time.Millisecond)
	if err := two.Withdraw(ctx, "dan", build, ""); err != nil {
		t.Error(err)
	}
	if err := <-answer; !errors.Is(err, install.ErrWithdrawn) {
		t.Errorf("whoever waited: %v", err)
	}
	for deadline := time.Now().Add(5 * time.Second); !one.Idle() && time.Now().Before(deadline); {
		time.Sleep(10 * time.Millisecond)
	}
	if n, s := len(files.Keys("installs/")), state(build); n != there || s != "gone" || !one.Idle() {
		t.Errorf("%d files, want %d; the one that was taken back is %q", n, there, s)
	}
}
