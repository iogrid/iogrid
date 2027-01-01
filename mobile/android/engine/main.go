// Package main is the engine of the app for Android, as a C library behind jni.c: the WireGuard of the iPhone app, with the
// same way through two countries, the same disguise and the same second key.
package main

// #cgo LDFLAGS: -llog
// #include <stdlib.h>
// #include <android/log.h>
// static void say(const char *text) { __android_log_write(ANDROID_LOG_WARN, "ioGrid", text); }
import "C"

import (
	"fmt"
	"sync"
	"unsafe"

	"golang.org/x/sys/unix"
	"golang.zx2c4.com/wireguard/apple/entry"
	"golang.zx2c4.com/wireguard/device"
	"golang.zx2c4.com/wireguard/tun"

	"github.com/iogrid/iogrid/mobile/android/engine/inner"
)

var (
	mu      sync.Mutex
	last    C.int
	devices = map[C.int]*engine{}
)

type engine struct {
	*entry.Device
	card *inner.Card
}

func find(number C.int) *engine {
	mu.Lock()
	defer mu.Unlock()
	return devices[number]
}

func say(format string, args ...any) {
	text := C.CString(fmt.Sprintf(format, args...))
	defer C.free(unsafe.Pointer(text))
	C.say(text)
}

// iogridStart begins with nobody at the other end. The descriptor belongs to the engine from now on, also when it fails.
//
//export iogridStart
func iogridStart(descriptor C.int) C.int {
	if err := unix.SetNonblock(int(descriptor), true); err != nil {
		_ = unix.Close(int(descriptor))
		return -1
	}
	tunnel, _, err := tun.CreateUnmonitoredTUNFromFD(int(descriptor))
	if err != nil {
		// Go has the descriptor by now and closes it. A second time it could be that of somebody else.
		say("the tunnel: %v", err)
		return -1
	}
	card := &inner.Card{Device: tunnel}
	d := entry.NewDevice(card, &device.Logger{Verbosef: device.DiscardLogf, Errorf: say})
	if err := d.Up(); err != nil {
		say("the start: %v", err)
		d.Close()
		return -1
	}
	mu.Lock()
	defer mu.Unlock()
	last++
	devices[last] = &engine{d, card}
	return last
}

// iogridPrepare opens the sockets of a way and names nobody yet. It writes them down for the app, which asks Android to
// let them past the VPN, and returns how many there are; less than 0: it did not work.
//
//export iogridPrepare
func iogridPrepare(number C.int, settings *C.char, sockets *C.int, room C.int) C.int {
	d := find(number)
	if d == nil {
		return -1
	}
	if err := d.IpcSet(inner.Quiet(d.card.Take(C.GoString(settings)))); err != nil {
		say("nobody: %v", err)
		return -1
	}
	// With none to let past the VPN, WireGuard would speak into its own tunnel.
	all := d.Sockets()
	if len(all) == 0 || len(all) > int(room) {
		return -1
	}
	for i, fd := range all {
		unsafe.Slice(sockets, room)[i] = C.int(fd)
	}
	return C.int(len(all))
}

// iogridSet names the computers. After it WireGuard speaks.
//
//export iogridSet
func iogridSet(number C.int, settings *C.char) C.int {
	d := find(number)
	if d == nil {
		return -1
	}
	if err := d.IpcSet(d.card.Take(C.GoString(settings))); err != nil {
		say("the settings: %v", err)
		return -1
	}
	return 0
}

// iogridMoved: the phone has another network. Its sockets belong to none, so they go on; one word tells the other end where
// the phone is now.
//
//export iogridMoved
func iogridMoved(number C.int) {
	if d := find(number); d != nil {
		d.SendKeepalivesToPeersWithCurrentKeypair()
	}
}

// iogridCounters: what has come and gone, and when the other side last proved who it is. The caller frees it.
//
//export iogridCounters
func iogridCounters(number C.int) *C.char {
	d := find(number)
	if d == nil {
		return nil
	}
	report, err := d.IpcGet()
	if err != nil {
		return nil
	}
	return C.CString(inner.Counters(report))
}

//export iogridStop
func iogridStop(number C.int) {
	mu.Lock()
	d := devices[number]
	delete(devices, number)
	mu.Unlock()
	if d != nil {
		d.Close()
	}
}

// The keys: each answer is a text that the caller frees, or NULL.

//export iogridNewKey
func iogridNewKey() *C.char { return answer(inner.NewKey()) }

//export iogridPublicKey
func iogridPublicKey(private *C.char) *C.char { return answer(inner.PublicKey(C.GoString(private))) }

//export iogridQuestion
func iogridQuestion() *C.char {
	seed, public, err := inner.Question()
	return answer(seed+" "+public, err)
}

//export iogridSecondKey
func iogridSecondKey(seed, sealed, theirs, mine *C.char) *C.char {
	return answer(inner.SecondKey(C.GoString(seed), C.GoString(sealed), C.GoString(theirs), C.GoString(mine)))
}

func answer(text string, err error) *C.char {
	if err != nil {
		return nil
	}
	return C.CString(text)
}

func main() {}
