package ledger

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"math"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// A call for AI costs units (docs/contracts/programs-v1.md, section 7). How many is known only when it has
// ended, so it holds the most that it can cost first. The calls of one key at one run of a model share a
// hold, which is one of those that are renewed (quota.go) and has units where the others have minutes: it
// covers what the ended calls have used and what the open ones may use. So a day with a thousand calls is
// one entry for the customer and a few parts for the owner of the computer.

// The kind of these holds, and the row of the table price.
const (
	aiKind = "ai"
	aiUnit = "ai_unit"
)

const (
	aiSlice = 10 * time.Minute // so often its owner earns what was used, and so long it stays open without a call
	aiHold  = 24 * time.Hour   // the oldest hold that takes another call
	// aiLost is far more than any call takes that does not say more itself: whoever made an older one is gone and will not
	// end it. It is free.
	aiLost = 30 * time.Minute
	aiKeep = 30 * 24 * time.Hour // the calls of a closed hold
)

// What a caller may ask for instead of aiLost.
const (
	LeastAILost = aiLost
	MostAILost  = 6 * time.Hour
)

// UnknownCall is the code of a Refusal.
const UnknownCall = "unknown_call"

// AICall is one call before it is made.
type AICall struct {
	ID        string // 32 hex; the same id is the same call
	Workspace uuid.UUID
	APIKey    string
	Run       string // the run of the model that answers
	Provider  uuid.UUID
	Owner     uuid.UUID  // of that computer
	OrderedBy *uuid.UUID // nil when nobody knows whose key it is
	Units     int        // the most that it can use
	// Leave is how many units more have to be free, for other calls of the caller. They are not held.
	Leave int
	// LostAfter is when it is given up if nobody ends it; 0: after aiLost.
	LostAfter time.Duration
}

// BeginAI holds the units of a call. On the caller's own computer it is free: then nothing is written, and
// there is nothing to end.
func (l *Ledger) BeginAI(ctx context.Context, c AICall) (free bool, err error) {
	if c.OrderedBy != nil && *c.OrderedBy == c.Owner {
		return true, nil
	}
	c.LostAfter = cmp.Or(c.LostAfter, aiLost)
	return false, l.locked(ctx, c.Workspace, func(tx pgx.Tx, a account) (*Refusal, error) {
		var same bool
		err := tx.QueryRow(ctx, `
			SELECT h.workspace_id = $2 AND h.api_key = $3 AND h.run_id = $4 AND c.held = $5 AND c.lost_after = $6::interval
			  FROM ai_call c JOIN ai_hold h USING (build_id) WHERE c.call_id = $1`,
			c.ID, c.Workspace, c.APIKey, c.Run, c.Units, c.LostAfter).Scan(&same)
		switch {
		case err == nil && !same:
			return &Refusal{Code: OtherContent, Message: "this call was begun with other content"}, nil
		case err == nil:
			return nil, nil
		case !errors.Is(err, pgx.ErrNoRows):
			return nil, err
		}

		if reason, err := standing(ctx, tx, &Hold{WorkspaceID: c.Workspace, APIKey: c.APIKey}); err != nil {
			return nil, err
		} else if reason == KeyRevoked {
			return &Refusal{Code: KeyRevoked, Message: "this key was revoked"}, nil
		} else if reason != "" {
			return refuse(reason, 0, 0), nil
		}
		h, err := openAI(ctx, tx, c)
		if err != nil {
			return nil, err
		}
		price := int64(0)
		if h != nil {
			price = h.Price
		} else if err := tx.QueryRow(ctx, `SELECT amount FROM price WHERE item = $1`, aiUnit).Scan(&price); errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNoPrice
		} else if err != nil {
			return nil, err
		}
		needed := price * int64(c.Units)
		if spent, err := aiSpent(ctx, tx, c.Workspace); err != nil {
			return nil, err
		} else if spent+needed > l.limits.AIPerDay {
			return &Refusal{Code: DailyLimitReached, Needed: l.limits.AIPerDay,
				Message: "the calls for AI of this workspace may cost " + GridText(l.limits.AIPerDay) + " in 24 hours"}, nil
		}
		if a.available < needed+price*int64(c.Leave) {
			if a.available+a.reserved < needed {
				return refuse(InsufficientCredit, needed, a.available), nil
			}
			no := refuse("credit", needed, a.available)
			no.Needed, no.Available = needed, a.available // who can do with less asks for that
			return no, nil
		}
		if h == nil {
			if h, err = newAI(ctx, tx, c, price); err != nil {
				return nil, err
			}
		}
		if _, err := tx.Exec(ctx, `INSERT INTO ai_call (call_id, build_id, held, lost_after) VALUES ($1, $2, $3, $4)`, c.ID, h.BuildID, c.Units, c.LostAfter); err != nil {
			return nil, err
		}
		if _, err := tx.Exec(ctx, `UPDATE ai_hold SET last_call_at = clock_timestamp() WHERE build_id = $1`, h.BuildID); err != nil {
			return nil, err
		}
		return nil, cover(ctx, tx, h.BuildID)
	})
}

// aiSpent is what the calls for AI of a workspace have cost in the last 24 hours, with the most that its open ones may
// still cost. A hold counts in full until a day after its end, so that nobody has to add up thousands of calls for each
// new one.
func aiSpent(ctx context.Context, tx pgx.Tx, workspace uuid.UUID) (spent int64, err error) {
	return spent, tx.QueryRow(ctx, `
		SELECT coalesce(sum(price * CASE WHEN closed_at IS NULL THEN reserved_minutes ELSE charged_minutes END), 0)::bigint
		  FROM credit_hold WHERE workspace_id = $1 AND kind = $2 AND (closed_at IS NULL OR closed_at > clock_timestamp() - interval '24 hours')`,
		workspace, aiKind).Scan(&spent)
}

// openAI returns the hold that takes this call, nil when a new one is needed.
func openAI(ctx context.Context, tx pgx.Tx, c AICall) (*Hold, error) {
	var build string
	err := tx.QueryRow(ctx, `
		SELECT h.build_id FROM ai_hold a JOIN credit_hold h USING (build_id)
		 WHERE a.workspace_id = $1 AND a.api_key = $2 AND a.run_id = $3 AND a.provider_id = $4 AND a.owner_user_id = $5
		   AND a.ordered_by IS NOT DISTINCT FROM $6
		   AND h.closed_at IS NULL AND h.created_at > clock_timestamp() - $7::interval
		 ORDER BY h.created_at DESC LIMIT 1`,
		c.Workspace, c.APIKey, c.Run, c.Provider, c.Owner, c.OrderedBy, aiHold).Scan(&build)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return find(ctx, tx, build)
}

// newAI opens a hold of one unit, the least that a hold can have. cover makes it as large as it has to be.
func newAI(ctx context.Context, tx pgx.Tx, c AICall, price int64) (*Hold, error) {
	build := strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err := tx.Exec(ctx, `
		INSERT INTO credit_hold (build_id, workspace_id, api_key, price, reserved_minutes, first_minutes, kind)
		VALUES ($1, $2, $3, $4, 1, 1, $5)`, build, c.Workspace, c.APIKey, price, aiKind); err != nil {
		return nil, err
	}
	if err := post(ctx, tx, entry{c.Workspace, "reserve", build, -price, price, programGateway, ""}); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO ai_hold (build_id, workspace_id, api_key, run_id, provider_id, owner_user_id, ordered_by)
		VALUES ($1, $2, $3, $4, $5, $6, $7)`, build, c.Workspace, c.APIKey, c.Run, c.Provider, c.Owner, c.OrderedBy); err != nil {
		return nil, err
	}
	return find(ctx, tx, build)
}

// who, for what the door for AI did.
const programGateway = "program-gateway"

// cover lets a hold have what its ended calls have used and its open ones may use.
func cover(ctx context.Context, tx pgx.Tx, build string) error {
	var workspace uuid.UUID
	var more int64
	if err := tx.QueryRow(ctx, `
		UPDATE credit_hold h SET reserved_minutes = n.units
		  FROM (SELECT o.build_id, o.reserved_minutes AS had, greatest(1, a.used +
		               coalesce((SELECT sum(held) FROM ai_call c WHERE c.build_id = a.build_id AND c.used IS NULL), 0))::int AS units
		          FROM ai_hold a JOIN credit_hold o USING (build_id) WHERE a.build_id = $1) n
		 WHERE h.build_id = n.build_id RETURNING h.workspace_id, h.price * (n.units - n.had)`, build).Scan(&workspace, &more); err != nil {
		return err
	}
	return move(ctx, tx, workspace, -more, more)
}

// EndAI says what a call has used, 0 when it brought nothing. More than it holds is not charged. The same
// call again gets the answer of the first time.
func (l *Ledger) EndAI(ctx context.Context, call string, workspace uuid.UUID, units int) (charged int64, err error) {
	err = l.locked(ctx, workspace, func(tx pgx.Tx, _ account) (*Refusal, error) {
		var build string
		var held int
		var used *int
		err := tx.QueryRow(ctx, `SELECT build_id, held, c.used FROM ai_call c JOIN ai_hold USING (build_id)
			WHERE call_id = $1 AND workspace_id = $2`, call, workspace).Scan(&build, &held, &used)
		if errors.Is(err, pgx.ErrNoRows) {
			return &Refusal{Code: UnknownCall, Message: "nobody has begun this call"}, nil
		}
		if err != nil {
			return nil, err
		}
		h, err := find(ctx, tx, build)
		if err != nil {
			return nil, err
		}
		if used != nil {
			charged = h.Price * int64(*used)
			return nil, nil
		}
		if h.ClosedAt != nil {
			return &Refusal{Code: HoldClosed, Message: "the hold of this call is closed"}, nil
		}
		units = min(max(units, 0), held)
		charged = h.Price * int64(units)
		return nil, l.endCall(ctx, tx, h, call, units)
	})
	return charged, err
}

func (l *Ledger) endCall(ctx context.Context, tx pgx.Tx, h *Hold, call string, units int) error {
	if _, err := tx.Exec(ctx, `UPDATE ai_call SET used = $2 WHERE call_id = $1`, call, units); err != nil {
		return err
	}
	var used int
	var owner uuid.UUID
	var orderedBy *uuid.UUID
	if err := tx.QueryRow(ctx, `UPDATE ai_hold SET used = used + $2, last_call_at = clock_timestamp()
		WHERE build_id = $1 RETURNING used, owner_user_id, ordered_by`, h.BuildID, units).Scan(&used, &owner, &orderedBy); err != nil {
		return err
	}
	// The slice before the hold shrinks, or after: both fit, for what is used stays covered.
	var due bool
	if err := tx.QueryRow(ctx, `
		UPDATE credit_hold h SET slice = slice + 1, renewed_at = clock_timestamp(), earned_minutes = $2, provider_id = a.provider_id
		  FROM ai_hold a
		 WHERE h.build_id = $1 AND a.build_id = h.build_id AND $2 > h.earned_minutes
		   AND coalesce(h.renewed_at, h.created_at) < clock_timestamp() - $3::interval
		RETURNING true`, h.BuildID, used, aiSlice).Scan(&due); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if due {
		if err := l.earnPart(ctx, tx, h.BuildID, h.Slice+1, used-h.EarnedMinutes, 0, &owner, orderedBy); err != nil {
			return err
		}
	}
	return cover(ctx, tx, h.BuildID)
}

// WatchAI closes the holds that nobody calls any more, now and once a minute, as Watch does its work.
func (l *Ledger) WatchAI(ctx context.Context, log *slog.Logger) {
	for tick := time.NewTicker(time.Minute); ; {
		if err := l.closeAI(ctx); err != nil && ctx.Err() == nil {
			log.Error("not all holds for AI could be closed", slog.String("error", err.Error()))
		}
		select {
		case <-ctx.Done():
			tick.Stop()
			return
		case <-tick.C:
		}
	}
}

// closeAI ends the calls that were lost, then closes the holds without an open call that had none for a
// while or are old, and forgets the calls of those that were closed long ago. A hold that only waits for its open calls is
// left out: many of them would take the places of those that can be closed.
func (l *Ledger) closeAI(ctx context.Context) error {
	rows, err := l.pool.Query(ctx, `
		SELECT a.build_id, a.workspace_id FROM ai_hold a JOIN credit_hold h USING (build_id)
		 WHERE h.closed_at IS NULL AND (
		       EXISTS (SELECT FROM ai_call c WHERE c.build_id = a.build_id AND c.used IS NULL AND c.began_at + c.lost_after < clock_timestamp())
		       OR (a.last_call_at < clock_timestamp() - $1::interval OR h.created_at < clock_timestamp() - $2::interval)
		          AND NOT EXISTS (SELECT FROM ai_call c WHERE c.build_id = a.build_id AND c.used IS NULL))
		 ORDER BY a.last_call_at LIMIT 500`, aiSlice, aiHold)
	if err != nil {
		return err
	}
	type due struct {
		Build     string
		Workspace uuid.UUID
	}
	all, err := pgx.CollectRows(rows, pgx.RowToStructByPos[due])
	if err != nil {
		return err
	}
	var errs []error
	for _, d := range all {
		errs = append(errs, l.locked(ctx, d.Workspace, func(tx pgx.Tx, _ account) (*Refusal, error) {
			return nil, l.closeIdleAI(ctx, tx, d.Build)
		}))
	}
	_, err = l.pool.Exec(ctx, `
		DELETE FROM ai_call c USING credit_hold h WHERE h.build_id = c.build_id AND h.closed_at < clock_timestamp() - $1::interval`, aiKeep)
	return errors.Join(append(errs, err)...)
}

func (l *Ledger) closeIdleAI(ctx context.Context, tx pgx.Tx, build string) error {
	if _, err := tx.Exec(ctx, `
		UPDATE ai_call SET used = 0 WHERE build_id = $1 AND used IS NULL AND began_at + lost_after < clock_timestamp()`,
		build); err != nil {
		return err
	}
	if h, err := find(ctx, tx, build); err != nil || h.ClosedAt != nil {
		return err // another replica was here
	}
	if err := cover(ctx, tx, build); err != nil {
		return err
	}
	var used int
	var provider, owner uuid.UUID
	var orderedBy *uuid.UUID
	err := tx.QueryRow(ctx, `
		SELECT a.used, a.provider_id, a.owner_user_id, a.ordered_by FROM ai_hold a JOIN credit_hold h USING (build_id)
		 WHERE a.build_id = $1 AND (a.last_call_at < clock_timestamp() - $2::interval OR h.created_at < clock_timestamp() - $3::interval)
		   AND NOT EXISTS (SELECT FROM ai_call c WHERE c.build_id = a.build_id AND c.used IS NULL)`,
		build, aiSlice, aiHold).Scan(&used, &provider, &owner, &orderedBy)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil // somebody calls again
	}
	if err != nil {
		return err
	}
	h, err := find(ctx, tx, build)
	if err != nil {
		return err
	}
	computer := &provider
	if used == 0 {
		computer = nil
	}
	if h, err = end(ctx, tx, *h, used, time.Time{}, computer, programGateway, ""); err != nil {
		return err
	}
	if used == 0 {
		return nil
	}
	_, err = l.earn(ctx, tx, *h, Run{ProviderID: provider, OwnerID: &owner, OrderedBy: orderedBy})
	return err
}

// MaxAIUnits is more than any call can use, so that no wrong number empties an account.
const MaxAIUnits = math.MaxInt16
