package computer

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.zx2c4.com/wireguard/tun"
	"golang.zx2c4.com/wireguard/windows/tunnel/winipcfg"
)

const adapter = "ioGrid VPN"

// The ranks of the card, for which Windows says metric: the lowest is first, also for names.
const firstOfAll, lastOfAll = 0, 9999

// The address of nobody (RFC 7600).
var nobody = netip.AddrFrom4([4]byte{192, 0, 0, 8})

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
	ours := winipcfg.LUID(c.LUID())
	row, err := known(ours)
	if err == nil {
		row.DadTransmits = 0 // nobody else can have its address, and Windows would wait for an answer
		row.NLMTU = mtu
		err = row.Set()
	}
	if err == nil {
		err = idle(ours)
	}
	if err != nil {
		return nil, errors.Join(fmt.Errorf("the card of the tunnel: %w", err), c.Close())
	}
	return c, nil
}

// idle leaves the card with the address of nobody, and as the last of all. Without an address Windows gives it one of
// 169.254 after some seconds. And as the first it would get what programs send to everybody: who looks for a printer or a
// television would find none while the VPN is off.
func idle(ours winipcfg.LUID) error {
	_ = rank(ours, windows.AF_INET6, lastOfAll) // nothing of IPv6 goes into the tunnel, and a computer may have none
	return errors.Join(rank(ours, windows.AF_INET, lastOfAll), address(ours, nobody))
}

func rank(ours winipcfg.LUID, family winipcfg.AddressFamily, metric uint32) error {
	row, err := ours.IPInterface(family)
	if err != nil || !row.UseAutomaticMetric && row.Metric == metric {
		return err
	}
	row.UseAutomaticMetric, row.Metric = false, metric
	return row.Set()
}

// settle waits until Windows has given back every packet that came in through the tunnel. Else the driver (Wintun 0.14.1, the
// newest that is signed) can write into memory that has gone with the card, and the whole computer stops. It counts a packet
// after that moment. One that it had no room for is never counted: so a while without any movement is enough too. False is
// when not all came back.
func settle(ours winipcfg.LUID, in uint64) bool {
	// Windows also keeps what a program has not read yet, for up to two seconds, or until its connection ends. That has to be
	// before the address goes: afterwards Windows refuses it (317). Measured.
	all, _ := addresses(ours)
	hangUp(all)
	_ = ours.FlushIPAddresses(windows.AF_INET)
	var last uint64
	for moved := time.Now(); time.Since(moved) < 2*time.Second; time.Sleep(10 * time.Millisecond) {
		row, err := ours.Interface()
		if err != nil {
			return false // the card has gone already
		}
		back := row.InUcastPkts + row.InErrors + row.InDiscards
		if back >= in {
			return true
		}
		if back != last {
			moved, last = time.Now(), back
		}
	}
	return false
}

var (
	iphlpapi    = windows.NewLazySystemDLL("iphlpapi.dll")
	getTCPTable = iphlpapi.NewProc("GetTcpTable")
	setTCPEntry = iphlpapi.NewProc("SetTcpEntry")
)

// hangUp ends every TCP connection from these addresses. Its program hears of it at once.
func hangUp(own []netip.Addr) {
	type row struct{ state, local, localPort, remote, remotePort uint32 } // MIB_TCPROW
	const end = 12                                                        // MIB_TCP_STATE_DELETE_TCB
	var table []uint32
	for size := uint32(1 << 14); ; {
		table = make([]uint32, size/4+1)
		code, _, _ := getTCPTable.Call(uintptr(unsafe.Pointer(&table[0])), uintptr(unsafe.Pointer(&size)), 0)
		if code == 0 {
			break
		}
		if windows.Errno(code) != windows.ERROR_INSUFFICIENT_BUFFER {
			return
		}
	}
	for _, c := range unsafe.Slice((*row)(unsafe.Pointer(&table[1])), table[0]) {
		var ip [4]byte
		binary.NativeEndian.PutUint32(ip[:], c.local)
		if slices.Contains(own, netip.AddrFrom4(ip)) {
			c.state = end
			_, _, _ = setTCPEntry.Call(uintptr(unsafe.Pointer(&c)))
		}
	}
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

// address gives the card this address alone. The one before goes after it, so that the card is never without.
func address(luid winipcfg.LUID, own netip.Addr) error {
	table, err := winipcfg.GetUnicastIPAddressTable(windows.AF_INET)
	if err != nil {
		return err
	}
	table = slices.DeleteFunc(table, func(a winipcfg.MibUnicastIPAddressRow) bool { return a.InterfaceLUID != luid })
	if !slices.ContainsFunc(table, func(a winipcfg.MibUnicastIPAddressRow) bool { return a.Address.Addr() == own }) {
		if err := luid.AddIPAddress(netip.PrefixFrom(own, 32)); err != nil {
			return fmt.Errorf("the address of the tunnel: %w", err)
		}
	}
	for i := range table {
		before := table[i].Address.Addr()
		if before == own {
			continue
		}
		// One that Windows gave it by itself (169.254) goes with the first of ours, and Windows then says all kinds of things
		// about it. So look.
		if no := table[i].Delete(); no != nil && !goes(luid, before) {
			err = errors.Join(err, fmt.Errorf("the address before: %w", no))
		}
	}
	return err
}

func goes(luid winipcfg.LUID, before netip.Addr) bool {
	for range 20 {
		if all, err := addresses(luid); err == nil && !slices.Contains(all, before) {
			return true
		}
		time.Sleep(50 * time.Millisecond)
	}
	return false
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
