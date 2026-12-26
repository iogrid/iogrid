//go:build integration

package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	billingv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/billing/v1"
	commonv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/common/v1"
	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/ledger"
	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/store"
	shareddb "github.com/iogrid/iogrid/coordinator/shared/db"
)

// From the credit of a customer to what the owner of the Mac reads: over HTTP as
// gateway-bff asks, and over the older call for one Mac.
func TestWhatAnOwnerIsTold(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL is not set")
	}
	if err := shareddb.MigrateUpFS(t.Context(), dsn, store.Migrations, "migrations"); err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	d := &CreditDeps{ServiceToken: "token", Ledger: ledger.New(pool, ledger.Limits{
		MinutesPerDay: 10_000, OpenBuilds: 100, BuildsPerHour: 1000, WorkspaceOpenBuilds: 100,
		GrantMax: 1000 * ledger.Grid, GrantsPerDay: 1_000_000 * ledger.Grid,
	})}
	call := func(status int, method, path, body string) map[string]any {
		t.Helper()
		w := asService(d, method, path, body)
		var got map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != status {
			t.Fatalf("%s %s: %d %s, want %d", method, path, w.Code, w.Body, status)
		}
		return got
	}

	ws, owner, mac := uuid.NewString(), uuid.NewString(), uuid.NewString()
	hold := func(build string) string { return "/v1/credit/holds/" + build }
	run := func(build, minutes, orderedBy string) string {
		build = hold(build)
		call(200, "POST", build, `{"workspace_id":"`+ws+`","api_key":"ci","timeout_secs":3600}`)
		body := `{"workspace_id":"` + ws + `","started_at":"2026-12-24T10:00:00Z","finished_at":"2026-12-24T10:` + minutes +
			`:00Z","provider_id":"` + mac + `","owner_user_id":"` + owner + `","ordered_by":"` + orderedBy + `"}`
		call(200, "POST", build+"/close", body)
		return body
	}
	newBuild := func() string { return strings.ReplaceAll(uuid.NewString(), "-", "") }
	mine := "/v1/earnings/" + owner
	call(200, "POST", "/v1/credit/grants", `{"id":"`+uuid.NewString()+`","workspace_id":"`+ws+`","amount":"900000000000","by":"op","reason":"x"}`)

	empty := call(200, "GET", mine, "")
	if fmt.Sprint(empty["earned"], empty["payouts"], empty["stopped"]) != "map[amount:0 builds:0] [] false" {
		t.Errorf("before the first build: %v", empty)
	}

	first, second, own := newBuild(), newBuild(), newBuild()
	body := run(first, "10", uuid.NewString()) // 5 GRID, of which 4.25 are his
	run(second, "20", uuid.NewString())        // 8.5 GRID
	run(own, "30", owner)
	call(409, "POST", hold(first)+"/close", strings.Replace(body, owner, uuid.NewString(), 1)) // another owner

	got := call(200, "GET", mine, "")
	for field, want := range map[string]string{
		"network": "devnet", "share": "85", "stopped": "false", "paying_out": "<nil>",
		"earned": "map[amount:12750000000 builds:2]", "payable": "map[amount:12750000000 builds:2]",
		"waiting": "map[amount:0 builds:0]", "held": "map[amount:0 builds:0]", "in_payout": "map[amount:0 builds:0]", "paid": "map[amount:0 builds:0]",
	} {
		if fmt.Sprint(got[field]) != want {
			t.Errorf("%s: %v, want %s", field, got[field], want)
		}
	}

	// The page says how it is paid out, once it is.
	open := &CreditDeps{ServiceToken: "token", Ledger: ledger.New(pool, ledger.Limits{Payouts: true, PayoutMin: ledger.Grid, PayoutEvery: 10 * time.Minute})}
	if body := asService(open, "GET", mine, "").Body.String(); !strings.Contains(body, `"paying_out":{"from":"1000000000","every_seconds":600}`) {
		t.Errorf("paid from 1 GRID on, every ten minutes: %s", body)
	}

	// The builds behind a figure, and nothing that names the customer.
	for query, want := range map[string]string{"": own + " " + second + " " + first, "?state=payable": second + " " + first,
		"?state=own": own, "?state=paid": "", "?before=" + second: first, "?payout=" + uuid.NewString(): ""} {
		page := call(200, "GET", mine+"/builds"+query, "")
		var ids []string
		for _, b := range page["builds"].([]any) {
			build := b.(map[string]any)
			ids = append(ids, build["build_id"].(string))
			if strings.Contains(fmt.Sprint(build), ws) {
				t.Errorf("a build names the customer: %v", build)
			}
			if build["phone"] != false {
				t.Errorf("a build of an app is no phone: %v", build)
			}
		}
		if strings.Join(ids, " ") != want || page["more"] != false {
			t.Errorf("builds%s: %v, want %q", query, page, want)
		}
	}
	for _, bad := range []string{"/v1/earnings/x", "/v1/earnings/" + uuid.Nil.String(), mine + "/builds?payout=x",
		mine + "/builds?state=x", mine + "/builds?state=%00", mine + "/builds?before=%27"} {
		call(400, "GET", bad, "")
	}

	call(200, "POST", mine+"/stop", `{"stopped":true,"by":"op","reason":"x"}`)
	if got := call(200, "GET", mine, ""); got["stopped"] != true || fmt.Sprint(got["held"]) != "map[amount:12750000000 builds:2]" {
		t.Errorf("a stopped owner: %v", got)
	}
	call(200, "POST", mine+"/stop", `{"stopped":false,"by":"op","reason":"x"}`)

	// A payout of the first build, as the daily run writes it, then its transfer.
	payout := uuid.NewString()
	if _, err := pool.Exec(t.Context(), `
		WITH p AS (INSERT INTO owner_payout (id, owner_user_id, day, wallet, amount, network)
			VALUES ($1, $2, '2000-01-01', 'his wallet', 4250000000, 'devnet') RETURNING id, amount)
		INSERT INTO owner_payout_item (payout_id, build_id, amount) SELECT id, $3, amount FROM p`, payout, owner, first); err != nil {
		t.Fatal(err)
	}
	if got := call(409, "POST", hold(first)+"/refund", `{"by":"op","reason":"x"}`); got["code"] != "already_paid_out" {
		t.Errorf("a refund after the payout: %v", got)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE owner_payout SET paid_at = now(), signature = 'the transfer '||id WHERE id = $1`, payout); err != nil {
		t.Fatal(err)
	}
	got = call(200, "GET", mine, "")
	if fmt.Sprint(got["paid"], got["payable"]) != "map[amount:4250000000 builds:1] map[amount:8500000000 builds:1]" {
		t.Errorf("after the payout: %v", got)
	}
	if p := got["payouts"].([]any)[0].(map[string]any); p["wallet"] != "his wallet" || p["amount"] != "4250000000" ||
		p["builds"] != 1.0 || p["signature"] != "the transfer "+payout || p["paid_at"] == nil || p["returned_at"] != nil {
		t.Errorf("the payout: %v", p)
	}
	if page := call(200, "GET", mine+"/builds?payout="+payout, ""); len(page["builds"].([]any)) != 1 {
		t.Errorf("the builds of the payout: %v", page)
	}

	// A phone is one line that grows while it runs, also when its first part is paid already.
	phone, his, its, customer := newBuild(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	call(200, "POST", hold(phone), `{"workspace_id":"`+ws+`","api_key":"ci","timeout_secs":600,"renewable":true}`)
	uses := func(slice, minutes, used string) {
		call(200, "POST", hold(phone)+"/extend", `{"workspace_id":"`+ws+`","slice":`+slice+`,"minutes":`+minutes+`,"used_minutes":`+used+
			`,"provider_id":"`+its+`","owner_user_id":"`+his+`","ordered_by":"`+customer+`"}`)
	}
	line := func(want string) {
		t.Helper()
		page := call(200, "GET", "/v1/earnings/"+his+"/builds", "")
		var lines []string
		for _, b := range page["builds"].([]any) {
			b := b.(map[string]any)
			if b["phone"] != true {
				t.Errorf("a hold that grows is a phone: %v", b)
			}
			lines = append(lines, fmt.Sprintf("%v %v %v %v %v %v", b["build_id"] == phone, b["minutes"], b["amount"], b["paid"], b["state"], b["running"]))
			if fmt.Sprintf("%.0f", b["minutes"].(float64)*500_000_000) != b["charged"] || b["from"] == nil || b["to"] == nil {
				t.Errorf("half a GRID for each minute, from when to when: %v", b)
			}
		}
		if fmt.Sprint(lines) != "["+want+"]" {
			t.Errorf("the phone is %v, want %s", lines, want)
		}
	}
	uses("1", "20", "10")
	line("true 10 4250000000 0 payable true")
	paid := uuid.NewString()
	if _, err := pool.Exec(t.Context(), `
		WITH p AS (INSERT INTO owner_payout (id, owner_user_id, day, wallet, amount, network)
			VALUES ($1, $2, '2000-01-01', 'his wallet', 4250000000, 'devnet') RETURNING id, amount)
		INSERT INTO owner_payout_item (payout_id, build_id, part, amount) SELECT id, $3, 1, amount FROM p`, paid, his, phone); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE owner_payout SET paid_at = now(), signature = 'the transfer '||id WHERE id = $1`, paid); err != nil {
		t.Fatal(err)
	}
	line("true 10 4250000000 4250000000 paid true")
	uses("2", "30", "20")
	line("true 20 8500000000 4250000000 several true")
	if b := call(200, "GET", "/v1/earnings/"+his+"/builds", "")["builds"].([]any)[0].(map[string]any); b["payable"] != "4250000000" ||
		b["waiting"] != "0" || b["in_payout"] != "0" || b["waits_until"] != nil {
		t.Errorf("the second slice goes into the next payout: %v", b)
	}
	call(200, "POST", hold(phone)+"/close", `{"workspace_id":"`+ws+`","started_at":"2026-12-24T10:00:00Z","finished_at":"2026-12-24T10:25:00Z","provider_id":"`+
		its+`","owner_user_id":"`+his+`","ordered_by":"`+customer+`"}`)
	line("true 25 10625000000 4250000000 several false")
	if back := call(200, "POST", hold(phone)+"/refund", `{"by":"op","reason":"x"}`); back["charged"] != "12500000000" || back["refunded_amount"] != "7500000000" {
		t.Errorf("what was not paid out comes back: %v", back)
	}
	line("true 10 4250000000 4250000000 paid false")

	refunded := newBuild()
	run(refunded, "10", uuid.NewString())
	call(200, "POST", hold(refunded)+"/refund", `{"by":"op","reason":"x"}`)

	// What the older call for one Mac counted before: usage in cents, and builds of the trial.
	for _, sql := range []string{
		`INSERT INTO usage_event (workspace_id, provider_id, workload_id, workload_type, quantity, cost_cents, recorded_at)
		 VALUES (gen_random_uuid(), $1, gen_random_uuid(), 'IOS_BUILD', 600, 50, now())`,
		`INSERT INTO grid_build_settlement (id, build_id, attempt_id, customer_wallet, provider_id, provider_wallet,
			escrowed_atomic, consumed_atomic, refund_atomic, provider_share, iogrid_share, tx_signature, settled_at)
		 VALUES (gen_random_uuid(), gen_random_uuid(), gen_random_uuid(), 'a', $1, 'b', 1000000000, 1000000000, 0, 850000000, 150000000, 'old', now())`,
	} {
		if _, err := pool.Exec(t.Context(), sql, mac); err != nil {
			t.Fatal(err)
		}
	}
	resp, err := NewEarningsHandler(store.New(pool)).GetEarningsSummary(t.Context(),
		connect.NewRequest(&billingv1.GetEarningsSummaryRequest{ProviderId: &commonv1.UUID{Value: mac}}))
	if err != nil {
		t.Fatal(err)
	}
	s := resp.Msg.GetSummary()
	for name, c := range map[string]struct {
		got  *commonv1.Money
		want int64
	}{
		"earned": {s.GetTotalEarned(), 12_750_000}, "30 days": {s.GetLast_30D(), 12_750_000}, "7 days": {s.GetLast_7D(), 12_750_000},
		"paid": {s.GetSettledGrid(), 4_250_000}, "not paid": {s.GetPendingPayout(), 8_500_000},
	} {
		if c.got.GetMicros() != c.want || c.got.GetCurrency() != "GRID" {
			t.Errorf("the Mac, %s: %v, want %d", name, c.got, c.want)
		}
	}
	if s.GetSettledBuilds() != 1 {
		t.Errorf("the Mac: %d builds are paid, want 1", s.GetSettledBuilds())
	}

	pool.Close()
	if w := asService(d, "GET", mine, ""); w.Code != http.StatusServiceUnavailable {
		t.Errorf("without a database: %d %s", w.Code, w.Body)
	}
}
