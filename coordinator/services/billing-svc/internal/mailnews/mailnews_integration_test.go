//go:build integration

package mailnews

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	_ "github.com/jackc/pgx/v5/stdlib" // the driver of db.MigrateUpFS

	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/db"
	"github.com/iogrid/iogrid/coordinator/shared/news"
)

// The looks read the tables as billing-svc fills them. Their keys to other tables are left out here.
//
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
	if err := db.MigrateUpFS(t.Context(), dsn, store.Migrations, "migrations"); err != nil {
		t.Fatal(err)
	}
	sql(`CREATE TABLE a (LIKE earning INCLUDING DEFAULTS INCLUDING GENERATED); DROP TABLE earning CASCADE; ALTER TABLE a RENAME TO earning`)
	sql(`CREATE TABLE b (LIKE ping_money INCLUDING ALL); DROP TABLE ping_money CASCADE; ALTER TABLE b RENAME TO ping_money`)
	sql(`CREATE TABLE c (LIKE topup INCLUDING ALL); DROP TABLE topup CASCADE; ALTER TABLE c RENAME TO topup`)

	ann, bob, eve, own := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	earns := func(owner, by uuid.UUID, charged int64, ago string) {
		t.Helper()
		sql(`INSERT INTO earning (build_id, workspace_id, provider_id, owner_user_id, ordered_by, charged, share, network, closed_at, payable_from, minutes)
			VALUES (gen_random_uuid()::text, gen_random_uuid(), gen_random_uuid(), $1, $2, $3, 85, 'devnet', now() - $4::text::interval, now(), 1)`, owner, by, charged, ago)
	}
	earns(ann, eve, 5_000_000_000, "3 minutes") // 85 percent of it are hers
	earns(ann, eve, 5_000_000, "2 minutes")
	earns(bob, eve, 5_000_000_000, "2 minutes") // not his first
	earns(bob, eve, 5_000_000_000, "3 days")
	earns(eve, ann, 1_000_000, "2 minutes") // almost nothing so far
	earns(own, own, 5_000_000_000, "2 minutes")

	// Ann is in a team, and buys for it. It is not hers.
	team := uuid.New()
	order := func(workspace uuid.UUID, who string) *uuid.UUID {
		t.Helper()
		id := uuid.New()
		sql(`INSERT INTO topup (id, workspace_id, shop, units, unit_amount, currency, unit_price, who, request) VALUES ($1, $2, 1, 100, 1, 'USD', 8, $3, '')`,
			id, workspace, who)
		return &id
	}
	hers := order(team, ann.String())
	minutes := 0 // every payment is a minute younger than the one before it
	pays := func(id string, topup *uuid.UUID, credit int64, state, took, ago, more string) {
		t.Helper()
		minutes++
		sql(`INSERT INTO ping_money (id, shop, receipt, payment_id, reference, topup_id, buyer, token, decimals, amount, quantity, outside, payer_check, received_at, changed_at, state, workspace_id, done_at, credit)
			SELECT $1, 1, true, 'p', 'r', $7, $1, 'USD', 2, 100, 1, 'x', 'clear', done - $3::text::interval, now(), $2,
			       CASE WHEN $2 = 'booked' THEN $5::uuid END, CASE WHEN $2 = 'booked' THEN done END, $6
			  FROM (SELECT now() - $4::text::interval - interval '1 hour' + make_interval(mins => $8) AS done) d`, id, state, took, ago, team, credit, topup, minutes)
		if more != "" {
			sql(`UPDATE ping_money SET `+more+` WHERE id = $1`, id)
		}
	}
	const much = 100_000_000_000
	pays("slow", hers, much, "booked", "26 minutes 40 seconds", "0", "")
	pays("quick", hers, much, "booked", "50 seconds", "0", "")
	pays("late", hers, much, "booked", "50 seconds", "0", "kind = 'late'")
	pays("a test", hers, much, "booked", "50 seconds", "0", "simulated = true")
	pays("by a clock ahead of ours", hers, much, "booked", "-50 seconds", "0", "")
	pays("without an order", nil, much, "booked", "50 seconds", "0", "")
	pays("ordered by a program", order(team, "a program"), much, "booked", "50 seconds", "0", "")
	pays("ordered by zeros", order(team, uuid.Nil.String()), much, "booked", "50 seconds", "0", "")
	pays("booked for others", order(uuid.New(), ann.String()), much, "booked", "50 seconds", "0", "")
	pays("long ago", hers, much, "booked", "26 minutes", "2 days", "")
	pays("not here yet", hers, 0, "operator", "26 minutes", "0", "")
	pays("gone back", hers, much, "booked", "50 seconds", "0", "taken_back = credit")
	pays("almost nothing", hers, 1_000_000, "booked", "50 seconds", "0", "")

	// Ann has undone one wallet, one was followed by another, and that one she has disconnected.
	wallets := func(who uuid.UUID, network, set string) (id string) {
		t.Helper()
		name := uuid.NewString()
		sql(`INSERT INTO payout_wallet_of (wallet, owner_user_id) VALUES ($1, $2)`, name, who)
		if err := pool.QueryRow(t.Context(), `INSERT INTO payout_wallet (owner_user_id, wallet, network, number, signature, set_at, usable_at)
			VALUES ($1, $2, $3, $2, 's', now() - $4::text::interval, '2100-01-05 23:59 UTC') RETURNING id::text`, who, name, network, set).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	undone, followed, ended, his := wallets(ann, "devnet", "5 minutes"), wallets(ann, "devnet", "4 minutes"), wallets(ann, "devnet", "3 minutes"), wallets(bob, "devnet", "2 days")
	wallets(ann, "another", "1 minute")
	sql(`INSERT INTO payout_wallet_undone (wallet_id, why, at) VALUES ($1::text::bigint, 'undone', now() - interval '3 minutes'), ($2::text::bigint, 'followed', now())`, undone, followed)
	sql(`INSERT INTO payout_wallet_ended (wallet_id, at) VALUES ($1::text::bigint, now() - interval '2 minutes'), ($2::text::bigint, now() - interval '2 days')`, ended, his)

	for want, look := range map[string]news.Look{
		fmt.Sprintf("first %s of person %s: 0 minutes", ann, ann): first(pool),
		strings.NewReplacer("ANN", "person "+ann.String(), "TEAM", "workspace "+team.String()).Replace(strings.Join([]string{
			"paid slow of ANN: 26 minutes",
			"paid quick of ANN: 0 minutes",
			"paid late of ANN: 0 minutes, late",
			"paid a test of ANN: 0 minutes, a test",
			"paid by a clock ahead of ours of ANN: 0 minutes",
			"paid without an order of TEAM: 0 minutes",
			"paid ordered by a program of TEAM: 0 minutes",
			"paid ordered by zeros of TEAM: 0 minutes",
			"paid booked for others of TEAM: 0 minutes",
		}, "; ")): paid(pool),
		fmt.Sprintf("wallet %s of person %s: 0 minutes, 2100-01-05; wallet %s of person %s: 0 minutes, 2100-01-05; wallet %s of person %s: 0 minutes, 2100-01-05",
			undone, ann, followed, ann, ended, ann): wallet(pool),
		fmt.Sprintf("wallet-off %s of person %s: 0 minutes; wallet-off %s of person %s: 0 minutes", undone, ann, ended, ann): walletOff(pool),
	} {
		events, err := look(t.Context())
		if err != nil {
			t.Error(err)
		}
		var got []string
		for _, e := range events {
			whose := "person " + e.User.String()
			if e.User == uuid.Nil {
				whose = "workspace " + e.Workspace.String()
			} else if e.Workspace != uuid.Nil {
				t.Errorf("%s names a person and a workspace: identity-svc does not take that", e.Name)
			}
			if e.Kind == news.Paid && e.About != team.String() {
				t.Errorf("%s is about %s, want the workspace %s: the mail names it and opens it", e.Name, e.About, team)
			}
			says := fmt.Sprintf("%s %s of %s: %d minutes", e.Kind, e.Name, whose, e.Facts.Minutes)
			if e.Facts.Late {
				says += ", late"
			}
			if e.Facts.Test {
				says += ", a test"
			}
			if e.Facts.Day != "" {
				says += ", " + e.Facts.Day
			}
			got = append(got, says)
		}
		if strings.Join(got, "; ") != want {
			t.Errorf("got  %s\nwant %s", strings.Join(got, "; "), want)
		}
	}
}
