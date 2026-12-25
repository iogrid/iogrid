// Package publicnet keeps connections that a customer asked for on the public
// internet: never this machine, its own network, or another private or special
// address, and none of [RefusedPorts].
//
// Set Control on the net.Dialer. The net package calls it with the address it
// is about to connect to, after the name was looked up and for every address
// it tries, so the address that is checked is the one that is connected to.
//
// The last blocks of the table are public addresses that carriers and clouds use
// inside their own networks. The address a NAT gives this machine on the outside
// is not known here; the NetworkPolicy of an installation leaves it out.
//
// The provider daemon has the same IPv4 table and the same ports in
// daemon/crates/routing/src/egress.rs, where the reasons are written. Change
// both.
package publicnet

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"syscall"
)

// ErrNotPublic is returned for an address customers may not reach.
var ErrNotPublic = errors.New("not an address of the public internet")

// ErrRefusedPort is returned for one of [RefusedPorts].
var ErrRefusedPort = errors.New("not a port customers may reach")

// RefusedPorts are the ports of protocols that home routers take part in, over
// TCP or UDP.
var RefusedPorts = []uint16{
	21,    // FTP
	69,    // TFTP
	111,   // Sun RPC
	137,   // NetBIOS names
	161,   // SNMP
	514,   // remote shell
	554,   // RTSP
	1701,  // L2TP
	1719,  // H.323
	1720,  // H.323
	1723,  // PPTP
	2000,  // SCCP
	5060,  // SIP
	5061,  // SIP over TLS
	6566,  // SANE
	6667,  // IRC
	7070,  // RTSP
	8554,  // RTSP
	10080, // Amanda
}

// globalV6 is the only block IPv6 addresses of the public internet are given
// from. The IPv6 forms that carry an IPv4 address are outside it or in notPublic.
var globalV6 = netip.MustParsePrefix("2000::/3")

var notPublic = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),       // this host
	netip.MustParsePrefix("10.0.0.0/8"),      // private
	netip.MustParsePrefix("100.64.0.0/10"),   // carrier NAT
	netip.MustParsePrefix("127.0.0.0/8"),     // loopback
	netip.MustParsePrefix("169.254.0.0/16"),  // link local, cloud metadata
	netip.MustParsePrefix("172.16.0.0/12"),   // private
	netip.MustParsePrefix("192.0.0.0/24"),    // protocol assignments
	netip.MustParsePrefix("192.0.2.0/24"),    // documentation
	netip.MustParsePrefix("192.88.99.0/24"),  // 6to4 relay
	netip.MustParsePrefix("192.168.0.0/16"),  // private
	netip.MustParsePrefix("198.18.0.0/15"),   // benchmark
	netip.MustParsePrefix("198.51.100.0/24"), // documentation
	netip.MustParsePrefix("203.0.113.0/24"),  // documentation
	netip.MustParsePrefix("224.0.0.0/4"),     // multicast
	netip.MustParsePrefix("240.0.0.0/4"),     // reserved, broadcast
	netip.MustParsePrefix("2001::/23"),       // Teredo and other protocol assignments
	netip.MustParsePrefix("2001:db8::/32"),   // documentation
	netip.MustParsePrefix("2002::/16"),       // 6to4
	netip.MustParsePrefix("3fff::/20"),       // documentation

	// used inside carriers and clouds
	netip.MustParsePrefix("7.0.0.0/8"),
	netip.MustParsePrefix("11.0.0.0/8"),
	netip.MustParsePrefix("21.0.0.0/8"),
	netip.MustParsePrefix("22.0.0.0/8"),
	netip.MustParsePrefix("25.0.0.0/8"),
	netip.MustParsePrefix("26.0.0.0/8"),
	netip.MustParsePrefix("28.0.0.0/8"),
	netip.MustParsePrefix("29.0.0.0/8"),
	netip.MustParsePrefix("30.0.0.0/8"),
	netip.MustParsePrefix("33.0.0.0/8"),
	netip.MustParsePrefix("55.0.0.0/8"),
}

// Control refuses every connection that does not go to the public internet, or
// goes to one of [RefusedPorts]. It fits net.Dialer.Control.
func Control(_, address string, _ syscall.RawConn) error {
	target, err := netip.ParseAddrPort(address)
	if err != nil {
		return err
	}
	if slices.Contains(RefusedPorts, target.Port()) {
		return fmt.Errorf("port %d: %w", target.Port(), ErrRefusedPort)
	}
	own, err := net.InterfaceAddrs()
	if err != nil {
		return err
	}
	return check(target.Addr(), own)
}

func check(ip netip.Addr, own []net.Addr) error {
	if !Special(ip) && !local(ip, own) {
		return nil
	}
	return fmt.Errorf("%s: %w", ip, ErrNotPublic)
}

// Special reports whether ip is no address of the public internet.
func Special(ip netip.Addr) bool {
	if !ip.Is4() && !globalV6.Contains(ip) {
		return true
	}
	for _, p := range notPublic {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

// local reports whether ip is in the network of an interface with a public
// address. For IPv6 that is the whole /48.
func local(ip netip.Addr, own []net.Addr) bool {
	for _, a := range own {
		n, ok := a.(*net.IPNet)
		if !ok {
			continue
		}
		addr, _ := netip.AddrFromSlice(n.IP)
		addr = addr.Unmap()
		bits, _ := n.Mask.Size()
		switch {
		case bits == 0: // no netmask is known: this one address, not all of them
			bits = addr.BitLen()
		case addr.Is6():
			bits = min(bits, 48)
		}
		if !Special(addr) && netip.PrefixFrom(addr, bits).Contains(ip) {
			return true
		}
	}
	return false
}
