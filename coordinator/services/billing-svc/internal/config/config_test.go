package config

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/ledger"
	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/ping"
)

func TestLoadRequiresDatabaseURL(t *testing.T) {
	t.Setenv("DATABASE_URL", "")
	_, err := Load()
	if err == nil {
		t.Fatalf("expected error when DATABASE_URL unset")
	}
}

func TestLoadAppliesDefaults(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://localhost/billing")
	t.Setenv("LISTEN_ADDR", "")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.ListenAddr != defaultListenAddr {
		t.Errorf("ListenAddr default: got %q", cfg.ListenAddr)
	}
}

func TestStripeEnabled(t *testing.T) {
	cfg := &Config{}
	if cfg.StripeEnabled() {
		t.Errorf("expected disabled when key empty")
	}
	cfg.StripeSecretKey = "sk_test_123"
	if !cfg.StripeEnabled() {
		t.Errorf("expected enabled when key set")
	}
}

func TestLoadPriceIDs(t *testing.T) {
	t.Setenv("STRIPE_PRICE_PAYG", "price_payg")
	t.Setenv("STRIPE_PRICE_GROWTH", "price_growth")
	t.Setenv("STRIPE_PRICE_STARTER", "")
	t.Setenv("STRIPE_PRICE_ENTERPRISE", "")
	m := loadPriceIDs()
	if m["PAYG"] != "price_payg" {
		t.Errorf("PAYG not set")
	}
	if m["GROWTH"] != "price_growth" {
		t.Errorf("GROWTH not set")
	}
	if _, ok := m["STARTER"]; ok {
		t.Errorf("STARTER should be omitted when empty")
	}
}

// Without the connection to Ping the service starts, but a wrong value is a typing error, and
// money could go elsewhere.
func TestTheConnectionToPing(t *testing.T) {
	const wallet = "TheWaLLetofThisShop111111111111111111111111"
	t.Setenv("DATABASE_URL", "postgres://localhost/billing")
	for _, c := range []struct {
		address, wallet, names string // names: the setting that the error names
	}{
		{"", "", ""}, {"https://payments.example.com", wallet, ""}, {"https://payments.example.com", "", ""},
		{"http://payments.example.com", wallet, "IOGRID_PING_URL"}, {"https://payments.example.com", "0x00", "IOGRID_PING_WALLET"},
	} {
		t.Setenv("IOGRID_PING_URL", c.address)
		t.Setenv("IOGRID_PING_WALLET", c.wallet)
		_, err := Load()
		if (err != nil) != (c.names != "") || err != nil && (!strings.Contains(err.Error(), c.names) || strings.Contains(err.Error(), "0x00")) {
			t.Errorf("%q and %q: %v", c.address, c.wallet, err)
		}
	}
}

// A test payment, for which nobody was charged, gives tokens only where somebody has said so,
// and never beside a main network.
func TestWhereATestPaymentCounts(t *testing.T) {
	const address, wallet = "https://payments.example.com", "TheWaLLetofThisShop111111111111111111111111"
	t.Setenv("DATABASE_URL", "postgres://localhost/billing")
	t.Setenv("IOGRID_PING_URL", address)
	t.Setenv("IOGRID_PING_WALLET", wallet)
	t.Setenv("WEB_BASE_URL", "https://iogrid.example")
	settings := func(simulated bool) ping.Settings {
		s, err := ping.NewSettings(address, wallet, ping.DefaultDir, "https://iogrid.example", simulated)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	for _, c := range []struct {
		value, node     string
		counts, refused bool
	}{
		{"", "", false, false}, {"false", "", false, false}, {"1", "", false, false}, {"yes", "", false, false}, {"True", "", false, false},
		{"true", "", true, false}, {"true", "https://api.testnet.solana.com", true, false},
		{"true", "https://api.mainnet-beta.solana.com", false, true}, {"true", "https://Solana-Mainnet.example/v2", false, true},
		{"false", "https://api.mainnet-beta.solana.com", false, false},
	} {
		t.Setenv("IOGRID_PING_SIMULATED", c.value)
		t.Setenv("SOLANA_RPC_URL", c.node)
		cfg, err := Load()
		if (err != nil) != c.refused || err != nil && !strings.Contains(err.Error(), "IOGRID_PING_SIMULATED") {
			t.Errorf("%q at %q: %v", c.value, c.node, err)
		}
		if !c.refused && !reflect.DeepEqual(cfg.Ping, settings(c.counts)) {
			t.Errorf("%q at %q: whether a test payment counts is not %v", c.value, c.node, c.counts)
		}
	}
}

// The mails are optional, so a wrong port must not stop the service.
func TestThePortOfTheMailServer(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://localhost/billing")
	for port, want := range map[string]int{
		"": 587, "25": 25, "587\n": 587, " 2525 ": 2525, "submission": 0, "0": 0, "-1": 0, "65536": 0, "5 87": 0,
	} {
		t.Setenv("SMTP_PORT", port)
		cfg, err := Load()
		if err != nil {
			t.Errorf("SMTP_PORT=%q stops the service: %v", port, err)
			continue
		}
		if (cfg.SMTPError == nil) != (want != 0) || want != 0 && cfg.SMTP.Port != want {
			t.Errorf("SMTP_PORT=%q: port %d, %v", port, cfg.SMTP.Port, cfg.SMTPError)
		}
	}
}

func TestTheLimitsOfTheCredit(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://localhost/billing")
	want := ledger.Limits{
		MinutesPerDay: 1200, OpenBuilds: 10, BuildsPerHour: 100, WorkspaceOpenBuilds: 20, OpenPrograms: 50, ProgramsPerHour: 500, AIPerDay: 500 * ledger.Grid,
		GrantMax: 1000 * ledger.Grid, GrantsPerDay: 10_000 * ledger.Grid, BookedPerDay: 10_000 * ledger.Grid,
		EarningAge: 7 * 24 * time.Hour, WalletWait: 7 * 24 * time.Hour, SendAge: 7 * 24 * time.Hour, Site: "app.iogrid.org",
		PayoutEvery: 24 * time.Hour,
		PayoutMin:   10 * ledger.Grid, PayoutOwnerPerDay: 5000 * ledger.Grid, PayoutAllPerDay: 50_000 * ledger.Grid,
	}
	if cfg, err := Load(); err != nil || cfg.CreditLimits != want {
		t.Errorf("without settings: %+v %v", cfg, err)
	}
	t.Setenv("IOGRID_CREDIT_OPEN_BUILDS", "3")
	t.Setenv("IOGRID_CREDIT_GRANT_MAX", "50")
	t.Setenv("IOGRID_CREDIT_BOOKED_PER_DAY", "70")
	want.OpenBuilds, want.GrantMax, want.BookedPerDay = 3, 50*ledger.Grid, 70*ledger.Grid
	if cfg, err := Load(); err != nil || cfg.CreditLimits != want {
		t.Errorf("with settings: %+v %v", cfg, err)
	}
	for _, bad := range []string{"0", "-1", "1.5", "1e3", "ten", "1000000001"} {
		t.Setenv("IOGRID_CREDIT_OPEN_BUILDS", bad)
		if _, err := Load(); err == nil || !strings.Contains(err.Error(), "IOGRID_CREDIT_OPEN_BUILDS") {
			t.Errorf("%q was accepted: %v", bad, err)
		}
	}
}

// The checks against the chain are optional, so wrong settings must not stop the service.
// A month of the VPN is sold only where somebody has said so.
func TestTheMonthOfTheVPN(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://x")
	for value, sold := range map[string]bool{"": false, "false": false, "yes": false, "true": true} {
		t.Setenv("IOGRID_VPN_MONTH_SOLD", value)
		if cfg, err := Load(); err != nil || cfg.VPNMonths != sold {
			t.Errorf("%q: sold %v, %v", value, cfg != nil && cfg.VPNMonths, err)
		}
	}
}

func TestTheConnectionToTheChain(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://localhost/billing")
	const mint, wallet = "So11111111111111111111111111111111111111112", "11111111111111111111111111111111"
	for name, c := range map[string]struct {
		node, mint, wallet string
		there, good        bool
	}{
		"no settings":   {"", "", "", false, true},
		"without node":  {"", mint, wallet, true, true}, // the public one of the test network
		"with a node":   {"https://node.example.com", mint, wallet, true, true},
		"half of them":  {"", mint, "", false, false},
		"no address":    {"node", mint, wallet, false, false},
		"a wrong place": {"", mint, "wallet", false, false},
	} {
		t.Setenv("SOLANA_RPC_URL", c.node)
		t.Setenv("GRID_TOKEN_MINT_ADDRESS", c.mint)
		t.Setenv("IOGRID_GRID_WALLET", c.wallet)
		if cfg, err := Load(); err != nil || (cfg.Chain != nil) != c.there || (cfg.ChainError == nil) != c.good {
			t.Errorf("%s: %v, a connection %t, %v", name, err, cfg.Chain != nil, cfg.ChainError)
		}
	}
}

// Payouts are off until somebody says devnet, and no word opens the main network.
func TestThePayouts(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://localhost/billing")
	for value, on := range map[string]bool{"": false, "off": false, "devnet": true} {
		t.Setenv("IOGRID_PAYOUTS", value)
		if cfg, err := Load(); err != nil || cfg.CreditLimits.Payouts != on {
			t.Errorf("%q: %v %v", value, cfg, err)
		}
	}
	for _, bad := range []string{"on", "true", "mainnet", "mainnet-beta", "Devnet"} {
		t.Setenv("IOGRID_PAYOUTS", bad)
		if _, err := Load(); err == nil || !strings.Contains(err.Error(), "IOGRID_PAYOUTS") {
			t.Errorf("%q was accepted: %v", bad, err)
		}
	}
}

// Without the link nobody is asked to connect a Ping wallet.
func TestTheLinkThatOpensPing(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://localhost/billing")
	for _, good := range []string{"", "cash://connect", "https://ping.example/connect"} {
		t.Setenv("IOGRID_PING_CONNECT", good)
		if cfg, err := Load(); err != nil || cfg.CreditLimits.PingConnect != good {
			t.Errorf("%q: %+v, %v", good, cfg, err)
		}
	}
	for _, bad := range []string{"connect", "http://ping.example/connect", "javascript://connect", "cash:connect", "cash://connect?to=iogrid",
		"cash://connect#", "https://ping.example/" + strings.Repeat("x", 30)} {
		t.Setenv("IOGRID_PING_CONNECT", bad)
		if _, err := Load(); err == nil || !strings.Contains(err.Error(), "IOGRID_PING_CONNECT") {
			t.Errorf("%q was accepted: %v", bad, err)
		}
	}
}

// A day for all that is smaller than the day of one owner could hold up his large builds for ever.
func TestTheLimitsOfPayoutsFit(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://localhost/billing")
	for _, c := range []struct {
		min, owner, all string
		fits            bool
	}{
		{"5", "5", "5", true}, {"1", "50", "500", true},
		{"6", "5", "50", false}, {"1", "50", "49", false},
	} {
		t.Setenv("IOGRID_PAYOUT_MIN", c.min)
		t.Setenv("IOGRID_PAYOUT_OWNER_PER_DAY", c.owner)
		t.Setenv("IOGRID_PAYOUT_ALL_PER_DAY", c.all)
		_, err := Load()
		if c.fits != (err == nil) || !c.fits && !strings.Contains(err.Error(), "IOGRID_PAYOUT_OWNER_PER_DAY") {
			t.Errorf("%+v: %v", c, err)
		}
	}
}

func TestTheTimesToWait(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://localhost/billing")
	for name, c := range map[string]struct {
		def  time.Duration
		read func(*Config) time.Duration
	}{
		"IOGRID_ALARM_EVENT_WAITS": {time.Hour, func(c *Config) time.Duration { return c.EventTooLong }},
		"IOGRID_EARNING_AGE":       {7 * 24 * time.Hour, func(c *Config) time.Duration { return c.CreditLimits.EarningAge }},
		"IOGRID_WALLET_WAIT":       {7 * 24 * time.Hour, func(c *Config) time.Duration { return c.CreditLimits.WalletWait }},
		"IOGRID_SEND_AGE":          {7 * 24 * time.Hour, func(c *Config) time.Duration { return c.CreditLimits.SendAge }},
		"IOGRID_PAYOUT_EVERY":      {24 * time.Hour, func(c *Config) time.Duration { return c.CreditLimits.PayoutEvery }},
	} {
		t.Run(name, func(t *testing.T) {
			for value, want := range map[string]time.Duration{"": c.def, "90m": 90 * time.Minute, "0": 0, "-1h": 0, "60": 0} {
				t.Setenv(name, value)
				cfg, err := Load()
				if want == 0 {
					if err == nil || !strings.Contains(err.Error(), name) {
						t.Errorf("%q was accepted: %v", value, err)
					}
				} else if err != nil || c.read(cfg) != want {
					t.Errorf("%q: %+v, %v", value, cfg, err)
				}
			}
		})
	}
}
