//go:build integration

package store

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/shared/kept"
)

// Orders that arrive while a workspace is closed: each is there when Close returns, for its caller
// to end, or it is refused. None comes later, and no key of an order stays.
func TestClose_WhileOrdersArrive(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	s := NewPostgres(testPool(t), nil)
	if err := s.EnsureSchema(ctx); err != nil {
		t.Fatal(err)
	}
	name := fmt.Sprintf("closing-%d", time.Now().UnixNano())
	order := func(workspace string, n int) error {
		return s.Create(ctx, &builds.Build{ID: fmt.Sprintf("%s-%d", workspace, n), WorkspaceID: workspace,
			Job: builds.Job{Order: &builds.Order{Key: fmt.Sprint(n), Fingerprint: []byte("f")}}}, 1000)
	}
	count := func(table, workspace string) (n int) {
		t.Helper()
		if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM `+table+` WHERE workspace_id = $1`, workspace).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	var all sync.WaitGroup
	var taken atomic.Int64
	for n := range 40 {
		all.Go(func() {
			switch err := order(name, n); {
			case err == nil:
				taken.Add(1)
			case !errors.Is(err, builds.ErrWorkspaceClosed):
				t.Error(err)
			}
		})
	}
	if err := errors.Join(order(name+"-other", 0), s.Close(ctx, name)); err != nil {
		t.Fatal(err)
	}
	there := count("build_gateway_builds", name)
	all.Wait()
	if after := count("build_gateway_builds", name); after != there || int64(after) != taken.Load() {
		t.Errorf("%d orders were there when the workspace was closed, %d are there now, %d were taken", there, after, taken.Load())
	}
	if err := errors.Join(s.Close(ctx, name), order(name+"-other", 1)); err != nil {
		t.Error(err)
	}
	if n := count("build_gateway_orders", name); n != 0 {
		t.Errorf("%d keys of orders stay", n)
	}
	if n := count("build_gateway_orders", name+"-other"); n != 2 {
		t.Errorf("somebody else has %d keys of orders, want 2", n)
	}
	if err := order(name, 41); !errors.Is(err, builds.ErrWorkspaceClosed) {
		t.Errorf("an order afterwards: %v", err)
	}
	// A key that is a setting may write the same workspace in capitals.
	capitals := strings.ToUpper(name)
	if err := order(capitals, 42); !errors.Is(err, builds.ErrWorkspaceClosed) {
		t.Errorf("an order afterwards, in capitals: %v", err)
	}
	if over, err := s.Closed(ctx, capitals); !over || err != nil {
		t.Errorf("it is closed in capitals: %t, %v", over, err)
	}
	if err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error { return KeepOpen(ctx, tx, capitals) }); !errors.Is(err, builds.ErrWorkspaceClosed) {
		t.Errorf("something that begins there in capitals: %v", err)
	}
	// What begins there holds the same lock, or Close would not wait for it.
	if err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := KeepOpen(ctx, tx, strings.ToUpper(name+"-other")); err != nil {
			return err
		}
		var free bool
		err := s.pool.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock(hashtextextended('build-open:' || $1::text, 0))`, name+"-other").Scan(&free)
		if err == nil && free {
			t.Error("a workspace is closed beside something that begins there in capitals")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(ctx, strings.ToUpper(name+"-other")); err != nil {
		t.Fatal(err)
	}
	if err := order(name+"-other", 2); !errors.Is(err, builds.ErrWorkspaceClosed) {
		t.Errorf("an order in a workspace that was closed in capitals: %v", err)
	}
}

// What a person has ordered and what is not over yet, in whatever workspace. The machine of a phone is
// not among it.
func TestListLiveOf(t *testing.T) {
	s := NewPostgres(testPool(t), nil)
	if err := s.EnsureSchema(t.Context()); err != nil {
		t.Fatal(err)
	}
	she := fmt.Sprintf("she-%d", time.Now().UnixNano())
	memory := NewInMemory(nil)
	for n, b := range []builds.Build{
		{SubmittedByUserID: she, Status: builds.StatusRunning},
		{SubmittedByUserID: she, Status: builds.StatusQueued},
		{SubmittedByUserID: she, Status: builds.StatusSucceeded},
		{SubmittedByUserID: she, Status: builds.StatusRunning, Job: builds.Job{DemoID: "a-phone"}},
		{SubmittedByUserID: "another", Status: builds.StatusRunning},
	} {
		b.ID, b.WorkspaceID = fmt.Sprintf("%s-%d", she, n), fmt.Sprintf("ws-%s-%d", she, n)
		if err := errors.Join(s.Create(t.Context(), &b, 1000), memory.Create(t.Context(), &b, 1000)); err != nil {
			t.Fatal(err)
		}
	}
	for name, st := range map[string]builds.Store{"PostgreSQL": s, "memory": memory} {
		live, err := st.ListLiveOf(t.Context(), she)
		var ids []string
		for _, b := range live {
			ids = append(ids, b.ID)
		}
		slices.Sort(ids)
		if want := []string{she + "-0", she + "-1"}; err != nil || !slices.Equal(ids, want) {
			t.Errorf("%s: %q, %v, want %q", name, ids, err, want)
		}
	}
}

// Two people of a workspace have ordered a build. The file of the one has both, and says who has ordered only where it
// was her.
func TestTheFileOfAPersonNamesNobodyElse(t *testing.T) {
	s := NewPostgres(testPool(t), nil)
	if err := s.EnsureSchema(t.Context()); err != nil {
		t.Fatal(err)
	}
	she, another, workspace := uuid.New(), uuid.New(), uuid.New()
	for _, by := range []uuid.UUID{she, another} {
		b := &builds.Build{ID: "of-" + by.String()[:8], WorkspaceID: workspace.String(), SubmittedByUserID: by.String()}
		if err := s.Create(t.Context(), b, 1000); err != nil {
			t.Fatal(err)
		}
	}
	parts, err := kept.Read(t.Context(), s.pool, Kept[:1], kept.Person{ID: she, Workspaces: []uuid.UUID{workspace}})
	if err != nil || len(parts) != 1 || parts[0].Of != 2 {
		t.Fatalf("%+v, %v", parts, err)
	}
	file := string(parts[0].Rows[0]) + string(parts[0].Rows[1])
	if !strings.Contains(file, she.String()) || strings.Contains(file, another.String()) || !strings.Contains(file, "of-"+another.String()[:8]) {
		t.Errorf("the file has %s", file)
	}
}
