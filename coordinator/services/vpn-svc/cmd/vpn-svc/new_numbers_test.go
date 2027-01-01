package main

import (
	"strings"
	"testing"

	"github.com/iogrid/iogrid/coordinator/services/vpn-svc/internal/server"
)

func TestHowManyComeFromOneNetwork(t *testing.T) {
	const setting = "VPN_NEW_FROM_ONE_NETWORK"
	for said, want := range map[string]int{
		"": 7, "1": 1, "200": 200, "1000": 1000, "1000000": 1_000_000,
		"0": 0, "-5": 0, "many": 0, "1e3": 0, "200 ": 0, "1000001": 0,
	} {
		t.Setenv(setting, said)
		got, err := howMany(setting, 7)
		if got != want || (err == nil) != (want > 0) {
			t.Errorf("%q: %d %v, want %d", said, got, err, want)
		}
		if err != nil && !strings.Contains(err.Error(), setting) {
			t.Errorf("%q: %v does not name the setting", said, err)
		}
	}
}

func TestHowManyComeFromOneNetwork_AtOnceAndInAnHour(t *testing.T) {
	for _, c := range []struct {
		atOnce, inAnHour         string
		wantAtOnce, wantInAnHour int
		names                    string
	}{
		{"", "", server.NewFromOneNetwork, server.NewInAnHour, ""},
		{"300", "", 300, server.NewInAnHour, ""},
		{"", "12", server.NewFromOneNetwork, 12, ""},
		{"many", "12", 0, 0, "VPN_NEW_FROM_ONE_NETWORK"},
		{"300", "0", 0, 0, "VPN_NEW_IN_AN_HOUR"},
	} {
		t.Setenv("VPN_NEW_FROM_ONE_NETWORK", c.atOnce)
		t.Setenv("VPN_NEW_IN_AN_HOUR", c.inAnHour)
		atOnce, inAnHour, err := newNumbers()
		if atOnce != c.wantAtOnce || inAnHour != c.wantInAnHour || (err == nil) != (c.names == "") {
			t.Errorf("%+v: %d %d %v", c, atOnce, inAnHour, err)
		}
		if err != nil && !strings.Contains(err.Error(), c.names) {
			t.Errorf("%+v: %v does not name the setting", c, err)
		}
	}
}
