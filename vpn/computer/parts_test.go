package computer

import (
	"net/netip"
	"testing"
)

// The routes of two tunnels stand side by side, lead everything into the tunnel, and none hides the default route.
func TestTheParts(t *testing.T) {
	seen := map[string]bool{}
	for turn := 1; turn <= 2; turn++ {
		var all []netip.Prefix
		v4, others := parts(turn)
		for _, text := range append(v4, others...) {
			p := netip.MustParsePrefix(text)
			if seen[text] || p != p.Masked() || p.Addr().IsUnspecified() {
				t.Errorf("turn %d: %s", turn, text)
			}
			seen[text] = true
			all = append(all, p)
		}
		leads := func(a netip.Addr) (n int) {
			for _, p := range all {
				if p.Contains(a) {
					n++
				}
			}
			return n
		}
		for first := 1; first < 256; first++ {
			for _, second := range []byte{0, 127, 128, 255} {
				if a := netip.AddrFrom4([4]byte{byte(first), second, 255, 1}); leads(a) != 1 {
					t.Errorf("turn %d: %d ways for %s", turn, leads(a), a)
				}
			}
		}
		v6 := [][16]byte{{0, 0x64, 0xff, 0x9b}} // behind it a network without IPv4 hides IPv4
		for first := byte(0x20); first < 0x40; first++ {
			v6 = append(v6, [16]byte{first, 1}, [16]byte{first, 255})
		}
		for _, a := range v6 {
			if leads(netip.AddrFrom16(a)) != 1 {
				t.Errorf("turn %d: no way for %s", turn, netip.AddrFrom16(a))
			}
		}
	}
}
