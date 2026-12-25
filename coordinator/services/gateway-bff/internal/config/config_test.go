package config

import (
	"testing"
)

func TestLoad_Defaults(t *testing.T) {
	t.Setenv("LISTEN_ADDR", "")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ListenAddr != ":8080" {
		t.Fatalf("default LISTEN_ADDR mismatch: %q", cfg.ListenAddr)
	}
	if cfg.AuthedRatePerSec != 60 {
		t.Fatalf("default AuthedRatePerSec = %d", cfg.AuthedRatePerSec)
	}
	if cfg.AnonymousRatePerSec != 10 || cfg.AnonymousBurst != 20 ||
		cfg.AnonymousUnknownIPRatePerSec != 100 || cfg.AnonymousUnknownIPBurst != 200 {
		t.Fatalf("defaults without a login: %d and %d for an IP, %d and %d without one",
			cfg.AnonymousRatePerSec, cfg.AnonymousBurst, cfg.AnonymousUnknownIPRatePerSec, cfg.AnonymousUnknownIPBurst)
	}
	if len(cfg.CORSAllowedOrigins) != 2 {
		t.Fatalf("CORS origins: %v", cfg.CORSAllowedOrigins)
	}
}

func TestLoad_OverrideViaEnv(t *testing.T) {
	t.Setenv("AUTHED_RATE_PER_SEC", "120")
	t.Setenv("CORS_ALLOWED_ORIGINS", "https://x.test,https://y.test")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.AuthedRatePerSec != 120 {
		t.Fatalf("override failed: %d", cfg.AuthedRatePerSec)
	}
	if len(cfg.CORSAllowedOrigins) != 2 || cfg.CORSAllowedOrigins[0] != "https://x.test" {
		t.Fatalf("cors override failed: %v", cfg.CORSAllowedOrigins)
	}
}

func TestLoad_RejectsZeroRate(t *testing.T) {
	for _, name := range []string{"AUTHED_RATE_PER_SEC", "ANONYMOUS_RATE_PER_SEC", "ANONYMOUS_UNKNOWN_IP_RATE_PER_SEC"} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(name, "0")
			if _, err := Load(); err == nil {
				t.Fatal("expected rejection")
			}
		})
	}
}

// An empty value is an answer: there is no proxy here.
func TestLoad_ProxyEndpoint(t *testing.T) {
	load := func() string {
		t.Helper()
		cfg, err := Load()
		if err != nil {
			t.Fatal(err)
		}
		return cfg.ProxyEndpoint
	}
	if got := load(); got != "proxy.iogrid.org:443" {
		t.Errorf("without the setting: %q", got)
	}
	for _, want := range []string{"", "proxy.example.org:1443"} {
		t.Setenv("PROXY_ENDPOINT", want)
		if got := load(); got != want {
			t.Errorf("set to %q: %q", want, got)
		}
	}
}

// The catalog's chart sets it where it leads the address for builds here.
func TestLoad_BuildsOff(t *testing.T) {
	for value, want := range map[string]bool{"": false, "false": false, "true": true} {
		t.Setenv("BUILDS_OFF", value)
		if cfg, err := Load(); err != nil || cfg.BuildsOff != want {
			t.Errorf("BUILDS_OFF=%q: %+v, %v", value, cfg, err)
		}
	}
	t.Setenv("BUILDS_OFF", "perhaps")
	if _, err := Load(); err == nil {
		t.Error("a value that is neither yes nor no is taken")
	}
}
