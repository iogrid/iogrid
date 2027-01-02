# The VPN alone, for a Mac

A small package beside the big one (`..`): the program `iogrid-vpn` with its service, and the app with the sign at the top of
the screen ([`../statusbar`](../statusbar/README.md)). People download the package itself, `iogrid-vpn.pkg`. `iogridd` is not
part of it, so such a Mac does nothing for others.

| File | What it is |
|---|---|
| `Makefile` | makes the program of both kinds of Mac one file, then the package, and for each what the signing service has to know |
| `programs.sh` | builds the program of a release out of `vpn/` and leaves it for the signing service. `installer-ci.yml` runs it |
| `scripts/postinstall` | starts the service, and the sign for the person at the screen |
| `uninstall` | takes it away again, but for the number of the Mac, which the month belongs to that is paid now; `--forget` takes that too. If the network is not back it stops there and can be asked again. The menu calls it, and so does `iogrid-vpn parts remove` at its end. `vpn/computer/uninstall` is a copy for the program: change both |
| `stand-in.swift` | answers the menu as the service does, and changes nobody's connection. For trials and tests |

What is where on the Mac:

| Path | Who brings it |
|---|---|
| `/Library/PrivilegedHelperTools/io.iogrid.vpn`, `/usr/local/bin/iogrid-vpn` (a link to it), `/Library/LaunchDaemons/io.iogrid.vpn.plist` | `iogrid-vpn install` |
| `/Library/Application Support/iogrid-vpn/uninstall` | the package, and the program when it is a new version |
| `/Library/Application Support/iogrid-vpn/state.json`, for the system alone | the service. When the VPN is taken away, only the number stays in it: no key, and no code of a month |
| `/Library/Application Support/iogrid-vpn/update/`, for the system alone | the service, while it takes a new version |
| `/Library/Application Support/iogrid-vpn/earn/`, for the system alone | `iogrid-vpn parts add`, while it brings the whole ioGrid |
| `/Applications/iogridd.app`, `~/Library/LaunchAgents/io.iogrid.statusbar.plist` | the package, and the big one the same |

Both packages can be there, in any order. The app is the same file by file, and macOS keeps the newer one. Whichever goes
first leaves the app and its sign to the other: `uninstall` looks for the service of `iogridd`, and `iogridd uninstall`
(`daemon/crates/platform-mac/src/service.rs`) for that of the VPN. An `iogridd` up to 0.1.21 does not know that yet and takes
the app along; the VPN goes on then, and its package brings the sign back.

`installer/test/vpn-package.sh` tries all of that on a Mac that is thrown away afterwards.

From 0.1.24 on the service fetches new versions by itself
([ADR 0035](../../../docs/adr/0035-the-vpn-takes-its-next-version-itself.md), and [the release, step 8](../../README.md#release)). It takes
the program and the app out of `iogrid-vpn.pkg` without the installer, so `scripts/postinstall` does not run then and macOS goes on naming the version
of the package that a person has opened last. Whoever has 0.1.23 or an older one opens the next package once, and a new package over
the old one always works.
