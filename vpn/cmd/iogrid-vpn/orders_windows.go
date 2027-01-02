package main

import (
	"slices"

	"github.com/iogrid/iogrid/vpn/computer"
)

func init() {
	// The box "also forget the number" in the dialog comes as "--forget=1", and as "--forget=" when it is empty.
	orders["leave"] = func(args []string) error { return computer.Leave(slices.Contains(args, "--forget=1")) }
}
