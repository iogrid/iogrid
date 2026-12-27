module github.com/iogrid/iogrid/cmd/iogrid

go 1.26.12

require (
	github.com/iogrid/iogrid/coordinator/direct v0.0.0
	github.com/iogrid/iogrid/sdks/go/vpn v0.0.0
)

require (
	github.com/coder/websocket v1.8.17 // indirect
	github.com/google/uuid v1.6.0 // indirect
	github.com/pion/dtls/v3 v3.1.9 // indirect
	github.com/pion/ice/v4 v4.4.11 // indirect
	github.com/pion/logging v0.2.4 // indirect
	github.com/pion/mdns/v2 v2.2.2 // indirect
	github.com/pion/randutil v0.1.0 // indirect
	github.com/pion/stun/v4 v4.0.1 // indirect
	github.com/pion/transport/v5 v5.1.7 // indirect
	github.com/pion/turn/v5 v5.1.2 // indirect
	github.com/quic-go/quic-go v0.67.0 // indirect
	github.com/vishvananda/netlink v1.3.0 // indirect
	github.com/vishvananda/netns v0.0.4 // indirect
	github.com/wlynxg/anet v0.0.5 // indirect
	golang.org/x/crypto v0.60.0 // indirect
	golang.org/x/net v0.64.0 // indirect
	golang.org/x/sys v0.51.0 // indirect
	golang.org/x/time v0.14.0 // indirect
	golang.zx2c4.com/wintun v0.0.0-20230126152724-0fa3db229ce2 // indirect
	golang.zx2c4.com/wireguard v0.0.0-20231211153847-12269c276173 // indirect
)

replace github.com/iogrid/iogrid/sdks/go/vpn => ../../sdks/go/vpn

replace github.com/iogrid/iogrid/coordinator/direct => ../../coordinator/direct
