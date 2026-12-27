package proof

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iogrid/iogrid/coordinator/shared/room"
)

// Records is what is kept: migration 0015.
type Records interface {
	// Challenge keeps the SHA-256 of a challenge, in the place of an earlier one for this run.
	Challenge(ctx context.Context, providerID, run string, sum [32]byte, now time.Time) error
	// Use takes the challenge away and says whether it was there and made after since.
	Use(ctx context.Context, providerID, run string, sum [32]byte, since time.Time) (bool, error)
	Shown(ctx context.Context, providerID, kind string, is shown, now time.Time) error
	Refused(ctx context.Context, providerID, kind, why string, now time.Time) error
	// Keep opens the room of p.Run at p.From, or renews it until p.Until. The errors are ErrOtherRoom and
	// ErrRoomOver.
	Keep(ctx context.Context, providerID string, p room.Pass) error
}

type postgres struct{ pool *pgxpool.Pool }

// NewPostgres returns records in the database of providers-svc.
func NewPostgres(pool *pgxpool.Pool) Records { return postgres{pool} }

func (db postgres) Challenge(ctx context.Context, providerID, run string, sum [32]byte, now time.Time) error {
	if _, err := db.pool.Exec(ctx, `DELETE FROM room_challenges WHERE made_at < $1`, now.Add(-challengeLasts)); err != nil {
		return fmt.Errorf("proof: old challenges: %w", err)
	}
	_, err := db.pool.Exec(ctx, `
		INSERT INTO room_challenges (provider_id, run, sha256, made_at) VALUES ($1, $2, $3, $4)
		ON CONFLICT (provider_id, run) DO UPDATE SET sha256 = EXCLUDED.sha256, made_at = EXCLUDED.made_at`,
		providerID, run, sum[:], now)
	if err != nil {
		return fmt.Errorf("proof: a challenge: %w", err)
	}
	return nil
}

func (db postgres) Use(ctx context.Context, providerID, run string, sum [32]byte, since time.Time) (bool, error) {
	var made time.Time
	err := db.pool.QueryRow(ctx, `DELETE FROM room_challenges WHERE provider_id = $1 AND run = $2 AND sha256 = $3 RETURNING made_at`,
		providerID, run, sum[:]).Scan(&made)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("proof: a challenge: %w", err)
	}
	return made.After(since), nil
}

func (db postgres) Shown(ctx context.Context, providerID, kind string, is shown, now time.Time) error {
	_, err := db.pool.Exec(ctx, `
		INSERT INTO proofs (provider_id, kind, level, version, shown_at) VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (provider_id) DO UPDATE SET kind = EXCLUDED.kind, level = EXCLUDED.level, version = EXCLUDED.version, shown_at = EXCLUDED.shown_at`,
		providerID, kind, is.level, is.version, now)
	if err != nil {
		return fmt.Errorf("proof: a proof: %w", err)
	}
	return nil
}

func (db postgres) Refused(ctx context.Context, providerID, kind, why string, now time.Time) error {
	_, err := db.pool.Exec(ctx, `
		INSERT INTO proofs (provider_id, refused_kind, refused_why, refused_at) VALUES ($1, $2, $3, $4)
		ON CONFLICT (provider_id) DO UPDATE SET refused_kind = EXCLUDED.refused_kind, refused_why = EXCLUDED.refused_why, refused_at = EXCLUDED.refused_at`,
		providerID, kind, why, now)
	if err != nil {
		return fmt.Errorf("proof: a refused proof: %w", err)
	}
	return nil
}

func (db postgres) Keep(ctx context.Context, providerID string, p room.Pass) error {
	if _, err := db.pool.Exec(ctx, `DELETE FROM rooms WHERE until < $1`, p.From.Add(-kept)); err != nil {
		return fmt.Errorf("proof: old rooms: %w", err)
	}
	// One statement, so two questions at the same time cannot make two rooms.
	tag, err := db.pool.Exec(ctx, `
		INSERT INTO rooms (run, provider_id, order_id, public_key, level, checked, version, opened_at, until)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		ON CONFLICT (run) DO UPDATE SET checked = EXCLUDED.checked, version = EXCLUDED.version, until = GREATEST(rooms.until, EXCLUDED.until)
		WHERE rooms.provider_id = EXCLUDED.provider_id AND rooms.order_id = EXCLUDED.order_id AND rooms.public_key = EXCLUDED.public_key
			AND rooms.level = EXCLUDED.level AND rooms.until > EXCLUDED.opened_at`,
		p.Run, providerID, p.Order, p.Room, p.Level, p.Checked, p.Version, p.From, p.Until)
	if err != nil {
		return fmt.Errorf("proof: a room: %w", err)
	}
	if tag.RowsAffected() > 0 {
		return nil
	}
	var same bool
	if err := db.pool.QueryRow(ctx, `SELECT provider_id = $2 AND order_id = $3 AND public_key = $4 AND level = $5 FROM rooms WHERE run = $1`,
		p.Run, providerID, p.Order, p.Room, p.Level).Scan(&same); err != nil {
		return fmt.Errorf("proof: a room: %w", err)
	}
	if same {
		return ErrRoomOver
	}
	return ErrOtherRoom
}
