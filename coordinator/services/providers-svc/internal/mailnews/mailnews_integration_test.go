//go:build integration

package mailnews

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	pdb "github.com/iogrid/iogrid/coordinator/services/providers-svc/internal/db"
	"github.com/iogrid/iogrid/coordinator/shared/news"
)

// DATABASE_URL must name a throwaway database.
func TestLooks(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL is not set")
	}
	pool, err := pgxpool.New(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	sql := func(q string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(t.Context(), q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	sql(`DROP SCHEMA public CASCADE; CREATE SCHEMA public`)
	if err := pdb.Apply(t.Context(), dsn); err != nil {
		t.Fatal(err)
	}
	owner := uuid.New()
	called := map[string]string{} // each computer, as the test calls it
	computer := func(name, silentFor, set string) uuid.UUID {
		t.Helper()
		id := uuid.New()
		sql(`INSERT INTO providers (id, owner_user_id, display_name, last_seen_at, build_trusted_at) VALUES ($1, $2, $3, now() - $4::text::interval, now())`, id, owner, "Büro "+name, silentFor)
		called[id.String()] = name
		if set != "" {
			sql(`UPDATE providers SET `+set+` WHERE id = $1`, id)
		}
		return id
	}
	check := func(id uuid.UUID, answer bool, ago string) {
		t.Helper()
		sql(`INSERT INTO build_checks (provider_id, asked_by, terms_version, answered_at, answer) VALUES ($1, $2, '1', now() - $3::text::interval, $4)`, id, owner, ago, answer)
	}
	names := func(l news.Look) (got []string) {
		t.Helper()
		events, err := l(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		seen := map[string]bool{}
		for _, e := range events {
			if e.User != owner || e.About == "" || e.Name == "" || e.At.IsZero() || seen[e.Name] {
				t.Errorf("%+v", e)
			}
			seen[e.Name] = true
			if told, err := json.Marshal(e); err != nil || strings.Contains(string(told), "Büro") {
				t.Errorf("%s has the name of a computer: %v", told, err)
			}
			got = append(got, called[e.About])
		}
		slices.Sort(got)
		return got
	}
	is := func(what string, l news.Look, want ...string) {
		t.Helper()
		if got := names(l); !slices.Equal(got, want) {
			t.Errorf("%s: %q, want %q", what, got, want)
		}
	}

	twice := computer("checked twice", "1 minute", "")
	check(twice, true, "5 hours")
	check(twice, true, "1 hour")
	check(computer("long ago", "1 minute", ""), true, "2 days")
	check(computer("a no", "1 minute", ""), false, "1 hour")
	check(computer("taken back", "1 minute", "build_trusted_at = NULL"), true, "1 hour")
	check(computer("stopped", "1 minute", "status = 'suspended'"), true, "1 hour")
	is("ready", ready(pool), "checked twice")

	for _, name := range []string{"up 1", "up 2", "up 3"} {
		computer(name, "1 minute", "")
	}
	computer("a nap", "40 minutes", "")
	computer("silent", "70 minutes", "")
	computer("silent for days", "3 days", "")
	computer("paused", "70 minutes", "paused_at = now()")
	computer("stopped by hand", "70 minutes", "public_key = 'its key'")
	sql(`INSERT INTO held_computers (public_key, held_at, held_by, reason) VALUES ('its key', now(), gen_random_uuid(), 'too slow')`)
	computer("removed", "70 minutes", "removed_at = now()")
	computer("not looked at", "70 minutes", "build_trusted_at = NULL")
	is("silent", silent(pool), "silent")

	// All at once: then it is we that hear nothing.
	sql(`UPDATE providers SET last_seen_at = now() - interval '70 minutes' WHERE display_name <> 'Büro up 1'`)
	is("our own fault", silent(pool))
}
