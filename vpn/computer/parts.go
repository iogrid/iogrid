package computer

import (
	"math"
	"net/netip"
	"slices"
)

// parts are the whole internet, for the routes into the tunnel: 1.0.0.0/8, 2.0.0.0/7, 4.0.0.0/6 and so on to 128.0.0.0/1.
// Not simply two halves: the first would begin at 0.0.0.0 like the default route, and macOS, asked for that one by a
// socket that is tied to the card, would find ours instead and send nothing (xnu, bsd/net/route.c, node_lookup_default).
// 0.0.0.0/8 is no address of anybody.
//
// Every second tunnel has each of them in two pieces, so that the routes of the next tunnel can stand beside those of the
// one before.
func parts(turn int) (v4, v6 []string) {
	for first := uint32(1); first < 256; first *= 2 {
		bits := 8 - math.Ilogb(float64(first))
		if turn%2 == 1 {
			v4 = append(v4, prefix(first<<24, bits))
		} else {
			v4 = append(v4, prefix(first<<24, bits+1), prefix(first<<24+1<<(31-bits), bits+1))
		}
	}
	// All public addresses, and those behind which a network without IPv4 hides it (64:ff9b::).
	if turn%2 == 1 {
		return v4, []string{"2000::/3", "64::/16"}
	}
	return v4, []string{"2000::/4", "3000::/4", "64::/17", "64:8000::/17"}
}

// local are the addresses that nobody has on the internet. They stay with the network that the computer is in.
var local = []string{"0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16", "172.16.0.0/12", "192.168.0.0/16", "224.0.0.0/3"}

// local6 are the same over IPv6.
var local6 = []string{"fc00::/7", "fe80::/10", "ff00::/8"}

// IsNear: this address is in the computer or in its own network, and a connection with it goes on while the VPN is on.
func IsNear(ip netip.Addr) bool {
	ip = ip.Unmap().WithZone("")
	return ip.IsLoopback() || slices.ContainsFunc(slices.Concat(local, local6), func(text string) bool {
		return netip.MustParsePrefix(text).Contains(ip)
	})
}

// line is one of the table of routes: whom it is for, and the card it leads to.
type line struct {
	to   netip.Prefix
	card int
}

// stands: the table leads the whole internet into the tunnel. A network may send routes along that are narrower than
// ours, and so may another VPN. Those to the cards of the computer do not count: there the firewall lets nothing out.
func stands(table []line, turn, tunnel int, cards ...int) bool {
	v4, v6 := parts(turn)
	missing := map[netip.Prefix]bool{}
	for _, text := range append(v4, v6...) {
		missing[netip.MustParsePrefix(text)] = true
	}
	for _, l := range table {
		if l.card == tunnel {
			delete(missing, l.to)
		}
	}
	return len(missing) == 0 && isFree(table, append(cards, tunnel)...)
}

// isFree: no other card than these has a way for some of the internet.
func isFree(table []line, cards ...int) bool {
	return !slices.ContainsFunc(table, func(l line) bool { return !slices.Contains(cards, l.card) && isPublic(l.to) })
}

// ofCard are the parts that lead to this card. Another VPN may have the same ones, and those are not ours to delete.
func ofCard(table []line, card int) (v4, v6 []string) {
	for turn := 1; turn <= 2; turn++ {
		four, six := parts(turn)
		for _, l := range table {
			switch text := l.to.String(); {
			case l.card != card:
			case slices.Contains(four, text):
				v4 = append(v4, text)
			case slices.Contains(six, text):
				v6 = append(v6, text)
			}
		}
	}
	return v4, v6
}

// isPublic: some of it is the internet. The default route is not meant; ours are narrower.
func isPublic(p netip.Prefix) bool {
	if p.Bits() == 0 {
		return false
	}
	if p.Addr().Is6() {
		_, v6 := parts(1)
		return slices.ContainsFunc(v6, func(text string) bool { return p.Overlaps(netip.MustParsePrefix(text)) })
	}
	return !slices.ContainsFunc(local, func(text string) bool {
		l := netip.MustParsePrefix(text)
		return l.Bits() <= p.Bits() && l.Contains(p.Addr())
	})
}

// isOut: one computer on the internet has this address.
func isOut(a netip.Addr) bool {
	return a.IsGlobalUnicast() && isPublic(netip.PrefixFrom(a, a.BitLen()))
}

func prefix(a uint32, bits int) string {
	return netip.PrefixFrom(netip.AddrFrom4([4]byte{byte(a >> 24), byte(a >> 16), byte(a >> 8), byte(a)}), bits).String()
}
