package main

import (
	"context"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/iogrid/iogrid/vpn/computer"
	"github.com/iogrid/iogrid/vpn/earn"
	"github.com/iogrid/iogrid/vpn/grow"
	"golang.org/x/sys/unix"
)

func init() {
	orders["parts"] = func(args []string) error {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		return parts(ctx, thisMac(), os.Geteuid() == 0, args, os.Stdin, os.Stdout, os.Stderr)
	}
}

func thisMac() *grow.Mac {
	return &grow.Mac{
		Root: "/", Own: version, Daemon: earn.Daemon{Socket: earn.Socket}, Whole: computer.NewWhole(version, grow.Folder), Looks: looks,
		Open: earn.Open, Run: grow.Order, Removes: computer.Removal(), Pause: 500 * time.Millisecond, Starts: time.Minute,
	}
}

func looks() grow.Looks {
	var is grow.Looks
	chip, err := unix.SysctlUint32("hw.optional.arm64")
	is.IsApple = err == nil && chip == 1
	if bytes, err := unix.SysctlUint64("hw.memsize"); err == nil {
		is.MemoryGB = (bytes + 1<<30 - 1) >> 30
	}
	system, _ := unix.Sysctl("kern.osproductversion")
	first, _, _ := strings.Cut(system, ".")
	is.MacOS, _ = strconv.Atoi(first)
	return is
}
