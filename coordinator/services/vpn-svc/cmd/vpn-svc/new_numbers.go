package main

import (
	"fmt"
	"os"
	"strconv"

	"github.com/iogrid/iogrid/coordinator/services/vpn-svc/internal/server"
)

// newFromOneNetwork is VPN_NEW_FROM_ONE_NETWORK: how many numbers can connect for the first time from one network at once.
// As many come back in server's fullAgain, so it is the rate as well.
func newFromOneNetwork() (int, error) {
	said := os.Getenv("VPN_NEW_FROM_ONE_NETWORK")
	if said == "" {
		return server.NewFromOneNetwork, nil
	}
	n, err := strconv.Atoi(said)
	if err != nil || n < 1 || n > 1_000_000 {
		return 0, fmt.Errorf("VPN_NEW_FROM_ONE_NETWORK=%q is no whole number from 1 to 1000000", said)
	}
	return n, nil
}
