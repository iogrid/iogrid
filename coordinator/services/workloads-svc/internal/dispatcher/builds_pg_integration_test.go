//go:build integration

// Runs every test of builds_test.go on Postgres, each replica with its own
// connection pool, and checks migration 00002 on the rows the previous release
// can have left behind (#843).
//
// It needs a database of its own, because it drops and creates the tables. Take
// the server from store_pg_integration_test.go, then:
//
//	psql "postgres://postgres:postgres@localhost:55434/postgres?sslmode=disable" \
//	    -c 'CREATE DATABASE workloads_svc_disp_test'
//	go test -tags=integration ./internal/dispatcher/...
//
// WORKLOADS_SVC_DISP_DATABASE_URL overrides the address. Skips if there is no
// database.

package dispatcher

import (
	"context"
	"errors"
	"math/rand/v2"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	_ "github.com/jackc/pgx/v5/stdlib"

	wdb "github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/db"
	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/store"
)

func pgDSN() string {
	if v := os.Getenv("WORKLOADS_SVC_DISP_DATABASE_URL"); v != "" {
		return v
	}
	return "postgres://postgres:postgres@localhost:55434/workloads_svc_disp_test?sslmode=disable"
}

func openPG(t *testing.T) *pgxpool.Pool {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, pgDSN())
	if err != nil {
		t.Skipf("postgres pool create failed (%q): %v", pgDSN(), err)
	}
	t.Cleanup(pool.Close)
	if err := pool.Ping(ctx); err != nil {
		t.Skipf("postgres ping failed (%q): %v", pgDSN(), err)
	}
	return pool
}

func execPG(t *testing.T, pool *pgxpool.Pool, q string, args ...any) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), q, args...); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
}

// emptyPG returns a pool on the schema of this release, without any rows.
func emptyPG(t *testing.T) *pgxpool.Pool {
	t.Helper()
	pool := openPG(t)
	execPG(t, pool, `DROP TABLE IF EXISTS workload_assignments, workloads, build_macs, computer_hours, goose_db_version CASCADE`)
	if err := wdb.Apply(context.Background(), pgDSN()); err != nil {
		t.Fatalf("apply migrations: %v", err)
	}
	return pool
}

// previousSchema takes the schema back to that of the release before 00002.
func previousSchema(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	execPG(t, pool, `DROP TABLE build_macs`)
	execPG(t, pool, `ALTER TABLE workloads DROP COLUMN given_back, DROP COLUMN not_begun, DROP COLUMN given_back_at, DROP COLUMN android_build_spec`)
	execPG(t, pool, `ALTER TABLE workload_assignments DROP COLUMN delivered_at, DROP COLUMN last_seen_at`)
	execPG(t, pool, `DROP INDEX idx_workloads_live_ios_builds, idx_workloads_live_builds`)
	execPG(t, pool, `DELETE FROM goose_db_version WHERE version_id >= 2`)
}

func init() {
	freshStore = func(t *testing.T) (store.Store, func() store.Store) {
		return store.NewPostgres(emptyPG(t)), func() store.Store { return store.NewPostgres(openPG(t)) }
	}
}

// legacyAttempt is an attempt as the previous release stored it, oldest first.
type legacyAttempt struct {
	mac    string
	status store.Status
}

// TestPostgres_MigrationOnLegacyRows puts one build of every shape the previous
// release could leave behind into its schema, migrates, and lets the service
// run. That release wrote the attempt, the build and the result one after the
// other and ignored errors, so each of them can be missing or stale.
func TestPostgres_MigrationOnLegacyRows(t *testing.T) {
	const old, fresh = 14 * 24 * time.Hour, time.Minute
	shapes := []struct {
		name     string
		typ      string // "" is an iOS build
		status   store.Status
		age      time.Duration
		attempts []legacyAttempt
		want     store.Status // right after the migration
		later    store.Status // when the sweeps are through with it
		dispatch bool         // may it still be given to a Mac?
	}{
		{name: "finished", status: "succeeded", age: old, attempts: []legacyAttempt{{"mac-1", "succeeded"}},
			want: "succeeded", later: "succeeded"},
		{name: "attempt ended, build still running", status: "running", age: old, attempts: []legacyAttempt{{"mac-1", "succeeded"}},
			want: "succeeded", later: "succeeded"},
		{name: "same, a minute ago", status: "running", age: fresh, attempts: []legacyAttempt{{"mac-1", "failed"}},
			want: "failed", later: "failed"},
		{name: "attempt ended, build still dispatched", status: "dispatched", age: old, attempts: []legacyAttempt{{"mac-1", "timed_out"}},
			want: "timed_out", later: "timed_out"},
		{name: "attempt declined by AckAssignment", status: "dispatched", age: fresh, attempts: []legacyAttempt{{"mac-1", "rejected"}},
			want: "rejected", later: "rejected"},
		{name: "every send failed, build still queued", status: "queued", age: old,
			attempts: []legacyAttempt{{"mac-1", "rejected"}, {"mac-2", "rejected"}}, want: "rejected", later: "rejected"},
		{name: "second Mac finished", status: "running", age: old,
			attempts: []legacyAttempt{{"mac-1", "rejected"}, {"mac-2", "succeeded"}}, want: "succeeded", later: "succeeded"},
		{name: "first attempt still looks live, second finished", status: "running", age: old,
			attempts: []legacyAttempt{{"mac-1", "dispatched"}, {"mac-2", "succeeded"}}, want: "succeeded", later: "succeeded"},
		{name: "two live attempts", status: "dispatched", age: fresh,
			attempts: []legacyAttempt{{"mac-1", "dispatched"}, {"mac-2", "dispatched"}}, want: "dispatched", later: "rejected"},
		{name: "running", status: "running", age: fresh, attempts: []legacyAttempt{{"mac-1", "running"}},
			want: "running", later: "rejected"},
		{name: "running for two weeks", status: "running", age: old, attempts: []legacyAttempt{{"mac-1", "running"}},
			want: "running", later: "timed_out"},
		{name: "dispatched, build still queued", status: "queued", age: old, attempts: []legacyAttempt{{"mac-1", "dispatched"}},
			want: "dispatched", later: "timed_out"},
		{name: "running, build still queued", status: "queued", age: fresh, attempts: []legacyAttempt{{"mac-1", "running"}},
			want: "running", later: "rejected"},
		{name: "cancelled, attempt still dispatched", status: "cancelled", age: fresh, attempts: []legacyAttempt{{"mac-1", "dispatched"}},
			want: "cancelled", later: "cancelled"},
		{name: "dispatched without an attempt", status: "dispatched", age: old, want: "rejected", later: "rejected"},
		{name: "same, a minute ago", status: "dispatched", age: fresh, want: "dispatched", later: "rejected"},
		{name: "queued long ago", status: "queued", age: old, want: "rejected", later: "rejected"},
		{name: "queued just now", status: "queued", age: fresh, want: "queued", later: "rejected", dispatch: true},
		{name: "docker", typ: store.TypeDocker, status: "running", age: old, attempts: []legacyAttempt{{"mac-1", "failed"}},
			want: "running", later: "running"},
		{name: "docker queued", typ: store.TypeDocker, status: "queued", age: old, want: "queued", later: "queued"},
	}

	pool := emptyPG(t)
	ctx := context.Background()
	previousSchema(t, pool)
	ids := make([]string, len(shapes))
	for i, sh := range shapes {
		ids[i] = uuid.NewString()
		typ, spec := sh.typ, any(nil)
		if typ == "" {
			typ, spec = store.TypeIOSBuild, `{"RepoURL": "https://example.com/app.git", "BuildCommand": "make"}`
		}
		submitted := time.Now().Add(-sh.age)
		execPG(t, pool, `INSERT INTO workloads (id, type, status, submitted_at, ios_build_spec) VALUES ($1, $2, $3, $4, $5)`,
			ids[i], typ, string(sh.status), submitted, spec)
		for n, a := range sh.attempts {
			created := submitted.Add(time.Duration(n) * time.Second)
			execPG(t, pool, `INSERT INTO workload_assignments (id, workload_id, provider_id, created_at, deadline, latest_status) VALUES ($1, $2, $3, $4, $5, $6)`,
				uuid.NewString(), ids[i], a.mac, created, created.Add(time.Minute), string(a.status))
		}
	}

	// Several new pods start at the same moment. (goose keeps its settings in
	// global variables, so here only one of them can go through it.)
	file, err := os.ReadFile("../db/00002_durable_build_dispatch.sql")
	if err != nil {
		t.Fatal(err)
	}
	up, _, _ := strings.Cut(string(file), "-- +goose Down")
	var wg sync.WaitGroup
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := pool.Exec(ctx, up); err != nil {
				t.Errorf("migrate: %v", err)
			}
		}()
	}
	if err := wdb.Apply(ctx, pgDSN()); err != nil {
		t.Errorf("migrate: %v", err)
	}
	wg.Wait()

	e := &buildEnv{t: t, st: store.NewPostgres(pool), open: func() store.Store { return store.NewPostgres(openPG(t)) }, trusted: map[string]Trust{}}
	attempts := func(i int) []*store.Assignment {
		t.Helper()
		all, err := e.st.AssignmentsForWorkload(ctx, ids[i])
		if err != nil {
			t.Fatal(err)
		}
		return all
	}
	status := func(i int) *store.Workload {
		t.Helper()
		w, err := e.st.GetWorkload(ctx, ids[i])
		if err != nil {
			t.Fatalf("%s: %v", shapes[i].name, err)
		}
		return w
	}
	for i, sh := range shapes {
		w := status(i)
		if w.Status != sh.want {
			t.Errorf("%s: %s after the migration, want %s", sh.name, w.Status, sh.want)
		}
		if closed := sh.want.Terminal() && !sh.status.Terminal(); closed &&
			(w.Result == nil || !w.Result.Abandoned || w.Result.Note == "" || w.FinishedAt.IsZero()) {
			t.Errorf("%s: closed with result %+v at %v; it must not be settled", sh.name, w.Result, w.FinishedAt)
		}
		live := 0
		for _, a := range attempts(i) {
			if sh.typ != "" {
				continue
			}
			if !a.LatestStatus.Terminal() {
				live++
				if a.DeliveredAt.IsZero() || a.LastSeenAt.IsZero() {
					t.Errorf("%s: an attempt that may be running does not count as collected", sh.name)
				}
			}
		}
		if live > 1 {
			t.Errorf("%s: %d live attempts", sh.name, live)
		}
	}

	// Two replicas sweep for a day, with other Macs connected than those that had
	// the builds. None of these ever polls again, so what they had goes back to the
	// queue, where nobody fetches it.
	a, b := e.replica(), e.replica()
	for ; e.elapsed < PlaceWithin+time.Hour; e.elapsed += 5 * time.Minute {
		for _, d := range []*D{a, b} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if err := d.Sweep(ctx); err != nil {
					t.Errorf("sweep: %v", err)
				}
			}()
		}
		wg.Wait()
		if e.elapsed == 0 {
			// Only what nobody has had yet may be collected now.
			for _, mac := range []string{"mac-3", "mac-4"} {
				for _, got := range e.poll(a, newMac(mac)) {
					for i, sh := range shapes {
						if ids[i] == got.Build.ID && !sh.dispatch {
							t.Errorf("%s: started on %s", sh.name, mac)
						}
					}
				}
			}
		}
	}
	for _, mac := range []string{"mac-1", "mac-2", "mac-3", "mac-4"} {
		if got := e.poll(a, newMac(mac)); len(got) != 0 {
			t.Errorf("%s still gets %d builds", mac, len(got))
		}
	}
	for i, sh := range shapes {
		want := len(sh.attempts)
		if sh.dispatch {
			want++
		}
		if got := len(attempts(i)); got != want {
			t.Errorf("%s: %d attempts in the end, want %d", sh.name, got, want)
		}
		if w := status(i); w.Status != sh.later {
			t.Errorf("%s: %s in the end, want %s", sh.name, w.Status, sh.later)
		}
	}
}

// A second pod that runs the migration while the first one is already at work
// must neither touch its builds nor deadlock with it.
func TestPostgres_MigrationWhileInService(t *testing.T) {
	e := newBuildEnv(t)
	ctx := context.Background()
	pool := openPG(t)
	d := e.replica()
	var builds []*store.Workload
	for i := 0; i < 20; i++ {
		w := e.submit(d)
		e.take(d, "mac-"+w.ID, w)
		builds = append(builds, w)
	}
	taken := e.submit(d) // taken back, so waiting for another Mac
	if _, err := d.GiveBack(ctx, taken.ID, e.take(d, "mac-1", taken).ID, "test"); err != nil {
		t.Fatal(err)
	}

	stop := make(chan struct{})
	var wg sync.WaitGroup
	for n := 0; n < 4; n++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				for _, w := range builds {
					select {
					case <-stop:
						return
					default:
					}
					if err := e.st.UpdateAttempt(ctx, w.ID, "", func(_ *store.Workload, a *store.Assignment) (*store.Assignment, error) {
						return a, nil
					}); err != nil {
						t.Errorf("in service: %v", err)
						return
					}
				}
			}
		}()
	}
	for i := 0; i < 10; i++ {
		execPG(t, pool, `DELETE FROM goose_db_version WHERE version_id >= 2`)
		if err := wdb.Apply(ctx, pgDSN()); err != nil {
			t.Errorf("migrate: %v", err)
		}
	}
	close(stop)
	wg.Wait()
	if got := e.want(taken, store.StatusQueued); got.NotBegun != 1 {
		t.Fatalf("came back %d times", got.NotBegun)
	}
	for _, w := range builds {
		e.want(w, store.StatusDispatched)
	}
	e.take(e.replica(), "mac-2", taken)
}

// Pods of the previous release keep writing while the first new pod migrates.
// Their statements must wait, not fail: that release ignores the errors. The store
// methods used here still send the same ones; the one that has changed since is written out.
func TestPostgres_MigrationWhilePreviousReleaseRuns(t *testing.T) {
	pool := emptyPG(t)
	ctx := context.Background()
	// Enough rows for the migration to take a moment.
	execPG(t, pool, `INSERT INTO workloads (id, type, status) SELECT gen_random_uuid(), 'ios_build', 'succeeded' FROM generate_series(1, 20000)`)
	execPG(t, pool, `INSERT INTO workload_assignments (id, workload_id, provider_id, latest_status) SELECT gen_random_uuid(), id, 'mac-2', 'succeeded' FROM workloads`)
	stop := make(chan struct{})
	var wg sync.WaitGroup
	for n := 0; n < 12; n++ {
		own := openPG(t)
		st := store.NewPostgres(own)
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				w := &store.Workload{ID: uuid.NewString()}
				a := &store.Assignment{ProviderID: "mac-1", WorkloadID: w.ID}
				_, err := own.Exec(ctx, `
					INSERT INTO workloads (id, workspace_id, submitted_by_user_id, type, priority, status, submitted_at, started_at,
						finished_at, labels, bandwidth_spec, docker_spec, gpu_spec, ios_build_spec, result)
					VALUES ($1, '', '', 'ios_build', 'normal', 'queued', $2, NULL, NULL, '{}', NULL, NULL, NULL, '{"RepoURL": "x"}', NULL)
					ON CONFLICT (id) DO NOTHING`, w.ID, time.Now())
				err = errors.Join(err, st.CreateAssignment(ctx, a), st.UpdateWorkloadStatus(ctx, w.ID, store.StatusDispatched, ""))
				a.LatestStatus = store.StatusSucceeded
				err = errors.Join(err, st.UpdateAssignment(ctx, a))
				time.Sleep(time.Duration(rand.IntN(100)) * time.Millisecond) // the migration may close the build now
				err = errors.Join(err, st.UpdateWorkloadStatus(ctx, w.ID, store.StatusSucceeded, ""))
				if err != nil {
					t.Errorf("previous release: %v", err)
					return
				}
			}
		}()
	}
	for i := 0; i < 10; i++ {
		previousSchema(t, pool)
		time.Sleep(10 * time.Millisecond)
		if err := wdb.Apply(ctx, pgDSN()); err != nil {
			t.Errorf("migrate: %v", err)
		}
	}
	close(stop)
	wg.Wait()
	var open int
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM workloads WHERE status <> 'succeeded'`).Scan(&open); err != nil || open != 0 {
		t.Errorf("%d builds did not end as reported (%v)", open, err)
	}
}
