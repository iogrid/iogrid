package grid

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/solana"
)

// These tests need no database. What needs one, including every way to pay
// twice, is in settlement_exactly_once_integration_test.go.

type transferCall struct {
	dest   string
	amount uint64
}

// stubChain is a PayoutChain that accepts everything and remembers the order.
type stubChain struct {
	balance uint64
	signErr error
	onSend  func()
	calls   []transferCall
	steps   *[]string
}

func (s *stubChain) step(name string) {
	if s.steps != nil {
		*s.steps = append(*s.steps, name)
	}
}

func (s *stubChain) Enabled() bool { return true }
func (s *stubChain) GRIDAtomicTreasuryBalance(context.Context) (uint64, error) {
	return s.balance, nil
}
func (s *stubChain) SignPayout(_ context.Context, wallet string, amount uint64) (*solana.SignedPayout, error) {
	s.step("sign")
	if s.signErr != nil {
		return nil, s.signErr
	}
	return &solana.SignedPayout{Signature: "sig-" + wallet, Recipient: wallet, Amount: amount}, nil
}
func (s *stubChain) SendPayout(ctx context.Context, p *solana.SignedPayout) error {
	if ctx.Err() != nil { // what the RPC client does
		return ctx.Err()
	}
	s.step("send")
	s.calls = append(s.calls, transferCall{dest: p.Recipient, amount: p.Amount})
	if s.onSend != nil {
		s.onSend()
	}
	return nil
}
func (s *stubChain) PayoutStatus(context.Context, *solana.SignedPayout) (solana.PayoutStatus, error) {
	return solana.PayoutStatus{Outcome: solana.PayoutLanded}, nil
}

// stubRecorder is the database side of drainBatches.
type stubRecorder struct {
	steps    *[]string
	recorded map[string]ledger
	noted    int
	err      error
	gone     bool
}

func (r *stubRecorder) record(ctx context.Context, l ledger, ids []uuid.UUID, p *solana.SignedPayout) (*payoutAttempt, error) {
	if r.steps != nil {
		*r.steps = append(*r.steps, "record")
	}
	if ctx.Err() != nil { // what pgx does
		return nil, ctx.Err()
	}
	if r.err != nil {
		return nil, r.err
	}
	if r.recorded == nil {
		r.recorded = map[string]ledger{}
	}
	r.recorded[p.Recipient] = l
	return &payoutAttempt{SignedPayout: *p, rows: len(ids)}, nil
}
func (r *stubRecorder) noteFailure(context.Context, ledger, []uuid.UUID, string) error {
	r.noted++
	return nil
}
func (r *stubRecorder) lost() bool { return r.gone }

func batch(sum uint64) walletBatch { return walletBatch{ids: []uuid.UUID{uuid.New()}, sum: sum} }

// A payout is recorded with its ledger before it is sent.
func TestDrainBatches_RecordsBeforeItSends(t *testing.T) {
	var steps []string
	sol := &stubChain{steps: &steps}
	db := &stubRecorder{steps: &steps}
	budget, sum := uint64(1_000_000_000), tally{}
	sent, err := (&SettlementCron{Solana: sol}).drainBatches(context.Background(), context.Background(), db, buildLedger,
		map[string]walletBatch{"walletA": batch(425_000_000)}, &budget, &sum)
	if err != nil || sum.err != nil || len(sent) != 1 {
		t.Fatalf("sent=%v err=%v tally=%+v", sent, err, sum)
	}
	if got := strings.Join(steps, " "); got != "sign record send" {
		t.Fatalf("steps = %q, want sign record send", got)
	}
	if db.recorded["walletA"] != buildLedger {
		t.Fatalf("recorded for ledger %+v", db.recorded)
	}
	if budget != 575_000_000 {
		t.Fatalf("budget = %d, want 575_000_000", budget)
	}
}

// What could not be recorded is not sent, and nothing more is once the lock is
// lost.
func TestDrainBatches_NotRecordedNotSent(t *testing.T) {
	for _, lost := range []bool{false, true} {
		sol := &stubChain{}
		db := &stubRecorder{err: errors.New("connection reset"), gone: lost}
		budget, sum := uint64(10), tally{}
		sent, err := (&SettlementCron{Solana: sol}).drainBatches(context.Background(), context.Background(), db, sessionLedger,
			map[string]walletBatch{"walletA": batch(1), "walletB": batch(2)}, &budget, &sum)
		if len(sent) != 0 || len(sol.calls) != 0 {
			t.Fatalf("lost=%v: sent %+v without a record", lost, sol.calls)
		}
		if wantFailed := map[bool]int{false: 2, true: 1}[lost]; sum.failed != wantFailed || (err != nil) != lost {
			t.Fatalf("lost=%v: failed=%d err=%v; the tick must go on only while it has the lock", lost, sum.failed, err)
		}
	}
}

// TestDrainBatches_SkipsOversizedPaysAffordable is the #818 regression test:
// a candidate set with ONE unaffordable wallet plus several affordable ones
// must pay the affordable wallets and SKIP (not fail, not abort) the
// unaffordable one. Before the fix, RunOnce aborted the whole tick on
// `treasury balance < grand total`, dead-locking ALL payouts for ~5 days on a
// single oversized synthetic row.
func TestDrainBatches_SkipsOversizedPaysAffordable(t *testing.T) {
	sol := &stubChain{}
	var alerts []string
	c := &SettlementCron{Solana: sol, Alerter: func(_ context.Context, body string) { alerts = append(alerts, body) }}
	budget, sum := uint64(10_000_000_000), tally{}
	_, err := c.drainBatches(context.Background(), context.Background(), &stubRecorder{}, sessionLedger, map[string]walletBatch{
		"big":   batch(29_000_000_000),
		"mid":   batch(2_000_000_000),
		"small": batch(1_000_000_000),
	}, &budget, &sum)
	if err != nil || sum.err != nil || sum.failed != 0 || sum.skippedWallets != 1 {
		t.Fatalf("err=%v tally=%+v, want one skip and no failure", err, sum)
	}
	want := []transferCall{{"small", 1_000_000_000}, {"mid", 2_000_000_000}}
	if len(sol.calls) != 2 || sol.calls[0] != want[0] || sol.calls[1] != want[1] {
		t.Fatalf("transfers = %+v, want %+v", sol.calls, want)
	}
	if budget != 7_000_000_000 {
		t.Fatalf("budget = %d, want 7_000_000_000", budget)
	}
	if len(alerts) != 1 || !strings.Contains(alerts[0], "big") {
		t.Fatalf("want one alert naming the skipped wallet, got %v", alerts)
	}
}

func TestDrainBatches_NotesPayoutsItCannotSign(t *testing.T) {
	sol := &stubChain{signErr: errors.New("rpc dead")}
	db := &stubRecorder{}
	budget, sum := uint64(10), tally{}
	if _, err := (&SettlementCron{Solana: sol}).drainBatches(context.Background(), context.Background(), db, sessionLedger,
		map[string]walletBatch{"walletA": batch(1)}, &budget, &sum); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(sum.err, sol.signErr) || sum.failed != 1 || db.noted != 1 || budget != 10 {
		t.Fatalf("tally=%+v noted=%d budget=%d", sum, db.noted, budget)
	}
}

// A worker stopped (SIGTERM cancels ctx) while it pays finishes that payout and
// does not begin another one.
func TestDrainBatches_StopFinishesOnlyThePayoutInFlight(t *testing.T) {
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	work, cancel := outlive(ctx, DrainTimeout)
	defer cancel()
	sol := &stubChain{}
	budget, sum := uint64(10), tally{}
	sol.onSend = stop
	sent, err := (&SettlementCron{Solana: sol}).drainBatches(ctx, work, &stubRecorder{}, sessionLedger,
		map[string]walletBatch{"first": batch(1), "second": batch(2)}, &budget, &sum)
	if err != nil || len(sent) != 1 || sent[0].Recipient != "first" {
		t.Fatalf("sent=%v err=%v, want only the payout in flight", sent, err)
	}
	if work.Err() != nil {
		t.Fatal("the stop cut the payout in flight")
	}
}

func TestOutlive_EndsAfterTheGrace(t *testing.T) {
	ctx, stop := context.WithCancel(context.Background())
	work, cancel := outlive(ctx, 10*time.Millisecond)
	defer cancel()
	if work.Err() != nil {
		t.Fatal("ended before the stop")
	}
	stop()
	select {
	case <-work.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("never ends")
	}
}

// #820: billing-svc can move to another chain while the worker runs. The tick
// must then stop before it reads a row or sends a transfer. Store is nil on
// purpose: a tick that gets past the check panics here.
func TestRunOnce_SkipsTickWhenChainNotVerified(t *testing.T) {
	mismatch := errors.New("billing-svc reads another chain")
	cases := []struct {
		name    string
		verify  func(context.Context) error
		wantErr string
	}{
		{"mismatch", func(context.Context) error { return mismatch }, mismatch.Error()},
		{"check not wired", nil, "no VerifyChain configured"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stub := &stubChain{balance: 1_000_000_000}
			var alerts []string
			c := &SettlementCron{
				Solana:      stub,
				VerifyChain: tc.verify,
				Alerter:     func(_ context.Context, body string) { alerts = append(alerts, body) },
			}
			// The alert must fire on the FIRST skipped tick and on each later one.
			for tick := 1; tick <= 2; tick++ {
				err := c.RunOnce(context.Background())
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("tick %d: got error %v, want %q", tick, err, tc.wantErr)
				}
				if len(alerts) != tick || !strings.Contains(alerts[tick-1], tc.wantErr) {
					t.Fatalf("tick %d: want one alert per tick naming the reason, got %v", tick, alerts)
				}
			}
			if len(stub.calls) != 0 {
				t.Fatalf("paid out on an unverified chain: %+v", stub.calls)
			}
		})
	}
}
