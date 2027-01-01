package app

import (
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/iogrid/iogrid/vpn/computer"
)

// TestInABrowser walks through the panel in a real browser, with the keys alone too, and lets a hostile website try what
// it can. It needs Node, and PANEL_WALK = a folder with playwright, @axe-core/playwright and a copy of walk.mjs.
// The pictures of every state come to lie in the folder "pictures" there.
func TestInABrowser(t *testing.T) {
	folder := os.Getenv("PANEL_WALK")
	if folder == "" {
		t.Skip("PANEL_WALK is not set")
	}
	s := &service{status: computer.Status{State: computer.Off}}
	d := newDoor(Panel(s.computer()))
	address, err := d.address()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.server.Close() })
	c := exec.Command("node", "walk.mjs", address)
	c.Dir, c.Stdout, c.Stderr = folder, os.Stdout, os.Stderr
	if err := c.Run(); err != nil {
		t.Error(err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if i := slices.IndexFunc(s.lines, func(l string) bool { return strings.Contains(l, "hostile") }); i >= 0 {
		t.Error("a website has given an order: ", s.lines[i])
	}
	if !slices.Contains(s.lines, `{"do":"off"}`) {
		t.Error("the page itself has not reached the service, so this has proved nothing")
	}
}
