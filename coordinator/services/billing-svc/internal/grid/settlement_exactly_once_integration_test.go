//go:build integration

// Every known way to pay a provider twice, against a real Postgres and a fake
// chain that keeps the real rules (internal/solana/fakechain). The worker, its
// SQL and its RPC requests are the production code.
//
// Run as described in store_postgres_integration_test.go.
//
// Refs #820.

package grid

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/config"
	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/solana"
	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/solana/fakechain"
)

// ── the test bench ───────────────────────────────────────────────────

// bench is one database and one chain. Every worker() is another process as far
// as the two can tell.
type bench struct {
	t      *testing.T
	pool   *pgxpool.Pool
	store  *PostgresStore
	chain  *fakechain.Chain
	cfg    *config.Config
	mu     sync.Mutex
	alerts []string
}

func newBench(t *testing.T) *bench { return newBenchWithBalance(t, 1_000_000_000_000) }

func newBenchWithBalance(t *testing.T, balance uint64) *bench {
	t.Helper()
	pool, store, cleanup := newPostgresFixture(t)
	t.Cleanup(cleanup)
	chain := fakechain.New(t, balance)
	b := &bench{t: t, pool: pool, store: store, chain: chain, cfg: chain.Config(t)}
	b.exec(`INSERT INTO grid_payout_legacy_check (cutoff, checked_at) VALUES (now(), now())`)
	return b
}

func newWorker(t *testing.T, store *PostgresStore, cfg *config.Config, h hooks) *SettlementCron {
	t.Helper()
	svc, err := solana.New(cfg, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatalf("solana.New: %v", err)
	}
	h.PayoutChain = svc
	return &SettlementCron{
		Store: store, Solana: &h,
		VerifyChain:     func(context.Context) error { return nil },
		finalityTimeout: 20 * time.Second,
		pollInterval:    time.Millisecond,
	}
}

func (b *bench) worker(h hooks) *SettlementCron {
	b.t.Helper()
	w := newWorker(b.t, b.store, b.cfg, h)
	w.Alerter = func(_ context.Context, body string) {
		b.mu.Lock()
		defer b.mu.Unlock()
		b.alerts = append(b.alerts, body)
	}
	return w
}

// impatient is a worker that waits for its payouts for a few looks only.
func (b *bench) impatient() *SettlementCron {
	w := b.worker(hooks{})
	w.finalityTimeout = 20 * time.Millisecond
	return w
}

// hooks lets a test act between two steps of a payout.
type hooks struct {
	PayoutChain
	afterSign, beforeSend, afterSend, beforeStatus func()
	afterStatus                                    func(solana.PayoutStatus)
}

func (h *hooks) SignPayout(ctx context.Context, wallet string, amount uint64) (*solana.SignedPayout, error) {
	p, err := h.PayoutChain.SignPayout(ctx, wallet, amount)
	if h.afterSign != nil {
		h.afterSign()
	}
	return p, err
}

func (h *hooks) SendPayout(ctx context.Context, p *solana.SignedPayout) error {
	if h.beforeSend != nil {
		h.beforeSend()
	}
	err := h.PayoutChain.SendPayout(ctx, p)
	if h.afterSend != nil {
		h.afterSend()
	}
	return err
}

func (h *hooks) PayoutStatus(ctx context.Context, p *solana.SignedPayout) (solana.PayoutStatus, error) {
	if h.beforeStatus != nil {
		h.beforeStatus()
	}
	st, err := h.PayoutChain.PayoutStatus(ctx, p)
	if h.afterStatus != nil && err == nil {
		h.afterStatus(st)
	}
	return st, err
}

func (b *bench) exec(sql string, args ...any) {
	b.t.Helper()
	if _, err := b.pool.Exec(context.Background(), sql, args...); err != nil {
		b.t.Fatalf("%s: %v", sql, err)
	}
}

func (b *bench) text(sql string, args ...any) string {
	b.t.Helper()
	var s string
	if err := b.pool.QueryRow(context.Background(), sql, args...).Scan(&s); err != nil {
		b.t.Fatalf("%s: %v", sql, err)
	}
	return s
}

// debt is one ledger row and the wallet it is owed to.
type debt struct {
	wallet string
	share  uint64
	id     uuid.UUID
	table  string
}

func (b *bench) owe(l ledger, wallet string, consumed uint64) debt {
	b.t.Helper()
	share, _ := ComputeShares(consumed)
	d := debt{wallet: wallet, share: share, table: l.table}
	var err error
	if l == sessionLedger {
		s := newSettlement(consumed, consumed)
		s.ProviderWallet, d.id = wallet, s.ID
		err = b.store.InsertSettlement(context.Background(), s)
	} else {
		s := newBuildSettlement(consumed, consumed)
		s.ProviderWallet, d.id = wallet, s.ID
		err = b.store.InsertBuildSettlement(context.Background(), s)
	}
	if err != nil {
		b.t.Fatalf("insert %s row: %v", l.name, err)
	}
	return d
}

func (b *bench) signature(d debt) string {
	b.t.Helper()
	return b.text(`SELECT COALESCE((SELECT tx_signature FROM `+d.table+` WHERE id = $1 AND settled_at IS NOT NULL), '')`, d.id)
}

// attempts returns "status=count" for every status there is, sorted.
func (b *bench) attempts() string {
	b.t.Helper()
	return b.text(`SELECT COALESCE(string_agg(status || '=' || n, ' ' ORDER BY status), '')
		FROM (SELECT status, count(*) n FROM grid_payout_attempt GROUP BY status) s`)
}

// alerted returns the alerts that contain the text.
func (b *bench) alerted(text string) (out []string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, a := range b.alerts {
		if strings.Contains(a, text) {
			out = append(out, a)
		}
	}
	return out
}

// tick runs one tick. It waits while a killed worker's connection still holds
// the lock, as the next tick five minutes later would not have to.
func (b *bench) tick(w *SettlementCron) error {
	b.t.Helper()
	for start := time.Now(); ; time.Sleep(20 * time.Millisecond) {
		err := w.RunOnce(context.Background())
		if !errors.Is(err, errPayoutsLocked) || time.Since(start) > 15*time.Second {
			return err
		}
	}
}

func (b *bench) mustTick(w *SettlementCron) {
	b.t.Helper()
	if err := b.tick(w); err != nil {
		b.t.Fatalf("tick: %v", err)
	}
}

// paidOnce checks the point of it all: each row is settled, and the chain moved
// exactly its amount exactly once.
func (b *bench) paidOnce(debts ...debt) {
	b.t.Helper()
	want := map[string][]uint64{}
	for _, d := range debts {
		want[d.wallet] = append(want[d.wallet], d.share)
		sig := b.signature(d)
		if sig == "" {
			b.t.Errorf("%s row for %s is not settled", d.table, d.wallet)
		} else if !slices.Contains(b.chain.Sends(), sig) {
			b.t.Errorf("%s row is settled with %s, which was never sent", d.table, sig)
		}
	}
	for wallet, amounts := range want {
		got := b.chain.Paid(wallet)
		slices.Sort(got)
		slices.Sort(amounts)
		if !slices.Equal(got, amounts) {
			b.t.Errorf("wallet %s received %v on chain, want exactly %v", wallet, got, amounts)
		}
	}
	if open := b.text(`SELECT count(*)::text FROM grid_payout_attempt WHERE status = 'open'`); open != "0" {
		b.t.Errorf("%s payouts are still open", open)
	}
}

// dropLock ends the connection that holds the payout lock, as a restart of
// Postgres or a broken network does.
func (b *bench) dropLock() {
	b.t.Helper()
	n := b.text(`SELECT count(pg_terminate_backend(pid))::text FROM pg_locks WHERE locktype = 'advisory' AND granted`)
	if n != "1" {
		b.t.Errorf("terminated %s lock holders, want 1", n)
	}
}

// ── (1) two workers ──────────────────────────────────────────────────

func TestExactlyOnce_SecondWorkerSkipsTheTick(t *testing.T) {
	b := newBench(t)
	d := b.owe(sessionLedger, fakechain.NewWallet(), 10_000_000)

	var second error
	first := b.worker(hooks{afterSign: func() {
		// The first worker has read the row and signed, but recorded nothing.
		b.chain.Advance(1) // another blockhash, so another signature
		second = b.worker(hooks{}).RunOnce(context.Background())
	}})
	if err := b.tick(first); err != nil {
		t.Errorf("the first worker's tick: %v", err)
	}
	if !errors.Is(second, errPayoutsLocked) {
		t.Errorf("the second worker's tick: %v, want %v", second, errPayoutsLocked)
	}
	if n := b.chain.Calls("getLatestBlockhash"); n != 1 {
		t.Errorf("%d payouts were signed, want 1", n)
	}
	if len(b.alerted("another settlement-worker")) != 1 {
		t.Errorf("the skipped tick raised no alert: %v", b.alerts)
	}
	b.paidOnce(d)
	b.mustTick(b.worker(hooks{})) // the lock is free again
	b.paidOnce(d)
}

// The timer and /admin/settle-now may fire at the same moment. In one process
// the second one waits instead.
func TestExactlyOnce_ConcurrentTicksOfOneWorker(t *testing.T) {
	b := newBench(t)
	d := b.owe(sessionLedger, fakechain.NewWallet(), 10_000_000)
	w := b.worker(hooks{afterSend: func() { time.Sleep(100 * time.Millisecond) }})
	errs := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() { errs <- w.RunOnce(context.Background()) }()
	}
	for i := 0; i < 2; i++ {
		if err := <-errs; err != nil {
			t.Errorf("RunOnce: %v", err)
		}
	}
	b.paidOnce(d)
}

// The worker must stop paying when its lock is gone, because another one may
// have taken it.
func TestExactlyOnce_LostLockStopsTheTick(t *testing.T) {
	b := newBench(t)
	small := b.owe(sessionLedger, fakechain.NewWallet(), 10_000_000)
	big := b.owe(sessionLedger, fakechain.NewWallet(), 20_000_000)
	var once sync.Once
	err := b.worker(hooks{afterSend: func() { once.Do(b.dropLock) }}).RunOnce(context.Background())
	if err == nil {
		t.Error("the tick reported no error")
	}
	if n := len(b.chain.Sends()); n != 1 {
		t.Errorf("%d payouts were sent, want only the one from before the loss", n)
	}
	b.mustTick(b.worker(hooks{}))
	b.paidOnce(small, big)
}

// The database itself refuses to put a row into two payouts, whatever a worker
// believes.
func TestExactlyOnce_RowOfAnOpenPayoutIsTaken(t *testing.T) {
	b := newBench(t)
	ctx := context.Background()
	wallet := fakechain.NewWallet()
	one, two := b.owe(sessionLedger, wallet, 10_000_000), b.owe(sessionLedger, wallet, 10_000_000)
	w := b.worker(hooks{})
	db, err := b.store.lockPayouts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer db.close()
	pay := func(ids ...uuid.UUID) error {
		b.chain.Advance(1) // another blockhash, so another signature
		p, err := w.Solana.SignPayout(ctx, wallet, one.share*uint64(len(ids)))
		if err != nil {
			t.Fatal(err)
		}
		_, err = db.record(ctx, sessionLedger, ids, p)
		return err
	}
	if err := pay(one.id); err != nil {
		t.Fatalf("first payout: %v", err)
	}
	if err := pay(one.id, two.id); err == nil {
		t.Error("a row entered a second payout while the first one is open")
	}
	if got := b.attempts(); got != "open=1" {
		t.Errorf("attempts: %s, want the refused one to leave no trace", got)
	}
	got, err := db.unpaid(ctx, sessionLedger, 10)
	if err != nil {
		t.Fatal(err)
	}
	if ids := got[wallet].ids; len(ids) != 1 || ids[0] != two.id {
		t.Errorf("unpaid rows %v, want only %v", ids, two.id)
	}
}

// A person may settle a row by hand while the worker is about to pay it.
func TestExactlyOnce_RowSettledMeanwhileIsNotPaid(t *testing.T) {
	b := newBench(t)
	wallet := fakechain.NewWallet()
	byHand := b.owe(sessionLedger, wallet, 10_000_000)
	b.owe(sessionLedger, wallet, 20_000_000)
	err := b.worker(hooks{afterSign: func() {
		settledWith(t, b.pool, "grid_settlement", "HandSig", byHand.id)
	}}).RunOnce(context.Background())
	if err == nil || len(b.chain.Sends()) != 0 {
		t.Errorf("tick: %v, sends %v; want the outdated payout refused", err, b.chain.Sends())
	}
	b.mustTick(b.worker(hooks{}))
	if paid := b.chain.Paid(wallet); len(paid) != 1 || paid[0] != 17_000_000 {
		t.Errorf("paid %v, want only the other row", paid)
	}
}

// ── (2) paid, but not recorded ───────────────────────────────────────

func TestExactlyOnce_DatabaseFailsAfterTheTransfer(t *testing.T) {
	b := newBench(t)
	d := b.owe(buildLedger, fakechain.NewWallet(), 10_000_000)
	var once sync.Once
	err := b.worker(hooks{afterStatus: func(st solana.PayoutStatus) {
		if st.Outcome == solana.PayoutLanded {
			once.Do(b.dropLock)
		}
	}}).RunOnce(context.Background())
	if err == nil || b.signature(d) != "" || len(b.chain.Paid(d.wallet)) != 1 {
		t.Fatalf("setup: err=%v settled=%q paid=%v; want a transfer that is not recorded", err, b.signature(d), b.chain.Paid(d.wallet))
	}
	b.mustTick(b.worker(hooks{}))
	b.paidOnce(d)
	if n := len(b.chain.Sends()); n != 1 {
		t.Errorf("%d sends, want the next tick to send nothing", n)
	}
}

// ── (3) the answer to the send is lost ───────────────────────────────

func TestExactlyOnce_SendTimesOut(t *testing.T) {
	for name, lostAnswers := range map[string]int{"once": 1, "always": 1000} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			d := b.owe(sessionLedger, fakechain.NewWallet(), 10_000_000)
			b.chain.OnSend(func(n int) fakechain.Verdict {
				if n <= lostAnswers {
					return fakechain.Verdict{Answer: 504}
				}
				return fakechain.Verdict{}
			})
			b.chain.OnCall(func(method string) {
				if method == "getLatestBlockhash" {
					b.chain.Advance(1) // whoever signs again gets another signature
				}
			})
			if err := b.tick(b.worker(hooks{})); err != nil {
				t.Errorf("tick: %v", err)
			}
			sends := b.chain.Sends()
			if len(sends) < 2 || len(slices.Compact(sends)) != 1 {
				t.Errorf("want one transaction sent again, got %v", sends)
			}
			b.paidOnce(d)
		})
	}
}

// ── (4) the transfer lands after the worker stopped waiting ──────────

func TestExactlyOnce_LandsAfterTheTimeout(t *testing.T) {
	b := newBench(t)
	late := b.owe(sessionLedger, fakechain.NewWallet(), 10_000_000)
	b.chain.BlocksPerLook = 0
	b.chain.OnSend(func(int) fakechain.Verdict { return fakechain.Verdict{Delay: 100} })

	if err := b.tick(b.impatient()); err == nil {
		t.Error("a payout with an unknown outcome is not a success")
	}
	if len(b.alerted("outcome still unknown")) != 1 {
		t.Errorf("no alert for the unknown outcome: %v", b.alerts)
	}

	// While it is unknown, others are paid and it is not.
	b.chain.OnSend(nil)
	other := b.owe(sessionLedger, fakechain.NewWallet(), 20_000_000)
	for i := 0; i < 3; i++ {
		b.chain.Advance(20)
		_ = b.tick(b.impatient())
	}
	if b.signature(other) == "" {
		t.Error("the open payout keeps another provider from being paid")
	}
	if got := b.attempts(); got != "open=1 settled=1" {
		t.Errorf("attempts: %s, want the late one open and no second one for it", got)
	}

	b.chain.Advance(100)
	b.mustTick(b.worker(hooks{}))
	b.paidOnce(late, other)
}

// Money promised to an open payout is not spent on another one.
func TestExactlyOnce_OpenPayoutReservesItsMoney(t *testing.T) {
	b := newBenchWithBalance(t, 10_000_000) // enough for one
	late := b.owe(sessionLedger, fakechain.NewWallet(), 10_000_000)
	b.chain.BlocksPerLook = 0
	b.chain.OnSend(func(int) fakechain.Verdict { return fakechain.Verdict{Delay: 100} })
	_ = b.tick(b.impatient())
	b.owe(sessionLedger, fakechain.NewWallet(), 10_000_000)
	_ = b.tick(b.impatient())
	if n := len(slices.Compact(b.chain.Sends())); n != 1 || len(b.alerted("skipped wallet")) != 1 {
		t.Errorf("%d payouts were sent, alerts %v; want the second wallet to wait for a top-up", n, b.alerts)
	}
	b.chain.Advance(200)
	b.mustTick(b.worker(hooks{}))
	b.paidOnce(late)
}

// ── a new payout, once the old one is proven dead ────────────────────

func TestExactlyOnce_DeadPayoutIsPaidAgain(t *testing.T) {
	for status, verdict := range map[string]fakechain.Verdict{
		"expired": {Lose: true},
		"failed":  {Fail: true},
	} {
		t.Run(status, func(t *testing.T) {
			b := newBench(t)
			d := b.owe(buildLedger, fakechain.NewWallet(), 10_000_000)
			b.chain.OnSend(func(n int) fakechain.Verdict {
				if n == 1 {
					return verdict
				}
				return fakechain.Verdict{}
			})
			if err := b.tick(b.worker(hooks{})); err == nil {
				t.Error("a payout that did not happen is not a success")
			}
			if got := b.attempts(); got != status+"=1" {
				t.Fatalf("attempts: %s, want %s=1", got, status)
			}
			if got := b.text(`SELECT settle_attempts || ' ' || last_error FROM grid_build_settlement WHERE id = $1`, d.id); !strings.HasPrefix(got, "1 ") {
				t.Errorf("the row does not say why it was not paid: %q", got)
			}
			b.mustTick(b.worker(hooks{}))
			b.paidOnce(d)
			if sends := b.chain.Sends(); len(sends) != 2 || sends[0] == sends[1] {
				t.Errorf("want two different transactions, got %v", sends)
			}
		})
	}
}

// ── the chain cannot tell ────────────────────────────────────────────

// unknowable leaves a payout that landed on a chain that has forgotten it.
func unknowable(b *bench, forget func()) debt {
	b.t.Helper()
	d := b.owe(sessionLedger, fakechain.NewWallet(), 10_000_000)
	b.chain.BlocksPerLook = 0
	_ = b.tick(b.impatient()) // sent, not final yet
	b.chain.Advance(300)
	if b.signature(d) != "" || len(b.chain.Paid(d.wallet)) != 1 {
		b.t.Fatalf("setup: settled=%q paid=%v", b.signature(d), b.chain.Paid(d.wallet))
	}
	forget()
	b.chain.BlocksPerLook = 10
	return d
}

func TestExactlyOnce_ForgottenPayoutWaitsForAPerson(t *testing.T) {
	for name, forget := range map[string]func(*bench){
		"old blocks deleted":     func(b *bench) { b.chain.Forget(false) },
		"only an archive has it": func(b *bench) { b.chain.Forget(true) },
		"another chain":          func(b *bench) { b.chain.Reset(); b.chain.Advance(300) },
	} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			d := unknowable(b, func() { forget(b) })
			sent := len(b.chain.Sends())
			other := b.owe(sessionLedger, fakechain.NewWallet(), 20_000_000)
			for i := 1; i <= 2; i++ {
				b.mustTick(b.worker(hooks{}))
				if n := len(b.alerted("NOT paid again; look it up elsewhere")); n != i {
					t.Errorf("tick %d: %d alerts, want one per tick: %v", i, n, b.alerts)
				}
			}
			if n := len(b.chain.Sends()); n != sent+1 || b.signature(other) == "" {
				t.Errorf("%d sends after the payout was forgotten (other provider settled: %v), want only the other provider's",
					n-sent, b.signature(other) != "")
			}
			if got := b.attempts(); b.signature(d) != "" || got != "open=1 settled=1" {
				t.Errorf("attempts %s, settled=%q; want it left open", got, b.signature(d))
			}
		})
	}
}

// runbookSQL returns the SQL block of the runbook that starts with "-- name:",
// with its placeholders filled in (pairs of placeholder and value).
func runbookSQL(t *testing.T, name string, fill ...string) string {
	t.Helper()
	raw, err := os.ReadFile("../../../../../docs/runbooks/2026-05-24-solana-local-validator.md")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile("(?s)```sql\n( *-- " + name + ":.*?);?\n *```").FindSubmatch(raw)
	if m == nil {
		t.Fatalf("the runbook has no SQL block that starts with %q", "-- "+name+":")
	}
	sql := strings.NewReplacer(fill...).Replace(string(m[1]))
	if left := regexp.MustCompile(`<[a-z_ ]+>`).FindString(sql); left != "" {
		t.Fatalf("placeholder %s is not filled in in the %q block", left, name)
	}
	return sql
}

// The runbook tells a person how to close such a payout. Run exactly that SQL.
func TestExactlyOnce_RunbookClosesAPayoutByHand(t *testing.T) {
	for _, landed := range []bool{true, false} {
		t.Run(fmt.Sprintf("landed=%v", landed), func(t *testing.T) {
			b := newBench(t)
			if !landed {
				b.chain.OnSend(func(int) fakechain.Verdict { return fakechain.Verdict{Lose: true} })
			}
			session := b.owe(sessionLedger, fakechain.NewWallet(), 10_000_000)
			build := b.owe(buildLedger, fakechain.NewWallet(), 20_000_000)
			b.chain.BlocksPerLook = 0
			_ = b.tick(b.impatient())
			b.chain.Advance(300)
			b.chain.Forget(false)
			b.chain.OnSend(nil)
			b.chain.BlocksPerLook = 10
			name := "settle by hand"
			if !landed {
				name = "release by hand"
			}
			if got := b.text(`SELECT count(*)::text FROM (` + runbookSQL(t, "open payouts") + `) q`); got != "2" {
				t.Errorf("the runbook lists %s open payouts, want 2", got)
			}
			for _, sig := range b.chain.Sends() {
				b.exec(runbookSQL(t, name, "<signature>", sig))
			}
			if landed {
				if got := b.text(runbookSQL(t, "recorded as paid", "<recipient_wallet>", build.wallet)); !strings.HasPrefix(got, "0.017") {
					t.Errorf("the runbook says %s $GRID were paid, want 0.017", got)
				}
			}
			for i := 0; i < 2; i++ {
				b.mustTick(b.worker(hooks{}))
			}
			b.paidOnce(session, build)
		})
	}
}

// ── rows the old worker left behind ──────────────────────────────────

func TestExactlyOnce_RowsFromBeforeWaitForTheCheck(t *testing.T) {
	b := newBench(t)
	b.exec(`DELETE FROM grid_payout_legacy_check`) // the first start of this version
	old := []debt{
		b.owe(sessionLedger, fakechain.NewWallet(), 10_000_000),
		b.owe(buildLedger, fakechain.NewWallet(), 20_000_000),
	}
	// The clock of the process that wrote this one runs ahead.
	b.exec(`UPDATE grid_settlement SET created_at = now() + interval '1 minute' WHERE id = $1`, old[0].id)
	b.mustTick(b.worker(hooks{}))
	later := b.owe(sessionLedger, fakechain.NewWallet(), 30_000_000)
	b.exec(`UPDATE grid_settlement SET created_at = now() + interval '2 minutes' WHERE id = $1`, later.id)
	b.mustTick(b.worker(hooks{}))

	for _, d := range old {
		if paid := b.chain.Paid(d.wallet); len(paid) != 0 {
			t.Errorf("a row the old worker may have paid was paid: %v", paid)
		}
	}
	if a := b.alerted("2 rows are from before"); len(a) != 2 {
		t.Errorf("want an alert on each tick, got %v", b.alerts)
	}
	b.paidOnce(later)

	b.exec(runbookSQL(t, "check done"))
	b.mustTick(b.worker(hooks{}))
	b.paidOnce(append(old, later)...)
}

// The one-time check itself, with the SQL of the runbook: the old worker paid
// one of two rows and died before it recorded that.
func TestExactlyOnce_RunbookFindsWhatTheOldWorkerPaid(t *testing.T) {
	b := newBench(t)
	paid := b.owe(sessionLedger, fakechain.NewWallet(), 10_000_000)
	unpaid := b.owe(sessionLedger, fakechain.NewWallet(), 20_000_000)
	ctx := context.Background()
	w := b.worker(hooks{})
	p, err := w.Solana.SignPayout(ctx, paid.wallet, paid.share)
	if err == nil {
		err = w.Solana.SendPayout(ctx, p)
	}
	if err != nil {
		t.Fatal(err)
	}
	b.chain.Advance(300)

	b.exec(runbookSQL(t, "after a restore")) // holds every row, like a first start
	b.mustTick(w)
	if n := b.text(`SELECT count(*)::text FROM (` + runbookSQL(t, "waiting rows") + `) q`); n != "2" {
		t.Errorf("the runbook lists %s wallets that wait, want 2", n)
	}
	known := `SELECT count(*)::text FROM (` + runbookSQL(t, "known signatures") + `) q(s) WHERE s = $1`
	if n := b.text(known, p.Signature); n != "0" {
		t.Error("the unrecorded transfer is on record")
	}
	settle := func(amount uint64) {
		b.exec(runbookSQL(t, "settle old rows", "<recipient_wallet>", paid.wallet, "<signature>", p.Signature,
			"<time of the transfer>", time.Now().Add(time.Minute).Format(time.RFC3339), "<amount_atomic>", fmt.Sprint(amount)))
	}
	settle(paid.share + 1)
	if b.signature(paid) != "" {
		t.Error("rows were settled with a transfer of another amount")
	}
	settle(paid.share)
	if n := b.text(known, p.Signature); n != "1" {
		t.Error("the transfer is still not on record")
	}
	b.exec(runbookSQL(t, "check done"))
	b.mustTick(w)
	b.paidOnce(paid, unpaid)
}

func TestExactlyOnce_NothingToCheckOnAFreshDatabase(t *testing.T) {
	b := newBench(t)
	b.exec(`DELETE FROM grid_payout_legacy_check`)
	b.mustTick(b.worker(hooks{}))
	d := b.owe(sessionLedger, fakechain.NewWallet(), 10_000_000)
	b.mustTick(b.worker(hooks{}))
	b.paidOnce(d)
	if len(b.alerts) != 0 {
		t.Errorf("alerts: %v", b.alerts)
	}
}

// ── stopped and killed workers ───────────────────────────────────────

// A stopped worker (SIGTERM) follows the payout it has begun to its end and
// begins no other.
func TestExactlyOnce_StopFinishesThePayoutInFlight(t *testing.T) {
	b := newBench(t)
	first := b.owe(sessionLedger, fakechain.NewWallet(), 10_000_000)
	second := b.owe(buildLedger, fakechain.NewWallet(), 20_000_000)
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	if err := b.worker(hooks{afterSend: stop}).RunOnce(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("stopped tick: %v, want %v", err, context.Canceled)
	}
	b.paidOnce(first)
	if n := len(b.chain.Sends()); n != 1 {
		t.Errorf("%d payouts were sent, want 1", n)
	}
	b.mustTick(b.worker(hooks{}))
	b.paidOnce(first, second)
}

const killEnv = "SETTLEMENT_TEST_KILL_AT"

// TestKilledWorkerProcess is not a test. It is the process that
// TestExactlyOnce_KilledBetweenAnyTwoSteps starts: a worker that runs one tick
// and kills itself at the given step.
func TestKilledWorkerProcess(t *testing.T) {
	at := os.Getenv(killEnv)
	if at == "" {
		t.Skip("started by TestExactlyOnce_KilledBetweenAnyTwoSteps")
	}
	pool, err := pgxpool.New(context.Background(), postgresDSN())
	if err != nil {
		t.Fatal(err)
	}
	die := func(step string) func() {
		return func() {
			if at == step {
				_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
				select {}
			}
		}
	}
	settledOne := false
	w := newWorker(t, NewPostgresStore(pool), &config.Config{
		SolanaRPCURL:        os.Getenv("SETTLEMENT_TEST_RPC"),
		SolanaHotWalletPath: os.Getenv("SETTLEMENT_TEST_KEY"),
		GRIDTokenMint:       os.Getenv("SETTLEMENT_TEST_MINT"),
	}, hooks{
		afterSign:  die("signed, not recorded"),
		beforeSend: die("recorded, not sent"),
		afterSend:  die("sent, not final"),
		beforeStatus: func() {
			if settledOne {
				die("one settled, the next not")()
			}
		},
		afterStatus: func(st solana.PayoutStatus) {
			if st.Outcome == solana.PayoutLanded {
				die("final, not settled")()
				settledOne = true
			}
		},
	})
	t.Logf("not killed at %q; the tick ended with: %v", at, w.RunOnce(context.Background()))
}

func TestExactlyOnce_KilledBetweenAnyTwoSteps(t *testing.T) {
	steps := []string{
		"signed, not recorded",
		"recording", // inside the transaction that records the payout
		"recorded, not sent",
		"sent, not final",
		"final, not settled",
		"settling", // inside the transaction that settles the rows
		"one settled, the next not",
	}
	fates := map[string]struct {
		verdict fakechain.Verdict // of everything the killed worker sent
		blocks  int               // that pass until the next worker starts
	}{
		"restart at once":                 {},
		"restart after it expired":        {blocks: 400},
		"lands while no worker runs":      {verdict: fakechain.Verdict{Delay: 100}, blocks: 120},
		"lost, restart at once":           {verdict: fakechain.Verdict{Lose: true}},
		"lost, restart after it expired":  {verdict: fakechain.Verdict{Lose: true}, blocks: 400},
		"lands late, after the restart":   {verdict: fakechain.Verdict{Delay: 140}},
		"answers time out, it lands late": {verdict: fakechain.Verdict{Delay: 100, Answer: 504}, blocks: 50},
	}
	for _, step := range steps {
		for fate, f := range fates {
			if f.verdict.Lose && (strings.HasPrefix(step, "final") || step == "settling" || strings.HasPrefix(step, "one settled")) {
				continue // a lost payout never gets there
			}
			t.Run(step+"/"+fate, func(t *testing.T) {
				b := newBench(t)
				one := b.owe(sessionLedger, fakechain.NewWallet(), 10_000_000)
				two := b.owe(buildLedger, fakechain.NewWallet(), 20_000_000)
				b.chain.OnSend(func(int) fakechain.Verdict { return f.verdict })

				b.killAt(step, one)

				b.chain.OnSend(nil)
				b.chain.Advance(f.blocks)
				// Enough ticks to replace a dead payout, plus one that must change nothing.
				for i := 0; i < 3; i++ {
					_ = b.tick(b.worker(hooks{}))
				}
				b.paidOnce(one, two)
			})
		}
	}
}

// killAt runs one tick in another process and kills that process at the step.
func (b *bench) killAt(step string, row debt) {
	b.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	// Two steps lie inside a database transaction. There this process holds a
	// lock the worker needs, and kills the worker while it waits for it.
	blocker, err := b.pool.Begin(ctx)
	if err != nil {
		b.t.Fatal(err)
	}
	defer blocker.Rollback(ctx) //nolint:errcheck // ends the block, also after a failure
	block := func(sql string, args ...any) {
		if _, err := blocker.Exec(ctx, sql, args...); err != nil {
			b.t.Errorf("block: %v", err)
		}
	}
	var once sync.Once
	switch step {
	case "recording":
		block(`LOCK TABLE grid_payout_attempt_row IN EXCLUSIVE MODE`)
	case "settling":
		b.chain.OnCall(func(method string) {
			if method == "sendTransaction" { // it is recorded now
				once.Do(func() { block(`SELECT 1 FROM grid_settlement WHERE id = $1 FOR UPDATE`, row.id) })
			}
		})
		defer b.chain.OnCall(nil)
	}

	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestKilledWorkerProcess$", "-test.v")
	cmd.Env = append(os.Environ(), killEnv+"="+step, "DATABASE_URL="+postgresDSN(),
		"SETTLEMENT_TEST_RPC="+b.cfg.SolanaRPCURL,
		"SETTLEMENT_TEST_KEY="+b.cfg.SolanaHotWalletPath,
		"SETTLEMENT_TEST_MINT="+b.cfg.GRIDTokenMint)
	var out strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Start(); err != nil {
		b.t.Fatal(err)
	}
	if step == "recording" || step == "settling" {
		for {
			if n := b.text(`SELECT count(*)::text FROM pg_locks WHERE NOT granted`); n != "0" {
				break
			}
			if ctx.Err() != nil {
				b.t.Fatalf("the worker never reached %q\n%s", step, out.String())
			}
			time.Sleep(5 * time.Millisecond)
		}
		_ = cmd.Process.Kill()
	}
	_ = cmd.Wait()
	if ws, ok := cmd.ProcessState.Sys().(syscall.WaitStatus); !ok || ws.Signal() != syscall.SIGKILL {
		b.t.Fatalf("the worker was not killed at %q\n%s", step, out.String())
	}
}

// ── the rest of a tick ───────────────────────────────────────────────

// One signature is one transfer, so the same amount to the same wallet from
// both ledgers must not share one: the second would count as paid by the first.
func TestExactlyOnce_SameAmountFromBothLedgers(t *testing.T) {
	b := newBench(t)
	wallet := fakechain.NewWallet()
	session := b.owe(sessionLedger, wallet, 10_000_000)
	build := b.owe(buildLedger, wallet, 10_000_000)
	for i := 0; i < 3; i++ {
		_ = b.tick(b.worker(hooks{}))
	}
	b.paidOnce(session, build)
}

func TestExactlyOnce_OneTransferPerWalletAndTick(t *testing.T) {
	b := newBench(t)
	wallet := fakechain.NewWallet()
	var sum uint64
	for i := 1; i <= 3; i++ {
		sum += b.owe(sessionLedger, wallet, uint64(i)*10_000_000).share
	}
	b.mustTick(b.worker(hooks{}))
	if paid := b.chain.Paid(wallet); len(paid) != 1 || paid[0] != sum {
		t.Fatalf("paid %v, want one transfer of %d", paid, sum)
	}
	if n := b.text(`SELECT count(*)::text FROM grid_settlement WHERE settled_at IS NOT NULL AND tx_signature = $1`, b.chain.Sends()[0]); n != "3" {
		t.Fatalf("%s rows are settled with it, want 3", n)
	}
}

// A payout that cannot be made (here: no valid address) is noted on its row and
// does not keep the others from being paid. After three such ticks in a row the
// worker raises an alert.
func TestExactlyOnce_BadWalletDoesNotBlockOthers(t *testing.T) {
	b := newBench(t)
	bad := b.owe(sessionLedger, "PrvWalletAddrBase58", 10_000_000)
	good := b.owe(sessionLedger, fakechain.NewWallet(), 20_000_000)
	w := b.worker(hooks{})
	for i := 1; i <= 3; i++ {
		if err := b.tick(w); err == nil {
			t.Fatalf("tick %d reported no error", i)
		}
		if got, want := len(b.alerted("3 consecutive failures")), i/3; got != want {
			t.Fatalf("tick %d: %d alerts, want %d", i, got, want)
		}
	}
	b.paidOnce(good)
	if got := b.text(`SELECT settle_attempts || ' ' || last_error FROM grid_settlement WHERE id = $1`, bad.id); !strings.HasPrefix(got, "3 ") || !strings.Contains(got, "malformed") {
		t.Fatalf("the row says %q", got)
	}
}

// A provider without a $GRID account cannot be paid yet. That must not leave a
// signed payout behind that somebody has to follow.
func TestExactlyOnce_PayoutThatWouldFailIsNotBegun(t *testing.T) {
	b := newBench(t)
	d := b.owe(sessionLedger, fakechain.NewWallet(), 10_000_000)
	b.chain.NoAccount(d.wallet, true)
	if err := b.tick(b.worker(hooks{})); err == nil || !strings.Contains(err.Error(), "would fail") {
		t.Errorf("tick: %v, want the reason", err)
	}
	if got := b.attempts(); got != "" || len(b.chain.Sends()) != 0 {
		t.Errorf("attempts %q, sends %v; want none", got, b.chain.Sends())
	}
	b.chain.NoAccount(d.wallet, false)
	b.mustTick(b.worker(hooks{}))
	b.paidOnce(d)
}

// The worker can start before billing-svc has applied the migration. Without a
// place to record a payout it must not make one.
func TestExactlyOnce_NoTableNoPayout(t *testing.T) {
	b := newBench(t)
	d := b.owe(sessionLedger, fakechain.NewWallet(), 10_000_000)
	b.exec(`ALTER TABLE grid_payout_attempt RENAME TO not_yet`)
	if err := b.tick(b.worker(hooks{})); err == nil || len(b.chain.Sends()) != 0 {
		t.Errorf("tick: %v, sends %v; want an error and no payout", err, b.chain.Sends())
	}
	b.exec(`ALTER TABLE not_yet RENAME TO grid_payout_attempt`)
	b.mustTick(b.worker(hooks{}))
	b.paidOnce(d)
}

// A skipped tick leaves the row unsettled, and the first tick after the chain
// check passes again pays it (#820).
func TestExactlyOnce_PaysOnlyWhileChainIsVerified(t *testing.T) {
	b := newBench(t)
	d := b.owe(sessionLedger, fakechain.NewWallet(), 10_000_000)
	mismatch := errors.New("billing-svc reads another chain")
	w := b.worker(hooks{})
	w.VerifyChain = func(context.Context) error { return mismatch }
	if err := b.tick(w); !errors.Is(err, mismatch) || len(b.chain.Sends()) != 0 {
		t.Fatalf("mismatch tick: err=%v sends=%v", err, b.chain.Sends())
	}
	w.VerifyChain = func(context.Context) error { return nil }
	b.mustTick(w)
	b.mustTick(w)
	b.paidOnce(d)
}
