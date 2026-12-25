package config

import (
	"strings"
	"testing"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/ledger"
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
		MinutesPerDay: 1200, OpenBuilds: 10, BuildsPerHour: 100, WorkspaceOpenBuilds: 20,
		GrantMax: 1000 * ledger.Grid, GrantsPerDay: 10_000 * ledger.Grid,
		EarningAge: 7 * 24 * time.Hour, WalletWait: 7 * 24 * time.Hour, Site: "app.iogrid.org",
		PayoutEvery: 24 * time.Hour,
		PayoutMin:   10 * ledger.Grid, PayoutOwnerPerDay: 5000 * ledger.Grid, PayoutAllPerDay: 50_000 * ledger.Grid,
	}
	if cfg, err := Load(); err != nil || cfg.CreditLimits != want {
		t.Errorf("without settings: %+v %v", cfg, err)
	}
	t.Setenv("IOGRID_CREDIT_OPEN_BUILDS", "3")
	t.Setenv("IOGRID_CREDIT_GRANT_MAX", "50")
	want.OpenBuilds, want.GrantMax = 3, 50*ledger.Grid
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
