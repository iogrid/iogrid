package store

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// MadeKey is an API key in billing-svc and the workspace that it is for.
type MadeKey struct {
	ID          uuid.UUID `json:"id"`
	WorkspaceID uuid.UUID `json:"workspace_id"`
}

// mayMakeKeys are the memberships m that can have an API key: one pays with the balance.
const mayMakeKeys = `m.role IN ('OWNER', 'ADMIN')`

// NoteKey writes down who has made a key. ErrMayNot: the maker may not have one, or not any more, so
// it has to end at once.
func (s *Store) NoteKey(ctx context.Context, key MadeKey, maker uuid.UUID) error {
	tag, err := s.Pool.Exec(ctx, `
		INSERT INTO key_makers (key_id, workspace_id, user_id)
		SELECT $1, m.workspace_id, m.user_id FROM workspace_members m WHERE m.workspace_id = $2 AND m.user_id = $3 AND `+mayMakeKeys+`
		ON CONFLICT (key_id) DO UPDATE SET made_at = key_makers.made_at`, key.ID, key.WorkspaceID, maker)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrMayNot
	}
	return err
}

// KeysToEnd lists the keys whose maker is in the team no more, or only looks: of one workspace, or
// with uuid.Nil of all. It lists 500 at most, so whoever ends them asks again until there is none.
func (s *Store) KeysToEnd(ctx context.Context, workspace uuid.UUID) ([]MadeKey, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT k.key_id, k.workspace_id FROM key_makers k
		 WHERE ($1 = '00000000-0000-0000-0000-000000000000'::uuid OR k.workspace_id = $1)
		   AND NOT EXISTS (SELECT 1 FROM workspace_members m WHERE m.workspace_id = k.workspace_id AND m.user_id = k.user_id AND `+mayMakeKeys+`)
		 ORDER BY k.made_at, k.key_id LIMIT 500`, workspace)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[MadeKey])
}

// KeysWithMaker lists the keys of a workspace of which this service knows who has made them. A key from
// before it did is not among them.
func (s *Store) KeysWithMaker(ctx context.Context, workspace uuid.UUID) ([]uuid.UUID, error) {
	rows, err := s.Pool.Query(ctx, `SELECT key_id FROM key_makers WHERE workspace_id = $1`, workspace)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
}

// KeyEnded forgets who made a key that is no more.
func (s *Store) KeyEnded(ctx context.Context, key uuid.UUID) error {
	_, err := s.Pool.Exec(ctx, `DELETE FROM key_makers WHERE key_id = $1`, key)
	return err
}
