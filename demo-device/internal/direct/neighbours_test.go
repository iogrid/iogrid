package direct

import (
	"net"
	"net/netip"
	"testing"
)

func TestNeighbours(t *testing.T) {
	addr := func(s string) net.Addr {
		ip, in, err := net.ParseCIDR(s)
		if err != nil {
			t.Fatal(err)
		}
		return &net.IPNet{IP: ip, Mask: in.Mask}
	}
	near := neighbours([]net.Addr{addr("127.0.0.1/8"), addr("203.0.113.9/29"), addr("2001:db8:1:2::5/64"), addr("2001:db8:7:8::5/128")})
	for at, want := range map[string]bool{
		"203.0.113.14":         true,
		"::ffff:203.0.113.14":  true,
		"203.0.113.17":         false,
		"2001:db8:1:2:9:9:9:9": true,
		"2001:db8:1:3::5":      false,
		"2001:db8:7:8::1":      true, // the same home, though the machine has its address alone
		"2001:db8:7:9::1":      false,
		"198.51.100.1":         false,
	} {
		if got := within(near, netip.MustParseAddr(at)); got != want {
			t.Errorf("%s in the network of the machine: %v", at, got)
		}
	}
}
