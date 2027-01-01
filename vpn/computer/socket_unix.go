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

func listen(ctx context.Context, s system, socket string) (net.Listener, error) {
	// What an earlier run has left. Only the system can write in this folder.
	if err := os.Remove(socket); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	l, err := net.Listen("unix", socket)
	if err != nil {
		return nil, err
	}
	// Who may order is asked of the system, for each line. The rights of the file only keep the crowd away.
	if d, ok := s.(doorkeeper); ok {
		err = errors.Join(os.Chmod(socket, 0o600), d.opens(socket))
		go func() {
			look := time.NewTicker(time.Second)
			defer look.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-look.C:
					_ = d.opens(socket) // somebody else may have sat down
				}
			}
		}()
	} else {
		err = os.Chmod(socket, 0o666)
	}
	if err != nil {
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
