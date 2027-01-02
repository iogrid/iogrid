# What comes from others

Their licences are in [`licenses/`](./licenses/). Whoever gives the program to people gives them this page and that folder too.

**On Windows, `wintun.dll` 0.14.1** from [wintun.net](https://www.wintun.net): the driver of the tunnel's card, made and signed by
WireGuard LLC. It is no open source in this form. Its licence (`licenses/wintun-dll.txt`) lets others pass the file on beside a program
that uses it only by the calls of its `wintun.h`, as WireGuard's own Go code does here, and only unchanged. So `install` takes only the
two files that it knows by their checksum (x64 and arm64).

| In the program | Licence |
|---|---|
| [wireguard-go](https://git.zx2c4.com/wireguard-go) | MIT |
| [gvisor](https://github.com/google/gvisor), with [btree](https://github.com/google/btree) | Apache-2.0 |
| [coder/websocket](https://github.com/coder/websocket) | ISC |
| Go and `golang.org/x/crypto`, `net`, `sync`, `sys`, `time` | BSD-3-Clause |
| only on Linux: [godbus/dbus](https://github.com/godbus/dbus), who sits at the screen, and the sign beside the clock | BSD-2-Clause |
| only on Linux: [google/nftables](https://github.com/google/nftables), the firewall | Apache-2.0 |
| only on Linux: [mdlayher/netlink](https://github.com/mdlayher/netlink) and [socket](https://github.com/mdlayher/socket) | MIT |
| only on Linux: [vishvananda/netlink](https://github.com/vishvananda/netlink) and [netns](https://github.com/vishvananda/netns), cards and routes | Apache-2.0 |
| only on Linux: the land on the globe (`app/panel/land.bin`), made from the land 1:110m of [Natural Earth](https://www.naturalearthdata.com) | Public domain |
| only on Windows: [wireguard-windows](https://git.zx2c4.com/wireguard-windows), addresses and routes | MIT |
| only on Windows: [wintun-go](https://git.zx2c4.com/wintun-go) | MIT |
| only on Windows: [tailscale/wf](https://github.com/tailscale/wf), the filters, with [netipx](https://github.com/go4org/netipx) | BSD-3-Clause |
| only on Windows: the loader of [go-webview2](https://github.com/wailsapp/go-webview2), for the window of the switch | ISC, parts of it MIT |
| only on Windows: `computer/zone.tab`, where the time zones are, from the [tz database](https://www.iana.org/time-zones) | public domain |

The versions are in `go.mod`. The icon (`app/panel/icon.png`) is our own, with the same land on it.
