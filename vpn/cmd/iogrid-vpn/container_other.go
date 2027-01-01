//go:build !linux

package main

import (
	"context"
	"errors"
	"log"

	"github.com/iogrid/iogrid/vpn/computer"
)

func engine(_ context.Context, server, folder string, l *log.Logger) (*computer.Engine, error) {
	return computer.New(server, folder, version, l)
}

func container(context.Context, []string) error { return errors.New("containers are for Linux") }
