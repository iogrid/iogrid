package computer

import (
	"math"
	"net/netip"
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

func prefix(a uint32, bits int) string {
	return netip.PrefixFrom(netip.AddrFrom4([4]byte{byte(a >> 24), byte(a >> 16), byte(a >> 8), byte(a)}), bits).String()
}
