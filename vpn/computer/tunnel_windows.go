package computer

import (
	"errors"
	"fmt"
	"net/netip"
	"time"

	"golang.org/x/sys/windows"
	"golang.zx2c4.com/wireguard/tun"
	"golang.zx2c4.com/wireguard/windows/tunnel/winipcfg"
)

// The two cards, one for every second tunnel. Each has the same number for ever: Windows keeps what it knows about a
// network by it, and would otherwise begin a new one each time.
var adapters = [2]struct {
	name string
	id   windows.GUID
}{
	{"ioGrid VPN 2", windows.GUID{Data1: 0x5f6b1f0a, Data2: 0x2f0c, Data3: 0x4d5e, Data4: [8]byte{0x9a, 0x61, 0x3b, 0x0e, 0x4c, 0x77, 0x12, 0x02}}},
	{"ioGrid VPN", windows.GUID{Data1: 0x5f6b1f0a, Data2: 0x2f0c, Data3: 0x4d5e, Data4: [8]byte{0x9a, 0x61, 0x3b, 0x0e, 0x4c, 0x77, 0x12, 0x01}}},
}

func init() { tun.WintunTunnelType = "ioGrid" }

// newCard makes the card of a tunnel. Windows takes it away when this program ends, however it ends.
func newCard(turn int) (*tun.NativeTun, error) {
	its := &adapters[turn%2]
	t, err := tun.CreateTUNWithRequestedGUID(its.name, &its.id, mtu)
	if err != nil {
		return nil, err
	}
	return t.(*tun.NativeTun), nil
}

// own6 is the tunnel's IPv6 address. Nobody else has it, and it is no address of the internet.
func own6(turn int) netip.Addr {
	return netip.MustParseAddr(fmt.Sprintf("fd69:6f67:7269:6400::%d", 2+turn%2))
}

// prepare gives the card its addresses. No route leads to it yet.
func prepare(luid winipcfg.LUID, own netip.Addr, turn int) error {
	for _, a := range []netip.Addr{own, own6(turn)} {
		family := winipcfg.AddressFamily(windows.AF_INET)
		if a.Is6() {
			family = windows.AF_INET6
		}
		row, err := its(luid, family)
		if errors.Is(err, windows.ERROR_NOT_FOUND) && a.Is6() {
			continue // this computer has no IPv6 at all
		}
		if err != nil {
			return fmt.Errorf("the card of the tunnel: %w", err)
		}
		row.RouterDiscoveryBehavior = winipcfg.RouterDiscoveryDisabled
		row.ManagedAddressConfigurationSupported, row.OtherStatefulConfigurationSupported = false, false
		row.DadTransmits = 0 // nobody else can have the address, and it would wait a second for it
		row.NLMTU = mtu
		row.UseAutomaticMetric, row.Metric = false, 0
		if err := row.Set(); err != nil {
			return fmt.Errorf("the card of the tunnel: %w", err)
		}
		if err := luid.SetIPAddressesForFamily(family, []netip.Prefix{netip.PrefixFrom(a, a.BitLen())}); err != nil {
			return fmt.Errorf("the address of the tunnel: %w", err)
		}
	}
	return nil
}

// its is what Windows knows about the card. That comes a moment after the card itself.
func its(luid winipcfg.LUID, family winipcfg.AddressFamily) (*winipcfg.MibIPInterfaceRow, error) {
	until := time.Now().Add(15 * time.Second)
	if family == windows.AF_INET6 {
		until = time.Now().Add(2 * time.Second)
	}
	for {
		row, err := luid.IPInterface(family)
		if err == nil || !errors.Is(err, windows.ERROR_NOT_FOUND) || time.Now().After(until) {
			return row, err
		}
		time.Sleep(50 * time.Millisecond)
	}
}
