//go:build !linux && !darwin

package way

import "syscall"

// littleWaits: this system decides by itself how much waits.
func littleWaits(_, _ string, _ syscall.RawConn) error { return nil }
