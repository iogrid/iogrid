package app

import (
	"errors"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/iogrid/iogrid/vpn/computer"
)

var coCreateInstance = windows.NewLazySystemDLL("ole32.dll").NewProc("CoCreateInstance")

// Windows' list of the networks, from netlistmgr.h: the object, and what it can do.
var (
	networks       = windows.GUID{Data1: 0xDCB00C01, Data2: 0x570F, Data3: 0x4A9B, Data4: [8]byte{0x8D, 0x69, 0x19, 0x9F, 0xDB, 0xA5, 0x72, 0x3B}}
	networkManager = windows.GUID{Data1: 0xDCB00000, Data2: 0x570F, Data3: 0x4A9B, Data4: [8]byte{0x8D, 0x69, 0x19, 0x9F, 0xDB, 0xA5, 0x72, 0x3B}}
)

// isClosed: Windows calls this network public, and there the service closes the printers and disks while the VPN is on
// (rulesOf in vpn/computer/firewall_windows.go).
func isClosed() bool {
	card, _, err := computer.Beside()
	if err != nil {
		return false
	}
	isPublic, err := calledPublic(card)
	return err == nil && isPublic
}

// calledPublic asks for the network at this card. It is an error when Windows does not know it yet.
func calledPublic(card windows.GUID) (bool, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	const wasSo = syscall.Errno(1) // S_FALSE
	if err := windows.CoInitializeEx(0, windows.COINIT_MULTITHREADED); err == nil || errors.Is(err, wasSo) {
		defer windows.CoUninitialize()
	}
	const anywhere = 23 // CLSCTX_ALL
	var all *com
	if r, _, _ := coCreateInstance.Call(uintptr(unsafe.Pointer(&networks)), 0, anywhere, uintptr(unsafe.Pointer(&networkManager)), uintptr(unsafe.Pointer(&all))); r != 0 {
		return false, syscall.Errno(uint32(r))
	}
	defer all.release()
	connections, err := all.get(9) // GetNetworkConnections
	if err != nil {
		return false, err
	}
	defer connections.release()
	for {
		var one *com
		var n uint32
		if err := connections.call(8, 1, uintptr(unsafe.Pointer(&one)), uintptr(unsafe.Pointer(&n))); err != nil { // Next
			return false, err
		}
		if n == 0 {
			return false, errors.New("no network is known at this card")
		}
		isPublic, isThis, err := networkOf(one, card)
		one.release()
		if err != nil || isThis {
			return isPublic, err
		}
	}
}

func networkOf(connection *com, card windows.GUID) (isPublic, isThis bool, err error) {
	var at windows.GUID
	if err := connection.call(12, uintptr(unsafe.Pointer(&at))); err != nil || at != card { // GetAdapterId
		return false, false, err
	}
	network, err := connection.get(7) // GetNetwork
	if err != nil {
		return false, false, err
	}
	defer network.release()
	const public = 0 // NLM_NETWORK_CATEGORY_PUBLIC
	category := int32(-1)
	err = network.call(18, uintptr(unsafe.Pointer(&category))) // GetCategory
	return category == public, true, err
}

// openSettings shows Windows' own page for this network. What the network is called there, only the person changes.
func openSettings() error {
	_, isWiFi, err := computer.Beside()
	if err != nil {
		return err
	}
	if isWiFi {
		return execute("ms-settings:network-wifi")
	}
	return execute("ms-settings:network-ethernet")
}
