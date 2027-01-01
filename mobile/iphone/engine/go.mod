module github.com/iogrid/iogrid/mobile/iphone/engine

go 1.26.12

require (
	github.com/iogrid/iogrid/vpn v0.0.0
	golang.zx2c4.com/wireguard v0.0.0-20260522210424-ecfc5a8d5446
	golang.zx2c4.com/wireguard/apple v0.0.0
)

require (
	github.com/coder/websocket v1.8.17 // indirect
	golang.org/x/crypto v0.60.0 // indirect
	golang.org/x/net v0.64.0 // indirect
	golang.org/x/sys v0.50.0 // indirect
	golang.zx2c4.com/wintun v0.0.0-20230126152724-0fa3db229ce2 // indirect
)

replace (
	github.com/iogrid/iogrid/vpn => ../../../vpn
	golang.zx2c4.com/wireguard/apple => ../../ios/vendor/wireguard-apple-swift6/Sources/WireGuardKitGo
)
