// Package main is the same end for the packet tunnel of the iPhone app, as a C library:
//
//	go build -buildmode=c-archive ./iphone
//
// The app gives it the descriptor of the tunnel's device, tells it when the phone has changed its network, and asks how
// it is. Everything is JSON, so that a new field needs no new function.
package main

// #include <stdlib.h>
import "C"

import (
	"crypto/subtle"
	"encoding/json"
	"os"
	"sync"
	"syscall"
	"unsafe"

	"golang.zx2c4.com/wireguard/tun"

	"github.com/iogrid/iogrid/vpn/way"
)

type settings struct {
	Server     string `json:"server"`
	Credential string `json:"credential"`
	Key        []byte `json:"key"`
	Home       string `json:"home"`
	// Homes are the keys that the app has kept, by the id of the home.
	Homes map[string][]byte `json:"homes"`
}

type running struct {
	tunnel *way.Tunnel
	mu     sync.Mutex
	homes  map[string][]byte
}

var (
	mu      sync.Mutex
	last    C.int
	tunnels = map[C.int]*running{}
)

// iogridVPNStart begins a tunnel and returns its number, or less than 0: -1 the settings, -2 the device, -3 WireGuard.
// The descriptor stays the caller's.
//
//export iogridVPNStart
func iogridVPNStart(text *C.char, descriptor C.int) C.int {
	var s settings
	if json.Unmarshal([]byte(C.GoString(text)), &s) != nil || len(s.Key) != 32 || s.Server == "" || s.Credential == "" {
		return -1
	}
	own, err := syscall.Dup(int(descriptor))
	if err != nil {
		return -2
	}
	if err := syscall.SetNonblock(own, true); err != nil {
		_ = syscall.Close(own)
		return -2
	}
	file := os.NewFile(uintptr(own), "/dev/tun")
	device, err := tun.CreateTUNFromFile(file, 0)
	if err != nil {
		_ = file.Close()
		return -2
	}
	r := &running{homes: s.Homes}
	if r.homes == nil {
		r.homes = map[string][]byte{}
	}
	if r.tunnel, err = way.Start(way.Config{Server: s.Server, Credential: s.Credential, Key: [32]byte(s.Key), HomeID: s.Home, Knows: r.knows}, device); err != nil {
		_ = device.Close()
		return -3
	}
	mu.Lock()
	defer mu.Unlock()
	last++
	tunnels[last] = r
	return last
}

func (r *running) knows(home string, key []byte) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if known, ok := r.homes[home]; ok {
		return subtle.ConstantTimeCompare(known, key) == 1
	}
	r.homes[home] = key
	return true
}

func find(number C.int) *running {
	mu.Lock()
	defer mu.Unlock()
	return tunnels[number]
}

// iogridVPNMoved: the phone is in another network now.
//
//export iogridVPNMoved
func iogridVPNMoved(number C.int) {
	if r := find(number); r != nil {
		r.tunnel.Moved()
	}
}

// iogridVPNStatus answers with the state, the bytes and the homes' keys, which the app keeps for the next time. The caller
// frees it. NULL: there is no such tunnel.
//
//export iogridVPNStatus
func iogridVPNStatus(number C.int) *C.char {
	r := find(number)
	if r == nil {
		return nil
	}
	received, sent := r.tunnel.Counts()
	r.mu.Lock()
	defer r.mu.Unlock()
	b, err := json.Marshal(struct {
		way.Status
		Received int64             `json:"received"`
		Sent     int64             `json:"sent"`
		Homes    map[string][]byte `json:"homes"`
	}{r.tunnel.Status(), received, sent, r.homes})
	if err != nil {
		return nil
	}
	return C.CString(string(b))
}

// iogridVPNStop ends a tunnel.
//
//export iogridVPNStop
func iogridVPNStop(number C.int) {
	mu.Lock()
	r := tunnels[number]
	delete(tunnels, number)
	mu.Unlock()
	if r != nil {
		r.tunnel.Close()
	}
}

// iogridVPNFree gives back what iogridVPNStatus has answered.
//
//export iogridVPNFree
func iogridVPNFree(text *C.char) { C.free(unsafe.Pointer(text)) }

func main() {}
