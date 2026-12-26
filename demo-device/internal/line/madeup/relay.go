// Package madeup is the relay's end of a line, for the trials and tests that stand for it.
package madeup

import (
	"context"
	"time"

	"github.com/coder/websocket"

	"github.com/iogrid/iogrid/demo-device/internal/wire"
)

// Every is how often the relay asks (demo-v1, "A line that breaks").
var Every = 2 * time.Second

// Asks says "clock" to a device for as long as the connection lasts, as the relay does. A relay that says nothing is a line that is dead: the
// device lets it go after 40 s and connects again.
func Asks(conn *websocket.Conn) {
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		err := conn.Write(ctx, websocket.MessageText, wire.Clock)
		cancel()
		if err != nil {
			return
		}
		time.Sleep(Every)
	}
}
