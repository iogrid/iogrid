package store

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Act is something that one of the people who look after ioGrid did, or whom they looked at.
type Act struct {
	ID int64     `json:"id"`
	At time.Time `json:"at"`
	By uuid.UUID `json:"by"`
	// Who is their address, while the account is there.
	Who  *string         `json:"who,omitempty"`
	Act  string          `json:"act"`
	Said json.RawMessage `json:"said"`
	// Before and After are how the thing stood that it changed. Nil: a look, or nobody could say.
	Before json.RawMessage `json:"before,omitempty"`
	After  json.RawMessage `json:"after,omitempty"`
	// Status is how it ended, as a status of HTTP. Nil: nobody has written that down.
	Status *int `json:"status,omitempty"`
}

// BeginAct writes down that it is about to happen, and returns its number for EndAct.
func (s *Store) BeginAct(ctx context.Context, by uuid.UUID, act string, said, before json.RawMessage) (id int64, err error) {
	err = s.Pool.QueryRow(ctx, `INSERT INTO admin_acts (by, act, said, before) VALUES ($1, $2, $3, $4) RETURNING id`, by, act, said, before).Scan(&id)
	return id, err
}

// EndAct writes down how it ended. The first word stays.
func (s *Store) EndAct(ctx context.Context, id int64, status int, after json.RawMessage) error {
	_, err := s.Pool.Exec(ctx, `INSERT INTO admin_act_ends (act_id, status, after) VALUES ($1, $2, $3) ON CONFLICT DO NOTHING`, id, status, after)
	return err
}

// PurgeActs deletes what is older than a year. The database refuses it of anything younger.
func (s *Store) PurgeActs(ctx context.Context) error {
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		for _, sql := range []string{
			`DELETE FROM admin_act_ends WHERE at < now() - interval '1 year'`,
			`DELETE FROM admin_acts a WHERE at < now() - interval '1 year' AND NOT EXISTS (SELECT 1 FROM admin_act_ends e WHERE e.act_id = a.id)`,
		} {
			if _, err := tx.Exec(ctx, sql); err != nil {
				return fmt.Errorf("old acts of administrators: %w", err)
			}
		}
		return nil
	})
}

// Acts are the newest before the one named; 0 begins at the top.
func (s *Store) Acts(ctx context.Context, before int64, most int) ([]Act, error) {
	rows, err := s.Pool.Query(ctx, `SELECT a.id, a.at, a.by,
			(SELECT i.email::text FROM identifiers i WHERE i.user_id = a.by AND i.email IS NOT NULL ORDER BY i.verified DESC, i.email LIMIT 1),
			a.act, a.said, a.before, e.after, e.status
		FROM admin_acts a LEFT JOIN admin_act_ends e ON e.act_id = a.id
		WHERE $1 = 0 OR a.id < $1 ORDER BY a.id DESC LIMIT $2`, before, most)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Act])
}
