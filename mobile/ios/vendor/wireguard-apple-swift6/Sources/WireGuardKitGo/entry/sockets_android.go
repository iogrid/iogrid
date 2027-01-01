package entry

import "golang.zx2c4.com/wireguard/conn"

// Sockets are the ones of the phone that are open now. The app for Android has to ask for each of them that it may pass
// beside the VPN; the iPhone does that by itself and has nothing of this file.
func (d *Device) Sockets() []int {
	d.mu.Lock()
	defer d.mu.Unlock()
	ways := []conn.Bind{d.net.direct}
	if d.entry != nil {
		ways = append(ways, d.inTo.Bind)
	}
	var all []int
	for _, way := range ways {
		std, is := way.(*conn.StdNetBind)
		if !is {
			continue
		}
		if fd, err := std.PeekLookAtSocketFd4(); err == nil {
			all = append(all, fd)
		}
		if fd, err := std.PeekLookAtSocketFd6(); err == nil {
			all = append(all, fd)
		}
	}
	return all
}
