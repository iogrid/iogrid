package grid

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/solana"
)

// ledger is one of the two tables whose rows the worker pays.
type ledger struct{ name, table string }

var (
	sessionLedger = ledger{"session", "grid_settlement"}
	buildLedger   = ledger{"build", "grid_build_settlement"}
	ledgers       = []ledger{sessionLedger, buildLedger}
)

// payoutAttempt is one signed payout and its row in grid_payout_attempt.
type payoutAttempt struct {
	solana.SignedPayout
	id   uuid.UUID
	rows int // ledger rows it covers
	// why is set when it was released, or when its outcome could not be read.
	why string
}

func (a *payoutAttempt) String() string {
	return fmt.Sprintf("payout %s (%d atomic to %s, %d rows)", a.Signature, a.Amount, a.Recipient, a.rows)
}

// payoutLockKey is the advisory lock that lets one worker pay at a time. Any
// constant will do ("grid_pay" in ASCII).
const payoutLockKey int64 = 0x677269645f706179

var errPayoutsLocked = errors.New("another settlement-worker is paying out")

// payoutSession is one tick's database connection. The advisory lock belongs to
// this connection, and every write of the tick goes through it: when it is
// lost, the lock is lost and so is the ability to record a payout, and a payout
// that is not recorded is not sent.
//
// DATABASE_URL must reach Postgres itself or a pooler in session mode; with
// transaction pooling the lock would not stay with the connection.
type payoutSession struct{ conn *pgx.Conn }

// lockPayouts opens the connection and takes the lock, or returns
// errPayoutsLocked at once when another process has it.
func (p *PostgresStore) lockPayouts(ctx context.Context) (*payoutSession, error) {
	ctx, cancel := context.WithTimeout(ctx, recordTimeout)
	defer cancel()
	cfg := p.pool.Config()
	if cfg.BeforeConnect != nil { // the password may have changed since the start
		if err := cfg.BeforeConnect(ctx, cfg.ConnConfig); err != nil {
			return nil, fmt.Errorf("connect for the payout lock: %w", err)
		}
	}
	conn, err := pgx.ConnectConfig(ctx, cfg.ConnConfig)
	if err != nil {
		return nil, fmt.Errorf("connect for the payout lock: %w", err)
	}
	s := &payoutSession{conn: conn}
	// synchronous_commit: a recorded payout must survive a crash of Postgres.
	// tcp_keepalives: when the worker's machine is gone, Postgres notices after
	// a minute and frees the lock; the default is more than two hours.
	var locked bool
	_, err = conn.Exec(ctx, `
		SELECT set_config('synchronous_commit', 'on', false),
		       set_config('tcp_keepalives_idle', '30', false),
		       set_config('tcp_keepalives_interval', '10', false),
		       set_config('tcp_keepalives_count', '3', false)`)
	if err == nil {
		err = conn.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, payoutLockKey).Scan(&locked)
	}
	if err != nil {
		s.close()
		return nil, fmt.Errorf("take the payout lock: %w", err)
	}
	if !locked {
		_ = conn.Close(ctx)
		return nil, errPayoutsLocked
	}
	return s, nil
}

// close frees the lock. Ending the connection alone frees it too, but only
// moments later.
func (s *payoutSession) close() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, _ = s.conn.Exec(ctx, `SELECT pg_advisory_unlock($1)`, payoutLockKey)
	_ = s.conn.Close(ctx)
}

// lost reports whether the connection is gone, and with it the lock.
func (s *payoutSession) lost() bool { return s.conn.IsClosed() }

// write runs f in one transaction on the lock's connection.
func (s *payoutSession) write(ctx context.Context, f func(context.Context, pgx.Tx) error) error {
	ctx, cancel := context.WithTimeout(ctx, recordTimeout)
	defer cancel()
	return pgx.BeginFunc(ctx, s.conn, func(tx pgx.Tx) error { return f(ctx, tx) })
}

// openAttempts returns the payouts whose outcome is not known, oldest first.
func (s *payoutSession) openAttempts(ctx context.Context) ([]*payoutAttempt, error) {
	ctx, cancel := context.WithTimeout(ctx, recordTimeout)
	defer cancel()
	rows, err := s.conn.Query(ctx, `
		SELECT a.id, a.signature, a.signed_tx, a.recipient_wallet, a.amount_atomic,
		       a.last_valid_block_height, a.genesis_hash, a.anchor_slot, a.anchor_block_height,
		       (SELECT count(*) FROM grid_payout_attempt_row r WHERE r.attempt_id = a.id)
		  FROM grid_payout_attempt a
		 WHERE a.status = 'open'
		 ORDER BY a.created_at`)
	if err != nil {
		return nil, fmt.Errorf("list open payouts: %w", err)
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (*payoutAttempt, error) {
		a := &payoutAttempt{}
		var amount, lastValid, slot, height int64
		err := row.Scan(&a.id, &a.Signature, &a.Tx, &a.Recipient, &amount,
			&lastValid, &a.GenesisHash, &slot, &height, &a.rows)
		a.Amount, a.LastValidBlockHeight = uint64(amount), uint64(lastValid)
		a.AnchorSlot, a.AnchorBlockHeight = uint64(slot), uint64(height)
		return a, err
	})
}

// payable selects the ledger rows somebody is owed for.
//
// Self-pay guard (#818): the same wallet on both sides is no real economy, and
// paying it would manufacture earnings from the treasury.
const payable = `l.settled_at IS NULL
	   AND l.provider_wallet <> ''
	   AND l.provider_wallet <> l.customer_wallet
	   AND l.provider_share >= $1`

// legacyRows returns how many payable rows are older than the first start of a
// worker that records its payouts and still wait for the one-time check. The
// first call marks that start.
func (s *payoutSession) legacyRows(ctx context.Context) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, recordTimeout)
	defer cancel()
	owed := fmt.Sprintf(`(SELECT l.created_at FROM %s l WHERE %s
	                      UNION ALL
	                      SELECT l.created_at FROM %s l WHERE %s) owed`,
		sessionLedger.table, payable, buildLedger.table, payable)
	var n int
	err := pgx.BeginFunc(ctx, s.conn, func(tx pgx.Tx) error {
		// The cutoff is after every row there is now, even if the clock that
		// stamped it runs ahead. Without such rows there is nothing to check.
		if _, err := tx.Exec(ctx, `
			INSERT INTO grid_payout_legacy_check (cutoff, checked_at)
			SELECT GREATEST(now(), max(created_at) + interval '1 microsecond'),
			       CASE WHEN count(*) = 0 THEN now() END
			  FROM `+owed+`
			ON CONFLICT (singleton) DO NOTHING`, int64(MinSettlementAtomic)); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `
			SELECT count(*) FROM `+owed+`, grid_payout_legacy_check c
			 WHERE c.checked_at IS NULL AND owed.created_at < c.cutoff`, int64(MinSettlementAtomic)).Scan(&n)
	})
	if err != nil {
		return 0, fmt.Errorf("count rows from before payouts were recorded: %w", err)
	}
	return n, nil
}

// unpaid returns up to limit rows to pay, oldest first, as one batch per
// provider wallet. It leaves out rows that belong to an open payout and rows
// that wait for the one-time check.
func (s *payoutSession) unpaid(ctx context.Context, l ledger, limit int) (map[string]walletBatch, error) {
	ctx, cancel := context.WithTimeout(ctx, recordTimeout)
	defer cancel()
	rows, err := s.conn.Query(ctx, fmt.Sprintf(`
		SELECT l.id, l.provider_wallet, l.provider_share
		  FROM %s l
		 WHERE %s
		   AND NOT EXISTS (SELECT 1 FROM grid_payout_attempt_row r
		                    WHERE r.ledger = $2 AND r.row_id = l.id AND r.holds_row)
		   AND EXISTS (SELECT 1 FROM grid_payout_legacy_check c
		                WHERE c.checked_at IS NOT NULL OR l.created_at >= c.cutoff)
		 ORDER BY l.created_at
		 LIMIT $3`, l.table, payable), int64(MinSettlementAtomic), l.name, limit)
	if err != nil {
		return nil, fmt.Errorf("list unpaid %s rows: %w", l.name, err)
	}
	defer rows.Close()
	out := make(map[string]walletBatch)
	for rows.Next() {
		var id uuid.UUID
		var wallet string
		var share int64
		if err := rows.Scan(&id, &wallet, &share); err != nil {
			return nil, err
		}
		b := out[wallet]
		b.ids = append(b.ids, id)
		b.sum += uint64(share)
		out[wallet] = b
	}
	return out, rows.Err()
}

// record stores a signed payout and the exact rows it covers. It fails, and
// stores nothing, unless all rows are still unsettled, belong to no other
// payout, and add up to the amount.
func (s *payoutSession) record(ctx context.Context, l ledger, ids []uuid.UUID, p *solana.SignedPayout) (*payoutAttempt, error) {
	a := &payoutAttempt{SignedPayout: *p, id: uuid.New(), rows: len(ids)}
	err := s.write(ctx, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `
			INSERT INTO grid_payout_attempt (
				id, signature, signed_tx, recipient_wallet, amount_atomic,
				last_valid_block_height, genesis_hash, anchor_slot, anchor_block_height
			) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
			a.id, a.Signature, a.Tx, a.Recipient, int64(a.Amount),
			int64(a.LastValidBlockHeight), a.GenesisHash, int64(a.AnchorSlot), int64(a.AnchorBlockHeight)); err != nil {
			return err
		}
		var n int
		var sum int64
		if err := tx.QueryRow(ctx, fmt.Sprintf(`
			WITH covered AS (
				INSERT INTO grid_payout_attempt_row (attempt_id, ledger, row_id, amount_atomic)
				SELECT $1, $2, l.id, l.provider_share
				  FROM %s l
				 WHERE l.id = ANY($3::uuid[]) AND l.settled_at IS NULL AND l.provider_wallet = $4
				   FOR UPDATE
				RETURNING amount_atomic)
			SELECT count(*), COALESCE(sum(amount_atomic), 0)::bigint FROM covered`, l.table),
			a.id, l.name, ids, a.Recipient).Scan(&n, &sum); err != nil {
			return err
		}
		if n != len(ids) || uint64(sum) != a.Amount {
			return fmt.Errorf("%d of %d rows are still unsettled and add up to %d, not %d", n, len(ids), sum, a.Amount)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("record payout: %w", err)
	}
	return a, nil
}

// settle closes a payout that is final on chain and settles its rows, in one
// transaction. It returns how many of the rows somebody else had settled
// already; there should be none.
func (s *payoutSession) settle(ctx context.Context, a *payoutAttempt) (settledBefore int, err error) {
	err = s.write(ctx, func(ctx context.Context, tx pgx.Tx) error {
		if err := closeAttempt(ctx, tx, a, "settled", ""); err != nil {
			return err
		}
		settledBefore = a.rows
		for _, l := range ledgers {
			tag, err := tx.Exec(ctx, fmt.Sprintf(`
				UPDATE %s l
				   SET settled_at = now(), tx_signature = $2
				  FROM grid_payout_attempt_row r
				 WHERE r.attempt_id = $1 AND r.ledger = $3 AND r.row_id = l.id
				   AND l.settled_at IS NULL`, l.table), a.id, a.Signature, l.name)
			if err != nil {
				return err
			}
			settledBefore -= int(tag.RowsAffected())
		}
		return nil
	})
	if err != nil {
		return 0, fmt.Errorf("settle %s: %w", a, err)
	}
	return settledBefore, nil
}

// release closes a payout that did not happen and never will ("failed" or
// "expired"), and frees its rows for another one.
func (s *payoutSession) release(ctx context.Context, a *payoutAttempt, status string) error {
	err := s.write(ctx, func(ctx context.Context, tx pgx.Tx) error {
		if err := closeAttempt(ctx, tx, a, status, a.why); err != nil {
			return err
		}
		for _, l := range ledgers {
			if _, err := tx.Exec(ctx, fmt.Sprintf(`
				UPDATE %s l
				   SET settle_attempts = settle_attempts + 1, last_error = $2
				  FROM grid_payout_attempt_row r
				 WHERE r.attempt_id = $1 AND r.ledger = $3 AND r.row_id = l.id
				   AND l.settled_at IS NULL`, l.table), a.id, a.why, l.name); err != nil {
				return err
			}
		}
		_, err := tx.Exec(ctx, `UPDATE grid_payout_attempt_row SET holds_row = FALSE WHERE attempt_id = $1`, a.id)
		return err
	})
	if err != nil {
		return fmt.Errorf("release %s: %w", a, err)
	}
	return nil
}

func closeAttempt(ctx context.Context, tx pgx.Tx, a *payoutAttempt, status, note string) error {
	tag, err := tx.Exec(ctx, `
		UPDATE grid_payout_attempt
		   SET status = $2, note = NULLIF($3, ''), closed_at = now()
		 WHERE id = $1 AND status = 'open'`, a.id, status, note)
	if err == nil && tag.RowsAffected() != 1 {
		return errors.New("it is no longer open")
	}
	return err
}

// noteFailure counts a payout that could not even be signed or recorded.
func (s *payoutSession) noteFailure(ctx context.Context, l ledger, ids []uuid.UUID, why string) error {
	return s.write(ctx, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, fmt.Sprintf(`
			UPDATE %s SET settle_attempts = settle_attempts + 1, last_error = $2
			 WHERE id = ANY($1::uuid[]) AND settled_at IS NULL`, l.table), ids, why)
		return err
	})
}
