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
	// Make lets a new device through a computer and returns its pass, once. ErrTooMany after maxDevices. After one
	// that was ended today it goes on with the amount of that one: nobody gets a new one by ending and adding.
	Make(ctx context.Context, owner, computer, computerName, name string) (Device, string, error)
	// Of returns the devices of a person, the newest first.
	Of(ctx context.Context, owner string) ([]Device, error)
	// End takes the pass of a device back. Nothing of the device stays but, until the day is over, the number of
	// bytes that it has used. A device that is not this person's is ErrNone.
	End(ctx context.Context, owner, id string) error
	// EndAll does it for all devices of a person. None is no error.
	EndAll(ctx context.Context, owner string) error
	// Find returns the device that has this pass.
	Find(ctx context.Context, pass string) (Device, error)
	// Count adds what went through a device to its amount and returns what that makes today. When the pass was
	// taken back it is ErrNone, and counted all the same.
	Count(ctx context.Context, id, amount string, bytes int64) (today int64, err error)
	// Tidy forgets what devices have used on the days before. Only the limit of a day needs it.
	Tidy(ctx context.Context) error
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
    used_at       TIMESTAMPTZ             -- when something went through last, for its owner's page
);
CREATE INDEX IF NOT EXISTS vpn_devices_owner ON vpn_devices (owner_id);
-- What may go through in a day. It outlives its device until the day is over, and the next device of the same
-- person has it then.
CREATE TABLE IF NOT EXISTS vpn_amounts (
    id        TEXT PRIMARY KEY,
    owner_id  TEXT NOT NULL,
    device_id TEXT UNIQUE,              -- who has it now
    day       DATE NOT NULL,            -- of the bytes, in UTC
    bytes     BIGINT NOT NULL DEFAULT 0 -- both ways
);
CREATE INDEX IF NOT EXISTS vpn_amounts_owner ON vpn_amounts (owner_id);`)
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
	// Amount is the id of what it may use in a day.
	Amount string `json:"-"`
	// Today is what went through today, both ways, in bytes.
	Today int64 `json:"today"`
}

// ErrTooMany says that somebody has as many devices as they may have.
var ErrTooMany = errors.New("vpn: too many devices")

// ErrNone says that there is no such pass or device, or no more.
var ErrNone = errors.New("vpn: no such device")

const thisDay = `(now() AT TIME ZONE 'UTC')::date`

const columns = `d.id, d.owner_id, d.provider_id, d.computer_name, d.name, d.made_at, d.used_at, a.id,
CASE WHEN a.day = ` + thisDay + ` THEN a.bytes ELSE 0 END`

const withAmounts = ` FROM vpn_devices d JOIN vpn_amounts a ON a.device_id = d.id `

func (d *Device) fields() []any {
	return []any{&d.ID, &d.Owner, &d.Computer, &d.ComputerName, &d.Name, &d.MadeAt, &d.UsedAt, &d.Amount, &d.Today}
}

// alone does something with the devices of one person while nobody else does.
func (p *Table) alone(ctx context.Context, owner string, do func(tx pgx.Tx) error) error {
	return pgx.BeginFunc(ctx, p.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('vpn-devices ' || $1::text, 0))`, owner); err != nil {
			return err
		}
		return do(tx)
	})
}

func (p *Table) Make(ctx context.Context, owner, computer, computerName, name string) (d Device, pass string, err error) {
	raw := make([]byte, 32)
	_, _ = rand.Read(raw) // it never returns an error
	pass = base64.RawURLEncoding.EncodeToString(raw)
	hash := sha256.Sum256([]byte(pass))
	err = p.alone(ctx, owner, func(tx pgx.Tx) error {
		var have int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM vpn_devices WHERE owner_id = $1`, owner).Scan(&have); err != nil {
			return err
		}
		if have >= maxDevices {
			return ErrTooMany
		}
		id := uuid.NewString()
		if _, err := tx.Exec(ctx, `INSERT INTO vpn_devices (id, owner_id, provider_id, computer_name, name, pass_hash)
VALUES ($1, $2, $3, $4, $5, $6)`, id, owner, computer, computerName, name, hash[:]); err != nil {
			return err
		}
		// It goes on with the amount of a device that was ended today, the one of which the least is left.
		if _, err := tx.Exec(ctx, `INSERT INTO vpn_amounts AS a (id, owner_id, device_id, day)
VALUES (coalesce((SELECT id FROM vpn_amounts WHERE owner_id = $2 AND device_id IS NULL AND day = `+thisDay+`
    ORDER BY bytes DESC, id LIMIT 1), $3), $2, $1, `+thisDay+`)
ON CONFLICT (id) DO UPDATE SET device_id = excluded.device_id`, id, owner, uuid.NewString()); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `SELECT `+columns+withAmounts+`WHERE d.id = $1`, id).Scan(d.fields()...)
	})
	if err != nil {
		return Device{}, "", fmt.Errorf("vpn: make: %w", err)
	}
	return d, pass, nil
}

func (p *Table) Of(ctx context.Context, owner string) ([]Device, error) {
	rows, err := p.pool.Query(ctx, `SELECT `+columns+withAmounts+`WHERE d.owner_id = $1 ORDER BY d.made_at DESC, d.id`, owner)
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
	err := p.alone(ctx, owner, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `DELETE FROM vpn_devices WHERE id = $1 AND owner_id = $2`, id, owner)
		if err == nil && tag.RowsAffected() == 0 {
			return ErrNone
		}
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE vpn_amounts SET device_id = NULL WHERE device_id = $1`, id)
		return err
	})
	if err != nil {
		return fmt.Errorf("vpn: end: %w", err)
	}
	return nil
}

// EndAll works also where the VPN was never switched on, and there is no table.
func (p *Table) EndAll(ctx context.Context, owner string) error {
	err := p.alone(ctx, owner, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `WITH devices AS (DELETE FROM vpn_devices WHERE owner_id = $1)
DELETE FROM vpn_amounts WHERE owner_id = $1`, owner)
		return err
	})
	if no, ok := errors.AsType[*pgconn.PgError](err); ok && no.Code == "42P01" {
		return nil // undefined_table
	}
	if err != nil {
		return fmt.Errorf("vpn: end all: %w", err)
	}
	return nil
}

func (p *Table) Tidy(ctx context.Context) error {
	if _, err := p.pool.Exec(ctx, `WITH ended AS (DELETE FROM vpn_amounts WHERE device_id IS NULL AND day < `+thisDay+`)
UPDATE vpn_amounts SET bytes = 0 WHERE device_id IS NOT NULL AND bytes > 0 AND day < `+thisDay); err != nil {
		return fmt.Errorf("vpn: tidy: %w", err)
	}
	return nil
}

func (p *Table) Find(ctx context.Context, pass string) (d Device, err error) {
	hash := sha256.Sum256([]byte(pass))
	err = p.pool.QueryRow(ctx, `SELECT `+columns+withAmounts+`WHERE d.pass_hash = $1`, hash[:]).Scan(d.fields()...)
	if errors.Is(err, pgx.ErrNoRows) {
		return d, ErrNone
	}
	if err != nil {
		return d, fmt.Errorf("vpn: find: %w", err)
	}
	return d, nil
}

func (p *Table) Count(ctx context.Context, id, amount string, bytes int64) (sum int64, err error) {
	var there bool
	err = p.pool.QueryRow(ctx, `WITH device AS (
    UPDATE vpn_devices SET used_at = CASE WHEN $3 > 0 THEN now() ELSE used_at END
    WHERE id = $1 RETURNING 1)
UPDATE vpn_amounts SET bytes = CASE WHEN day = `+thisDay+` THEN bytes ELSE 0 END + $3, day = `+thisDay+`
WHERE id = $2 RETURNING bytes, EXISTS (SELECT 1 FROM device)`, id, amount, bytes).Scan(&sum, &there)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && !there {
		return 0, ErrNone
	}
	if err != nil {
		return 0, fmt.Errorf("vpn: count: %w", err)
	}
	return sum, nil
}
