package phones

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit"
)

// Ledger is billing-svc, which charges for the data that is kept.
type Ledger interface {
	// Storage charges one day (2026-12-31, by UTC) of a phone: once, however often and by whichever pod it is asked for.
	Storage(ctx context.Context, workspaceID, phoneID, day string, bytes int64) error
}

// askAgain is how long nobody asks once more for a phone whose day is not paid yet: another pod may be at it, billing-svc may
// not answer, or the credit is not enough.
const askAgain = 5 * time.Minute

// day is one of a phone that has data and is not paid yet.
type day struct {
	phone, workspace, day string
	bytes                 int64
}

// sweepStorage has each day charged on which a phone has saved data. It is an idempotent receiver that is told at least once:
// the ledger takes a phone and a day once, and stored_on only saves the question. So it does not matter how many pods ask, and
// where one of them stops. A day on which none of them runs is a gift.
//
// Without enough credit the phone is marked, and nothing else happens: no data is deleted because of it, and no debt grows.
func (s *Service) sweepStorage(ctx context.Context) error {
	if s.ledger == nil || s.files == nil {
		return nil
	}
	var failed error
	for {
		some, err := s.unpaid(ctx)
		if err != nil || len(some) == 0 {
			return errors.Join(failed, err)
		}
		for _, d := range some {
			// One of them is enough to know: without billing-svc it is the same for all.
			if err := s.payStorage(ctx, d); err != nil && failed == nil {
				failed = fmt.Errorf("the data of phone %s on %s: %w", d.phone, d.day, err)
			}
		}
	}
}

// unpaid takes phones whose data is not paid for today, for askAgain. A deleted one costs nothing, nor does the version before
// the present one.
func (s *Service) unpaid(ctx context.Context) ([]day, error) {
	rows, err := s.pool.Query(ctx, `
UPDATE build_gateway_phones p SET stored_asked_at = now()
  FROM (SELECT p.id, v.size, (now() AT TIME ZONE 'utc')::date AS today
          FROM build_gateway_phones p JOIN build_gateway_phone_files v ON v.phone_id = p.id AND v.version = p.version
         WHERE p.stays AND p.deleted_at IS NULL AND p.version > 0 AND v.saved_at IS NOT NULL AND p.platform = ANY($1)
           AND (p.stored_on IS NULL OR p.stored_on < (now() AT TIME ZONE 'utc')::date)
           AND (p.stored_asked_at IS NULL OR p.stored_asked_at < now() - $2::interval)
         ORDER BY p.stored_asked_at NULLS FIRST, p.id LIMIT 50 FOR UPDATE OF p SKIP LOCKED) due
 WHERE p.id = due.id RETURNING p.id, p.workspace_id, due.today::text, due.size`, s.platformsKept(), askAgain)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (d day, err error) {
		return d, r.Scan(&d.phone, &d.workspace, &d.day, &d.bytes)
	})
}

func (s *Service) payStorage(ctx context.Context, d day) error {
	err := s.ledger.Storage(ctx, d.workspace, d.phone, d.day, d.bytes)
	if no := (*credit.Refusal)(nil); errors.As(err, &no) && (no.Code == credit.Insufficient || no.Code == credit.Frozen) {
		_, err = s.pool.Exec(ctx, `UPDATE build_gateway_phones SET unpaid_since = COALESCE(unpaid_since, now()) WHERE id = $1`, d.phone)
		return err
	}
	if err != nil {
		return err
	}
	_, err = s.pool.Exec(ctx, `UPDATE build_gateway_phones SET stored_on = GREATEST(stored_on, $2::date), unpaid_since = NULL WHERE id = $1`, d.phone, d.day)
	return err
}
