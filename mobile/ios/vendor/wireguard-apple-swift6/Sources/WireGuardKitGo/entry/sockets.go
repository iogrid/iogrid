//go:build !darwin

package entry

import "golang.zx2c4.com/wireguard/conn"

// Sockets are the ones of the phone that are open now. The app for Android has to ask for each of them that it may pass
// beside the VPN; the iPhone does that by itself and has nothing of this file.
func (d *Device) Sockets() []int {
	d.mu.Lock()
	defer d.mu.Unlock()
	// With an entry in between, no socket is open for the exit.
	way := d.net.direct
	if d.entry != nil {
		way = d.inTo.Bind
	}
	open, is := way.(conn.PeekLookAtSocketFd)
	if !is {
		return nil
	}
	var all []int
	for _, look := range []func() (int, error){open.PeekLookAtSocketFd4, open.PeekLookAtSocketFd6} {
		if fd, is := number(look); is {
			all = append(all, fd)
		}
	}
	return all
}

// A phone without IPv6 has only one of the two sockets, and wireguard-go falls over the one that is missing.
func number(look func() (int, error)) (fd int, is bool) {
	defer func() {
		if recover() != nil {
			is = false
		}
	}()
	fd, err := look()
	return fd, err == nil
}
