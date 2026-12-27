package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// behind starts a program that is a server, and returns when it is healthy: the way to it. Its arguments have
// {port} or {socket} where it listens; {socket} is a file in the scratch folder, so that nothing has a port.
func (o options) behind(ctx context.Context, number int, failed chan<- error) (*http.Client, error) {
	var port string
	network, address := "unix", filepath.Join(o.scratch, fmt.Sprintf("engine-%d.sock", number))
	if !strings.Contains(strings.Join(o.engine, " "), "{socket}") {
		var err error
		if port, err = freePort(); err != nil {
			return nil, err
		}
		network, address = "tcp", "127.0.0.1:"+port
	}
	args := make([]string, len(o.engine))
	for i, a := range o.engine {
		args[i] = strings.NewReplacer("{port}", port, "{socket}", address).Replace(a)
	}
	cmd := command(ctx, args[0], args[1:]...)
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	ended := make(chan error, 1)
	go func() {
		err := fmt.Errorf("%s has ended: %w", filepath.Base(args[0]), errors.Join(cmd.Wait(), ctx.Err()))
		ended <- err
		failed <- err
	}()
	server := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, address)
	}}}
	return server, healthy(ctx, server, ended)
}

// command is a program that ends with this one. What it prints is thrown away.
func command(ctx context.Context, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = 3 * time.Second
	return cmd
}

func freePort() (string, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	defer func() { _ = l.Close() }()
	return strconv.Itoa(l.Addr().(*net.TCPAddr).Port), nil
}

// healthy waits until the model is loaded, which takes a while from a slow disk.
func healthy(ctx context.Context, server *http.Client, ended <-chan error) error {
	for {
		if resp, err := server.Get("http://engine/health"); err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return nil
			}
		}
		select {
		case err := <-ended:
			return err
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
}
