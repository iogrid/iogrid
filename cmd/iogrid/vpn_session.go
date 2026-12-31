package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"
)

// The tunnel belongs to the process of "iogrid vpn connect", and no other process can close it. So that one listens
// on a socket beside the login: as long as it answers there the VPN is on, and a line that comes in ends it.

// openTunnel is the part of vpn.BastionClient that the time after Connect needs.
type openTunnel interface {
	RefreshMetrics(ctx context.Context, bytesIn, bytesOut uint64) error
	Disconnect(ctx context.Context) error
}

var errNoSession = errors.New("no active VPN session")

func sessionSocketPath() string { return filepath.Join(configDir(), "session.sock") }

// holdTunnel keeps the tunnel open until ctx ends or "iogrid vpn disconnect" asks for it, and closes it then.
func holdTunnel(ctx context.Context, tunnel openTunnel, state sessionState, refresh time.Duration) {
	ctx, end := context.WithCancel(ctx)
	defer end()
	closed, err := announceSession(state, end)
	if err != nil {
		fmt.Fprintf(os.Stderr, "`iogrid vpn status` and `iogrid vpn disconnect` will not find this tunnel: %v\n", err)
	}
	defer closed()

	ticker := time.NewTicker(refresh)
	defer ticker.Stop()
	var bytesIn, bytesOut uint64
	for {
		select {
		case <-ctx.Done():
			fmt.Println("\nDisconnecting...")
			if err := tunnel.Disconnect(context.Background()); err != nil {
				fmt.Fprintf(os.Stderr, "disconnect: %v\n", err)
			}
			fmt.Println("✓ Tunnel closed.")
			return
		case <-ticker.C:
			if err := tunnel.RefreshMetrics(ctx, bytesIn, bytesOut); err != nil {
				fmt.Fprintf(os.Stderr, "refresh: %v (will retry next tick)\n", err)
			}
		}
	}
}

// announceSession lets the other commands find the session until closed is called. A command that asks for the end
// waits for that.
func announceSession(state sessionState, end func()) (closed func(), err error) {
	if err := writeSessionState(state); err != nil {
		return func() {}, err
	}
	_ = os.Remove(sessionSocketPath()) // left by a process that was killed; a living one was looked for before
	l, err := net.Listen("unix", sessionSocketPath())
	if err != nil {
		_ = os.Remove(sessionStatePath())
		return func() {}, err
	}
	done := make(chan struct{})
	var asking sync.WaitGroup
	asking.Go(func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			asking.Go(func() {
				defer conn.Close()
				if _, err := bufio.NewReader(conn).ReadString('\n'); err == nil {
					end()
					<-done
				}
			})
		}
	})
	return func() {
		_ = os.Remove(sessionStatePath())
		_ = l.Close() // it takes the socket away too
		close(done)
		asking.Wait() // each one has heard it before this process ends
	}, nil
}

// dialSession reaches the process that has the tunnel, or returns errNoSession.
func dialSession() (net.Conn, error) {
	if _, err := os.Stat(sessionSocketPath()); errors.Is(err, fs.ErrNotExist) {
		return nil, errNoSession
	}
	conn, err := net.DialTimeout("unix", sessionSocketPath(), 5*time.Second)
	if errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, fs.ErrNotExist) {
		return nil, errNoSession
	}
	return conn, err
}

// openSession is the session that another process holds, or errNoSession.
func openSession() (sessionState, error) {
	conn, err := dialSession()
	if err != nil {
		return sessionState{}, err
	}
	_ = conn.Close()
	return readSessionState()
}

// endSession asks the process that has the tunnel to close it, and waits until it has.
func endSession(wait time.Duration) error {
	conn, err := dialSession()
	if err != nil {
		return err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(wait))
	if _, err := conn.Write([]byte("disconnect\n")); err != nil {
		return err
	}
	// The connection ends with the tunnel, also when that process is killed.
	if _, err := io.Copy(io.Discard, conn); errors.Is(err, os.ErrDeadlineExceeded) {
		return errors.New("the tunnel is still open. Press Ctrl-C where `iogrid vpn connect` runs")
	}
	return nil
}
