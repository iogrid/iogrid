//go:build !windows

package computer

import (
	"context"
	"errors"
	"net"
	"os"
	"syscall"
	"time"
)

func listen(socket string) (net.Listener, error) {
	// What an earlier run has left. Only the system can write in this folder.
	if err := os.Remove(socket); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	l, err := net.Listen("unix", socket)
	if err != nil {
		return nil, err
	}
	// Everybody may knock. Who it is decides, and that the system says.
	if err := os.Chmod(socket, 0o666); err != nil {
		return nil, errors.Join(err, l.Close())
	}
	return l, nil
}

// dial waits while so many knock that the system has no place for one more.
func dial(ctx context.Context, socket string) (net.Conn, error) {
	for {
		c, err := new(net.Dialer).DialContext(ctx, "unix", socket)
		if !errors.Is(err, syscall.EAGAIN) {
			return c, err
		}
		select {
		case <-ctx.Done():
			return nil, err
		case <-time.After(10 * time.Millisecond):
		}
	}
}

// private makes a folder for the system alone.
func private(folder string) error { return os.MkdirAll(folder, 0o700) }

// AsService runs the work of the service. The system has started it as any other program, and keeps what it writes.
func AsService(ctx context.Context, work func(context.Context, *os.File) error) error {
	return work(ctx, os.Stderr)
}
