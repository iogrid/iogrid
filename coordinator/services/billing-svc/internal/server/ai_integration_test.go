//go:build integration

package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/ledger"
	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/store"
	shareddb "github.com/iogrid/iogrid/coordinator/shared/db"
)

// What the door for AI sends: as it always did, and with the two fields of a pass.
func TestACallForAIOnTheWire(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL is not set")
	}
	if err := shareddb.MigrateUpFS(t.Context(), dsn, store.Migrations, "migrations"); err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.New(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	d := &CreditDeps{ServiceToken: "token", Ledger: ledger.New(pool, ledger.Limits{AIPerDay: 100 * ledger.Grid, GrantMax: 100 * ledger.Grid, GrantsPerDay: 100_000 * ledger.Grid})}
	ws := uuid.New()
	if err := d.Ledger.Grant(t.Context(), uuid.New(), ws, ledger.Grid, "op", "trial"); err != nil { // 1000 units
		t.Fatal(err)
	}
	for _, c := range []struct {
		name, more string
		status     int
		lost       time.Duration
		says       map[string]any
	}{
		{"as before", `"units":30`, http.StatusOK, 30 * time.Minute, map[string]any{"free": false}},
		{"a pass", `"units":700,"leave_units":270,"hold_minutes":360`, http.StatusOK, 6 * time.Hour, map[string]any{"free": false}},
		{"too much beside what it leaves", `"units":300,"leave_units":280`, http.StatusTooManyRequests, 0,
			map[string]any{"code": "try_again_later", "reason": "credit", "needed": "300000000", "available": "270000000"}},
		{"held too long", `"units":1,"hold_minutes":361`, http.StatusBadRequest, 0, map[string]any{"code": "bad_request"}},
		{"held too short", `"units":1,"hold_minutes":29`, http.StatusBadRequest, 0, map[string]any{"code": "bad_request"}},
		{"leaves less than nothing", `"units":1,"leave_units":-1`, http.StatusBadRequest, 0, map[string]any{"code": "bad_request"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			id := strings.ReplaceAll(uuid.NewString(), "-", "")
			w := asService(d, "POST", "/v1/credit/ai/"+id, fmt.Sprintf(`{"workspace_id":"%s","api_key":"ci","run_id":"%s","provider_id":"%s","owner_user_id":"%s",%s}`,
				ws, strings.Repeat("a", 32), aWorkspace, aWorkspace, c.more))
			var got map[string]any
			if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != c.status {
				t.Fatalf("%d %s, want %d", w.Code, w.Body, c.status)
			}
			for field, want := range c.says {
				if got[field] != want {
					t.Errorf("%s is %v, want %v", field, got[field], want)
				}
			}
			var lost time.Duration
			if err := pool.QueryRow(t.Context(), `SELECT coalesce((SELECT lost_after FROM ai_call WHERE call_id = $1), interval '0')`, id).Scan(&lost); err != nil || lost != c.lost {
				t.Errorf("it is given up after %v (%v), want %v", lost, err, c.lost)
			}
		})
	}
}
