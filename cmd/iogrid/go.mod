module github.com/iogrid/iogrid/cmd/iogrid

go 1.26.12

require (
	github.com/coder/websocket v1.8.17
	github.com/iogrid/iogrid/coordinator/shared v0.0.0
	github.com/iogrid/iogrid/sdks/go/vpn v0.0.0
)

require (
	github.com/vishvananda/netlink v1.3.0 // indirect
	github.com/vishvananda/netns v0.0.4 // indirect
	golang.org/x/crypto v0.60.0 // indirect
	golang.org/x/net v0.64.0 // indirect
	golang.org/x/sys v0.50.0 // indirect
	golang.zx2c4.com/wintun v0.0.0-20230126152724-0fa3db229ce2 // indirect
	golang.zx2c4.com/wireguard v0.0.0-20231211153847-12269c276173 // indirect
)

replace github.com/iogrid/iogrid/sdks/go/vpn => ../../sdks/go/vpn

// The pass of a room and the closed envelope: docs/contracts/room-v1.md
replace github.com/iogrid/iogrid/coordinator/shared => ../../coordinator/shared
