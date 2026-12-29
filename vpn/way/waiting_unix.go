//go:build linux || darwin

package way

import (
	"syscall"

	"golang.org/x/sys/unix"
)

// littleWaits asks the system to keep only little of the line to our server that is not sent yet. Otherwise some
// megabytes wait there on a slow line, and everything behind them is late by seconds.
func littleWaits(_, _ string, c syscall.RawConn) error {
	return c.Control(func(fd uintptr) {
		// Without it the line works as well, only later.
		_ = unix.SetsockoptInt(int(fd), unix.IPPROTO_TCP, unix.TCP_NOTSENT_LOWAT, mostWaiting)
	})
}
