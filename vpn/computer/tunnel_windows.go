package computer

import (
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"time"

	"golang.org/x/sys/windows"
	"golang.zx2c4.com/wireguard/tun"
	"golang.zx2c4.com/wireguard/windows/tunnel/winipcfg"
)

const adapter = "ioGrid VPN"

// The card has the same number for ever: Windows keeps what it knows about a network by it, and would otherwise begin a
// new one each time.
var adapterID = windows.GUID{Data1: 0x5f6b1f0a, Data2: 0x2f0c, Data3: 0x4d5e, Data4: [8]byte{0x9a, 0x61, 0x3b, 0x0e, 0x4c, 0x77, 0x12, 0x01}}

func init() { tun.WintunTunnelType = "ioGrid" }

// newCard makes the card of the tunnel. Windows takes it away when this program ends, however it ends.
func newCard() (*tun.NativeTun, error) {
	t, err := tun.CreateTUNWithRequestedGUID(adapter, &adapterID, mtu)
	if err != nil {
		return nil, err
	}
	c := t.(*tun.NativeTun)
	row, err := known(winipcfg.LUID(c.LUID()))
	if err == nil {
		row.DadTransmits = 0 // nobody else can have its address, and Windows would wait for an answer
		row.NLMTU = mtu
		row.UseAutomaticMetric, row.Metric = false, 0 // the first card of all, also for names
		err = row.Set()
	}
	if err != nil {
		return nil, errors.Join(fmt.Errorf("the card of the tunnel: %w", err), c.Close())
	}
	return c, nil
}

// known is what Windows knows about the card. That comes a moment after the card itself.
func known(luid winipcfg.LUID) (*winipcfg.MibIPInterfaceRow, error) {
	until := time.Now().Add(15 * time.Second)
	for {
		row, err := luid.IPInterface(windows.AF_INET)
		if err == nil || !errors.Is(err, windows.ERROR_NOT_FOUND) || time.Now().After(until) {
			return row, err
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// address gives the card this address. The one before goes after it, so that the card is never without.
func address(luid winipcfg.LUID, own netip.Addr) error {
	all, err := addresses(luid)
	if err != nil {
		return err
	}
	if !slices.Contains(all, own) {
		if err := luid.AddIPAddress(netip.PrefixFrom(own, 32)); err != nil {
			return fmt.Errorf("the address of the tunnel: %w", err)
		}
	}
	for _, a := range all {
		if a != own {
			err = errors.Join(err, luid.DeleteIPAddress(netip.PrefixFrom(a, 32)))
		}
	}
	return err
}

func addresses(luid winipcfg.LUID) (all []netip.Addr, err error) {
	table, err := winipcfg.GetUnicastIPAddressTable(windows.AF_INET)
	for i := range table {
		if table[i].InterfaceLUID == luid {
			all = append(all, table[i].Address.Addr())
		}
	}
	return all, err
}
