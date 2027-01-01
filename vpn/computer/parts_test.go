package computer

import (
	"net/netip"
	"slices"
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

// Who else may be in the table of routes, and whether the VPN may still say that it is on.
func TestTheTableOfRoutes(t *testing.T) {
	const card, second, tunnel, other = 4, 5, 9, 11
	v4, v6 := parts(1)
	ours := []line{{netip.PrefixFrom(netip.IPv4Unspecified(), 0), card}}
	for _, text := range append(v4, v6...) {
		ours = append(ours, line{netip.MustParsePrefix(text), tunnel})
	}
	public4 := netip.PrefixFrom(netip.AddrFrom4([4]byte{203, 0, 113, 0}), 24)
	public6 := netip.PrefixFrom(netip.AddrFrom16([16]byte{0x20, 1, 0xd, 0xb8}), 32)
	for name, c := range map[string]struct {
		more   []line
		less   string
		stands bool
	}{
		"ours alone":                        {stands: true},
		"one of ours is gone":               {less: v4[3]},
		"IPv6 is open again":                {less: v6[0]},
		"narrower, to the card":             {more: []line{{public4, card}}, stands: true}, // the firewall is there
		"narrower, to a second card":        {more: []line{{public4, second}, {public6, second}}, stands: true},
		"narrower, to another card":         {more: []line{{public4, other}}},
		"narrower, to another card, IPv6":   {more: []line{{public6, other}}},
		"a network of its own, as at home":  {more: []line{{netip.MustParsePrefix("192.168.0.0/16"), other}}, stands: true},
		"half the internet, to another VPN": {more: []line{{netip.PrefixFrom(netip.IPv4Unspecified(), 1), other}}},
	} {
		table := slices.DeleteFunc(slices.Clone(ours), func(l line) bool { return l.to.String() == c.less })
		if got := stands(append(table, c.more...), 1, tunnel, card, second); got != c.stands {
			t.Errorf("%s: %t", name, got)
		}
		if got := isFree(append(table, c.more...), card, second, tunnel); got != (c.stands || c.less != "") {
			t.Errorf("%s, free: %t", name, got)
		}
	}
}

// Another VPN has one of the same routes: when ours goes, that one stays.
func TestWhatIsOurs(t *testing.T) {
	const tunnel, other = 9, 11
	var table []line
	var want []string
	for turn := 1; turn <= 2; turn++ {
		v4, v6 := parts(turn)
		for _, text := range append(v4, v6...) {
			l := line{netip.MustParsePrefix(text), tunnel}
			if text == "128.0.0.0/1" {
				l.card = other
			} else {
				want = append(want, text)
			}
			table = append(table, l)
		}
	}
	table = append(table, line{netip.MustParsePrefix("10.66.0.0/16"), tunnel})
	v4, v6 := ofCard(table, tunnel)
	got := append(v4, v6...)
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("%v", got)
	}
}
