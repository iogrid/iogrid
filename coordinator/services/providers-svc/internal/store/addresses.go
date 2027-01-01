package store

import (
	"context"
	"fmt"
	"log/slog"
	"net/netip"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/iogrid/iogrid/coordinator/shared/uplink"
)

// addressKept is how long an address stays written down after the computer has another one: as long as vpn-svc knows
// whose a connection was.
const addressKept = 31 * 24 * time.Hour

// HadAddress is one computer that has called us from an address.
type HadAddress struct {
	ProviderID string `json:"provider_id" db:"provider_id"`
	Address    string `json:"address" db:"address"`
	// Since is empty when the computer had the address already as we began to write it down, Until when it has it still.
	Since    *time.Time `json:"since,omitempty" db:"since"`
	Until    *time.Time `json:"until,omitempty" db:"until"`
	LastSeen time.Time  `json:"last_seen" db:"last_seen_at"`
	Removed  bool       `json:"removed" db:"removed"`
}

// AddressBook knows which computer had an address when. The store in memory is none.
type AddressBook interface {
	// HadAddress returns the computers that had the address at any time between from and to, the newest first. Of an IPv6
	// address the network of the home counts: a computer changes the rest by itself.
	HadAddress(ctx context.Context, address netip.Addr, from, to time.Time) ([]HadAddress, error)
	// Uplinks returns what the internet connections of these computers count as, for each one that there is.
	Uplinks(ctx context.Context, providerIDs ...string) (map[string]uplink.Uplink, error)
	// ForgetAddresses deletes what is older than we keep it.
	ForgetAddresses(ctx context.Context) error
}

func (p *pgStore) HadAddress(ctx context.Context, address netip.Addr, from, to time.Time) ([]HadAddress, error) {
	address = address.Unmap()
	bits := 32
	if address.Is6() {
		bits = 64
	}
	home, err := address.Prefix(bits)
	if err != nil {
		return nil, fmt.Errorf("who had an address: %w", err)
	}
	// A computer that was silent before from may have had another address since: its last one does not count then.
	rows, err := p.pool.Query(ctx, `
		SELECT a.provider_id::text, host(a.address) AS address, a.since, a.until, v.last_seen_at, v.removed_at IS NOT NULL AS removed
		  FROM provider_addresses a JOIN providers v ON v.id = a.provider_id
		 WHERE a.address <<= $1::text::inet
		   AND (a.since IS NULL OR a.since <= $3) AND COALESCE(a.until, v.last_seen_at) >= $2
		 ORDER BY a.since DESC NULLS LAST, a.provider_id
		 LIMIT 100`, home.String(), from, to)
	if err != nil {
		return nil, fmt.Errorf("who had an address: %w", err)
	}
	had, err := pgx.CollectRows(rows, pgx.RowToStructByName[HadAddress])
	if err != nil {
		return nil, fmt.Errorf("who had an address: %w", err)
	}
	return had, nil
}

// noteAddress writes down that a computer has this address from now on. tx holds the lock of the computer's row.
func noteAddress(ctx context.Context, tx pgx.Tx, pr *Provider, at time.Time) error {
	address := nullString(pr.NetworkInfo.PublicIP)
	if _, err := tx.Exec(ctx, `
		UPDATE provider_addresses SET until = $3
		 WHERE provider_id = $1 AND until IS NULL AND address IS DISTINCT FROM $2::text::inet`, pr.ID, address, at); err != nil {
		return fmt.Errorf("end the address of a computer: %w", err)
	}
	if address == nil {
		return nil
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO provider_addresses (provider_id, address, since) VALUES ($1, $2::text::inet, $3)
		ON CONFLICT DO NOTHING`, pr.ID, address, at); err != nil {
		return fmt.Errorf("note the address of a computer: %w", err)
	}
	return nil
}

func (p *pgStore) ForgetAddresses(ctx context.Context) error {
	_, err := p.pool.Exec(ctx, `DELETE FROM provider_addresses WHERE until < $1`, time.Now().Add(-addressKept))
	return err
}

// CleanAddresses forgets old addresses at the start and then every hour, until ctx ends. A round that fails is made up
// for by the next one. Several copies of the service may do it at once.
func CleanAddresses(ctx context.Context, book AddressBook, log *slog.Logger) {
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		if err := book.ForgetAddresses(ctx); err != nil && ctx.Err() == nil {
			log.Warn("old addresses of computers were not deleted, the next round tries again", slog.String("error", err.Error()))
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

var _ AddressBook = (*pgStore)(nil)
