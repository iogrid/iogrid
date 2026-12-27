// Package vpn lets an iPhone, iPad or Mac into the internet through a computer of the same person at home
// (docs/adr/0020, docs/contracts/vpn-v1.md). The device asks for each connection with HTTP/2 CONNECT, and the
// computer opens it, over the line that it holds to us.
//
// Nobody writes down where a device goes to: no target stands in a log, a table or a trace here, and no pass.
package vpn

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	// maxDevices is how many devices of one person have a pass at the same time.
	maxDevices = 10
	// passLetters is the length of a pass: 256 random bits in base64url without its end.
	passLetters = 43
)

// Passes are the devices that may go out through a computer. The pass itself is nowhere, only its hash.
type Passes interface {
	// Make lets a new device through a computer and returns its pass, once. ErrTooMany after maxDevices.
	Make(ctx context.Context, owner, computer, computerName, name string) (Device, string, error)
	// Of returns the devices of a person, the newest first.
	Of(ctx context.Context, owner string) ([]Device, error)
	// End takes the pass of a device back, and nothing of the device stays. A device that is not this person's
	// is ErrNone.
	End(ctx context.Context, owner, id string) error
	// EndAll does it for all devices of a person. None is no error.
	EndAll(ctx context.Context, owner string) error
	// Find returns the device that has this pass.
	Find(ctx context.Context, pass string) (Device, error)
	// Count adds what went through a device and returns what that makes today. A pass that was taken back
	// is ErrNone.
	Count(ctx context.Context, id string, bytes int64) (today int64, err error)
}

// Table has them in PostgreSQL.
type Table struct{ pool *pgxpool.Pool }

func NewTable(pool *pgxpool.Pool) *Table { return &Table{pool: pool} }

// EnsureSchema makes the table. Every pod may call it at any time.
func (p *Table) EnsureSchema(ctx context.Context) error {
	_, err := p.pool.Exec(ctx, `
SELECT pg_advisory_xact_lock(hashtextextended('build-schema', 0));
CREATE TABLE IF NOT EXISTS vpn_devices (
    id            TEXT PRIMARY KEY,
    owner_id      TEXT NOT NULL,          -- whose device it is, and whose computer
    provider_id   TEXT NOT NULL,          -- the computer it goes out through
    computer_name TEXT NOT NULL,
    name          TEXT NOT NULL,          -- of the device, in its owner's words
    pass_hash     BYTEA NOT NULL UNIQUE,  -- SHA-256
    made_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    used_at       TIMESTAMPTZ,            -- when something went through last
    day           DATE,                   -- the day of day_bytes, in UTC
    day_bytes     BIGINT NOT NULL DEFAULT 0,
    all_bytes     BIGINT NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS vpn_devices_owner ON vpn_devices (owner_id);`)
	if err != nil {
		return fmt.Errorf("vpn: ensure schema: %w", err)
	}
	return nil
}

// Device is one of them, for its owner.
type Device struct {
	ID           string     `json:"id"`
	Owner        string     `json:"-"`
	Computer     string     `json:"computer"`
	ComputerName string     `json:"computer_name"`
	Name         string     `json:"name"`
	MadeAt       time.Time  `json:"made_at"`
	UsedAt       *time.Time `json:"used_at"`
	// Today is what went through today, both ways, in bytes.
	Today int64 `json:"today"`
}

// ErrTooMany says that somebody has as many devices as they may have.
var ErrTooMany = errors.New("vpn: too many devices")

// ErrNone says that there is no such pass or device, or no more.
var ErrNone = errors.New("vpn: no such device")

const columns = `id, owner_id, provider_id, computer_name, name, made_at, used_at,
CASE WHEN day = (now() AT TIME ZONE 'UTC')::date THEN day_bytes ELSE 0 END`

func (d *Device) fields() []any {
	return []any{&d.ID, &d.Owner, &d.Computer, &d.ComputerName, &d.Name, &d.MadeAt, &d.UsedAt, &d.Today}
}

func (p *Table) Make(ctx context.Context, owner, computer, computerName, name string) (d Device, pass string, err error) {
	raw := make([]byte, 32)
	_, _ = rand.Read(raw) // it never returns an error
	pass = base64.RawURLEncoding.EncodeToString(raw)
	hash := sha256.Sum256([]byte(pass))
	err = pgx.BeginFunc(ctx, p.pool, func(tx pgx.Tx) error {
		// One after the other for each person, so that the count is right.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('vpn-devices ' || $1::text, 0))`, owner); err != nil {
			return err
		}
		var have int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM vpn_devices WHERE owner_id = $1`, owner).Scan(&have); err != nil {
			return err
		}
		if have >= maxDevices {
			return ErrTooMany
		}
		return tx.QueryRow(ctx, `INSERT INTO vpn_devices (id, owner_id, provider_id, computer_name, name, pass_hash)
VALUES ($1, $2, $3, $4, $5, $6) RETURNING `+columns, uuid.NewString(), owner, computer, computerName, name, hash[:]).Scan(d.fields()...)
	})
	if err != nil {
		return Device{}, "", fmt.Errorf("vpn: make: %w", err)
	}
	return d, pass, nil
}

func (p *Table) Of(ctx context.Context, owner string) ([]Device, error) {
	rows, err := p.pool.Query(ctx, `SELECT `+columns+` FROM vpn_devices WHERE owner_id = $1 ORDER BY made_at DESC, id`, owner)
	if err != nil {
		return nil, fmt.Errorf("vpn: devices: %w", err)
	}
	all, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (d Device, err error) { return d, row.Scan(d.fields()...) })
	if err != nil {
		return nil, fmt.Errorf("vpn: devices: %w", err)
	}
	return all, nil
}

func (p *Table) End(ctx context.Context, owner, id string) error {
	tag, err := p.pool.Exec(ctx, `DELETE FROM vpn_devices WHERE id = $1 AND owner_id = $2`, id, owner)
	if err != nil {
		return fmt.Errorf("vpn: end: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNone
	}
	return nil
}

// EndAll works also where the VPN was never switched on, and there is no table.
func (p *Table) EndAll(ctx context.Context, owner string) error {
	_, err := p.pool.Exec(ctx, `DELETE FROM vpn_devices WHERE owner_id = $1`, owner)
	if no, ok := errors.AsType[*pgconn.PgError](err); ok && no.Code == "42P01" {
		return nil // undefined_table
	}
	if err != nil {
		return fmt.Errorf("vpn: end all: %w", err)
	}
	return nil
}

func (p *Table) Find(ctx context.Context, pass string) (d Device, err error) {
	hash := sha256.Sum256([]byte(pass))
	err = p.pool.QueryRow(ctx, `SELECT `+columns+` FROM vpn_devices WHERE pass_hash = $1`, hash[:]).Scan(d.fields()...)
	if errors.Is(err, pgx.ErrNoRows) {
		return d, ErrNone
	}
	if err != nil {
		return d, fmt.Errorf("vpn: find: %w", err)
	}
	return d, nil
}

func (p *Table) Count(ctx context.Context, id string, bytes int64) (today int64, err error) {
	err = p.pool.QueryRow(ctx, `UPDATE vpn_devices SET
    day_bytes = CASE WHEN day = (now() AT TIME ZONE 'UTC')::date THEN day_bytes ELSE 0 END + $2,
    day = (now() AT TIME ZONE 'UTC')::date,
    all_bytes = all_bytes + $2,
    used_at = CASE WHEN $2 > 0 THEN now() ELSE used_at END
WHERE id = $1 RETURNING day_bytes`, id, bytes).Scan(&today)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, ErrNone
	}
	if err != nil {
		return 0, fmt.Errorf("vpn: count: %w", err)
	}
	return today, nil
}
