package publicnet

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"testing"
)

func TestSpecialRangesAreRefused(t *testing.T) {
	// First and last address of every range.
	for _, r := range [][2]string{
		{"0.0.0.0", "0.255.255.255"},
		{"10.0.0.0", "10.255.255.255"},
		{"100.64.0.0", "100.127.255.255"},
		{"127.0.0.0", "127.255.255.255"},
		{"169.254.0.0", "169.254.255.255"},
		{"172.16.0.0", "172.31.255.255"},
		{"192.0.0.0", "192.0.0.255"},
		{"192.0.2.0", "192.0.2.255"},
		{"192.88.99.0", "192.88.99.255"},
		{"192.168.0.0", "192.168.255.255"},
		{"198.18.0.0", "198.19.255.255"},
		{"198.51.100.0", "198.51.100.255"},
		{"203.0.113.0", "203.0.113.255"},
		{"224.0.0.0", "239.255.255.255"},
		{"240.0.0.0", "255.255.255.255"},
		{"::", "::1"},
		{"::8.8.8.8", "::10.0.0.1"},
		{"::ffff:0.0.0.0", "::ffff:255.255.255.255"},
		{"64:ff9b::", "64:ff9b::ffff:ffff"},
		{"64:ff9b:1::", "64:ff9b:1:ffff:ffff:ffff:ffff:ffff"},
		{"100::", "100::ffff:ffff:ffff:ffff"},
		{"2001::", "2001:1ff:ffff:ffff:ffff:ffff:ffff:ffff"},
		{"2001:db8::", "2001:db8:ffff:ffff:ffff:ffff:ffff:ffff"},
		{"2002::", "2002:ffff:ffff:ffff:ffff:ffff:ffff:ffff"},
		{"3fff::", "3fff:fff:ffff:ffff:ffff:ffff:ffff:ffff"},
		{"5f00::", "5f00:ffff:ffff:ffff:ffff:ffff:ffff:ffff"},
		{"fc00::", "fdff:ffff:ffff:ffff:ffff:ffff:ffff:ffff"},
		{"fe80::", "fe80::1%eth0"},
		{"fec0::", "feff:ffff:ffff:ffff:ffff:ffff:ffff:ffff"},
		{"ff00::", "ffff:ffff:ffff:ffff:ffff:ffff:ffff:ffff"},
		{"7.0.0.0", "7.255.255.255"},
		{"11.0.0.0", "11.255.255.255"},
		{"21.0.0.0", "22.255.255.255"},
		{"22.0.0.0", "21.255.255.255"},
		{"25.0.0.0", "26.255.255.255"},
		{"26.0.0.0", "25.255.255.255"},
		{"28.0.0.0", "30.255.255.255"},
		{"29.0.0.0", "28.255.255.255"},
		{"30.0.0.0", "29.255.255.255"},
		{"33.0.0.0", "33.255.255.255"},
		{"55.0.0.0", "55.255.255.255"},
	} {
		for _, a := range r {
			if err := check(netip.MustParseAddr(a), nil); !errors.Is(err, ErrNotPublic) {
				t.Errorf("%s: %v, want ErrNotPublic", a, err)
			}
		}
	}
}

func TestPublicAddressesAreAllowed(t *testing.T) {
	for _, a := range []string{
		"1.1.1.1", "6.255.255.255", "8.0.0.0", "9.9.9.9", "9.255.255.255", "12.0.0.0",
		"20.255.255.255", "23.0.0.0", "24.255.255.255", "27.0.0.0", "31.0.0.0",
		"32.255.255.255", "34.0.0.0", "51.0.0.0", "54.255.255.255", "56.0.0.0", "100.63.255.255", "100.128.0.0",
		"126.255.255.255", "128.0.0.0", "169.253.255.255", "169.255.0.0",
		"172.15.255.255", "172.32.0.0", "192.0.1.0", "192.0.3.0", "192.167.255.255",
		"192.169.0.0", "198.17.255.255", "198.20.0.0", "203.0.114.0", "223.255.255.255",
		"2001:200::", "2001:db9::", "2003::", "2606:4700:4700::1111", "3fff:1000::",
	} {
		if err := check(netip.MustParseAddr(a), nil); err != nil {
			t.Errorf("%s: %v", a, err)
		}
	}
}

func TestOwnPublicNetworksAreRefused(t *testing.T) {
	var own []net.Addr
	for _, cidr := range []string{"2a02:8070:1:2::10/64", "80.1.2.3/24", "10.1.0.4/8"} {
		ip, n, err := net.ParseCIDR(cidr)
		if err != nil {
			t.Fatal(err)
		}
		own = append(own, &net.IPNet{IP: ip, Mask: n.Mask})
	}
	for _, a := range []string{"80.1.2.3", "80.1.2.200", "2a02:8070:1:2::10", "2a02:8070:1:ff::1"} {
		if check(netip.MustParseAddr(a), own) == nil {
			t.Errorf("%s is in a network of this machine and was allowed", a)
		}
	}
	for _, a := range []string{"80.1.3.1", "2a02:8070:2::1"} {
		if err := check(netip.MustParseAddr(a), own); err != nil {
			t.Errorf("%s: %v", a, err)
		}
	}
}

// Some systems give no netmask for a point-to-point interface.
func TestAnInterfaceWithoutANetmaskIsOneAddress(t *testing.T) {
	for _, mask := range []net.IPMask{nil, net.CIDRMask(0, 32), net.CIDRMask(0, 128)} {
		own := []net.Addr{
			&net.IPNet{IP: net.ParseIP("80.1.2.3"), Mask: mask},
			&net.IPNet{IP: net.ParseIP("2a02:8070:1:2::10"), Mask: mask},
		}
		for _, a := range []string{"80.1.2.3", "2a02:8070:1:2::10"} {
			if check(netip.MustParseAddr(a), own) == nil {
				t.Errorf("mask %v: %s is this machine and was allowed", mask, a)
			}
		}
		for _, a := range []string{"80.1.2.4", "1.1.1.1", "2606:4700::1"} {
			if err := check(netip.MustParseAddr(a), own); err != nil {
				t.Errorf("mask %v: %v", mask, err)
			}
		}
	}
}

// The dialer asks about the address behind a name, not about the name.
func TestDialerRefusesWhatANameStandsFor(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	d := &net.Dialer{Control: Control}
	for _, host := range []string{"localhost", "127.0.0.1", "::ffff:127.0.0.1"} {
		c, err := d.DialContext(context.Background(), "tcp", net.JoinHostPort(host, port))
		if !errors.Is(err, ErrNotPublic) {
			t.Errorf("%s: %v, want ErrNotPublic", host, err)
		}
		if c != nil {
			_ = c.Close()
		}
	}
	if err := Control("tcp4", "1.1.1.1:443", nil); err != nil {
		t.Errorf("1.1.1.1: %v", err)
	}
}

func TestPortsThatRoutersTakePartInAreRefused(t *testing.T) {
	for _, network := range []string{"tcp4", "udp4", "tcp6"} {
		host := "1.1.1.1"
		if network == "tcp6" {
			host = "2606:4700:4700::1111"
		}
		for _, port := range []string{
			"21", "69", "111", "137", "161", "514", "554", "1701", "1719", "1720", "1723", "2000",
			"5060", "5061", "6566", "6667", "7070", "8554", "10080",
		} {
			if err := Control(network, net.JoinHostPort(host, port), nil); !errors.Is(err, ErrRefusedPort) {
				t.Errorf("%s port %s: %v, want ErrRefusedPort", network, port, err)
			}
		}
		for _, port := range []string{"20", "22", "80", "443", "5062", "8080"} {
			if err := Control(network, net.JoinHostPort(host, port), nil); err != nil {
				t.Errorf("%s port %s: %v", network, port, err)
			}
		}
	}
}
