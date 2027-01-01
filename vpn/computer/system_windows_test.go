package computer

import (
	"net/netip"
	"os"
	"slices"
	"testing"
	"time"

	"golang.org/x/sys/windows"
	"golang.zx2c4.com/wireguard/windows/tunnel/winipcfg"
)

// These tests change the network of the computer. vpn/test/on-windows.ps1 runs them on one that is thrown away afterwards.
func onWindows(t *testing.T) {
	if os.Getenv("ON_A_WINDOWS_TO_THROW_AWAY") == "" {
		t.Skip("it changes the network of this computer")
	}
}

// addressesOf are those of the card with this name; nil when there is no such card.
func addressesOf(t *testing.T, name string) []netip.Addr {
	t.Helper()
	all, err := winipcfg.GetAdaptersAddresses(windows.AF_UNSPEC, winipcfg.GAAFlagDefault)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range all {
		if a.FriendlyName() != name {
			continue
		}
		found := []netip.Addr{}
		for u := a.FirstUnicastAddress; u != nil; u = u.Next {
			if ip, ok := netip.AddrFromSlice(u.Address.IP()); ok {
				found = append(found, ip.Unmap())
			}
		}
		return found
	}
	return nil
}

// Two tunnels stand side by side while the next one takes over, and the exits may give both the same address.
func TestOnWindowsTwoCards(t *testing.T) {
	onWindows(t)
	own := netip.MustParseAddr("10.66.0.9")
	for turn := 1; turn <= 2; turn++ {
		began := time.Now()
		c, err := newCard(turn)
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			c.Close()
			if left := addressesOf(t, adapters[turn%2].name); left != nil {
				t.Errorf("card %d is left: %v", turn, left)
			}
		}()
		if err := prepare(winipcfg.LUID(c.LUID()), own, turn); err != nil {
			t.Errorf("card %d: %v", turn, err)
		}
		a := addressesOf(t, adapters[turn%2].name)
		t.Logf("card %d stands after %v: %v", turn, time.Since(began).Round(time.Millisecond), a)
		if !slices.Contains(a, own) || !slices.Contains(a, own6(turn)) {
			t.Errorf("card %d has %v", turn, a)
		}
		if turn == 2 && !slices.Contains(addressesOf(t, adapters[1].name), own) {
			t.Error("the first one has lost its address")
		}
	}
}
