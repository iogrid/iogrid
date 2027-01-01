package store

import (
	"testing"
	"time"

	"github.com/iogrid/iogrid/coordinator/shared/uplink"
)

func TestAddressStays(t *testing.T) {
	now := time.Now()
	days := func(n int) time.Time { return now.Add(-time.Duration(n) * 24 * time.Hour) }
	for name, c := range map[string]struct {
		address string
		had     []addressSince
		want    string
	}{
		"measured long enough":     {"203.0.113.7", []addressSince{{"203.0.113.7", days(15)}}, uplink.Fixed},
		"measured for a week":      {"203.0.113.7", []addressSince{{"203.0.113.7", days(7)}}, uplink.Unknown},
		"had another one":          {"203.0.113.7", []addressSince{{"203.0.113.99", days(40)}, {"203.0.113.7", days(20)}}, uplink.Changing},
		"and it is back":           {"203.0.113.7", []addressSince{{"203.0.113.7", days(40)}, {"203.0.113.99", days(3)}, {"203.0.113.7", days(2)}}, uplink.Changing},
		"its own new IPv6 address": {"2001:db8::9", []addressSince{{"2001:db8::1", days(20)}, {"2001:db8::9", days(1)}}, uplink.Fixed},
		"another IPv6 network":     {"2001:db8::9", []addressSince{{"2001:db8:0:1::1", days(20)}, {"2001:db8::9", days(1)}}, uplink.Changing},
		"over IPv4 and IPv6":       {"203.0.113.7", []addressSince{{"203.0.113.7", days(20)}, {"2001:db8::1", days(2)}}, uplink.Fixed},
		"one of our inside":        {"10.0.0.7", []addressSince{{"10.0.0.7", days(20)}}, uplink.Unknown},
		"no address":               {"", nil, uplink.Unknown},
	} {
		if got := addressStays(c.address, now, c.had); got != c.want {
			t.Errorf("%s: %s, want %s", name, got, c.want)
		}
	}
	// It was off most of the time: nobody knows what it had then.
	if got := addressStays("203.0.113.7", days(38), []addressSince{{"203.0.113.7", days(40)}}); got != uplink.Unknown {
		t.Errorf("seen for two days: %s", got)
	}
}
