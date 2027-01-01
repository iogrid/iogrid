package store

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Eraser takes a customer out of the books at once, because he asks for it.
type Eraser struct{ pool *pgxpool.Pool }

func NewEraser(pool *pgxpool.Pool) *Eraser { return &Eraser{pool} }

// Erase ends every connection of a customer, and makes it nobody's like Forget, and so is every paid month and every stop
// of his that has ended. found says whether there was anything.
//
// What has let him in at the homes of others is deleted. guests are these connections: the homes still have them.
//
// What a connection was for the owner of the computer stays, so he still gets what it has earned. Its time stays as well
// until Forget takes it, or the goal of the VPN would count it as one that failed.
//
// A paid month that runs and a stop that holds keep their customer: whoever knows a number could take the one from
// somebody else, and get rid of the other.
func (e *Eraser) Erase(ctx context.Context, customer uuid.UUID) (found bool, guests []string, err error) {
	err = pgx.BeginFunc(ctx, e.pool, func(tx pgx.Tx) error {
		// MixMonths writes all months anew: it has to be done first, or a month would come back with its customer.
		if _, err := tx.Exec(ctx, `LOCK TABLE vpn_months IN ROW EXCLUSIVE MODE`); err != nil {
			return err
		}
		if err := lockMonthsOf(ctx, tx, customer); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `
			DELETE FROM vpn_way_guests g USING vpn_sessions s WHERE s.id = g.session_id AND s.customer_id = $1
			RETURNING s.id::text`, customer)
		if err != nil {
			return err
		}
		if guests, err = pgx.CollectRows(rows, pgx.RowTo[string]); err != nil {
			return err
		}
		for _, q := range []string{`
			WITH his AS (
				SELECT id, date_trunc('day', created_at, 'UTC') AS day FROM vpn_sessions WHERE customer_id = $1 ORDER BY id FOR UPDATE
			), nobody AS (
				SELECT day, gen_random_uuid() AS number FROM his GROUP BY day
			), held AS (
				UPDATE vpn_session_escrow e SET customer_id = nobody.number FROM his JOIN nobody USING (day) WHERE e.session_id = his.id
			)
			UPDATE vpn_sessions s
			   SET customer_id = nobody.number, ` + ofNobody + `,
			       state = CASE WHEN s.terminated_at IS NULL THEN 'TERMINATING' ELSE s.state END, terminated_at = COALESCE(s.terminated_at, now())
			  FROM his JOIN nobody USING (day) WHERE s.id = his.id`, `
			UPDATE vpn_months SET customer_id = gen_random_uuid(), off_at = NULL, kind = ''
			 WHERE customer_id = $1 AND ends_on < (now() AT TIME ZONE 'UTC')::date`, `
			UPDATE vpn_stops SET customer_id = gen_random_uuid() WHERE customer_id = $1 AND ended_at IS NOT NULL`,
		} {
			done, err := tx.Exec(ctx, q, customer)
			if err != nil {
				return err
			}
			found = found || done.RowsAffected() > 0
		}
		return nil
	})
	if err != nil {
		return false, nil, fmt.Errorf("erase a customer: %w", err)
	}
	return found, guests, nil
}
