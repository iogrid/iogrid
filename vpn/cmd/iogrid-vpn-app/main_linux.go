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

func main() {
	onlySign := flag.Bool("sign", false, "only the sign beside the clock, as when somebody signs in")
	isVersion := flag.Bool("version", false, "say which one this is")
	flag.Parse()
	if *isVersion {
		fmt.Println(version)
		return
	}
	if err := app.Run(*onlySign); err != nil {
		fmt.Fprintln(os.Stderr, "iogrid-vpn-app:", err)
		os.Exit(1)
	}
}
