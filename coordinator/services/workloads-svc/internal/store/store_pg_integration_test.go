//go:build integration

// Postgres integration tests for the #771 workloads-svc assignment store.
//
// The bug: assignments lived ONLY in process memory (NewInMemory). With
// multiple replicas (HPA maxReplicas:10) the poll-dispatch path (#705) is
// split-brain — a long iOS build's terminal-status POST can land on a
// different replica than the one that created the assignment → GetAssignment
// 404 → the build-gateway ForwardStatus never fires → the build stays
// "running", metering / $GRID settle never run. ping's #770 Ping.app built but
// never settled.
//
// These tests pin the Postgres path on a real database so the SQL-level
// contract (column names, JSONB spec/result round-trip, NULL handling on the
// nullable timestamp columns, the DeliverAssignments filter) is verified —
// the in-memory mirror can't surface SQL drift. The headline test
// (TestPostgres_CrossReplicaAssignmentSurvives) builds TWO independent store
// instances over the SAME database (= two replicas) and proves the terminal
// status resolves on the OTHER instance: the exact boundary that 404'd before.
//
// Run with:
//
//	docker run --rm -d -p 55434:5432 \
//	    -e POSTGRES_PASSWORD=postgres -e POSTGRES_DB=workloads_svc_test \
//	    postgres:16
//	DATABASE_URL=postgres://postgres:postgres@localhost:55434/workloads_svc_test?sslmode=disable \
//	    go test -tags=integration ./internal/store/...
//
// Port 55434 avoids clashing with #608's vpn-svc fixture (55432) and #597's
// billing-svc fixture (55433) so all three suites can co-tenant on a dev box.
//
// If DATABASE_URL is unset and the default localhost:55434 DSN is unreachable
// the tests skip cleanly — same pattern as billing-svc/grid and vpn-svc/store.
//
// Refs #771, #770, #740.

package store

import (
	"context"
	"errors"
	"os"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	// stdlib registers the "pgx" sql.Driver name goose (via db.Apply) uses.
	_ "github.com/jackc/pgx/v5/stdlib"

	wdb "github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/db"
)

const defaultPostgresDSN = "postgres://postgres:postgres@localhost:55434/workloads_svc_test?sslmode=disable"

func postgresDSN() string {
	if v := os.Getenv("DATABASE_URL"); v != "" {
		return v
	}
	return defaultPostgresDSN
}

// newPostgresPool brings up a pool against the configured DATABASE_URL and
// skips cleanly if unreachable. It does NOT migrate — call wipeAndMigrate once
// per test (it's destructive by design).
func newPostgresPool(t *testing.T) (*pgxpool.Pool, func()) {
	t.Helper()
	dsn := postgresDSN()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Skipf("postgres pool create failed (DATABASE_URL=%q): %v", dsn, err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		t.Skipf("postgres ping failed (DATABASE_URL=%q): %v", dsn, err)
	}
	return pool, func() { pool.Close() }
}

// wipeAndMigrate drops the workloads-svc schema (incl. the goose marker) and
// re-applies the embedded migrations so every run starts clean.
func wipeAndMigrate(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	for _, s := range []string{
		`DROP TABLE IF EXISTS workload_assignments CASCADE`,
		`DROP TABLE IF EXISTS workloads CASCADE`,
		`DROP TABLE IF EXISTS build_macs CASCADE`,
		`DROP TABLE IF EXISTS goose_db_version CASCADE`,
	} {
		if _, err := pool.Exec(ctx, s); err != nil {
			t.Fatalf("wipe (%s): %v", s, err)
		}
	}
	if err := wdb.Apply(context.Background(), postgresDSN()); err != nil {
		t.Fatalf("apply migrations: %v", err)
	}
}

// fullIOSWorkload builds a Workload with EVERY field populated (the
// field-complete round-trip requirement) — a gateway-originated iOS build with
// a build_id label (the routing key the settle path depends on).
func fullIOSWorkload() *Workload {
	now := time.Now().UTC().Truncate(time.Microsecond) // pg timestamptz µs resolution
	return &Workload{
		ID:                uuid.NewString(),
		WorkspaceID:       "ws-ping",
		SubmittedByUserID: "user-ping-ci",
		Type:              TypeIOSBuild,
		Priority:          "high",
		Status:            StatusQueued,
		SubmittedAt:       now,
		Labels: map[string]string{
			"build_id":   "bld_f1afa5da",
			"repo":       "ping-cash/ping-cash",
			"git_commit": "f1afa5da9c",
		},
		IOSBuild: &IOSBuildSpec{
			SourceTarballS3Key: "s3://iogrid-src/ping/f1afa5da.tar.gz",
			TartImage:          "ghcr.io/cirruslabs/macos-sequoia-xcode:26",
			BuildCommands:      []string{"pod install", "xcodebuild -scheme Ping"},
			ArtifactBucket:     "iogrid-artifacts",
			ArtifactPrefix:     "ping/f1afa5da",
			RepoURL:            "https://github.com/ping-cash/ping-cash",
			GitRef:             "refs/heads/main",
			BuildCommand:       "fastlane build",
			UploadURL:          "https://upload.iogrid.org/ping/f1afa5da",
			ArtifactGuestPath:  "/tmp/Ping.app",
			CPU:                8,
			MemoryMiB:          16384,
			BootTimeoutSecs:    600,
		},
	}
}

// TestPostgres_WorkloadRoundTripFieldComplete asserts every persisted Workload
// field (incl. the full IOSBuildSpec + labels) survives Create → Get.
func TestPostgres_WorkloadRoundTripFieldComplete(t *testing.T) {
	pool, cleanup := newPostgresPool(t)
	defer cleanup()
	wipeAndMigrate(t, pool)
	s := NewPostgres(pool)
	ctx := context.Background()

	want := fullIOSWorkload()
	if err := s.CreateWorkload(ctx, want); err != nil {
		t.Fatalf("CreateWorkload: %v", err)
	}

	got, err := s.GetWorkload(ctx, want.ID)
	if err != nil {
		t.Fatalf("GetWorkload: %v", err)
	}

	if got.ID != want.ID || got.WorkspaceID != want.WorkspaceID ||
		got.SubmittedByUserID != want.SubmittedByUserID || got.Type != want.Type ||
		got.Priority != want.Priority || got.Status != want.Status {
		t.Errorf("scalar mismatch:\n got=%+v\nwant=%+v", got, want)
	}
	if !got.SubmittedAt.Equal(want.SubmittedAt) {
		t.Errorf("SubmittedAt = %v, want %v", got.SubmittedAt, want.SubmittedAt)
	}
	if got.Labels["build_id"] != "bld_f1afa5da" || got.Labels["repo"] != "ping-cash/ping-cash" {
		t.Errorf("labels not round-tripped: %+v", got.Labels)
	}
	if got.IOSBuild == nil {
		t.Fatalf("IOSBuild spec lost on round-trip")
	}
	gb, wb := got.IOSBuild, want.IOSBuild
	if gb.SourceTarballS3Key != wb.SourceTarballS3Key || gb.TartImage != wb.TartImage ||
		gb.ArtifactBucket != wb.ArtifactBucket || gb.ArtifactPrefix != wb.ArtifactPrefix ||
		gb.RepoURL != wb.RepoURL || gb.GitRef != wb.GitRef || gb.BuildCommand != wb.BuildCommand ||
		gb.UploadURL != wb.UploadURL || gb.ArtifactGuestPath != wb.ArtifactGuestPath ||
		gb.CPU != wb.CPU || gb.MemoryMiB != wb.MemoryMiB || gb.BootTimeoutSecs != wb.BootTimeoutSecs {
		t.Errorf("IOSBuildSpec mismatch:\n got=%+v\nwant=%+v", gb, wb)
	}
	if len(gb.BuildCommands) != len(wb.BuildCommands) {
		t.Errorf("BuildCommands len = %d, want %d", len(gb.BuildCommands), len(wb.BuildCommands))
	}
	// The other specs MUST be nil (type-discriminated invariant preserved).
	if got.Bandwidth != nil || got.Docker != nil || got.GPU != nil {
		t.Errorf("non-iOS specs should be nil: bw=%v dk=%v gpu=%v", got.Bandwidth, got.Docker, got.GPU)
	}
}

// TestPostgres_AssignmentRoundTrip asserts the full Assignment survives
// Create → Get and that UpdateAssignment + SetWorkloadResult persist.
func TestPostgres_AssignmentRoundTrip(t *testing.T) {
	pool, cleanup := newPostgresPool(t)
	defer cleanup()
	wipeAndMigrate(t, pool)
	s := NewPostgres(pool)
	ctx := context.Background()

	w := fullIOSWorkload()
	if err := s.CreateWorkload(ctx, w); err != nil {
		t.Fatalf("CreateWorkload: %v", err)
	}
	deadline := time.Now().UTC().Add(time.Hour).Truncate(time.Microsecond)
	a := &Assignment{
		ID:           uuid.NewString(),
		WorkloadID:   w.ID,
		ProviderID:   "808ce330-prov",
		Deadline:     deadline,
		LatestStatus: StatusDispatched,
	}
	if err := s.CreateAssignment(ctx, a); err != nil {
		t.Fatalf("CreateAssignment: %v", err)
	}

	got, err := s.GetAssignment(ctx, a.ID)
	if err != nil {
		t.Fatalf("GetAssignment: %v", err)
	}
	if got.WorkloadID != a.WorkloadID || got.ProviderID != a.ProviderID ||
		got.LatestStatus != StatusDispatched || !got.Deadline.Equal(deadline) {
		t.Errorf("assignment mismatch:\n got=%+v\nwant=%+v", got, a)
	}

	// Drain it (the terminal path): move off "dispatched".
	got.LatestStatus = StatusSucceeded
	if err := s.UpdateAssignment(ctx, got); err != nil {
		t.Fatalf("UpdateAssignment: %v", err)
	}
	reread, _ := s.GetAssignment(ctx, a.ID)
	if reread.LatestStatus != StatusSucceeded {
		t.Errorf("latest_status after update = %q, want succeeded", reread.LatestStatus)
	}

	// Result blob persists.
	if err := s.SetWorkloadResult(ctx, w.ID, &Result{
		TerminalStatus: "succeeded", ExitCode: 0, ArtifactS3Keys: []string{"ping/f1afa5da/Ping.app"},
	}); err != nil {
		t.Fatalf("SetWorkloadResult: %v", err)
	}
	wl, _ := s.GetWorkload(ctx, w.ID)
	if wl.Result == nil || wl.Result.TerminalStatus != "succeeded" ||
		len(wl.Result.ArtifactS3Keys) != 1 {
		t.Errorf("result not round-tripped: %+v", wl.Result)
	}
}

// TestPostgres_CrossReplicaAssignmentSurvives is the headline #771 test. It
// builds TWO independent store instances over the SAME database — modelling
// replica A (handles the daemon's poll, creates the assignment) and replica B
// (handles the daemon's terminal-status POST 5.5 min later). With the OLD
// in-memory store, replica B's GetAssignment 404s and the build never settles.
// With the shared Postgres store, B resolves the assignment, drains it, and
// flips the workload terminal — exactly what unblocks ForwardStatus → metering
// → $GRID settle.
func TestPostgres_CrossReplicaAssignmentSurvives(t *testing.T) {
	// Replica A's pool.
	poolA, cleanupA := newPostgresPool(t)
	defer cleanupA()
	wipeAndMigrate(t, poolA)
	replicaA := NewPostgres(poolA)

	// Replica B: a SEPARATE pool (distinct connections) over the same DB. This
	// is the crux — a fresh process-state store that never saw A's writes
	// except through Postgres.
	ctxB, cancelB := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelB()
	poolB, err := pgxpool.New(ctxB, postgresDSN())
	if err != nil {
		t.Fatalf("replica B pool: %v", err)
	}
	defer poolB.Close()
	replicaB := NewPostgres(poolB)

	ctx := context.Background()

	// --- Replica A: submit + dispatch (poll lands here) ---
	w := fullIOSWorkload()
	if err := replicaA.CreateWorkload(ctx, w); err != nil {
		t.Fatalf("A CreateWorkload: %v", err)
	}
	attemptID := uuid.NewString()
	if err := replicaA.CreateAssignment(ctx, &Assignment{
		ID:           attemptID,
		WorkloadID:   w.ID,
		ProviderID:   "808ce330-prov",
		Deadline:     time.Now().UTC().Add(time.Hour),
		LatestStatus: StatusDispatched,
	}); err != nil {
		t.Fatalf("A CreateAssignment: %v", err)
	}
	// A also marks the workload dispatched + the daemon reported RUNNING via A.
	_ = replicaA.UpdateWorkloadStatus(ctx, w.ID, StatusDispatched, "dispatched to provider")

	// The daemon polls A and gets exactly this one assignment.
	pending, err := replicaA.DeliverAssignments(ctx, "808ce330-prov", PartAll, nil)
	if err != nil || len(pending) != 1 || pending[0].ID != attemptID {
		t.Fatalf("A DeliverAssignments = %+v (err %v), want the one attempt %s", pending, err, attemptID)
	}

	// --- Replica B: the terminal-status POST lands here 5.5 min later ---
	// This is the call that 404'd with the in-memory store.
	a, err := replicaB.GetAssignment(ctx, attemptID)
	if err != nil {
		t.Fatalf("B GetAssignment(%s) FAILED — this is the #771 404: %v", attemptID, err)
	}
	if a.ProviderID != "808ce330-prov" {
		t.Errorf("B resolved wrong provider: %q", a.ProviderID)
	}

	// B drives the exact drain the handler does: mark assignment + workload
	// terminal, set the result.
	a.LatestStatus = StatusSucceeded
	if err := replicaB.UpdateAssignment(ctx, a); err != nil {
		t.Fatalf("B UpdateAssignment: %v", err)
	}
	if err := replicaB.UpdateWorkloadStatus(ctx, a.WorkloadID, StatusSucceeded, "exit 0"); err != nil {
		t.Fatalf("B UpdateWorkloadStatus: %v", err)
	}
	if err := replicaB.SetWorkloadResult(ctx, a.WorkloadID, &Result{TerminalStatus: "succeeded"}); err != nil {
		t.Fatalf("B SetWorkloadResult: %v", err)
	}

	// B MUST be able to resolve the build_id label (the ForwardStatus routing
	// key) from the workload it never created — the metering/settle hop.
	wlB, err := replicaB.GetWorkload(ctx, a.WorkloadID)
	if err != nil {
		t.Fatalf("B GetWorkload: %v", err)
	}
	if wlB.Labels["build_id"] != "bld_f1afa5da" {
		t.Fatalf("B could not resolve build_id (settle key) cross-replica: %+v", wlB.Labels)
	}

	// --- Replica A observes the terminal state (shared store) ---
	wlA, err := replicaA.GetWorkload(ctx, w.ID)
	if err != nil {
		t.Fatalf("A GetWorkload after B drain: %v", err)
	}
	if wlA.Status != StatusSucceeded {
		t.Errorf("A sees status %q after B's drain, want succeeded", wlA.Status)
	}
	if wlA.FinishedAt.IsZero() {
		t.Errorf("A sees no FinishedAt after B's terminal transition")
	}

	// And the assignment has drained off the poll list (no re-run on restart).
	pendingAfter, _ := replicaA.DeliverAssignments(ctx, "808ce330-prov", PartAll, nil)
	if len(pendingAfter) != 0 {
		t.Errorf("assignment still pending after terminal drain: %+v", pendingAfter)
	}
}

// TestPostgres_GetAssignmentNotFound mirrors memStore's ErrNotFound contract:
// the handler returns 404 only for a genuinely-absent attempt, never a SQL
// error.
func TestPostgres_GetAssignmentNotFound(t *testing.T) {
	pool, cleanup := newPostgresPool(t)
	defer cleanup()
	wipeAndMigrate(t, pool)
	s := NewPostgres(pool)

	_, err := s.GetAssignment(context.Background(), uuid.NewString())
	if err != ErrNotFound {
		t.Errorf("GetAssignment(missing) = %v, want ErrNotFound", err)
	}
	// A non-UUID id is also "not found", not a parse-error leak.
	if _, err := s.GetAssignment(context.Background(), "not-a-uuid"); err != ErrNotFound {
		t.Errorf("GetAssignment(non-uuid) = %v, want ErrNotFound", err)
	}
}

// TestPostgres_MigrationMarksLiveAttemptsDelivered (#843): attempts that were
// live when the release arrives may be running on a Mac, so they must count as
// collected. Everything else in the old rows stays as it was.
func TestPostgres_MigrationMarksLiveAttemptsDelivered(t *testing.T) {
	pool, cleanup := newPostgresPool(t)
	defer cleanup()
	wipeAndMigrate(t, pool)
	ctx := context.Background()
	// Back to the schema of the previous release, with its rows in it.
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	exec(`ALTER TABLE workload_assignments DROP COLUMN delivered_at, DROP COLUMN last_seen_at`)
	exec(`DROP INDEX idx_workloads_live_ios_builds`)
	exec(`DROP TABLE build_macs`)
	exec(`ALTER TABLE workloads DROP COLUMN given_back, DROP COLUMN not_begun, DROP COLUMN given_back_at`)
	exec(`DELETE FROM goose_db_version WHERE version_id >= 2`)
	add := func(typ, status string, age time.Duration, attempt string) (wid, aid string) {
		wid, aid = uuid.NewString(), uuid.NewString()
		exec(`INSERT INTO workloads (id, type, status, submitted_at) VALUES ($1, $2, $3, $4)`, wid, typ, status, time.Now().Add(-age))
		if attempt != "" {
			exec(`INSERT INTO workload_assignments (id, workload_id, provider_id, latest_status) VALUES ($1, $2, 'mac-1', $3)`, aid, wid, attempt)
		}
		return wid, aid
	}
	_, running := add(TypeIOSBuild, "running", time.Hour, "running")
	_, waiting := add(TypeIOSBuild, "dispatched", time.Minute, "dispatched")
	_, done := add(TypeIOSBuild, "succeeded", time.Hour, "succeeded")
	_, docker := add(TypeDocker, "running", time.Hour, "running")
	oldQueued, _ := add(TypeIOSBuild, "queued", 48*time.Hour, "")
	newQueued, _ := add(TypeIOSBuild, "queued", time.Second, "")

	for i := 0; i < 2; i++ { // twice: every pod runs it at its start
		if err := wdb.Apply(ctx, postgresDSN()); err != nil {
			t.Fatalf("migrate: %v", err)
		}
	}
	s := NewPostgres(pool)
	for id, want := range map[string]bool{running: true, waiting: true, done: false, docker: false} {
		a, err := s.GetAssignment(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if got := !a.DeliveredAt.IsZero() && !a.LastSeenAt.IsZero(); got != want {
			t.Errorf("attempt that was %s: delivered = %v, want %v", a.LatestStatus, got, want)
		}
	}
	// A build left over from long ago must not start on a Mac now.
	for id, want := range map[string]Status{oldQueued: StatusRejected, newQueued: StatusQueued} {
		if w, err := s.GetWorkload(ctx, id); err != nil || w.Status != want {
			t.Errorf("queued build: %+v, %v; want %s", w, err, want)
		}
	}
}

// TestPostgres_DeliverOrRelease (#843) has many replicas release attempts while
// their provider's polls collect them. For each build exactly one side may win;
// if both did, two Macs would run it.
// What was said of a program goes with its end. The migration does that for those that were over before.
func TestPostgres_MigrationForgetsProgramsThatAreOver(t *testing.T) {
	pool, closePool := newPostgresPool(t)
	defer closePool()
	wipeAndMigrate(t, pool)
	st := NewPostgres(pool)
	ctx := t.Context()
	const image = "registry.example/theirs"
	add := func(w *Workload) *Assignment {
		t.Helper()
		w.ID, w.SubmittedByUserID, w.Priority, w.SubmittedAt = uuid.NewString(), "customer", "normal", time.Now().UTC()
		a := &Assignment{ID: uuid.NewString(), WorkloadID: w.ID, ProviderID: "a computer", CreatedAt: w.SubmittedAt, LatestStatus: w.Status}
		if err := errors.Join(st.CreateWorkload(ctx, w), st.CreateAssignment(ctx, a)); err != nil {
			t.Fatal(err)
		}
		// As a computer has got it.
		if _, err := pool.Exec(ctx, `UPDATE workload_assignments SET image = $1 WHERE id = $2`, image, a.ID); err != nil {
			t.Fatal(err)
		}
		return a
	}
	program := func(s Status) *Workload {
		return &Workload{Type: TypeProgram, Status: s, Program: &ProgramSpec{ProgramID: "p", Image: image, Ready: "/theirs", EnvNames: []string{"THEIRS"}, MemoryMiB: 1024}}
	}
	over, runs := program(StatusFailed), program(StatusRunning)
	build := &Workload{Type: TypeIOSBuild, Status: StatusFailed, IOSBuild: &IOSBuildSpec{TartImage: image}}
	attempts := []*Assignment{add(over), add(runs), add(build)}

	if _, err := pool.Exec(ctx, `DELETE FROM goose_db_version WHERE version_id >= 10`); err != nil {
		t.Fatal(err)
	}
	if err := wdb.Apply(ctx, postgresDSN()); err != nil {
		t.Fatal(err)
	}
	for i, w := range []*Workload{over, runs, build} {
		got, err := st.GetWorkload(ctx, w.ID)
		if err != nil {
			t.Fatal(err)
		}
		a, err := st.GetAssignment(ctx, attempts[i].ID)
		if err != nil {
			t.Fatal(err)
		}
		want, wantImage := w.Program, image
		if w == over {
			want, wantImage = &ProgramSpec{ProgramID: "p", MemoryMiB: 1024}, ""
		}
		if !reflect.DeepEqual(got.Program, want) || a.Image != wantImage {
			t.Errorf("%s, %s: %+v and an attempt with %q", w.Type, w.Status, got.Program, a.Image)
		}
	}
}

func TestPostgres_DeliverOrRelease(t *testing.T) {
	pool, cleanup := newPostgresPool(t)
	defer cleanup()
	wipeAndMigrate(t, pool)
	s := NewPostgres(pool)
	ctx := context.Background()

	const n = 40
	ids := map[string]string{} // workload → attempt
	for i := 0; i < n; i++ {
		w := fullIOSWorkload()
		w.Status = StatusDispatched
		if err := s.CreateWorkload(ctx, w); err != nil {
			t.Fatal(err)
		}
		a := &Assignment{ID: uuid.NewString(), WorkloadID: w.ID, ProviderID: "mac-1", LatestStatus: StatusDispatched}
		if err := s.CreateAssignment(ctx, a); err != nil {
			t.Fatal(err)
		}
		ids[w.ID] = a.ID
	}
	errKeep := errors.New("collected")
	var (
		mu                  sync.Mutex
		delivered, released = map[string]bool{}, map[string]int{}
		wg                  sync.WaitGroup
	)
	for r := 0; r < 4; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for wid := range ids {
				err := s.UpdateAttempt(ctx, wid, "", func(w *Workload, a *Assignment) (*Assignment, error) {
					if a.LatestStatus != StatusDispatched || !a.DeliveredAt.IsZero() {
						return nil, errKeep
					}
					w.Status, a.LatestStatus = StatusQueued, StatusRejected
					return a, nil
				})
				if err == nil {
					mu.Lock()
					released[wid]++
					mu.Unlock()
				} else if !errors.Is(err, errKeep) {
					t.Errorf("release: %v", err)
				}
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		time.Sleep(5 * time.Millisecond) // let some releases through first
		got, err := s.DeliverAssignments(ctx, "mac-1", PartAll, nil)
		if err != nil {
			t.Errorf("deliver: %v", err)
		}
		mu.Lock()
		defer mu.Unlock()
		for _, a := range got {
			delivered[a.WorkloadID] = true
		}
	}()
	wg.Wait()
	t.Logf("delivered %d, released %d of %d", len(delivered), len(released), n)
	for wid := range ids {
		won := released[wid]
		if delivered[wid] {
			won++
		}
		if won != 1 {
			t.Errorf("build %s: delivered=%v released=%d times", wid, delivered[wid], released[wid])
		}
	}
}

// TestPostgres_AndroidBuild: an Android build and what a Mac says about itself come back as
// they were written, and the queue has both kinds of builds.
func TestPostgres_AndroidBuild(t *testing.T) {
	pool, cleanup := newPostgresPool(t)
	defer cleanup()
	wipeAndMigrate(t, pool)
	s := NewPostgres(pool)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)
	w := &Workload{ID: uuid.NewString(), Type: TypeAndroidBuild, Status: StatusQueued, SubmittedAt: now, Labels: map[string]string{"build_id": "bld_1"},
		AndroidBuild: &AndroidBuildSpec{Upload: true, RepoURL: "https://example.com/shop.git", GitRef: "main", BuildCommand: "./gradlew test",
			Image: "iogrid-android:1", CPU: 4, MemoryMiB: 12288, TimeoutSecs: 600, AnyOwner: true, Demo: true}}
	ios := fullIOSWorkload()
	ios.SubmittedAt = now.Add(-time.Second)
	container := &Workload{ID: uuid.NewString(), Type: TypeDocker, Status: StatusQueued, SubmittedAt: now}
	if err := errors.Join(s.CreateWorkload(ctx, w), s.CreateWorkload(ctx, ios), s.CreateWorkload(ctx, container)); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetWorkload(ctx, w.ID)
	if err != nil || got.IOSBuild != nil || !reflect.DeepEqual(got.AndroidBuild, w.AndroidBuild) || got.Type != TypeAndroidBuild {
		t.Fatalf("came back as %+v, %v", got, err)
	}
	if live, err := s.ListLiveBuilds(ctx); err != nil || len(live) != 2 || live[0].ID != ios.ID || live[1].ID != w.ID {
		t.Fatalf("queue = %+v, %v", live, err)
	}
	for _, b := range []*Workload{w, ios} {
		a := &Assignment{ID: uuid.NewString(), WorkloadID: b.ID, ProviderID: "mac-1", CreatedAt: now, DeliveredAt: now, LastSeenAt: now, LatestStatus: StatusDispatched}
		if err := s.ClaimBuild(ctx, a, 1); b == w && err != nil || b == ios && !errors.Is(err, ErrInvalidState) {
			t.Errorf("%s: %v; both count for the room of a Mac", b.Type, err)
		}
	}
	if live, err := s.DeliverAssignments(ctx, "mac-1", PartAll, nil); err != nil || len(live) != 1 || live[0].WorkloadID != w.ID {
		t.Errorf("delivered %+v, %v", live, err)
	}
	if last, err := s.LastBuildAttempts(ctx, "mac-1", 5); err != nil || len(last) != 1 || last[0].Image != "iogrid-android:1" {
		t.Errorf("last attempts %+v, %v", last, err)
	}
	again := *ios
	again.ID, again.Status = uuid.NewString(), StatusSucceeded
	if err := s.CreateWorkload(ctx, &again); err != nil {
		t.Fatal(err)
	}
	for since, want := range map[time.Time][]string{now.Add(-time.Minute): {ios.BuildImage(), "iogrid-android:1"}, now: {"iogrid-android:1"}, now.Add(time.Minute): nil} {
		var images []string
		kinds, err := s.KindsOfBuilds(ctx, since)
		for _, one := range kinds {
			images = append(images, one.BuildImage())
		}
		slices.Sort(images)
		if err != nil || !slices.Equal(images, want) {
			t.Errorf("since %v: %v, %v; want %v", since, images, err, want)
		}
	}

	for _, m := range []Mac{
		{ProviderID: "says nothing", LastPollAt: now},
		{ProviderID: "nothing", LastPollAt: now, Platforms: []string{}},
		{ProviderID: "both", LastPollAt: now, Platforms: []string{PlatformIOS, PlatformAndroid}, MemoryMiB: 12288, SaysMemory: true},
		{ProviderID: "full", LastPollAt: now, SaysMemory: true},
	} {
		if err := s.SaveMac(ctx, &m); err != nil {
			t.Fatal(err)
		}
	}
	// A pod of the release before writes only the columns that it knows.
	if _, err := pool.Exec(ctx, `INSERT INTO build_macs (provider_id, last_poll_at) VALUES ('older pod', $1)`, now); err != nil {
		t.Fatal(err)
	}
	macs, err := s.Macs(ctx, now)
	if err != nil || len(macs) != 5 {
		t.Fatalf("%+v, %v", macs, err)
	}
	for _, m := range macs {
		want := map[string][2]bool{"says nothing": {true, false}, "nothing": {false, false}, "both": {true, true}, "full": {true, false}, "older pod": {true, false}}[m.ProviderID]
		if m.Takes(PlatformIOS) != want[0] || m.Takes(PlatformAndroid) != want[1] || (m.MemoryMiB == 12288) != (m.ProviderID == "both") {
			t.Errorf("%+v", m)
		}
		// Nothing said is not the same as no memory left: an iPhone order goes only to the first.
		if says := m.ProviderID == "both" || m.ProviderID == "full"; m.SaysMemory != says && m.ProviderID != "older pod" || m.MemoryMiB < 0 {
			t.Errorf("%+v", m)
		}
	}
}

// A computer asks for builds, and for programs with a question of its own. Each of them says only its half.
func TestPostgres_TwoAskOnOneComputer(t *testing.T) {
	pool, cleanup := newPostgresPool(t)
	defer cleanup()
	wipeAndMigrate(t, pool)
	ctx, now := context.Background(), time.Now().UTC().Truncate(time.Microsecond)
	for name, s := range map[string]Store{"postgres": NewPostgres(pool), "memory": NewInMemory()} {
		t.Run(name, func(t *testing.T) {
			// SetMacOS makes a row before anybody has asked, as the dispatch stream does.
			if err := s.SetMacOS(ctx, "mac-1", 26); err != nil {
				t.Fatal(err)
			}
			builds := Mac{ProviderID: "mac-1", Protocol: 2, MaxBuilds: 2, Images: []string{"an image"}, Trusted: true, OwnerUserID: "me", MemoryMiB: 8192, SaysMemory: true, LastPollAt: now}
			programs := Mac{ProviderID: "mac-1", Protocol: 2, Platforms: []string{PlatformProgram}, Trusted: true, OwnerUserID: "me", OffDone: -1, Country: "DE", Address: "a home",
				Program: Offer{Processor: "arm64", Guard: 1, AI: []string{"piper"}, OnlyEnds: true}, LastPollAt: now.Add(time.Second)}
			save := func(m Mac) {
				t.Helper()
				if err := s.SaveMac(ctx, &m); err != nil {
					t.Fatal(err)
				}
			}
			save(programs)
			only, err := s.Mac(ctx, "mac-1")
			if err != nil || only.Takes(PlatformIOS) || !only.Takes(PlatformProgram) || only.MacOS != 26 || only.Hears() {
				t.Errorf("%+v, %v", only, err)
			}
			if err := s.SwitchOff(ctx, "mac-1", "me", []string{PlatformIOS}); !errors.Is(err, ErrInvalidState) {
				t.Errorf("one that never asked for builds: %v", err)
			}
			for _, order := range [][]Mac{{builds}, {programs, builds}, {builds, programs}} {
				for _, m := range order {
					save(m)
				}
				m, err := s.Mac(ctx, "mac-1")
				if err != nil || !m.Takes(PlatformIOS) || !m.Takes(PlatformProgram) || m.Takes(PlatformAndroid) || m.MaxBuilds != 2 || !slices.Equal(m.Images, builds.Images) ||
					m.MemoryMiB != 8192 || !m.Hears() || !slices.Equal(m.Program.AI, []string{"piper"}) || m.Program.Guard != 1 || !m.Program.OnlyEnds || m.Country != "DE" || m.Address != "a home" || !m.LastPollAt.Equal(programs.LastPollAt) {
					t.Errorf("%+v, %v", m, err)
				}
			}
			// For one poll nobody says whose computer it is: whichever half asks, what was known stays.
			for _, m := range []Mac{builds, programs} {
				m.TrustUnknown, m.Trusted, m.OwnerUserID, m.Country = true, false, "", ""
				save(m)
				if m, err := s.Mac(ctx, "mac-1"); err != nil || !m.Trusted || m.OwnerUserID != "me" || m.Country != "DE" || m.TrustUnknown {
					t.Errorf("%+v, %v", m, err)
				}
			}
			// Only one of them still asks.
			macs, err := s.Macs(ctx, programs.LastPollAt)
			if err != nil || len(macs) != 1 || macs[0].Takes(PlatformIOS) || !macs[0].Takes(PlatformProgram) {
				t.Errorf("%+v, %v", macs, err)
			}
			builds.LastPollAt = now.Add(time.Minute)
			save(builds)
			if macs, err = s.Macs(ctx, builds.LastPollAt); err != nil || len(macs) != 1 || !macs[0].Takes(PlatformIOS) || macs[0].Takes(PlatformProgram) {
				t.Errorf("%+v, %v", macs, err)
			}
			if macs, err = s.Macs(ctx, builds.LastPollAt.Add(time.Second)); err != nil || len(macs) != 0 {
				t.Errorf("%+v, %v", macs, err)
			}
			// It is set up again. Whichever half the new program asks for first, it has nothing of the other one.
			for _, order := range [][2]Mac{{builds, programs}, {programs, builds}} {
				before, after := order[0], order[1]
				before.LastPollAt = now.Add(2 * time.Minute)
				save(before)
				after.LastPollAt, after.SetUpAt = now.Add(3*time.Minute), now.Add(2*time.Minute+time.Second)
				save(after)
				m, err := s.Mac(ctx, "mac-1")
				if err != nil || m.Takes(PlatformIOS) != (after.Part() == PartBuilds) || m.Takes(PlatformProgram) != (after.Part() == PartPrograms) || !m.SetUpAt.IsZero() {
					t.Errorf("after %s: %+v, %v", after.Part(), m, err)
				}
				// The other one of the new program comes, and then nothing goes any more.
				before.LastPollAt, before.SetUpAt = now.Add(3*time.Minute), after.SetUpAt
				save(before)
				save(after)
				if m, err := s.Mac(ctx, "mac-1"); err != nil || !m.Takes(PlatformIOS) || !m.Takes(PlatformProgram) {
					t.Errorf("both of the new one: %+v, %v", m, err)
				}
			}
		})
	}
	for name, s := range map[string]Store{"postgres": NewPostgres(pool), "memory": NewInMemory()} {
		t.Run("a computer that is taken out: "+name, func(t *testing.T) {
			testForgetPlace(t, s)
		})
	}
	// A pod of the release before has one question for everything, and does not write when it was for programs.
	if _, err := pool.Exec(ctx, `INSERT INTO build_macs (provider_id, platforms, processor, last_poll_at) VALUES ('older pod', '{program}', 'amd64', $1)`, now); err != nil {
		t.Fatal(err)
	}
	if m, err := NewPostgres(pool).Mac(ctx, "older pod"); err != nil || !m.Takes(PlatformProgram) || m.Takes(PlatformIOS) {
		t.Errorf("%+v, %v", m, err)
	}
}

func TestPostgres_SwitchOff(t *testing.T) {
	pool, cleanup := newPostgresPool(t)
	defer cleanup()
	wipeAndMigrate(t, pool)
	s, ctx := NewPostgres(pool), context.Background()
	if err := s.SetMacOS(ctx, "mac-1", 26); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Mac(ctx, "mac-1"); !errors.Is(err, ErrNotFound) {
		t.Errorf("%v before its first poll", err)
	}
	poll := func(done int64) Mac {
		t.Helper()
		before, err := s.Mac(ctx, "mac-1")
		if errors.Is(err, ErrNotFound) {
			before.OffDone = -1
		}
		m := Mac{ProviderID: "mac-1", OwnerUserID: "me", LastPollAt: time.Now().UTC().Truncate(time.Microsecond), OffDone: done, Renews: done == 1}
		if err := s.SaveMac(ctx, &m); err != nil {
			t.Fatal(err)
		}
		kept, err := s.Mac(ctx, "mac-1")
		if err != nil || kept.MacOS != 26 || kept.OffDone != m.OffDone || m.OffDone < max(done, before.OffDone) || kept.Renews != m.Renews || kept.OffOrder != m.OffOrder || !slices.Equal(kept.OffPlatforms, m.OffPlatforms) {
			t.Errorf("kept %+v, %v, want %+v", kept, err, m)
		}
		return m
	}
	want := func(m Mac, order int64, platforms ...string) {
		t.Helper()
		if got, off := m.Off(); got != order || !slices.Equal(off, platforms) {
			t.Errorf("%d %v, want %d %v", got, off, order, platforms)
		}
	}
	off := func(who string, platforms ...string) error { return s.SwitchOff(ctx, "mac-1", who, platforms) }
	want(poll(-1), 0)
	if err := off("me", PlatformIOS); !errors.Is(err, ErrInvalidState) {
		t.Errorf("a program that does not know it: %v", err)
	}
	want(poll(0), 0)
	if err := off("somebody", PlatformIOS); !errors.Is(err, ErrNotFound) {
		t.Errorf("somebody else: %v", err)
	}
	if err := errors.Join(off("me", PlatformIOS), off("me", PlatformIOS, PlatformAndroid)); err != nil {
		t.Fatal(err)
	}
	want(poll(0), 2, PlatformAndroid, PlatformIOS)
	want(poll(1), 2, PlatformAndroid, PlatformIOS)
	want(poll(2), 0)
	want(poll(0), 0) // new settings on the same Mac
	// The database was set back: the Mac has done more than it knows.
	want(poll(7), 0)
	if err := off("me", PlatformIOS); err != nil {
		t.Fatal(err)
	}
	want(poll(7), 8, PlatformIOS)
}

// TestPostgres_UpdateAttempt pins the SQL behind a build's transitions.
func TestPostgres_UpdateAttempt(t *testing.T) {
	pool, cleanup := newPostgresPool(t)
	defer cleanup()
	wipeAndMigrate(t, pool)
	s := NewPostgres(pool)
	ctx := context.Background()
	w := fullIOSWorkload()
	if err := s.CreateWorkload(ctx, w); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	first := &Assignment{ID: uuid.NewString(), WorkloadID: w.ID, ProviderID: "mac-1", CreatedAt: now, Deadline: now, LatestStatus: StatusDispatched}
	if err := s.UpdateAttempt(ctx, w.ID, "", func(w *Workload, a *Assignment) (*Assignment, error) {
		if a != nil || w.IOSBuild == nil {
			t.Errorf("got attempt %+v, spec %+v", a, w.IOSBuild)
		}
		w.Status = StatusDispatched
		return first, nil
	}); err != nil {
		t.Fatal(err)
	}
	if live, err := s.ListLiveBuilds(ctx); err != nil || len(live) != 1 || live[0].ID != w.ID {
		t.Fatalf("ListLiveBuilds = %+v, %v", live, err)
	}

	// An error leaves everything as it was.
	boom := errors.New("boom")
	if err := s.UpdateAttempt(ctx, w.ID, first.ID, func(w *Workload, a *Assignment) (*Assignment, error) {
		w.Status, a.LatestStatus = StatusFailed, StatusFailed
		return a, boom
	}); !errors.Is(err, boom) {
		t.Fatalf("err = %v, want boom", err)
	}
	if err := s.UpdateAttempt(ctx, w.ID, first.ID, func(w *Workload, a *Assignment) (*Assignment, error) {
		if w.Status != StatusDispatched || a.LatestStatus != StatusDispatched || !a.CreatedAt.Equal(now) {
			t.Errorf("not rolled back: %s / %+v", w.Status, a)
		}
		w.Status, w.StartedAt, w.FinishedAt = StatusFailed, now, now
		w.Result = &Result{TerminalStatus: "failed", ExitCode: -1, Note: "why", Abandoned: true,
			Failure: "machine", Measured: `{"xcode":"a\u0000b"}`} // JSONB does not take this as JSON
		a.LatestStatus, a.DeliveredAt, a.LastSeenAt = StatusFailed, now, now
		return a, nil
	}); err != nil {
		t.Fatal(err)
	}
	got, _ := s.GetWorkload(ctx, w.ID)
	a, _ := s.GetAssignment(ctx, first.ID)
	if got.Status != StatusFailed || !got.StartedAt.Equal(now) || !got.FinishedAt.Equal(now) ||
		got.Result == nil || !got.Result.Abandoned || got.Result.Note != "why" ||
		got.Result.Failure != "machine" || got.Result.Measured != `{"xcode":"a\u0000b"}` || got.Labels["build_id"] != "bld_f1afa5da" {
		t.Errorf("workload = %+v, result %+v", got, got.Result)
	}
	if a.LatestStatus != StatusFailed || !a.DeliveredAt.Equal(now) || !a.LastSeenAt.Equal(now) {
		t.Errorf("attempt = %+v", a)
	}
	if live, _ := s.ListLiveBuilds(ctx); len(live) != 0 {
		t.Errorf("ended build is still live")
	}
	if err := s.CancelWorkload(ctx, w.ID, "x"); !errors.Is(err, ErrInvalidState) {
		t.Errorf("cancel of an ended build: %v", err)
	}
	for _, ids := range [][2]string{{uuid.NewString(), ""}, {w.ID, uuid.NewString()}} {
		if err := s.UpdateAttempt(ctx, ids[0], ids[1], nil); !errors.Is(err, ErrNotFound) {
			t.Errorf("UpdateAttempt(%v) = %v, want ErrNotFound", ids, err)
		}
	}
}
