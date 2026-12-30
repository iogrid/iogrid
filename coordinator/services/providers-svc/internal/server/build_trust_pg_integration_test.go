//go:build integration

package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iogrid/iogrid/coordinator/services/providers-svc/internal/ca"
	pdb "github.com/iogrid/iogrid/coordinator/services/providers-svc/internal/db"
	"github.com/iogrid/iogrid/coordinator/services/providers-svc/internal/store"
)

// The mark on a real Postgres: kept over a restart, bound to the key of the Mac,
// with its audit entry, and untouched by a pod of the previous release.
func TestBuildTrust_Postgres(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL is not set")
	}
	ctx := context.Background()
	if err := pdb.Apply(ctx, dsn); err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	authority, err := ca.NewInMemory()
	if err != nil {
		t.Fatal(err)
	}
	st := store.NewPostgres(pool)
	r := chi.NewRouter()
	MountGuarded(Deps{Store: st, CA: authority}, svcToken)(r)
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)

	p := &store.Provider{OwnerUserID: uuid.NewString(), DisplayName: "mac", PublicKey: []byte("key-1"), NetworkInfo: store.NetworkInfo{CountryCode: "DE"}}
	if err := st.CreateProvider(ctx, p); err != nil {
		t.Fatal(err)
	}
	admin := uuid.NewString()
	url := srv.URL + "/internal/v1/providers/" + p.ID + "/build-trust"
	want := func(when, part string) {
		t.Helper()
		if code, body := call(t, http.MethodGet, url, svcToken, ""); code != http.StatusOK ||
			!strings.Contains(body, part) || !strings.Contains(body, p.OwnerUserID) {
			t.Fatalf("%s: %d %s, want %s", when, code, body, part)
		}
	}
	mark := func(trusted string) {
		t.Helper()
		if code, body := call(t, http.MethodPut, url, svcToken,
			`{"trusted":`+trusted+`,"by":"`+admin+`","reason":"agreed"}`); code != http.StatusOK || !strings.Contains(body, `"trusted":`+trusted) {
			t.Fatalf("mark %s: %d %s", trusted, code, body)
		}
	}
	want("paired", `"trusted":false`)
	want("paired", `"earns":false`)
	want("paired", `"country":"DE"`)
	mark("true")
	want("marked", `"trusted_by":"`+admin+`"`)
	want("marked", `"earns":true`)
	st = store.NewPostgres(pool)
	got, err := st.GetProvider(ctx, p.ID)
	if err != nil || !got.Trusted() || time.Since(got.BuildTrust.At).Abs() > time.Minute {
		t.Fatalf("after a restart: %+v, %v", got, err)
	}
	audit, _, err := st.ListAuditEvents(ctx, p.ID, store.AuditQuery{})
	if err != nil || len(audit) != 1 || audit[0].Metadata["by"] != admin || audit[0].Metadata["reason"] != "agreed" {
		t.Fatalf("audit = %+v, %v", audit, err)
	}

	got.DisplayName = "renamed"
	if err := st.UpdateProvider(ctx, got); err != nil {
		t.Fatal(err)
	}
	want("after an update", `"trusted":true`)
	if _, err := pool.Exec(ctx, `UPDATE providers SET public_key = 'key-2' WHERE id = $1`, p.ID); err != nil {
		t.Fatal(err)
	}
	want("another key in the same row", `"trusted":false`)
	mark("true")
	mark("false")
	want("the mark was taken", `"trusted":false`)
	want("the mark was taken", `"earns":false`)
	if err := st.DeactivateProvider(ctx, p.ID, "test"); err != nil {
		t.Fatal(err)
	}
	if code, body := call(t, http.MethodPut, url, svcToken, `{"trusted":true,"by":"`+admin+`","reason":"x"}`); code != http.StatusConflict {
		t.Fatalf("marking a deactivated one: %d %s", code, body)
	}
}
