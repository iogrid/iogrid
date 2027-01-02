// Package config centralises the environment-driven configuration for
// the gateway-bff microservice.
//
// Every value is loaded once at process boot via Load() and passed by
// value/pointer to the things that need it. No package-level globals.
//
// All addresses are full URLs (scheme included) so downstream Connect
// clients can wire them directly. In production this will look like
// "http://identity-svc.iogrid.svc.cluster.local:8080".
package config

import (
	"fmt"
	"os"
	"time"

	"github.com/caarlos0/env/v11"
)

// Config bundles every knob the gateway-bff binary reads from env.
type Config struct {
	// Network -------------------------------------------------------------

	// ListenAddr is the TCP listen for the public HTTP server. Defaults
	// to :8080 if unset; respected by the shared server bootstrap as
	// well.
	ListenAddr string `env:"LISTEN_ADDR" envDefault:":8080"`

	// Downstream services ------------------------------------------------

	IdentitySvcURL  string `env:"IDENTITY_SVC_URL"   envDefault:"http://identity-svc:8080"`
	ProvidersSvcURL string `env:"PROVIDERS_SVC_URL"  envDefault:"http://providers-svc:8080"`
	WorkloadsSvcURL string `env:"WORKLOADS_SVC_URL"  envDefault:"http://workloads-svc:8080"`
	AntiAbuseSvcURL string `env:"ANTIABUSE_SVC_URL"  envDefault:"http://antiabuse-svc:8080"`
	BillingSvcURL   string `env:"BILLING_SVC_URL"    envDefault:"http://billing-svc:8080"`
	// VPNGatewayURL is the vpn-gateway control-plane URL (in-cluster).
	// The BFF proxies the per-platform config download request to this
	// endpoint via /v1/config/render.
	VPNGatewayURL string `env:"VPN_GATEWAY_URL"    envDefault:"http://vpn-gateway:8080"`
	// TelemetrySvcURL backs the public /status/* proxy (posture + uptime
	// feeds for the iogrid.org/status dashboard, #674).
	TelemetrySvcURL string `env:"TELEMETRY_SVC_URL"  envDefault:"http://telemetry-svc:8080"`
	// BuildGatewayURL is where the links that install an app on an iPhone are made.
	BuildGatewayURL string `env:"BUILD_GATEWAY_URL"  envDefault:"http://build-gateway:8080"`
	// ProgramGatewayURL is where a phone goes out through its owner's computer (docs/adr/0020). Without it
	// the page says that this is not open yet.
	ProgramGatewayURL string `env:"PROGRAM_GATEWAY_URL"`

	// Downstream timeouts ------------------------------------------------

	DownstreamTimeout time.Duration `env:"DOWNSTREAM_TIMEOUT" envDefault:"10s"`
	DownstreamRetries int           `env:"DOWNSTREAM_RETRIES" envDefault:"2"`

	// ServiceToken is the shared secret gateway-bff presents to
	// identity-svc on outbound Connect-RPC calls so the Phase 0 shim
	// (X-Iogrid-User-Id + X-Iogrid-Session-Id) is accepted. Mounted
	// from the same sealed Secret as the web pod's IOGRID_SERVICE_TOKEN.
	// Optional in tests / dev — when empty, the header-forwarding
	// interceptor no-ops and downstream services see anonymous calls.
	ServiceToken string `env:"IOGRID_SERVICE_TOKEN" envDefault:""`

	// JWT -----------------------------------------------------------------

	// JWKSURL is the public key endpoint exposed by identity-svc. The
	// gateway-bff caches its keys and rotates them on TTL expiry.
	JWKSURL string `env:"JWKS_URL" envDefault:"http://identity-svc:8080/v1/.well-known/jwks.json"`
	// JWTIssuer is the expected `iss` claim. Tokens with a different
	// issuer are rejected outright.
	JWTIssuer string `env:"JWT_ISSUER" envDefault:"https://api.iogrid.org/identity"`
	// JWTAudience is the expected entry in the `aud` claim. We accept
	// tokens whose audience contains this string.
	JWTAudience string `env:"JWT_AUDIENCE" envDefault:"gateway-bff"`
	// JWKSRefreshInterval is how often we re-poll the JWKS endpoint.
	JWKSRefreshInterval time.Duration `env:"JWKS_REFRESH_INTERVAL" envDefault:"15m"`

	// CORS ----------------------------------------------------------------

	// CORSAllowedOrigins lists the exact (scheme+host) values we allow.
	// Defaults to the iogrid production web app.
	CORSAllowedOrigins []string `env:"CORS_ALLOWED_ORIGINS" envSeparator:"," envDefault:"https://app.iogrid.org,https://iogrid.org"`

	// Rate limiting -------------------------------------------------------

	// AuthedRatePerSec is the per-user request budget. 60 by default.
	AuthedRatePerSec int `env:"AUTHED_RATE_PER_SEC" envDefault:"60"`
	// AuthedBurst is the bucket size for the per-user limiter.
	AuthedBurst int `env:"AUTHED_BURST" envDefault:"120"`
	// AnonymousRatePerSec is the per-IP request budget for unauth requests.
	AnonymousRatePerSec int `env:"ANONYMOUS_RATE_PER_SEC" envDefault:"10"`
	// AnonymousBurst is the bucket size for the per-IP limiter.
	AnonymousBurst int `env:"ANONYMOUS_BURST" envDefault:"20"`
	// AnonymousUnknownIPRatePerSec is for all unauth requests together whose
	// caller's address is not known: ten callers at their full rate, and less
	// than two signed-in users may send.
	AnonymousUnknownIPRatePerSec int `env:"ANONYMOUS_UNKNOWN_IP_RATE_PER_SEC" envDefault:"100"`
	// AnonymousUnknownIPBurst is their bucket size: ten full bursts of one caller.
	AnonymousUnknownIPBurst int `env:"ANONYMOUS_UNKNOWN_IP_BURST" envDefault:"200"`

	// Proxy ---------------------------------------------------------------

	// ProxyEndpoint is the address of proxy-gateway that a new customer gets
	// with the first API key. Set to an empty value it means that this
	// installation offers no proxy.
	ProxyEndpoint string `env:"PROXY_ENDPOINT" envDefault:"proxy.iogrid.org:443"`

	// Builds --------------------------------------------------------------

	// BuildsOff says that this installation has no build-gateway and leads its public
	// address for builds here. It is a setting because every other path of the API's
	// address ends here too, also where builds are on.
	BuildsOff bool `env:"BUILDS_OFF"`

	// Earning -------------------------------------------------------------

	// EarnOpen are the parts with which a computer can earn today, by their words in
	// docs/contracts/earn-computer-v1.md. The application offers no other one.
	EarnOpen []string `env:"IOGRID_EARN_OPEN" envSeparator:","`

	// SSE -----------------------------------------------------------------

	// SSEKeepAliveInterval is how often the BFF emits a keep-alive comment
	// on long-lived SSE connections to keep proxies from idle-closing.
	SSEKeepAliveInterval time.Duration `env:"SSE_KEEPALIVE_INTERVAL" envDefault:"15s"`
}

// Load parses environment variables into a Config. Returns an error if
// any required value is malformed.
func Load() (*Config, error) {
	cfg := &Config{}
	if err := env.Parse(cfg); err != nil {
		return nil, fmt.Errorf("config: %w", err)
	}
	// env.Parse takes the default for an empty value too.
	if v, ok := os.LookupEnv("PROXY_ENDPOINT"); ok {
		cfg.ProxyEndpoint = v
	}
	if cfg.AuthedRatePerSec <= 0 {
		return nil, fmt.Errorf("config: AUTHED_RATE_PER_SEC must be > 0")
	}
	if cfg.AnonymousRatePerSec <= 0 {
		return nil, fmt.Errorf("config: ANONYMOUS_RATE_PER_SEC must be > 0")
	}
	if cfg.AnonymousUnknownIPRatePerSec <= 0 {
		return nil, fmt.Errorf("config: ANONYMOUS_UNKNOWN_IP_RATE_PER_SEC must be > 0")
	}
	return cfg, nil
}
