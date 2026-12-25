package config

import (
	"strings"
	"testing"
)

func set(t *testing.T, more map[string]string) {
	t.Helper()
	all := map[string]string{
		"LISTEN_ADDR":                 "",
		"DATABASE_URL":                "postgres://db/x",
		"IOGRID_PAYOUT_KEY_PATH":      "/key",
		"SOLANA_RPC_URL":              "http://node",
		"GRID_TOKEN_MINT_ADDRESS":     "mint",
		"IOGRID_PAYOUT_GENESIS":       "genesis",
		"IOGRID_PAYOUT_OWNER_PER_DAY": "",
		"IOGRID_PAYOUT_ALL_PER_DAY":   "",
	}
	for name, value := range more {
		all[name] = value
	}
	for name, value := range all {
		t.Setenv(name, value)
	}
}

func TestLoad(t *testing.T) {
	set(t, nil)
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	want := Config{
		Listen: ":8080", DatabaseURL: "postgres://db/x", KeyPath: "/key", NodeURL: "http://node", Mint: "mint", Genesis: "genesis",
		OwnerPerDay: 1_000 * grid, AllPerDay: 10_000 * grid, LamportsPerDay: 100_000_000,
	}
	if *c != want {
		t.Errorf("got %+v, want %+v", *c, want)
	}
	set(t, map[string]string{"IOGRID_PAYOUT_OWNER_PER_DAY": "7", "IOGRID_PAYOUT_ALL_PER_DAY": "9"})
	if c, err = Load(); err != nil || c.OwnerPerDay != 7*grid || c.AllPerDay != 9*grid {
		t.Errorf("got %+v, %v", c, err)
	}
}

// No network, no key and no token has a default: a service that pays must have
// been told where.
func TestWhatIsMissingIsNamed(t *testing.T) {
	for _, name := range []string{"DATABASE_URL", "IOGRID_PAYOUT_KEY_PATH", "SOLANA_RPC_URL", "GRID_TOKEN_MINT_ADDRESS", "IOGRID_PAYOUT_GENESIS"} {
		set(t, map[string]string{name: ""})
		if _, err := Load(); err == nil || err.Error() != name+" is required" {
			t.Errorf("without %s: %v", name, err)
		}
	}
	for _, bad := range []string{"0", "-5", "ten", "1000000001", "1.5"} {
		set(t, map[string]string{"IOGRID_PAYOUT_ALL_PER_DAY": bad})
		if _, err := Load(); err == nil || !strings.Contains(err.Error(), "IOGRID_PAYOUT_ALL_PER_DAY") {
			t.Errorf("a limit of %q: %v", bad, err)
		}
	}
}
