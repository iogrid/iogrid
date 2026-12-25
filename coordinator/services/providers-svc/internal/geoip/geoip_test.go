package geoip

import (
	"errors"
	"testing"
)

// --- makeRegionSlug --------------------------------------------------------

func TestMakeRegionSlug(t *testing.T) {
	cases := []struct {
		country, region, want string
	}{
		{"TR", "Istanbul", "tr-istanbul"},
		{"US", "California", "us-california"},
		{"US", "", "us"},
		{"DE", "Berlin Stadt", "de-berlin-stadt"},
		{"DE", "Baden-Württemberg", "de-baden-w-rttemberg"}, // non-ascii collapsed
		{"", "Anywhere", ""},
		{"GB", "  ", "gb"},
		{"NL", "Noord-Holland", "nl-noord-holland"},
	}
	for _, tc := range cases {
		got := makeRegionSlug(tc.country, tc.region)
		if got != tc.want {
			t.Errorf("makeRegionSlug(%q,%q) = %q; want %q", tc.country, tc.region, got, tc.want)
		}
	}
}

// --- NoopLookuper ----------------------------------------------------------

func TestNoopLookuper(t *testing.T) {
	var l Lookuper = NoopLookuper{}
	r, err := l.Lookup("203.0.113.7")
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("want ErrUnavailable, got %v", err)
	}
	if (r != Result{}) {
		t.Fatalf("want zero result, got %+v", r)
	}
}

// --- reader ----------------------------------------------------------------

// There is no database behind this reader: it must not be asked.
func TestInsideAddressesAreNotLookedUp(t *testing.T) {
	for _, address := range []string{"", "10.42.0.1", "127.0.0.1", "169.254.3.4", "100.64.0.7", "0.0.0.0", "fd00::9", "::ffff:10.42.0.1"} {
		if _, err := (&reader{}).Lookup(address); !errors.Is(err, ErrNotFound) {
			t.Errorf("%q: %v, want ErrNotFound", address, err)
		}
	}
}

// --- New(path) -------------------------------------------------------------

func TestNewEmptyPathUnavailable(t *testing.T) {
	_, err := New("")
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("want ErrUnavailable, got %v", err)
	}
}

func TestNewMissingFileError(t *testing.T) {
	_, err := New("/nonexistent/path/dbip.mmdb")
	if err == nil {
		t.Fatal("want error for missing file")
	}
	if errors.Is(err, ErrUnavailable) {
		t.Fatalf("missing file should not be ErrUnavailable: %v", err)
	}
}

