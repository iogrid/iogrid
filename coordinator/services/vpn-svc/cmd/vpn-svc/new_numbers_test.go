package main

import (
	"strings"
	"testing"

	"github.com/iogrid/iogrid/coordinator/services/vpn-svc/internal/server"
)

func TestHowManyComeFromOneNetwork(t *testing.T) {
	for said, want := range map[string]int{
		"": server.NewFromOneNetwork, "1": 1, "200": 200, "1000": 1000, "1000000": 1_000_000,
		"0": 0, "-5": 0, "many": 0, "1e3": 0, "200 ": 0, "1000001": 0,
	} {
		t.Setenv("VPN_NEW_FROM_ONE_NETWORK", said)
		got, err := newFromOneNetwork()
		if got != want || (err == nil) != (want > 0) {
			t.Errorf("%q: %d %v, want %d", said, got, err, want)
		}
		if err != nil && !strings.Contains(err.Error(), "VPN_NEW_FROM_ONE_NETWORK") {
			t.Errorf("%q: %v does not name the setting", said, err)
		}
	}
}
