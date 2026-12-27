//go:build integration

package store

import "testing"

func TestPostgres_CloseWorkspace(t *testing.T) {
	pool, cleanup := newPostgresPool(t)
	defer cleanup()
	wipeAndMigrate(t, pool)
	testCloseWorkspace(t, NewPostgres(pool))
}

func TestPostgres_EndPerson(t *testing.T) {
	pool, cleanup := newPostgresPool(t)
	defer cleanup()
	wipeAndMigrate(t, pool)
	testEndPerson(t, NewPostgres(pool))
}

// There is a workload for every connection through the proxy: many more than one step takes, and many
// of the same instant.
func TestPostgres_CloseWorkspace_ManyConnections(t *testing.T) {
	pool, cleanup := newPostgresPool(t)
	defer cleanup()
	wipeAndMigrate(t, pool)
	if _, err := pool.Exec(t.Context(), `
		INSERT INTO workloads (id, workspace_id, submitted_by_user_id, type, priority, status, submitted_at, labels, bandwidth_spec)
		SELECT gen_random_uuid(), CASE WHEN n % 7 = 0 THEN 'theirs' ELSE 'mine' END, '', 'bandwidth', 'normal', 'dispatched',
			now() - (n / 4000) * interval '1 hour', '{"sticky_provider_hint": "ada"}', '{"TargetURL": "tcp://ada.example:443", "MaxSpendMicros": 7}'
		FROM generate_series(1, 14000) AS n`); err != nil {
		t.Fatal(err)
	}
	if err := NewPostgres(pool).(Closer).CloseWorkspace(t.Context(), "mine"); err != nil {
		t.Fatal(err)
	}
	var mine, others int
	if err := pool.QueryRow(t.Context(), `
		SELECT count(*) FILTER (WHERE workspace_id = 'mine' AND status = 'cancelled' AND labels = '{}'
				AND bandwidth_spec = '{"MaxSpendMicros": 7}' AND finished_at IS NOT NULL),
			count(*) FILTER (WHERE workspace_id = 'theirs' AND status = 'dispatched' AND labels::text LIKE '%ada%'
				AND bandwidth_spec::text LIKE '%ada%' AND finished_at IS NULL)
		FROM workloads`).Scan(&mine, &others); err != nil {
		t.Fatal(err)
	}
	if mine != 12000 || others != 2000 {
		t.Errorf("%d connections of the workspace are over and emptied, want 12000; %d of another one go on, want 2000", mine, others)
	}
}
