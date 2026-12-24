package vpn

import (
	"errors"
	"runtime"
)

// ErrPlatform is the answer of Connect where configureTunnelInterface does
// nothing (tunnel_route_other.go).
var ErrPlatform = errors.New("the VPN works on Linux only so far: on this system your traffic would not go through the tunnel, so nothing was connected")

var platform = runtime.GOOS // a test sets another one
