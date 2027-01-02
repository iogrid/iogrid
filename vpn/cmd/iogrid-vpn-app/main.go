//go:build linux || windows

// iogrid-vpn-app is the switch for the VPN of this computer: the sign beside the clock, and the panel (vpn/app). It runs
// as the person who sits there.
package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/iogrid/iogrid/vpn/app"
)

// version is set when it is built: -ldflags "-X main.version=...".
var version = "dev"

// orders are what the installer says to it, as "iogrid-vpn-app end".
var orders = map[string]func() error{}

func main() {
	onlySign := flag.Bool("sign", false, "only the sign beside the clock, as when somebody signs in")
	isVersion := flag.Bool("version", false, "say which one this is")
	flag.Parse()
	if *isVersion {
		fmt.Println(version)
		return
	}
	do := func() error { return app.Run(*onlySign) }
	if flag.NArg() > 0 {
		var ok bool
		if do, ok = orders[flag.Arg(0)]; !ok || flag.NArg() > 1 {
			flag.Usage()
			os.Exit(2)
		}
	}
	if err := do(); err != nil {
		fmt.Fprintln(os.Stderr, "iogrid-vpn-app:", err)
		os.Exit(1)
	}
}
