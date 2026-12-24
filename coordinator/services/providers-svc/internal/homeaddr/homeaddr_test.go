package homeaddr

import "testing"

func TestKnown(t *testing.T) {
	known, err := ParseKnown(" 80.1.2.3, 93.184.215.0/24,,2a02:8070::1 ")
	if err != nil {
		t.Fatal(err)
	}
	for address, want := range map[string]bool{
		"80.1.2.3":          true,
		"::ffff:80.1.2.3":   true,
		"80.1.2.4":          false,
		"93.184.215.0":      true,
		"93.184.215.255":    true,
		"93.184.216.0":      false,
		"2a02:8070::1":      true,
		"2a02:8070::2":      false,
		"":                  false,
		"not an address":    false,
		"93.184.215.14:443": false,
	} {
		if got := known.Contains(address); got != want {
			t.Errorf("%q: %v, want %v", address, got, want)
		}
	}
	if none, err := ParseKnown(""); err != nil || none.Contains("80.1.2.3") {
		t.Errorf("no setting: %v, %v", none, err)
	}
	for _, wrong := range []string{"80.1.2", "80.1.2.3 80.1.2.4", "80.1.2.3/33", "carrier.example"} {
		if _, err := ParseKnown("93.184.215.14," + wrong); err == nil {
			t.Errorf("%q was taken", wrong)
		}
	}
}
