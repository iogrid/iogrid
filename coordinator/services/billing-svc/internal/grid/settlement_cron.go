package grid

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/solana"
)

// SettlementCron is the long-running tick loop used by the
// settlement-worker binary. It selects unsettled rows GROUPed by
// provider_wallet and submits one SPL TransferChecked per (ledger, wallet,
// tick).
//
// Refs iogrid/iogrid#598.
//
// Design notes:
//
//   - Defaults to a 5-minute tick (LOCKED MODEL).
//   - VerifyChain runs first, on every tick: nothing is paid out unless
//     billing-svc still reads the chain + mint this worker pays on (#820).
//   - Per wallet: sum provider_share atomic units, submit a single
//     TransferChecked, then mark all rows settled with that signature.
//   - On 3 consecutive failed ticks: emit a stuck alert via the
//     Alerter callback (prometheus + chepherd hook).
//
// No row is paid twice, wherever the worker is killed and whatever the network
// loses (#820):
//
//   - One worker at a time: a tick holds a Postgres advisory lock, and
//     everything it records goes through the connection that holds it.
//   - A payout is signed, then recorded with the rows it covers, then sent.
//     Those rows cannot enter another payout while it is open or settled.
//   - Only the recorded transaction is ever sent again. The rows are free for a
//     new one only after the chain proved that the old one failed or can no
//     longer land. If it cannot prove that, the rows wait for a person.
//   - Every tick starts with the payouts that are still open.
type SettlementCron struct {
	Store      *PostgresStore
	Solana     PayoutChain
	Metrics    SettlementMetrics
	Logger     *slog.Logger
	Tick       time.Duration
	BatchLimit int
	Alerter    AlertCallback
	// VerifyChain returns an error when this worker must not pay out now.
	// Required: without it every tick is skipped.
	VerifyChain func(ctx context.Context) error
	// mu lets one tick run at a time in this process: the timer and
	// /admin/settle-now. The advisory lock covers other processes.
	mu sync.Mutex
	// failuresInARow is shared across ticks; reset to 0 on the first
	// success. Internal.
	failuresInARow int
	// Shorter in tests; zero means the constants below.
	finalityTimeout, pollInterval time.Duration
}

const (
	// rpcTimeout covers one step on the chain: signing a payout, sending it, or
	// asking for its outcome.
	rpcTimeout = 30 * time.Second
	// recordTimeout covers one write to the database.
	recordTimeout = 15 * time.Second
	// defaultFinalityTimeout is how long a tick waits for its payouts. A payout
	// is final about 15 s after it landed; one that was lost is provably dead
	// after 60 to 90 s. What takes longer is left to the next tick.
	defaultFinalityTimeout = 2 * time.Minute
	defaultPollInterval    = 2 * time.Second
	// DrainTimeout is how long a stopped worker may still need to finish the
	// payouts it has begun. The pod's terminationGracePeriodSeconds must be
	// longer. A worker killed earlier pays nothing twice, but the payouts then
	// stay open until the next start.
	DrainTimeout = 2*rpcTimeout + recordTimeout + defaultFinalityTimeout + recordTimeout
)

// PayoutChain is the narrow slice of solana.Service the cron uses.
type PayoutChain interface {
	Enabled() bool
	// GRIDAtomicTreasuryBalance returns the treasury ATA balance.
	GRIDAtomicTreasuryBalance(ctx context.Context) (uint64, error)
	// SignPayout signs a transfer of `amount` atomic units and sends nothing.
	SignPayout(ctx context.Context, wallet string, amount uint64) (*solana.SignedPayout, error)
	// SendPayout sends exactly that transaction, any number of times.
	SendPayout(ctx context.Context, p *solana.SignedPayout) error
	// PayoutStatus asks the chain what became of it.
	PayoutStatus(ctx context.Context, p *solana.SignedPayout) (solana.PayoutStatus, error)
}

// SettlementMetrics is a narrow recorder for the cron's per-tick
// outcomes — implemented by PromMetrics.
type SettlementMetrics interface {
	SettledOK(n int)
	SettledFailed(n int)
}

// AlertCallback fires when somebody has to look: a payout whose outcome is not
// known, a skipped tick or wallet, or `n` consecutive failed ticks.
// Production wires this to chepherd.alert_human.
type AlertCallback func(ctx context.Context, body string)

// Run blocks until ctx is canceled. Runs RunOnce on a Tick interval.
func (c *SettlementCron) Run(ctx context.Context) error {
	tick := c.Tick
	if tick == 0 {
		tick = 5 * time.Minute
	}
	// Run once immediately so a freshly-deployed pod doesn't sit idle for
	// 5 min before the first settlement.
	if err := c.RunOnce(ctx); err != nil && ctx.Err() == nil {
		c.logErr("initial tick failed", err)
	}
	t := time.NewTicker(tick)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
			if err := c.RunOnce(ctx); err != nil && ctx.Err() == nil {
				c.logErr("tick failed", err)
			}
		}
	}
}

// tally counts the ledger rows of one tick and keeps its first error.
type tally struct {
	settled, failed, skippedWallets int
	err                             error
}

func (t *tally) fail(rows int, err error) {
	t.failed += rows
	if t.err == nil {
		t.err = err
	}
}

// RunOnce processes one tick. Exposed for tests + an /admin/settle-now
// route. Returns the first error encountered (subsequent wallets in the
// same tick still get attempted), or ctx.Err() when it was stopped early.
//
// Canceling ctx starts no new payout, but the ones already begun are still
// followed to their end, for at most DrainTimeout.
func (c *SettlementCron) RunOnce(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if c.Solana == nil || !c.Solana.Enabled() {
		c.logInfo("solana stub mode — skipping settlement tick")
		return nil
	}
	// The check at boot is not enough: billing-svc can move to another chain or
	// mint while this worker keeps running. The rows stay unsettled, so the
	// first tick after the two agree again pays them.
	if err := c.verifyChain(ctx); err != nil {
		c.alert(ctx, "tick skipped, nothing paid out — "+err.Error())
		return fmt.Errorf("tick skipped: %w", err)
	}

	work, cancel := outlive(ctx, DrainTimeout)
	defer cancel()
	db, err := c.Store.lockPayouts(work)
	if errors.Is(err, errPayoutsLocked) {
		c.alert(ctx, "tick skipped, nothing paid out — "+err.Error())
		return fmt.Errorf("tick skipped: %w", err)
	}
	if err != nil {
		c.bumpFailure(ctx, err.Error())
		return err
	}
	defer db.close()

	var sum tally
	if err := c.settleUp(ctx, work, db, &sum); err != nil {
		sum.fail(0, err)
	}
	if c.Metrics != nil {
		if sum.settled > 0 {
			c.Metrics.SettledOK(sum.settled)
		}
		if sum.failed > 0 {
			c.Metrics.SettledFailed(sum.failed)
		}
	}
	// A wallet we deliberately SKIPPED for insufficient funds is NOT a tick
	// failure — it raised its own scoped alert inside drainBatches. Only a
	// genuine error counts toward the consecutive-failure counter. This is what
	// unwedges the worker: an underfunded oversized row no longer increments
	// "1430 consecutive failures" forever (#818).
	if sum.err != nil {
		c.bumpFailure(ctx, "settlement tick had failures: "+sum.err.Error())
		return sum.err
	}
	if err := ctx.Err(); err != nil {
		c.logInfo("settlement tick stopped early; unpaid rows wait for the next start",
			"settled_rows", sum.settled)
		return err
	}
	if sum.skippedWallets > 0 {
		c.logInfo("settlement tick made progress with skips",
			"settled_rows", sum.settled, "skipped_wallets", sum.skippedWallets)
	}
	c.failuresInARow = 0
	return nil
}

// settleUp does the work of one tick: first the payouts that are still open,
// then new ones. ctx says whether to begin another payout; work is what every
// step runs on. It returns an error when the tick cannot go on.
func (c *SettlementCron) settleUp(ctx, work context.Context, db *payoutSession, sum *tally) error {
	open, err := db.openAttempts(work)
	if err != nil {
		return err
	}
	open, _, err = c.resolve(work, db, open, sum)
	if err != nil {
		return err
	}
	for _, a := range open {
		// The worker may have died before it sent this one.
		c.send(work, a)
	}
	sent, payErr := c.payUnpaid(ctx, work, db, open, sum)
	if db.lost() { // no outcome could be recorded any more
		return payErr
	}
	if err := c.awaitFinality(work, db, append(open, sent...), sum); err != nil {
		return err
	}
	return payErr
}

// resolve asks the chain about each payout and closes those with a final
// outcome. It returns the ones that may still land and the ones it released.
// A payout the chain cannot tell about is in neither: it stays open, raises an
// alert, and waits for a person. An error means that the lock is lost.
func (c *SettlementCron) resolve(ctx context.Context, db *payoutSession, open []*payoutAttempt, sum *tally) (pending, released []*payoutAttempt, err error) {
	for _, a := range open {
		askCtx, cancel := context.WithTimeout(ctx, rpcTimeout)
		st, err := c.Solana.PayoutStatus(askCtx, &a.SignedPayout)
		cancel()
		a.why = ""
		if errors.Is(err, solana.ErrOutcomeUnprovable) {
			c.alert(ctx, fmt.Sprintf("%s: %v. It is NOT paid again; look it up elsewhere, then settle or release it by hand (runbook: Payouts with an unknown outcome)", a, err))
			continue
		}
		if err != nil {
			a.why = err.Error()
			pending = append(pending, a)
			continue
		}
		var dbErr error
		switch st.Outcome {
		case solana.PayoutLanded:
			var settledBefore int
			if settledBefore, dbErr = db.settle(ctx, a); dbErr != nil {
				break
			}
			sum.settled += a.rows
			c.logInfo("settlement batch confirmed",
				"wallet", a.Recipient, "rows", a.rows, "sum_atomic", a.Amount, "sig", a.Signature)
			if settledBefore > 0 {
				c.alert(ctx, fmt.Sprintf("%s: %d of its rows had already been settled by hand; compare the two payments", a, settledBefore))
			}
		case solana.PayoutFailed:
			a.why = "failed on chain: " + st.Detail
			if dbErr = db.release(ctx, a, "failed"); dbErr == nil {
				released = append(released, a)
			}
		case solana.PayoutExpired:
			a.why = "never landed and no longer can"
			if dbErr = db.release(ctx, a, "expired"); dbErr == nil {
				released = append(released, a)
			}
		default:
			pending = append(pending, a)
		}
		if dbErr != nil {
			// It stays open, so the next tick finds the same outcome.
			c.logErr("payout outcome not recorded", dbErr)
			sum.fail(a.rows, dbErr)
			if db.lost() {
				return pending, released, fmt.Errorf("payout lock lost: %w", dbErr)
			}
		}
	}
	for _, a := range released {
		c.logErr("payout did not happen; its rows can be paid again", fmt.Errorf("%s: %s", a, a.why))
	}
	return pending, released, nil
}

// awaitFinality follows payouts until each has a final outcome or the time is
// up. What is left then stays open for the next tick.
func (c *SettlementCron) awaitFinality(ctx context.Context, db *payoutSession, open []*payoutAttempt, sum *tally) error {
	timeout, poll := c.finalityTimeout, c.pollInterval
	if timeout == 0 {
		timeout = defaultFinalityTimeout
	}
	if poll == 0 {
		poll = defaultPollInterval
	}
	deadline := time.Now().Add(timeout)
	for len(open) > 0 && time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(poll):
		}
		var released []*payoutAttempt
		var err error
		open, released, err = c.resolve(ctx, db, open, sum)
		for _, a := range released {
			sum.fail(a.rows, fmt.Errorf("%s: %s", a, a.why))
		}
		if err != nil {
			return err
		}
	}
	for _, a := range open {
		if a.why == "" {
			a.why = "not final yet"
		}
		sum.fail(a.rows, fmt.Errorf("%s: outcome unknown: %s", a, a.why))
		c.alert(ctx, fmt.Sprintf("%s: outcome still unknown after %s (%s). It is NOT paid again; the next tick asks again", a, timeout, a.why))
	}
	return nil
}

// payUnpaid begins a payout for every wallet that is owed something and
// returns the ones that were sent.
func (c *SettlementCron) payUnpaid(ctx, work context.Context, db *payoutSession, open []*payoutAttempt, sum *tally) ([]*payoutAttempt, error) {
	limit := c.BatchLimit
	if limit <= 0 {
		limit = 500
	}
	legacy, err := db.legacyRows(work)
	if err != nil {
		return nil, err
	}
	if legacy > 0 {
		c.alert(ctx, fmt.Sprintf("%d rows are from before payouts were recorded and may have been paid already. They are NOT paid until the one-time check is done (runbook: First start of a worker that records its payouts)", legacy))
	}
	// Drain BOTH ledgers: VPN-session settlements (grid_settlement) AND
	// iOS-build settlements (grid_build_settlement). Before #748 only the
	// session table was drained, so build provider-shares never reached the
	// chain and providers' wallets stayed empty.
	batches := make([]map[string]walletBatch, len(ledgers))
	total := 0
	for i, l := range ledgers {
		if batches[i], err = db.unpaid(work, l, limit); err != nil {
			return nil, err
		}
		total += len(batches[i])
	}
	if total == 0 {
		c.logInfo("no unsettled rows")
		return nil, nil
	}
	// Read the treasury balance ONCE per tick. We no longer abort the whole
	// tick when the balance is below the GRAND total — that all-or-nothing
	// pre-flight let a single oversized (often synthetic/self-pay) wallet
	// dead-lock every affordable payout for days (#818). Instead drainBatches
	// pays each wallet that fits the REMAINING balance and skips+alerts the
	// ones that don't, so forward progress is never blocked by one row.
	balCtx, cancel := context.WithTimeout(work, rpcTimeout)
	budget, err := c.Solana.GRIDAtomicTreasuryBalance(balCtx)
	cancel()
	if err != nil {
		return nil, fmt.Errorf("treasury balance: %w", err)
	}
	// The balance does not show yet what the open payouts will take.
	for _, a := range open {
		budget -= min(budget, a.Amount)
	}
	// budget is what the two drains share: session payouts first, then builds.
	var sent []*payoutAttempt
	for i, l := range ledgers {
		more, err := c.drainBatches(ctx, work, db, l, batches[i], &budget, sum)
		sent = append(sent, more...)
		if err != nil {
			return sent, err
		}
	}
	return sent, nil
}

func (c *SettlementCron) verifyChain(ctx context.Context) error {
	if c.VerifyChain == nil {
		return errors.New("no VerifyChain configured")
	}
	return c.VerifyChain(ctx)
}

// walletBatch is the per-wallet aggregate the cron transfers in one tx.
type walletBatch struct {
	ids []uuid.UUID
	sum uint64
}

// recorder is the part of payoutSession that drainBatches needs.
type recorder interface {
	record(ctx context.Context, l ledger, ids []uuid.UUID, p *solana.SignedPayout) (*payoutAttempt, error)
	noteFailure(ctx context.Context, l ledger, ids []uuid.UUID, why string) error
	lost() bool
}

// drainBatches signs, records and sends one payout per wallet, and returns
// them. Whether they arrive is for awaitFinality to find out. An error means
// that the lock is lost: no further payout may begin.
//
// budget is the REMAINING treasury balance (atomic $GRID). A wallet whose
// batch exceeds the remaining budget is SKIPPED (not failed): its rows stay
// unsettled for a future tick, it raises a scoped Alerter notification, and
// the rest of the wallets keep settling. This is the #818 fix — one oversized
// row no longer aborts the whole tick. budget is decremented by each payout
// and never goes negative.
//
// When ctx is canceled the current wallet is still finished, and the remaining
// ones are left for the next tick.
func (c *SettlementCron) drainBatches(
	ctx, work context.Context,
	db recorder,
	l ledger,
	batches map[string]walletBatch,
	budget *uint64,
	sum *tally,
) (sent []*payoutAttempt, err error) {
	// Settle smallest-first so a single oversized wallet can never starve the
	// affordable backlog: we spend the budget on the cheapest payouts first.
	for _, wallet := range walletsBySumAsc(batches) {
		if ctx.Err() != nil {
			break
		}
		b := batches[wallet]
		// Affordability: skip (don't fail) any batch that exceeds what's left.
		if b.sum > *budget {
			sum.skippedWallets++
			c.alert(ctx, fmt.Sprintf(
				"skipped wallet %s — payout %d > remaining treasury %d; needs top-up (other wallets still settling)",
				wallet, b.sum, *budget))
			continue
		}
		signCtx, cancel := context.WithTimeout(work, rpcTimeout)
		p, err := c.Solana.SignPayout(signCtx, wallet, b.sum)
		cancel()
		if err != nil {
			c.logErr("payout not signed", fmt.Errorf("wallet=%s sum=%d: %w", wallet, b.sum, err))
			sum.fail(len(b.ids), err)
			_ = db.noteFailure(work, l, b.ids, err.Error())
			continue
		}
		// Record first, send second. In the other order a worker killed in
		// between would not know that it had paid.
		a, err := db.record(work, l, b.ids, p)
		if err != nil {
			c.logErr("payout not recorded, so not sent", fmt.Errorf("wallet=%s sum=%d: %w", wallet, b.sum, err))
			sum.fail(len(b.ids), err)
			if db.lost() {
				return sent, fmt.Errorf("payout lock lost: %w", err)
			}
			continue
		}
		*budget -= b.sum
		c.send(work, a)
		sent = append(sent, a)
	}
	return sent, nil
}

// send hands a recorded payout to the chain. An error changes nothing: the
// payout may have got through, so only its status on chain counts.
func (c *SettlementCron) send(ctx context.Context, a *payoutAttempt) {
	ctx, cancel := context.WithTimeout(ctx, rpcTimeout)
	defer cancel()
	if err := c.Solana.SendPayout(ctx, &a.SignedPayout); err != nil {
		c.logErr("payout sent with an error; the chain decides", fmt.Errorf("%s: %w", a, err))
	}
}

// outlive returns a context that ends `grace` after ctx is canceled, instead
// of at once.
func outlive(ctx context.Context, grace time.Duration) (context.Context, context.CancelFunc) {
	work, cancel := context.WithCancel(context.WithoutCancel(ctx))
	stop := context.AfterFunc(ctx, func() {
		select {
		case <-time.After(grace):
			cancel()
		case <-work.Done():
		}
	})
	return work, func() { stop(); cancel() }
}

// walletsBySumAsc returns the wallet keys ordered by ascending batch sum so
// the budget is spent on the cheapest payouts first — maximising the number
// of providers paid when the treasury can't cover everyone.
func walletsBySumAsc(batches map[string]walletBatch) []string {
	wallets := make([]string, 0, len(batches))
	for w := range batches {
		wallets = append(wallets, w)
	}
	sort.SliceStable(wallets, func(i, j int) bool {
		return batches[wallets[i]].sum < batches[wallets[j]].sum
	})
	return wallets
}

func (c *SettlementCron) bumpFailure(ctx context.Context, body string) {
	c.failuresInARow++
	c.logErr("settlement tick failed", errors.New(body))
	if c.failuresInARow >= 3 {
		c.alert(ctx, fmt.Sprintf("%d consecutive failures — %s", c.failuresInARow, body))
	}
}

func (c *SettlementCron) alert(ctx context.Context, body string) {
	if c.Alerter != nil {
		c.Alerter(ctx, "settlement-worker: "+body)
	}
}

func (c *SettlementCron) logInfo(msg string, kv ...any) {
	if c.Logger == nil {
		return
	}
	c.Logger.Info(msg, slogKV(kv)...)
}

func (c *SettlementCron) logErr(msg string, err error) {
	if c.Logger == nil {
		return
	}
	c.Logger.Error(msg, slog.String("error", err.Error()))
}

func slogKV(kv []any) []any {
	out := make([]any, 0, len(kv))
	for i := 0; i+1 < len(kv); i += 2 {
		k, _ := kv[i].(string)
		out = append(out, slog.Any(k, kv[i+1]))
	}
	return out
}
