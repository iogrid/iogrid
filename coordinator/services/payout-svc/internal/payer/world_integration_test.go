//go:build integration

package payer

import (
	"context"
	"crypto/ed25519"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iogrid/iogrid/coordinator/services/payout-svc/internal/chain"
	"github.com/iogrid/iogrid/coordinator/services/payout-svc/internal/fakechain"
	"github.com/iogrid/iogrid/coordinator/shared/db"
	"github.com/iogrid/iogrid/coordinator/shared/payoutwallet"
)

const (
	grid   = 1_000_000_000
	earned = 25_500_000_000 // for one build of an hour: 85 of 100 of 30 GRID
	slice  = 4_250_000_000  // for ten minutes of a phone
	fifty  = 50 * grid      // what a customer sends
	ledger = "../../../billing-svc/internal/store/"
	sol    = 1_000_000_000 // in lamports
)

// world is the ledger's database, a chain, and the settings of the worker.
type world struct {
	*testing.T
	db      *pgxpool.Pool // as the owner of the tables
	net     *fakechain.Chain
	set     Settings
	genesis string // that the settings name
}

func fresh(t *testing.T) *world {
	t.Helper()
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL is not set")
	}
	w := &world{T: t, set: Settings{
		Site: site, OwnerPerDay: 5_000 * grid, AllPerDay: 50_000 * grid, LamportsPerDay: 100_000_000,
		Every: time.Millisecond, Open: time.Millisecond, Second: time.Millisecond, Check: time.Hour, Late: time.Hour,
		Skew: -time.Second, // the chain counts in whole seconds: no start waits for the next one
	}}
	w.db = w.connect(nil)
	w.do(`DROP SCHEMA public CASCADE; CREATE SCHEMA public`)
	if err := db.MigrateUp(t.Context(), dsn, ledger+"migrations"); err != nil {
		t.Fatal(err)
	}
	w.do(`DO $$ BEGIN CREATE ROLE payout_user; EXCEPTION WHEN duplicate_object OR unique_violation THEN NULL; END $$`)
	rights, err := os.ReadFile(ledger + "grant_payouts.sql")
	if err != nil {
		t.Fatal(err)
	}
	w.do(string(rights))
	w.newChain()
	return w
}

// newChain begins with a chain on which every call takes 40 blocks, about 16 seconds.
func (w *world) newChain() {
	w.net = fakechain.New(w, sol, 10_000*grid)
	w.genesis = w.net.Genesis()
	w.net.Advance(400)
	w.net.PerCall(40)
}

func (w *world) connect(change func(*pgxpool.Config)) *pgxpool.Pool {
	w.Helper()
	cfg, err := pgxpool.ParseConfig(os.Getenv("DATABASE_URL"))
	if err != nil {
		w.Fatal(err)
	}
	if change != nil {
		change(cfg)
	}
	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		w.Fatal(err)
	}
	w.Cleanup(pool.Close)
	return pool
}

func (w *world) do(sql string, args ...any) {
	w.Helper()
	if _, err := w.db.Exec(w.Context(), sql, args...); err != nil {
		w.Fatalf("%v in %s", err, sql)
	}
}

// around writes what the rules of the tables would not let through.
func (w *world) around(sql string, args ...any) {
	w.Helper()
	err := pgx.BeginFunc(w.Context(), w.db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(w.Context(), `SET LOCAL session_replication_role = replica`); err != nil {
			return err
		}
		_, err := tx.Exec(w.Context(), sql, args...)
		return err
	})
	if err != nil {
		w.Fatalf("%v in %s", err, sql)
	}
}

func (w *world) text(sql string, args ...any) (s string) {
	w.Helper()
	if err := w.db.QueryRow(w.Context(), sql, args...).Scan(&s); err != nil {
		w.Fatalf("%v in %s", err, sql)
	}
	return s
}

// wallet gives an owner a wallet, signed for long ago.
func (w *world) wallet(owner uuid.UUID) string {
	w.Helper()
	pub, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		w.Fatal(err)
	}
	address, number := payoutwallet.Base58(pub), uuid.NewString()
	signature := payoutwallet.Base58(ed25519.Sign(key, []byte(payoutwallet.Text(site, owner, address, "devnet", number))))
	w.do(`INSERT INTO payout_wallet_of (wallet, owner_user_id) VALUES ($1, $2)`, address, owner)
	w.do(`INSERT INTO payout_wallet (owner_user_id, wallet, network, number, signature, set_at, usable_at)
		VALUES ($1, $2, 'devnet', $3, $4, now() - interval '9 days', now() - interval '6 days')`, owner, address, number, signature)
	return address
}

// pingWallet is the same for one that was connected with Ping.
func (w *world) pingWallet(owner uuid.UUID) string {
	w.Helper()
	pub, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		w.Fatal(err)
	}
	address, ask := payoutwallet.Base58(pub), strings.ReplaceAll(uuid.NewString(), "-", "")
	text := payoutwallet.PingText(site, address, "devnet", ask, "2026-12-26T06:00:00.000Z", "2026-12-26T06:10:00.000Z")
	w.do(`INSERT INTO payout_wallet_of (wallet, owner_user_id) VALUES ($1, $2)`, address, owner)
	w.do(`WITH set AS (INSERT INTO payout_wallet (owner_user_id, wallet, network, number, signature, set_at, usable_at)
		VALUES ($1, $2, 'devnet', $3, $4, now() - interval '9 days', now() - interval '6 days') RETURNING id)
		INSERT INTO payout_wallet_message (wallet_id, message) SELECT id, $5 FROM set`,
		owner, address, ask, payoutwallet.Base58(ed25519.Sign(key, []byte(text))), text)
	return address
}

// approve writes down a payout of so many builds as billing-svc does.
func (w *world) approve(owner uuid.UUID, wallet string, builds int) uuid.UUID {
	w.Helper()
	id := uuid.New()
	w.around(`INSERT INTO owner_payout (id, owner_user_id, wallet, amount, network) VALUES ($1, $2, $3, $4, 'devnet')`,
		id, owner, wallet, int64(builds)*earned)
	for range builds {
		build, customer := strings.ReplaceAll(uuid.NewString(), "-", ""), uuid.New()
		w.around(`INSERT INTO credit_account (workspace_id) VALUES ($1)`, customer)
		w.around(`INSERT INTO credit_hold (build_id, workspace_id, price, reserved_minutes, charged_minutes, provider_id, closed_at)
			VALUES ($1, $2, 500000000, 60, 60, gen_random_uuid(), now() - interval '10 days')`, build, customer)
		w.around(`INSERT INTO earning (build_id, workspace_id, provider_id, owner_user_id, ordered_by, minutes, charged, share, network, closed_at, payable_from)
			SELECT build_id, workspace_id, provider_id, $2, gen_random_uuid(), 60, 30000000000, 85, 'devnet', closed_at, now() - interval '3 days'
			FROM credit_hold WHERE build_id = $1`, build, owner)
		w.around(`INSERT INTO owner_payout_item (payout_id, build_id, amount) VALUES ($1, $2, $3)`, id, build, int64(earned))
	}
	return id
}

// sends takes 50 GRID off a new balance of 80 and approves its way to a wallet, as billing-svc does.
func (w *world) sends(owner uuid.UUID, wallet string) (payout, workspace uuid.UUID) {
	w.Helper()
	id, payout, workspace := uuid.New(), uuid.New(), uuid.New()
	err := pgx.BeginFunc(w.Context(), w.db, func(tx pgx.Tx) error {
		for _, q := range []struct {
			sql  string
			args []any
		}{
			{`INSERT INTO credit_account (workspace_id, available) VALUES ($1, $2)`, []any{workspace, int64(80*grid - fifty)}},
			{`INSERT INTO credit_entry (workspace_id, kind, reference, available, reserved, who) VALUES ($1, 'grant', $2, $3, 0, 'a test')`,
				[]any{workspace, uuid.NewString(), int64(80 * grid)}},
			{`INSERT INTO owner_payout (id, owner_user_id, wallet, amount, network) VALUES ($1, $2, $3, $4, 'devnet')`,
				[]any{payout, owner, wallet, int64(fifty)}},
			{`INSERT INTO wallet_send (id, workspace_id, payout_id, amount) VALUES ($1, $2, $3, $4)`, []any{id, workspace, payout, int64(fifty)}},
			{`INSERT INTO credit_entry (workspace_id, kind, reference, available, reserved, who) VALUES ($1, 'send', $2, $3, 0, 'a test')`,
				[]any{workspace, id.String(), int64(-fifty)}},
		} {
			if _, err := tx.Exec(w.Context(), q.sql, q.args...); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		w.Fatal(err)
	}
	return payout, workspace
}

// left holds the balance of a workspace, and the sum of its entries, against what should be there.
func (w *world) left(workspace uuid.UUID, want int64) {
	w.Helper()
	var has, entries int64
	if err := w.db.QueryRow(w.Context(), `SELECT available, (SELECT sum(available) FROM credit_entry e WHERE e.workspace_id = a.workspace_id)::bigint
		FROM credit_account a WHERE workspace_id = $1`, workspace).Scan(&has, &entries); err != nil {
		w.Fatal(err)
	}
	if has != want || entries != want {
		w.Errorf("the balance is %d and its entries say %d, want %d", has, entries, want)
	}
}

// phone is one that runs: its hold is open, and each of its slices charged ten minutes.
func (w *world) phone(owner uuid.UUID, slices int) (build string) {
	w.Helper()
	build = strings.ReplaceAll(uuid.NewString(), "-", "")
	customer := uuid.New()
	w.around(`INSERT INTO credit_account (workspace_id) VALUES ($1)`, customer)
	w.around(`INSERT INTO credit_hold (build_id, workspace_id, price, reserved_minutes, provider_id, first_minutes, slice, earned_minutes)
		VALUES ($1, $2, 500000000, 1000, gen_random_uuid(), 10, $3::int, 10 * $3::int)`, build, customer, slices)
	w.around(`INSERT INTO earning (build_id, part, workspace_id, provider_id, owner_user_id, ordered_by, minutes, charged, share, network, closed_at, payable_from)
		SELECT build_id, n, workspace_id, provider_id, $2, gen_random_uuid(), 10, 5000000000, 85, 'devnet', now() - interval '10 days', now() - interval '3 days'
		FROM credit_hold, generate_series(1, $3::int) n WHERE build_id = $1`, build, owner, slices)
	return build
}

// cheap makes the slices of a phone from this one on such of the low price, 0.01 GRID a minute,
// as they are once the first minutes of its day are over.
func (w *world) cheap(build string, from int) {
	w.Helper()
	w.around(`UPDATE earning SET low_minutes = minutes, charged = 10000000 * minutes WHERE build_id = $1 AND part >= $2`, build, from)
	w.around(`UPDATE credit_hold SET phone_id = 'a phone', low_price = 10000000, priced_minutes = reserved_minutes + earned_minutes,
		earned_low = (SELECT sum(low_minutes) FROM earning WHERE build_id = $1) WHERE build_id = $1`, build)
}

// parts writes down a payout of these slices of a phone as billing-svc does.
func (w *world) parts(owner uuid.UUID, wallet, build string, parts ...int) uuid.UUID {
	w.Helper()
	id := uuid.New()
	w.around(`INSERT INTO owner_payout (id, owner_user_id, wallet, amount, network)
		SELECT $1, $2, $3, sum(amount), 'devnet' FROM earning WHERE build_id = $4 AND part = ANY($5::int[])`,
		id, owner, wallet, build, parts)
	w.around(`INSERT INTO owner_payout_item (payout_id, build_id, part, amount)
		SELECT $1, build_id, part, amount FROM earning WHERE build_id = $2 AND part = ANY($3::int[])`,
		id, build, parts)
	return id
}

// one is a payout of a new owner.
func (w *world) one() (payout uuid.UUID, wallet string, owner uuid.UUID) {
	w.Helper()
	owner = uuid.New()
	wallet = w.wallet(owner)
	return w.approve(owner, wallet, 1), wallet, owner
}

// worker is a payout-svc that has just started, with the rights that it has in earnest.
func (w *world) worker(trace pgx.QueryTracer) *Payer {
	w.Helper()
	pool := w.connect(func(cfg *pgxpool.Config) {
		cfg.ConnConfig.Tracer = trace
		cfg.AfterConnect = func(ctx context.Context, c *pgx.Conn) error {
			_, err := c.Exec(ctx, `SET SESSION AUTHORIZATION payout_user`)
			return err
		}
	})
	return New(pool, w.client(), w.set, slog.New(slog.NewTextHandler(w.Output(), nil)))
}

func (w *world) client() *chain.Client {
	w.Helper()
	key, err := chain.LoadKey(w.net.KeyFile)
	if err != nil {
		w.Fatal(err)
	}
	c, err := chain.New(w.net.URL, w.genesis, w.net.Mint, key)
	if err != nil {
		w.Fatal(err)
	}
	return c
}

// until lets a worker run until it has come to that.
func (w *world) until(p *Payer, done func() bool) {
	w.Helper()
	ctx, stop := context.WithCancel(w.Context())
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		p.Run(ctx)
	}()
	good := false
	for limit := time.Now().Add(20 * time.Second); !good && time.Now().Before(limit); time.Sleep(time.Millisecond) {
		good = done()
	}
	stop()
	<-ended
	if !good {
		w.Fatalf("it did not come to that: %s; alarms: %s", w.books(), w.alarms())
	}
}

// rounds lets a worker go round so many times.
func (w *world) rounds(p *Payer, n int) {
	w.Helper()
	before := w.net.Calls("getGenesisHash")
	w.until(p, func() bool { return w.net.Calls("getGenesisHash") > before+n })
}

// ends lets a new worker run until every payout has come to its end.
func (w *world) ends() {
	w.Helper()
	w.until(w.worker(nil), func() bool {
		return w.text(`SELECT count(*)::text FROM owner_payout WHERE paid_at IS NULL AND returned_at IS NULL`) == "0"
	})
}

// is says what became of a payout: open, paid, or the reason why it came back; and after it
// what became of each of its transactions.
func (w *world) is(payout uuid.UUID) string {
	w.Helper()
	return w.text(`
		SELECT CASE WHEN p.paid_at IS NOT NULL THEN 'paid' WHEN p.returned_at IS NOT NULL THEN p.return_reason ELSE 'open' END
		    || coalesce((SELECT ': ' || string_agg(CASE a.outcome WHEN '' THEN 'under way' ELSE a.outcome END, ', ' ORDER BY a.id)
		                 FROM payout_attempt a WHERE a.payout_id = p.id), '')
		FROM owner_payout p WHERE p.id = $1`, payout)
}

func (w *world) must(payout uuid.UUID, want string) {
	w.Helper()
	if got := w.is(payout); got != want {
		w.Errorf("the payout is %q, want %q; alarms: %s", got, want, w.alarms())
	}
}

func (w *world) books() string {
	w.Helper()
	rows, _ := w.db.Query(w.Context(), `SELECT id FROM owner_payout ORDER BY created_at, id`)
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		w.Fatal(err)
	}
	var all []string
	for _, id := range ids {
		all = append(all, w.is(id))
	}
	return strings.Join(all, "; ")
}

// alarms is what each alarm is about, without its day.
func (w *world) alarms() string {
	w.Helper()
	return w.text(`SELECT coalesce(string_agg(regexp_replace(reference, ' [0-9-]{10}$', ''), ', ' ORDER BY id), '')
		FROM alarm WHERE kind = 'payout_svc'`)
}

func (w *world) alarmed(want string) {
	w.Helper()
	if got := w.alarms(); got != want {
		w.Errorf("the alarms are about %q, want %q", got, want)
	}
}

// got holds the transfers that reached a wallet against what should have.
func (w *world) got(wallet string, want ...uint64) {
	w.Helper()
	got := w.net.Got(wallet)
	if len(got) != len(want) {
		w.Fatalf("the wallet got %v, want %v; %s", got, want, w.books())
	}
	for i := range want {
		if got[i] != want[i] {
			w.Fatalf("the wallet got %v, want %v", got, want)
		}
	}
}

// sent counts the different transactions that went out.
func (w *world) sent(want int) {
	w.Helper()
	different := map[string]bool{}
	for _, s := range w.net.Sent() {
		different[s] = true
	}
	if len(different) != want {
		w.Errorf("%d transactions went out, want %d; %s", len(different), want, w.books())
	}
}

// clear empties the books.
func (w *world) clear() {
	w.Helper()
	w.around(`DELETE FROM payout_attempt; DELETE FROM payout_look; DELETE FROM payout_known; DELETE FROM owner_payout_item; DELETE FROM wallet_send; DELETE FROM credit_entry;
		DELETE FROM owner_payout; DELETE FROM earning; DELETE FROM credit_hold; DELETE FROM credit_account; DELETE FROM alarm`)
}
