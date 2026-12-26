// Package config reads the settings of payout-svc.
package config

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"strconv"
)

const (
	grid = 1_000_000_000
	// 0.1 SOL: twenty thousand transfers, or accounts for some fifty owners.
	lamportsPerDay = 100_000_000
)

// Config is what payout-svc needs.
type Config struct {
	Listen      string
	DatabaseURL string
	// KeyPath is the file with the key of the paying wallet.
	KeyPath string
	NodeURL string
	Mint    string
	// Genesis names the one network on which this service signs.
	Genesis string
	// Site is our web address, as it stands in what an owner signs for his wallet.
	Site string

	OwnerPerDay    int64
	AllPerDay      int64
	LamportsPerDay int64
}

// Load reads the settings. The limits of the ledger stand in billing-svc; the
// two here are this service's own, and the lower ones count.
func Load() (*Config, error) {
	var bad []error
	required := func(name string) string {
		value := os.Getenv(name)
		if value == "" {
			bad = append(bad, fmt.Errorf("%s is required", name))
		}
		return value
	}
	number := func(name string, def int64) int64 {
		value := os.Getenv(name)
		if value == "" {
			return def
		}
		n, err := strconv.ParseInt(value, 10, 64)
		if err != nil || n < 1 || n > 1_000_000_000 {
			bad = append(bad, fmt.Errorf("%s=%q is not a whole number from 1 to 1000000000", name, value))
		}
		return n
	}

	c := &Config{
		Listen:         os.Getenv("LISTEN_ADDR"),
		DatabaseURL:    required("DATABASE_URL"),
		KeyPath:        required("IOGRID_PAYOUT_KEY_PATH"),
		NodeURL:        required("SOLANA_RPC_URL"),
		Mint:           required("GRID_TOKEN_MINT_ADDRESS"),
		Genesis:        required("IOGRID_PAYOUT_GENESIS"),
		OwnerPerDay:    number("IOGRID_PAYOUT_OWNER_PER_DAY", 5_000) * grid,
		AllPerDay:      number("IOGRID_PAYOUT_ALL_PER_DAY", 50_000) * grid,
		LamportsPerDay: lamportsPerDay,
	}
	if c.Listen == "" {
		c.Listen = ":8080"
	}
	if web := required("WEB_BASE_URL"); web != "" {
		address, err := url.Parse(web)
		if err != nil || address.Host == "" {
			bad = append(bad, fmt.Errorf("WEB_BASE_URL=%q is not an address such as https://iogrid.example", web))
		} else {
			c.Site = address.Host
		}
	}
	if len(bad) > 0 {
		return nil, errors.Join(bad...)
	}
	return c, nil
}
