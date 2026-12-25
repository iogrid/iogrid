package main

import (
	"slices"
	"testing"
)

func TestDirect_Settings(t *testing.T) {
	usual := []string{"stun.cloudflare.com:3478", "stun.l.google.com:19302"}
	for _, c := range []struct {
		direct, stun string
		on           bool
		want         []string
	}{
		{"", "", true, usual},
		{"on", " ", true, usual},
		{" on ", "a.example:1, b.example:2", true, []string{"a.example:1", "b.example:2"}},
		{"off", "", false, nil},
		{"off", "a.example:1", false, nil},
	} {
		on, stun, err := direct(func(name string) string {
			return map[string]string{"BUILD_GATEWAY_DEMO_DIRECT": c.direct, "BUILD_GATEWAY_DEMO_STUN": c.stun}[name]
		})
		if on != c.on || !slices.Equal(stun, c.want) || err != nil {
			t.Errorf("%q, %q: %t %q %v", c.direct, c.stun, on, stun, err)
		}
	}
	for _, v := range []string{"true", "no", "OFF", "0"} {
		if _, _, err := direct(func(string) string { return v }); err == nil {
			t.Errorf("%q accepted", v)
		}
	}
}
