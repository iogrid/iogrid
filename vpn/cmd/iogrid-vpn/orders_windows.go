package main

import (
	"slices"

	"github.com/iogrid/iogrid/vpn/computer"
)

func init() {
	// FORGET=1 in the command of the installer comes as "--forget=1", and as "--forget=" without it.
	orders["leave"] = func(args []string) error { return computer.Leave(slices.Contains(args, "--forget=1")) }
}
