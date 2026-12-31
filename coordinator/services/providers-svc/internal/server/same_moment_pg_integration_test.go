//go:build integration

package server

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iogrid/iogrid/coordinator/services/providers-svc/internal/ca"
	pdb "github.com/iogrid/iogrid/coordinator/services/providers-svc/internal/db"
	"github.com/iogrid/iogrid/coordinator/services/providers-svc/internal/store"
)

// Two change the entry of a computer at the same moment: its program, or its owner who connects it again,
// and somebody else. Neither undoes what the other has done.
func TestAtTheSameMoment_Postgres(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	check(pdb.Apply(ctx, dsn))
	pool, err := pgxpool.New(ctx, dsn)
	check(err)
	t.Cleanup(pool.Close)
	authority, err := ca.NewInMemory()
	check(err)
	st := store.NewPostgres(pool)
	r := chi.NewRouter()
	MountGuarded(Deps{Store: st, CA: authority}, svcToken)(r)
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)

	// meanwhile lets act begin while change is on its way, and ends change only when act waits for it. What
	// act has read without waiting is old by then.
	meanwhile := func(id, change string, act func()) *store.Provider {
		t.Helper()
		tx, err := pool.Begin(ctx)
		check(err)
		defer tx.Rollback(ctx) //nolint:errcheck // committed below
		_, err = tx.Exec(ctx, change, id)
		check(err)
		done := make(chan struct{})
		go func() { defer close(done); act() }()
		for waits := false; !waits; time.Sleep(5 * time.Millisecond) {
			check(pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE $1 = ANY(pg_blocking_pids(pid)))`,
				int32(tx.Conn().PgConn().PID())).Scan(&waits))
		}
		check(tx.Commit(ctx))
		<-done
		p, err := st.GetProvider(ctx, id)
		check(err)
		return p
	}

	// Its program reports what it can do. Meanwhile ioGrid stops it, and what is known of its owner is erased.
	id, cred := pair(t, srv.URL, st, "mac")
	p := meanwhile(id, `UPDATE providers SET status = 'deactivated', display_name = '', public_ip = NULL WHERE id = $1`, func() {
		if code, body := call(t, http.MethodPost, srv.URL+"/api/v1/providers/"+id+"/capabilities", cred, `{"supported_types":["IOS_BUILD"],"ios_build_enabled":true}`); code != http.StatusOK {
			t.Errorf("the report: %d %s", code, body)
		}
	})
	if !p.Stopped() || p.DisplayName != "" || p.NetworkInfo.PublicIP != "" {
		t.Errorf("after the report: status %s, name %q, address %q", p.Status, p.DisplayName, p.NetworkInfo.PublicIP)
	}

	// Its owner connects it again. Meanwhile ioGrid stops it.
	owner := uuid.NewString()
	connects := func() (*store.Provider, error) {
		tok, err := st.IssuePairingToken(ctx, owner, "", time.Minute)
		check(err)
		p := &store.Provider{DisplayName: "mac", PublicKey: []byte("key-" + owner)}
		return p, st.Pair(ctx, tok, p)
	}
	mac, err := connects()
	check(err)
	var again error
	p = meanwhile(mac.ID, `UPDATE providers SET status = 'deactivated' WHERE id = $1`, func() { _, again = connects() })
	if !p.Stopped() || !errors.Is(again, store.ErrBlocked) {
		t.Errorf("connected again: status %s, %v; want it to be refused", p.Status, again)
	}
}
