package config

import (
	"slices"
	"testing"
	"time"
)

func TestDefaults(t *testing.T) {
	c := Defaults()
	if c.ListenAddr != ":443" {
		t.Fatalf("ListenAddr = %q", c.ListenAddr)
	}
	if c.SessionTTL != 30*time.Minute {
		t.Fatalf("SessionTTL = %v", c.SessionTTL)
	}
	if c.MaxFailoverAttempts != 3 {
		t.Fatalf("MaxFailoverAttempts = %d", c.MaxFailoverAttempts)
	}
	// Kubernetes kills a pod 30 seconds after SIGTERM, when nothing else is set.
	if c.StopTimeout != 20*time.Second {
		t.Fatalf("StopTimeout = %v", c.StopTimeout)
	}
	// docs/LEGAL.md mandated outbound port blocks, and the ports daemons refuse.
	slices.Sort(c.BlockPorts)
	if want := []int{
		21, 25, 69, 111, 137, 161, 465, 514, 554, 587, 1701, 1719, 1720, 1723, 2000, 2525,
		5060, 5061, 6566, 6667, 6697, 7070, 8554, 9001, 9030, 10080,
	}; !slices.Equal(c.BlockPorts, want) {
		t.Fatalf("BlockPorts = %v, want %v", c.BlockPorts, want)
	}
}

func TestLoad_Env(t *testing.T) {
	t.Setenv("LISTEN_ADDR", ":1443")
	t.Setenv("WORKLOADS_SVC_URL", "http://workloads.example")
	t.Setenv("ANTIABUSE_SVC_URL", "http://aa.example")
	t.Setenv("BILLING_SVC_URL", "http://billing.example")
	t.Setenv("NATS_URL", "nats://x:4222")
	t.Setenv("REDIS_URL", "redis://x:6379/0")
	t.Setenv("SESSION_TTL", "15m")
	t.Setenv("STOP_TIMEOUT", "50s")
	t.Setenv("MAX_FAILOVER_ATTEMPTS", "5")
	t.Setenv("ALLOW_PORTS", "80,443,8080")
	t.Setenv("BLOCK_PORTS", "25,123")
	t.Setenv("TLS_CERT_PATH", "/tls/tls.crt")
	t.Setenv("TLS_KEY_PATH", "/tls/tls.key")

	c := Load()
	if c.ListenAddr != ":1443" {
		t.Fatalf("ListenAddr = %q", c.ListenAddr)
	}
	if c.WorkloadsSvcURL != "http://workloads.example" {
		t.Fatalf("WorkloadsSvcURL = %q", c.WorkloadsSvcURL)
	}
	if c.SessionTTL != 15*time.Minute {
		t.Fatalf("SessionTTL = %v", c.SessionTTL)
	}
	if c.StopTimeout != 50*time.Second {
		t.Fatalf("StopTimeout = %v", c.StopTimeout)
	}
	if c.MaxFailoverAttempts != 5 {
		t.Fatalf("MaxFailoverAttempts = %d", c.MaxFailoverAttempts)
	}
	if len(c.AllowPorts) != 3 || c.AllowPorts[0] != 80 {
		t.Fatalf("AllowPorts = %v", c.AllowPorts)
	}
	if !c.TLSEnabled() {
		t.Fatalf("TLSEnabled() should be true")
	}
}

func TestTLSDisabledWithoutBothPaths(t *testing.T) {
	t.Setenv("TLS_CERT_PATH", "/tls/tls.crt")
	t.Setenv("TLS_KEY_PATH", "")
	c := Load()
	if c.TLSEnabled() {
		t.Fatal("TLSEnabled() should require BOTH cert and key")
	}
}

// TestLoad_AntiabuseFailOpen — issue #360: the env knob must default
// OFF (fail-closed kill switch) and accept the standard truthy
// spellings.
func TestLoad_AntiabuseFailOpen(t *testing.T) {
	// Default OFF.
	c := Load()
	if c.AntiabuseFailOpen {
		t.Fatal("AntiabuseFailOpen default = true; want false (fail-closed)")
	}
	for _, v := range []string{"1", "true", "TRUE", "on", "yes", "y"} {
		t.Setenv("ANTIABUSE_FAIL_OPEN", v)
		c := Load()
		if !c.AntiabuseFailOpen {
			t.Errorf("ANTIABUSE_FAIL_OPEN=%q parsed false", v)
		}
	}
	for _, v := range []string{"0", "false", "off", "no", "n", "bogus"} {
		t.Setenv("ANTIABUSE_FAIL_OPEN", v)
		c := Load()
		if c.AntiabuseFailOpen {
			t.Errorf("ANTIABUSE_FAIL_OPEN=%q parsed true", v)
		}
	}
}
