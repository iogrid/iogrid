// Package begin keeps the two ends of a tunnel from beginning at the same moment.
package begin

import (
	"sync/atomic"
	"time"

	"golang.zx2c4.com/wireguard/conn"
	"golang.zx2c4.com/wireguard/device"
)

// Alone is a way out for WireGuard where it begins alone: for some seconds after it has asked for a new connection, it
// does not hear that the other end asks for one.
//
// WireGuard for Go mixes the two up (ConsumeMessageResponse does not look again whether the connection is still the one it
// has asked for), says that it is connected, and throws every answer away until it begins anew, 15 seconds later. It
// happens when a network lets through at once what it has held back. The other end asks again after as long as this, and is
// heard then: an exit that nobody answers gives up the connection that it has.
//
// What is left is the moment in which WireGuard has made its request and not sent it yet. The other end is heard in it, neither
// answer fits, and both ask again after 5 seconds.
//
// The engine of the phones has the same once more (mobile/ios/vendor/wireguard-apple-swift6/Sources/WireGuardKitGo/entry),
// because it is a module of its own that knows nothing of this one.
func Alone(way conn.Bind) conn.Bind { return &alone{Bind: way} }

type alone struct {
	conn.Bind
	asked atomic.Pointer[time.Time]
}

func asks(message []byte) bool {
	return len(message) == device.MessageInitiationSize && message[0] == device.MessageInitiationType
}

func (a *alone) Send(messages [][]byte, to conn.Endpoint) error {
	for _, m := range messages {
		if asks(m) {
			now := time.Now()
			a.asked.Store(&now)
		}
	}
	return a.Bind.Send(messages, to)
}

func (a *alone) Open(port uint16) ([]conn.ReceiveFunc, uint16, error) {
	all, port, err := a.Bind.Open(port)
	for i, receive := range all {
		all[i] = func(into [][]byte, sizes []int, from []conn.Endpoint) (int, error) {
			n, err := receive(into, sizes, from)
			for i, size := range sizes[:n] {
				if asks(into[i][:size]) && a.hasAsked() {
					sizes[i] = 0 // WireGuard throws an empty packet away
				}
			}
			return n, err
		}
	}
	return all, port, err
}

func (a *alone) hasAsked() bool {
	asked := a.asked.Load()
	return asked != nil && time.Since(*asked) < device.RekeyTimeout
}
