package way

import (
	"context"
	"errors"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Device is a phone or a computer that its owner has let into their VPN.
type Device struct {
	ID, Account, Name string
	// PublicKey is its WireGuard key, 32 bytes. The other half never leaves it.
	PublicKey []byte
	// SecretHash is the SHA-256 of what it shows to come in.
	SecretHash []byte
	CreatedAt  time.Time
	LastSeen   time.Time
}

var (
	// ErrNoCode: the code is unknown, used or too old. Nobody learns which.
	ErrNoCode = errors.New("way: no such code")
	// ErrNoDevice: it is unknown or has been removed.
	ErrNoDevice = errors.New("way: no such device")
	// ErrTooMany: the account has as many devices as it may have.
	ErrTooMany = errors.New("way: too many devices")
)

// MostDevices is how many devices one account may have.
const MostDevices = 10

// Store keeps the devices and the codes that let them in.
type Store interface {
	// AddCode adds the one code of this account that counts from now on: an older one is over.
	AddCode(ctx context.Context, hash []byte, account string, until time.Time) error
	// UseCode takes the code away and adds the device to its account, both or neither.
	UseCode(ctx context.Context, hash []byte, d Device) (Device, error)
	Device(ctx context.Context, id string) (Device, error)
	Devices(ctx context.Context, account string) ([]Device, error)
	Remove(ctx context.Context, account, id string) error
	// RemoveAll removes all devices of an account, the codes that wait for one, and how long its computers were there for
	// others. It returns which devices.
	RemoveAll(ctx context.Context, account string) (ids []string, err error)
	Seen(ctx context.Context, id string) error
}

// Nothing is the store of a service without a database, where no device was ever kept. It is for [Hub.MountOff], which
// asks for nothing else.
type Nothing struct{ Store }

// RemoveAll implements [Store].
func (Nothing) RemoveAll(context.Context, string) ([]string, error) { return nil, nil }

// Postgres is the store of the service.
type Postgres struct{ Pool *pgxpool.Pool }

func (p Postgres) AddCode(ctx context.Context, hash []byte, account string, until time.Time) error {
	return pgx.BeginFunc(ctx, p.Pool, func(tx pgx.Tx) error {
		// Two new codes of one account may come at the same moment.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('vpn_way_codes:' || $1, 0))`, account); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `
			WITH old AS (DELETE FROM vpn_way_codes WHERE account_id = $2 OR expires_at < now())
			INSERT INTO vpn_way_codes (code_hash, account_id, expires_at) VALUES ($1, $2, $3)`, hash, account, until)
		return err
	})
}

func (p Postgres) UseCode(ctx context.Context, hash []byte, d Device) (Device, error) {
	err := pgx.BeginFunc(ctx, p.Pool, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx,
			`DELETE FROM vpn_way_codes WHERE code_hash = $1 AND expires_at > now() RETURNING account_id`, hash).Scan(&d.Account)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNoCode
		}
		if err != nil {
			return err
		}
		// Nobody adds another device to this account now: it has no second code, and a new one waits for this one (AddCode).
		err = tx.QueryRow(ctx, `
			INSERT INTO vpn_way_devices (id, account_id, name, public_key, secret_hash)
			SELECT $1, $2, $3, $4, $5 WHERE (SELECT count(*) FROM vpn_way_devices WHERE account_id = $2) < $6
			RETURNING created_at`, d.ID, d.Account, d.Name, d.PublicKey, d.SecretHash, MostDevices).Scan(&d.CreatedAt)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrTooMany
		}
		return err
	})
	return d, err
}

const deviceColumns = `id::text, account_id, name, public_key, secret_hash, created_at, coalesce(last_seen_at, 'epoch')`

func scanDevice(row pgx.CollectableRow) (d Device, err error) {
	err = row.Scan(&d.ID, &d.Account, &d.Name, &d.PublicKey, &d.SecretHash, &d.CreatedAt, &d.LastSeen)
	return d, err
}

func (p Postgres) Device(ctx context.Context, id string) (Device, error) {
	if uuid.Validate(id) != nil {
		return Device{}, ErrNoDevice
	}
	rows, err := p.Pool.Query(ctx, `SELECT `+deviceColumns+` FROM vpn_way_devices WHERE id = $1`, id)
	if err != nil {
		return Device{}, err
	}
	d, err := pgx.CollectExactlyOneRow(rows, scanDevice)
	if errors.Is(err, pgx.ErrNoRows) {
		return Device{}, ErrNoDevice
	}
	return d, err
}

func (p Postgres) Devices(ctx context.Context, account string) ([]Device, error) {
	rows, err := p.Pool.Query(ctx, `SELECT `+deviceColumns+` FROM vpn_way_devices WHERE account_id = $1 ORDER BY created_at, id`, account)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanDevice)
}

func (p Postgres) Remove(ctx context.Context, account, id string) error {
	if uuid.Validate(id) != nil {
		return ErrNoDevice
	}
	done, err := p.Pool.Exec(ctx, `DELETE FROM vpn_way_devices WHERE id = $1 AND account_id = $2`, id, account)
	if err == nil && done.RowsAffected() == 0 {
		return ErrNoDevice
	}
	return err
}

func (p Postgres) RemoveAll(ctx context.Context, account string) (ids []string, err error) {
	// The codes first: a device that comes in with one at this moment is through before, or finds none.
	if _, err := p.Pool.Exec(ctx, `DELETE FROM vpn_way_codes WHERE account_id = $1`, account); err != nil {
		return nil, err
	}
	if _, err := p.Pool.Exec(ctx, `DELETE FROM vpn_way_shared WHERE account_id = $1`, account); err != nil {
		return nil, err
	}
	rows, err := p.Pool.Query(ctx, `DELETE FROM vpn_way_devices WHERE account_id = $1 RETURNING id::text`, account)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

func (p Postgres) Seen(ctx context.Context, id string) error {
	_, err := p.Pool.Exec(ctx, `UPDATE vpn_way_devices SET last_seen_at = now() WHERE id = $1`, id)
	return err
}

// Memory is a store for tests.
type Memory struct {
	mu      sync.Mutex
	codes   map[string]code
	devices []Device
}

type code struct {
	account string
	until   time.Time
}

func (m *Memory) AddCode(_ context.Context, hash []byte, account string, until time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.codes == nil {
		m.codes = map[string]code{}
	}
	maps.DeleteFunc(m.codes, func(_ string, c code) bool { return c.account == account })
	m.codes[string(hash)] = code{account, until}
	return nil
}

func (m *Memory) UseCode(_ context.Context, hash []byte, d Device) (Device, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.codes[string(hash)]
	if !ok || !time.Now().Before(c.until) {
		return Device{}, ErrNoCode
	}
	count := 0
	for _, other := range m.devices {
		if other.Account == c.account {
			count++
		}
	}
	if count >= MostDevices {
		return Device{}, ErrTooMany
	}
	delete(m.codes, string(hash))
	d.Account, d.CreatedAt = c.account, time.Now()
	m.devices = append(m.devices, d)
	return d, nil
}

func (m *Memory) Device(_ context.Context, id string) (Device, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, d := range m.devices {
		if d.ID == id {
			return d, nil
		}
	}
	return Device{}, ErrNoDevice
}

func (m *Memory) Devices(_ context.Context, account string) (own []Device, _ error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, d := range m.devices {
		if d.Account == account {
			own = append(own, d)
		}
	}
	return own, nil
}

func (m *Memory) Remove(_ context.Context, account, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	at := slices.IndexFunc(m.devices, func(d Device) bool { return d.ID == id && d.Account == account })
	if at < 0 {
		return ErrNoDevice
	}
	m.devices = slices.Delete(m.devices, at, at+1)
	return nil
}

func (m *Memory) RemoveAll(_ context.Context, account string) (ids []string, _ error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	maps.DeleteFunc(m.codes, func(_ string, c code) bool { return c.account == account })
	m.devices = slices.DeleteFunc(m.devices, func(d Device) bool {
		if d.Account == account {
			ids = append(ids, d.ID)
		}
		return d.Account == account
	})
	return ids, nil
}

func (m *Memory) Seen(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.devices {
		if m.devices[i].ID == id {
			m.devices[i].LastSeen = time.Now()
		}
	}
	return nil
}
