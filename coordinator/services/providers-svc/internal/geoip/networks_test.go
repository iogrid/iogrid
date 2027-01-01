package geoip

import (
	"os"
	"path/filepath"
	"testing"
)

// asFile writes the smallest file of its kind (https://maxmind.github.io/MaxMind-DB/): one place in the tree, and both
// ways lead to the same network.
func asFile(t *testing.T, kind string) string {
	t.Helper()
	text := func(s string) string { return string(rune(2<<5|len(s))) + s } // up to 28 letters
	tree := "\x00\x00\x11\x00\x00\x11"                                     // 17 is the one place, the 16 bytes behind the tree, and the first thing there
	data := "\xe1" + text("autonomous_system_number") + "\xc2\xfb\xf4"
	about := "\xe5" + text("node_count") + "\xc1\x01" + text("record_size") + "\xa1\x18" + text("ip_version") + "\xa1\x04" +
		text("database_type") + text(kind) + text("binary_format_major_version") + "\xa1\x02"
	path := filepath.Join(t.TempDir(), "networks.mmdb")
	file := tree + "\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00" + data + "\xab\xcd\xefMaxMind.com" + about
	if err := os.WriteFile(path, []byte(file), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestWithNetworks(t *testing.T) {
	countries := StubLookuper{ByIP: map[string]Result{"198.51.100.7": {CountryCode: "DE", RegionSlug: "de"}}}
	l, err := WithNetworks(countries, asFile(t, "GeoLite2-ASN"))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := l.Lookup("198.51.100.7"); err != nil || got != (Result{CountryCode: "DE", RegionSlug: "de", ASN: 64500}) {
		t.Errorf("got %+v, %v", got, err)
	}
	if got, err := l.Lookup("198.51.100.8"); err == nil {
		t.Errorf("an address that the other one does not know: %+v", got)
	}
}

// The service goes on with the countries alone.
func TestWithNetworksNeedsAFileOfNetworks(t *testing.T) {
	for name, path := range map[string]string{
		"no file":                   filepath.Join(t.TempDir(), "none"),
		"the file of the countries": asFile(t, "DBIP-City-Lite"),
	} {
		if _, err := WithNetworks(StubLookuper{}, path); err == nil {
			t.Errorf("%s was taken", name)
		}
	}
}
