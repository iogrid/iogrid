package main

import (
	"fmt"
	"os"
	"strconv"

	"github.com/iogrid/iogrid/coordinator/services/vpn-svc/internal/server"
)

// newNumbers is how many numbers can connect for the first time from one network at once (VPN_NEW_FROM_ONE_NETWORK), and how
// many more in each hour after that (VPN_NEW_IN_AN_HOUR).
func newNumbers() (atOnce, inAnHour int, err error) {
	if atOnce, err = howMany("VPN_NEW_FROM_ONE_NETWORK", server.NewFromOneNetwork); err != nil {
		return 0, 0, err
	}
	if inAnHour, err = howMany("VPN_NEW_IN_AN_HOUR", server.NewInAnHour); err != nil {
		return 0, 0, err
	}
	return atOnce, inAnHour, nil
}

func howMany(setting string, unsaid int) (int, error) {
	said := os.Getenv(setting)
	if said == "" {
		return unsaid, nil
	}
	n, err := strconv.Atoi(said)
	if err != nil || n < 1 || n > 1_000_000 {
		return 0, fmt.Errorf("%s=%q is no whole number from 1 to 1000000", setting, said)
	}
	return n, nil
}
