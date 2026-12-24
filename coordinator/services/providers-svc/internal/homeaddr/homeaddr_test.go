package homeaddr

import "testing"

func TestKnown(t *testing.T) {
	known, err := ParseKnown(" 192.0.2.3, 203.0.113.0/24,,2001:db8::1 ")
	if err != nil {
		t.Fatal(err)
	}
	for address, want := range map[string]bool{
		"192.0.2.3":        true,
		"::ffff:192.0.2.3": true,
		"192.0.2.4":        false,
		"203.0.113.0":      true,
		"203.0.113.255":    true,
		"198.51.100.0":     false,
		"2001:db8::1":      true,
		"2001:db8::2":      false,
		"":                 false,
		"not an address":   false,
		"203.0.113.14:443": false,
	} {
		if got := known.Contains(address); got != want {
			t.Errorf("%q: %v, want %v", address, got, want)
		}
	}
	if none, err := ParseKnown(""); err != nil || none.Contains("192.0.2.3") {
		t.Errorf("no setting: %v, %v", none, err)
	}
	for _, wrong := range []string{"192.0.2", "192.0.2.3 192.0.2.4", "192.0.2.3/33", "carrier.example"} {
		if _, err := ParseKnown("203.0.113.14," + wrong); err == nil {
			t.Errorf("%q was taken", wrong)
		}
	}
}
