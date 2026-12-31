// Package config centralises the env-var contract for billing-svc.
//
// All external integrations (Stripe, off-ramp partners, NATS, Postgres)
// are configured here so a single struct documents the deployment surface.
// Defaults are conservative: missing required values cause Load() to return
// an error rather than silently degrading.
package config

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/chain"
	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/ledger"
	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/ping"
	"github.com/iogrid/iogrid/coordinator/shared/mail"
)

// Config is the resolved runtime configuration for billing-svc.
type Config struct {
	// HTTP listen address (chi router). Defaults to :8080.
	ListenAddr string

	// Postgres connection URL for billing-svc's logical database.
	DatabaseURL string

	// NATS JetStream URL — the BILLING stream's metering subject is
	// consumed from here. Empty disables the metering consumer.
	NATSURL string

	// Stripe (customer subscriptions).
	StripeSecretKey     string
	StripeWebhookSecret string

	// Per-tier Stripe Price IDs. The wire enum maps to these at
	// CreateCheckoutSession time. Empty entries cause that tier to be
	// rejected with an explicit error.
	StripePriceIDs map[string]string

	// Public URL of the management plane; used to construct success /
	// cancel return URLs that Stripe Checkout redirects to.
	WebBaseURL string

	// --- Off-ramp adapters (issue #167 / #169 / #170) --------------------
	//
	// OffRampProviders is the comma-separated list of provider names to
	// register at boot. Order matters — the web UI displays providers in
	// this order, so put the default real implementation first.
	//   "moonpay,sociable-cash,coinbase"
	// Empty disables the /api/v1/offramp/* routes (they return 503).
	OffRampProviders []string

	// MoonPay — default real off-ramp implementation. See
	// internal/offramp/moonpay.
	MoonPayAPIKey        string
	MoonPayWebhookSecret string
	MoonPayBaseURL       string

	// Sociable Cash — documented contract stub; the real adapter is
	// implemented in the sociable-cloud/cash repo and replaces this
	// package's body without changing the offramp.Provider interface.
	CashWebhookSecret string
	CashBaseURL       string

	// What a key, a workspace and the operators may do with credit
	// (docs/adr/0004-paying-for-builds.md, sections 6 and 7).
	CreditLimits ledger.Limits
	// VPNMonths: a month of the VPN without a limit is sold from the balance. Only where the computers measure what
	// goes through them, for otherwise the free share never ends and the month would buy nothing.
	VPNMonths bool
	// Chain confirms money that an operator found in our wallet; nil confirms none.
	Chain *chain.Chain
	// ChainError is what is wrong with its settings. It ends the checks, not the service.
	ChainError error

	// Ping is the connection to the payment service through which a workspace buys credit
	// (section 7 of the record). Without one of its settings nothing is sold. WEB_BASE_URL is
	// one of them, and its default is not good enough: a buyer would come back elsewhere.
	Ping ping.Settings

	// IdentityURL and ProvidersURL are where the ledger asks for an owner's workspace and for his
	// Macs before it puts what they earned into his balance (docs/adr/0009-providers-earn.md,
	// section 11). Without one of them the earnings wait, with an alarm after a day.
	IdentityURL, ProvidersURL string

	// AlarmMailTo gets a mail about each new alarm; empty sends none.
	AlarmMailTo string
	SMTP        mail.Config
	// SMTPError is what is wrong with SMTP. It ends the mails, not the service.
	SMTPError error
	// EventTooLong is for how long an event may wait in NATS without an alarm.
	EventTooLong time.Duration
}

// Defaults applied when env vars are empty.
const defaultListenAddr = ":8080"

// Load reads env vars and produces a validated Config. Returns a non-nil
// error if any REQUIRED value is missing.
func Load() (*Config, error) {
	cfg := &Config{
		ListenAddr:          getenv("LISTEN_ADDR", defaultListenAddr),
		DatabaseURL:         os.Getenv("DATABASE_URL"),
		NATSURL:             os.Getenv("NATS_URL"),
		StripeSecretKey:     os.Getenv("STRIPE_SECRET_KEY"),
		StripeWebhookSecret: os.Getenv("STRIPE_WEBHOOK_SECRET"),
		StripePriceIDs:      loadPriceIDs(),
		WebBaseURL:          getenv("WEB_BASE_URL", "https://app.iogrid.org"),

		OffRampProviders:     splitCSV(os.Getenv("OFFRAMP_PROVIDERS")),
		MoonPayAPIKey:        os.Getenv("MOONPAY_API_KEY"),
		MoonPayWebhookSecret: os.Getenv("MOONPAY_WEBHOOK_SECRET"),
		MoonPayBaseURL:       os.Getenv("MOONPAY_BASE_URL"),
		CashWebhookSecret:    os.Getenv("CASH_WEBHOOK_SECRET"),
		CashBaseURL:          os.Getenv("CASH_BASE_URL"),

		IdentityURL:  os.Getenv("IDENTITY_SVC_URL"),
		ProvidersURL: os.Getenv("PROVIDERS_SVC_URL"),

		VPNMonths: os.Getenv("IOGRID_VPN_MONTH_SOLD") == "true",
	}

	// Required for any real Stripe operation. Skipped silently if the
	// service is started in "metering-only" mode (DATABASE_URL still
	// required because the BILLING stream needs an aggregate table).
	if cfg.DatabaseURL == "" {
		return nil, errors.New("DATABASE_URL is required")
	}

	var bad []error
	number := func(name string, def int) int {
		v := os.Getenv(name)
		if v == "" {
			return def
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 1_000_000_000 {
			bad = append(bad, fmt.Errorf("%s=%q is not a whole number from 1 to 1000000000", name, v))
		}
		return n
	}
	cfg.CreditLimits = ledger.Limits{
		MinutesPerDay:       number("IOGRID_CREDIT_MINUTES_PER_DAY", 1200),
		OpenBuilds:          number("IOGRID_CREDIT_OPEN_BUILDS", 10),
		BuildsPerHour:       number("IOGRID_CREDIT_BUILDS_PER_HOUR", 100),
		WorkspaceOpenBuilds: number("IOGRID_CREDIT_WORKSPACE_OPEN_BUILDS", 20),
		OpenPrograms:        number("IOGRID_CREDIT_OPEN_PROGRAMS", 50),
		ProgramsPerHour:     number("IOGRID_CREDIT_PROGRAMS_PER_HOUR", 500),
		AIPerDay:            int64(number("IOGRID_CREDIT_AI_PER_DAY", 500)) * ledger.Grid,
		GrantMax:            int64(number("IOGRID_CREDIT_GRANT_MAX", 1000)) * ledger.Grid,
		GrantsPerDay:        int64(number("IOGRID_CREDIT_GRANTS_PER_DAY", 10000)) * ledger.Grid,
		BookedPerDay:        int64(number("IOGRID_CREDIT_BOOKED_PER_DAY", 10000)) * ledger.Grid,
	}
	node := getenv("SOLANA_RPC_URL", "https://api.devnet.solana.com")
	cfg.Chain, cfg.ChainError = chain.New(node, os.Getenv("GRID_TOKEN_MINT_ADDRESS"), os.Getenv("IOGRID_GRID_WALLET"))
	// Credit for which nobody paid never stands beside real money.
	simulated := os.Getenv("IOGRID_PING_SIMULATED") == "true"
	if simulated && strings.Contains(strings.ToLower(node), "mainnet") {
		simulated = false
		bad = append(bad, errors.New("IOGRID_PING_SIMULATED is only for a test network, and SOLANA_RPC_URL names the main one"))
	}
	var err error
	if cfg.Ping, err = ping.NewSettings(os.Getenv("IOGRID_PING_URL"), os.Getenv("IOGRID_PING_WALLET"),
		getenv("IOGRID_PING_DIR", ping.DefaultDir), os.Getenv("WEB_BASE_URL"), simulated); err != nil {
		bad = append(bad, err)
	}
	duration := func(name, def string) time.Duration {
		d, err := time.ParseDuration(getenv(name, def))
		if err != nil || d <= 0 {
			bad = append(bad, fmt.Errorf("%s=%q is not a time such as 90m", name, os.Getenv(name)))
		}
		return d
	}
	if v := os.Getenv("IOGRID_PING_CONNECT"); v != "" {
		// With the rest of the link it has to fit into the code that the page draws.
		link, err := url.Parse(v)
		if err != nil || !slices.Contains([]string{"cash", "https"}, link.Scheme) || link.Host == "" || strings.ContainsAny(v, "?#") || len(v) > 50 {
			bad = append(bad, fmt.Errorf("IOGRID_PING_CONNECT=%q is not the beginning of a link such as cash://connect", v))
		}
		cfg.CreditLimits.PingConnect = v
	}
	cfg.EventTooLong = duration("IOGRID_ALARM_EVENT_WAITS", "1h")
	cfg.CreditLimits.EarningAge = duration("IOGRID_EARNING_AGE", "168h")
	cfg.CreditLimits.WalletWait = duration("IOGRID_WALLET_WAIT", "168h")
	cfg.CreditLimits.SendAge = duration("IOGRID_SEND_AGE", "168h")
	web, err := url.Parse(cfg.WebBaseURL)
	if err != nil || web.Host == "" {
		bad = append(bad, fmt.Errorf("WEB_BASE_URL=%q is not an address such as https://iogrid.example", cfg.WebBaseURL))
	} else {
		cfg.CreditLimits.Site = web.Host
	}
	switch v := getenv("IOGRID_PAYOUTS", "off"); v {
	case "off":
	case ledger.Network:
		cfg.CreditLimits.Payouts = true
	default:
		bad = append(bad, fmt.Errorf("IOGRID_PAYOUTS=%q is neither off nor %s, the only network that a payout goes to", v, ledger.Network))
	}
	cfg.CreditLimits.PayoutEvery = duration("IOGRID_PAYOUT_EVERY", "24h")
	cfg.CreditLimits.PayoutMin = int64(number("IOGRID_PAYOUT_MIN", 10)) * ledger.Grid
	cfg.CreditLimits.PayoutOwnerPerDay = int64(number("IOGRID_PAYOUT_OWNER_PER_DAY", 5000)) * ledger.Grid
	cfg.CreditLimits.PayoutAllPerDay = int64(number("IOGRID_PAYOUT_ALL_PER_DAY", 50000)) * ledger.Grid
	if l := cfg.CreditLimits; l.PayoutMin > l.PayoutOwnerPerDay || l.PayoutOwnerPerDay > l.PayoutAllPerDay {
		bad = append(bad, errors.New("IOGRID_PAYOUT_MIN is at most IOGRID_PAYOUT_OWNER_PER_DAY, and that at most IOGRID_PAYOUT_ALL_PER_DAY"))
	}
	cfg.AlarmMailTo = os.Getenv("IOGRID_ALARM_MAIL_TO")
	port := strings.TrimSpace(getenv("SMTP_PORT", "587"))
	smtpPort, err := strconv.ParseUint(port, 10, 16)
	if err != nil || smtpPort == 0 {
		cfg.SMTPError = fmt.Errorf("SMTP_PORT=%q is not a port", port)
	}
	cfg.SMTP = mail.Config{
		Host:     os.Getenv("SMTP_HOST"),
		Port:     int(smtpPort),
		From:     os.Getenv("SMTP_FROM"),
		FromName: "ioGrid",
		Username: os.Getenv("SMTP_USERNAME"),
		Password: os.Getenv("SMTP_PASSWORD"),
		StartTLS: getenv("SMTP_STARTTLS", "true") == "true",
	}
	return cfg, errors.Join(bad...)
}

// StripeEnabled is true when STRIPE_SECRET_KEY is configured. In test
// environments the Stripe key is left empty and routes return 503.
func (c *Config) StripeEnabled() bool {
	return strings.TrimSpace(c.StripeSecretKey) != ""
}

func getenv(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// loadPriceIDs reads STRIPE_PRICE_PAYG / STRIPE_PRICE_STARTER /
// STRIPE_PRICE_GROWTH / STRIPE_PRICE_ENTERPRISE — one env var per tier.
func loadPriceIDs() map[string]string {
	out := map[string]string{}
	for _, tier := range []string{"PAYG", "STARTER", "GROWTH", "ENTERPRISE"} {
		if v := os.Getenv("STRIPE_PRICE_" + tier); v != "" {
			out[tier] = v
		}
	}
	return out
}

// splitCSV splits a comma-separated env value into trimmed,
// case-folded entries. "moonpay, Sociable-Cash" → ["moonpay","sociable-cash"].
func splitCSV(v string) []string {
	v = strings.TrimSpace(v)
	if v == "" {
		return nil
	}
	parts := strings.Split(v, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.ToLower(strings.TrimSpace(p))
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}
