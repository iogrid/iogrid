module github.com/iogrid/iogrid/mobile/android/engine

go 1.26.12

require (
	golang.org/x/sys v0.50.0
	golang.zx2c4.com/wireguard v0.0.0-20230209153558-1e2c3e5a3c14
	golang.zx2c4.com/wireguard/apple v0.0.0
)

require (
	golang.org/x/crypto v0.60.0 // indirect
	golang.org/x/net v0.63.0 // indirect
	golang.zx2c4.com/wintun v0.0.0-20230126152724-0fa3db229ce2 // indirect
)

replace golang.zx2c4.com/wireguard/apple => ../../ios/vendor/wireguard-apple-swift6/Sources/WireGuardKitGo
