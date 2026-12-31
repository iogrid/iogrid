package store

import "testing"

// Addresses as shared/server.Caller writes them.
func TestMaybeOneHome(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"192.0.2.7", "192.0.2.7", true},
		{"192.0.2.7", "192.0.2.8", false},
		{"2001:db8:1:2::/64", "2001:db8:1:2::/64", true},
		{"2001:db8:1:2::/64", "2001:db8:1:ff00::/64", true}, // its network for guests
		{"2001:db8:1:2::/64", "2001:db8:2:2::/64", false},
		{"192.0.2.7", "2001:db8:1:2::/64", true}, // nobody knows
		{"2001:db8:1:2::/64", "192.0.2.7", true},
		{"", "192.0.2.7", true},
		{"", "", true},
	} {
		if got := MaybeOneHome(c.a, c.b); got != c.want {
			t.Errorf("%q and %q: %v", c.a, c.b, got)
		}
	}
}
