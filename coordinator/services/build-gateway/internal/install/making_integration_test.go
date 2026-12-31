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

// workshop has two replicas on one database, and a store that takes a file only when it is told to.
type workshop struct {
	*testing.T
	pool     *pgxpool.Pool
	ahead    atomic.Int64 // of the clock of both
	files    *slowStore
	one, two *install.Service
	n        int
}

// newWorkshop makes one whose replicas look every so often whether their work is still wanted.
func newWorkshop(t *testing.T, touchEvery time.Duration) *workshop {
	t.Helper()
	dsn := os.Getenv("BUILD_GATEWAY_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("BUILD_GATEWAY_TEST_DATABASE_URL is not set")
	}
	t.Cleanup(install.SetTouchEvery(touchEvery)) // after the replicas have ended
	pool, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	w := &workshop{T: t, pool: pool, files: &slowStore{s3artifact.NewInMemory(), make(chan string, 9), make(chan struct{}, 9), func() {}}}
	if err := store.NewPostgres(pool, w.now).EnsureSchema(context.Background()); err != nil {
		t.Fatal(err)
	}
	w.one, w.two = w.replica(), w.replica()
	return w
}

func (w *workshop) now() time.Time { return time.Now().Add(time.Duration(w.ahead.Load())) }

func (w *workshop) replica() *install.Service {
	s := install.New(install.Options{Store: store.NewPostgres(w.pool, w.now), Builds: oneApp{apptest.Archive("Demo", "org.example.demo", "1", nil)}, Storage: w.files, Now: w.now,
		Trust: func(context.Context, string) (install.Trust, error) {
			return install.Trust{Since: time.Unix(1, 0)}, nil
		}, Logger: slog.New(slog.DiscardHandler)})
	w.Cleanup(func() { _ = s.Close(context.Background()) })
	return s
}

func (w *workshop) newBuild() string {
	w.n++
	return fmt.Sprintf("build-%d-%d", time.Now().UnixNano(), w.n)
}

// begin returns a build of this maker whose file the first replica is at work on.
func (w *workshop) begin(maker string) (build string) {
	w.Helper()
	build = w.newBuild()
	if _, err := w.one.NewLink(context.Background(), maker, build, "", 0); !errors.Is(err, install.ErrMaking) {
		w.Fatal(err)
	}
	<-w.files.begun
	return build
}

// state is that of the file of a build, or empty if there is none.
func (w *workshop) state(build string) (s string) {
	w.Helper()
	_ = w.pool.QueryRow(context.Background(), `SELECT state FROM build_gateway_install_files WHERE build_id = $1`, build).Scan(&s)
	return s
}

func TestMaking_ALongWork(t *testing.T) {
	w := newWorkshop(t, 20*time.Millisecond)
	ctx, pool, ahead, files, one, two := context.Background(), w.pool, &w.ahead, w.files, w.one, w.two
	newBuild, begin, state := w.newBuild, w.begin, w.state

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
	w.one = w.replica()
	one = w.one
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
	if s := state(build); s != "gone" {
		t.Errorf("the row says %q", s)
	}
	ahead.Add(int64(2 * time.Minute))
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

	// Somebody waits, and looks once a second by now. The file gets ready in between and goes at
	// once, taken back or for a newer version. The reason is still there.
	for how, want := range map[string]error{"taken back": install.ErrWithdrawn, "a newer version": install.ErrFileReplaced} {
		build = begin("dan")
		go func() { _, err := two.NewLink(ctx, "dan", build, "", 10*time.Second); answer <- err }()
		time.Sleep(900 * time.Millisecond)
		files.goOn <- struct{}{}
		for deadline := time.Now().Add(5 * time.Second); state(build) != "ready" && time.Now().Before(deadline); {
			time.Sleep(time.Millisecond)
		}
		var err error
		if how == "taken back" {
			err = one.Withdraw(ctx, "dan", build, "")
		} else {
			files.goOn <- struct{}{}
			_, err = one.NewLink(ctx, "dan", newBuild(), "", 10*time.Second)
			<-files.begun
		}
		if err != nil {
			t.Errorf("%s: %v", how, err)
		}
		if err := <-answer; !errors.Is(err, want) {
			t.Errorf("%s: whoever waited: %v", how, err)
		}
	}
}

// Here the replicas do not look by themselves whether their work is still wanted.
func TestMaking_TakenBackMeanwhile(t *testing.T) {
	w := newWorkshop(t, time.Hour)
	ctx, ahead, files, one, two := context.Background(), &w.ahead, w.files, w.one, w.two
	newBuild, begin, state := w.newBuild, w.begin, w.state

	// It is taken back on the other replica, and the one that is at work on it does not know yet.
	// Until it does, the maker can begin no other one. When it is dead, that is after 5 minutes.
	far := begin("dan")
	if err := two.Withdraw(ctx, "dan", far, ""); err != nil {
		t.Error(err)
	}
	for _, next := range []string{far, newBuild()} {
		if _, err := two.NewLink(ctx, "dan", next, "", 0); !errors.Is(err, install.ErrBusy) {
			t.Errorf("while the other replica is at work: %v", err)
		}
	}
	if err := two.Sweep(ctx); err != nil {
		t.Error(err)
	}
	if s := state(far); s != "stopping" {
		t.Errorf("the sweep takes it for %q", s)
	}
	ahead.Add(int64(6 * time.Minute))
	files.goOn <- struct{}{} // and now it is ready after all
	files.goOn <- struct{}{}
	if _, err := two.NewLink(ctx, "dan", newBuild(), "", 10*time.Second); err != nil {
		t.Errorf("after 6 minutes: %v", err)
	}
	<-files.begun

	// On its own replica it ends at once, also in the line.
	begin("eve")
	builds := map[string]string{"bob": begin("bob"), "joe": newBuild()}
	if _, err := one.NewLink(ctx, "joe", builds["joe"], "", 0); !errors.Is(err, install.ErrMaking) {
		t.Fatal(err)
	}
	for _, maker := range []string{"joe", "bob"} {
		build := builds[maker]
		if err := one.Withdraw(ctx, maker, build, ""); err != nil {
			t.Error(err)
		}
		for deadline := time.Now().Add(5 * time.Second); state(build) != "gone" && time.Now().Before(deadline); {
			time.Sleep(time.Millisecond)
		}
		if s := state(build); s != "gone" {
			t.Errorf("%s: it is still %q", maker, s)
		}
	}
	files.goOn <- struct{}{}
}

// A file that is stored as begun, and nobody at work on it, would keep its maker from the next one
// for 5 minutes. So whoever hangs up while it is being stored gets it all the same.
func TestMaking_ThePersonHangsUp(t *testing.T) {
	w := newWorkshop(t, time.Hour)
	ctx := context.Background()
	tx, err := w.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `LOCK TABLE build_gateway_install_files IN ACCESS EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}
	build := w.newBuild()
	person, hangUp := context.WithCancel(ctx)
	defer hangUp()
	answer := make(chan error, 1)
	go func() { _, err := w.one.NewLink(person, "pat", build, "", 10*time.Second); answer <- err }()
	for waits, deadline := 0, time.Now().Add(5*time.Second); waits == 0; time.Sleep(5 * time.Millisecond) {
		if err := w.pool.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity WHERE wait_event_type = 'Lock' AND datname = current_database()`).Scan(&waits); err != nil || time.Now().After(deadline) {
			t.Fatalf("it does not wait: %v", err)
		}
	}
	hangUp()
	time.Sleep(50 * time.Millisecond) // the database hears of it, if anybody tells it
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-answer; !errors.Is(err, context.Canceled) {
		t.Errorf("the person: %v", err)
	}
	select {
	case <-w.files.begun:
	case <-time.After(5 * time.Second):
		t.Fatalf("nobody is at work on it, and it is %q", w.state(build))
	}
	w.files.goOn <- struct{}{}
	if _, err := w.two.NewLink(ctx, "pat", build, "", 10*time.Second); err != nil {
		t.Errorf("the next call: %v", err)
	}
}
