// Package config loads identity-svc's runtime configuration from environment
// variables. Every secret / external-endpoint is overridable via env so the
// same binary boots in dev (docker-compose), CI (dockertest), and prod
// (k8s sealed-secrets) without recompilation.
package config

import (
	"fmt"
	"time"

	"github.com/caarlos0/env/v11"
)

// Config is the parsed environment for identity-svc. Field-level `env`
// tags document defaults; missing required vars produce a startup error
// (fail-fast — no silent fallbacks).
type Config struct {
	// --- HTTP server ----------------------------------------------------
	ListenAddr string `env:"LISTEN_ADDR" envDefault:":8080"`
	BaseURL    string `env:"BASE_URL"    envDefault:"http://localhost:8080"`

	// --- Storage --------------------------------------------------------
	DatabaseURL string `env:"DATABASE_URL"`
	RedisURL    string `env:"REDIS_URL" envDefault:"redis://localhost:6379/0"`

	// --- Google OAuth ---------------------------------------------------
	// Without client id and secret there is no sign-in with Google.
	GoogleClientID     string `env:"GOOGLE_CLIENT_ID"`
	GoogleClientSecret string `env:"GOOGLE_CLIENT_SECRET"`
	GoogleRedirectURL  string `env:"GOOGLE_REDIRECT_URL" envDefault:"http://localhost:8080/v1/auth/google/callback"`

	// --- JWT ------------------------------------------------------------
	// The signing key comes from JWTSigningSecret, a random text of at least
	// 32 characters, or from the two files, never from both.
	JWTSigningSecret  string        `env:"JWT_SIGNING_SECRET"`
	JWTPrivateKeyPath string        `env:"JWT_PRIVATE_KEY_PATH"`
	JWTPublicKeyPath  string        `env:"JWT_PUBLIC_KEY_PATH"`
	JWTIssuer         string        `env:"JWT_ISSUER"          envDefault:"https://api.iogrid.org/identity"`
	JWTAudience       []string      `env:"JWT_AUDIENCE"        envSeparator:"," envDefault:"gateway-bff,proxy-gateway"`
	JWTKeyID          string        `env:"JWT_KEY_ID"          envDefault:"primary"`
	AccessTokenTTL    time.Duration `env:"ACCESS_TOKEN_TTL"    envDefault:"15m"`
	RefreshTokenTTL   time.Duration `env:"REFRESH_TOKEN_TTL"   envDefault:"720h"` // 30 days
	StepUpTTL         time.Duration `env:"STEP_UP_TTL"         envDefault:"5m"`

	// Keys that only verify, for ACCESS_TOKEN_TTL after a change of the key.
	JWTPreviousSecret   string   `env:"JWT_PREVIOUS_SIGNING_SECRET"`
	JWTVerifierKeyPaths []string `env:"JWT_VERIFIER_PUBLIC_KEY_PATHS" envSeparator:","` // <key id>=<path>

	// JWTKeypairAutogen enables an ephemeral keypair-generate-at-boot
	// path for dev / e2e. When true the binary mints a fresh RSA-2048
	// keypair, writes both PEM files under JWTAutogenDir, logs a loud
	// warning, and overrides JWT{Private,Public}KeyPath. Tokens do not
	// survive pod restart; verifiers that cached the previous public
	// key reject them. NEVER set in prod.
	JWTKeypairAutogen bool   `env:"JWT_KEYPAIR_AUTOGEN" envDefault:"false"`
	JWTAutogenDir     string `env:"JWT_AUTOGEN_DIR"     envDefault:"/tmp/jwt-keys"`

	// --- SMTP (Stalwart) ------------------------------------------------
	SMTPHost     string `env:"SMTP_HOST"     envDefault:"mail.openova.io"`
	SMTPPort     int    `env:"SMTP_PORT"     envDefault:"587"`
	SMTPFrom     string `env:"SMTP_FROM"     envDefault:"no-reply@iogrid.org"`
	SMTPFromName string `env:"SMTP_FROM_NAME" envDefault:"iogrid"`
	SMTPUsername string `env:"SMTP_USERNAME" envDefault:""`
	SMTPPassword string `env:"SMTP_PASSWORD" envDefault:""`
	SMTPStartTLS bool   `env:"SMTP_STARTTLS" envDefault:"true"`

	// --- Sign-in codes --------------------------------------------------
	// The notification service of the platform that mails the codes. Without an
	// address nobody signs in with one. Its token is the one of this pod, for the
	// audience of that service.
	NoticeURL       string `env:"IOGRID_NOTICE_URL"`
	NoticeTokenPath string `env:"IOGRID_NOTICE_TOKEN_PATH" envDefault:"/var/run/secrets/notice/token"`

	// --- Mails that people need (package mails) -------------------------
	// They leave over the notification service above. While this is not true none is
	// written and none is sent, but for those about a wallet and about alarms: they need no
	// switch. SiteURL is where their button goes, AlarmMailTo hears that a new alarm stands
	// in the admin console.
	Mails       bool   `env:"IOGRID_MAILS"         envDefault:"false"`
	SiteURL     string `env:"IOGRID_SITE_URL"      envDefault:"https://iogrid.org"`
	AlarmMailTo string `env:"IOGRID_ALARM_MAIL_TO"`

	// --- Magic-link / rate limits --------------------------------------
	MagicLinkTTL             time.Duration `env:"MAGIC_LINK_TTL"               envDefault:"10m"`
	MagicLinkPerEmailPerHour int           `env:"MAGIC_LINK_PER_EMAIL_PER_HOUR" envDefault:"3"`
	MagicLinkPerIPPerHour    int           `env:"MAGIC_LINK_PER_IP_PER_HOUR"    envDefault:"30"`
	// For all callers together whose address is not known: a hundred people who ask
	// three times. As the one for a caller it is a count for each door, and only an
	// address without an account waits when it is reached.
	MagicLinkUnknownIPPerHour int `env:"MAGIC_LINK_UNKNOWN_IP_PER_HOUR" envDefault:"300"`

	// --- Behaviour toggles ---------------------------------------------
	// InvitedOnly closes the installation: only the addresses that
	// `identity-svc invited add` has written down sign in. The website has the
	// setting too, with the same name.
	InvitedOnly bool `env:"IOGRID_PRIVATE_BETA" envDefault:"false"`

	// AllowedReturnHosts is the allow-list of hostnames that may appear
	// in OAuth `return_to` and magic-link redirect URLs. Defends against
	// open-redirect.
	AllowedReturnHosts []string `env:"ALLOWED_RETURN_HOSTS" envSeparator:"," envDefault:"localhost,127.0.0.1,iogrid.org,app.iogrid.org"`
}

// Load parses environment variables into Config and returns the populated
// struct. Caller is responsible for surfacing the error.
func Load() (Config, error) {
	var c Config
	if err := env.Parse(&c); err != nil {
		return Config{}, fmt.Errorf("identity-svc: parse env: %w", err)
	}
	return c, nil
}

// SMTPAddress returns the host:port form used by net/smtp.
func (c Config) SMTPAddress() string {
	return fmt.Sprintf("%s:%d", c.SMTPHost, c.SMTPPort)
}
