// Package config centralises the env-var contract for billing-svc.
//
// All external integrations (Stripe, off-ramp partners, NATS, Postgres)
// are configured here so a single struct documents the deployment surface.
// Defaults are conservative: missing required values cause Load() to return
// an error rather than silently degrading.
package config

import (
	"errors"
	"os"
	"strings"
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
	}

	// Required for any real Stripe operation. Skipped silently if the
	// service is started in "metering-only" mode (DATABASE_URL still
	// required because the BILLING stream needs an aggregate table).
	if cfg.DatabaseURL == "" {
		return nil, errors.New("DATABASE_URL is required")
	}

	return cfg, nil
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
