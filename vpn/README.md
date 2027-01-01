# The VPN of a computer

`cmd/iogrid-vpn` is one program with two uses:

| Use | Commands | What it is |
|---|---|---|
| The whole computer goes out at another one of the ioGrid network | `on`, `off`, `status`, `places`; `install`, `uninstall` | a service of the system: `computer/`, [ADR 0032](../docs/adr/0032-the-vpn-for-a-computer.md). **macOS and Windows so far** |
| Single programs go out at your own computer at home | `join`, `up` | needs no administrator and changes nothing in the system: `way/`, `inside/` |

This page is about the first one. What a menu says to the service: [vpn-computer-v1.md](../docs/contracts/vpn-computer-v1.md).

## On a Mac

```
CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -trimpath -ldflags "-X main.version=0.1.0" -o iogrid-vpn ./cmd/iogrid-vpn
sudo ./iogrid-vpn install      # a copy that only the administrator can change, and launchd keeps it running
iogrid-vpn places
iogrid-vpn on gb-london
iogrid-vpn off
# The copy of the system: in /usr/local/bin others may be able to put a file.
sudo /Library/PrivilegedHelperTools/io.iogrid.vpn uninstall   # leaves only the number of this computer; with --forget nothing
```

**A paid month belongs to the number of the computer**, in `/Library/Application Support/iogrid-vpn`. So `uninstall` keeps that file, and a new install goes on with it. Without the file it is a new computer.

| While it is on | |
|---|---|
| Connections over IPv4 | through the tunnel |
| Names | asked in the tunnel, at 1.1.1.1 and 1.0.0.1 |
| IPv6 | closed, as on the iPhone. A program hears that at once and takes IPv4 |
| Printer, router and other devices at home | as before |
| What comes in through the tunnel | only answers to what this Mac has asked. Nobody at the other end reaches what listens here |
| ioGrid's own program on this Mac | out at this Mac's own address, see below |
| A computer that goes silent | the next one in the same place takes over. Until it does, nothing leaves the Mac past the VPN |

### Nothing goes past the tunnel

The routes lead everything into it, and the firewall lets nothing public out at the network card, and no question for a name. So neither a network that sends routes of its own along (DHCP option 121) nor a program that asks for the card gets past. Two accounts may: ioGrid's (below) and the system's own (user 0), because the service is one of those. Every few seconds, and when something changes, the service reads the whole table of routes. When another VPN has a way of its own for some of the internet, ours does not say "on" but why (`no_way_beside`), and it does not touch that one's routes.

### How the internet comes back

The routes hang on the tunnel's card, and the name servers on a `scutil` that the service holds open. macOS takes both away when the service ends, in whatever way. Only the rules of the firewall would stay, and with them nobody gets out at the card: the next start takes them away before it does anything else, also when somebody has deleted the folder of the service. launchd starts the service again at once, and it goes on where it was. A restart of the Mac takes them away too. When it ends a second time within ten minutes it stays off and says so (`interrupted`).

### Why the routes are not two halves

The usual way is `0.0.0.0/1` and `128.0.0.0/1`, beside the default route. On macOS the first one breaks the tunnel itself. Its packets leave through a socket that is tied to the network card, and for such a socket the system looks for the default route by the address `0.0.0.0` alone. It finds ours and says "network is unreachable" (xnu, `bsd/net/route.c`, `node_lookup_default`; measured on macOS 15.7.7). So the routes are `1.0.0.0/8`, `2.0.0.0/7` and so on to `128.0.0.0/1`. The person's own default route is not touched.

## ioGrid's program keeps its own address

`iogridd` runs as the account `_iogrid`. Customers pay for this home's address, so what it sends must not go through the VPN of the person.

There were two ways:

| | |
|---|---|
| **Taken: a rule of the firewall (pf) for the account** | Packets of the account are sent back from the tunnel to the card, and get the card's address there. It catches everything that runs under the account, also programs that it starts, and needs no new version of `iogridd` |
| Not taken: `iogridd` ties its sockets to the card | Each place that opens a socket would have to do it, in every version that is installed. One that is forgotten goes through the VPN, and nobody notices |

The rules stand in an anchor of their own, `com.apple/iogrid-vpn`. macOS reads everything under `com.apple/`, so `/etc/pf.conf` stays as it is. When somebody has taken that line out of it, the VPN does not go on and says so (`no_way_beside`).

The answers need a second rule. They come to the tunnel's address at the network card, and macOS throws such a packet away, so that nobody in the network can look for a tunnel (xnu, `bsd/netinet/ip_input.c`, `ip_input_check_interface`). pf hands the answers it knows over by `lo0`, where they are taken. Measured on macOS 15.7.7 (arm64): the account keeps the Mac's own address while the VPN is on, 5 MB come to it, and UDP gets its answer and keeps its port. Without the second rule neither TCP nor UDP got one.

## What it does not do

- **It is no entry in the network settings of macOS.** That needs Apple's own framework, a signed app and the consent of the person.
- **What the system's own account sends can go past it**, when a program of that account asks for the card or the network has a route for it. The firewall cannot tell this service from the others of that account.
- **A network with a page to sign in, as in a hotel:** switch the VPN off for that page.
- **Devices at home with public addresses** (some universities) are not reached while it is on.
- **Connections that are open when it goes on** have to be made again. Programs hear at once that the old one is gone.
- **Names that ioGrid's program asks for** are asked in the tunnel, because macOS asks for them in the name of all programs. Its connections are its own.
- **Customers' virtual machines on this Mac have no connections while it is on.** The firewall refuses what they send, so nothing of theirs goes through the VPN of the person. Nothing goes straight out either: no rule may send every virtual machine past the VPN, because the person's own are behind the same kind of card.
- **When another program switches the firewall off or takes our rules away**, it is open for the few seconds until the service looks again. Then it puts them back, or says `no_way_beside`.
- **Only the network card that the Mac uses for the internet is closed.** With cable and Wi-Fi at once, a program that asks for the other one goes past.
- **A company's VPN for some addresses may stop while ours is on**, and the person's own virtual machines have no internet: the firewall refuses both.
- **After a restart of the Mac it is off**, as on the iPhone.

## On Windows

Made for Windows 10 and 11, x64, and tried on a Windows Server 2025, which has the same base as Windows 11. Nobody has run it on Windows 10 yet, nor the build for arm64.

```
GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "-X main.version=0.1.0" -o iogrid-vpn.exe ./cmd/iogrid-vpn
```

`wintun.dll` has to lie beside it: the file `bin/amd64/wintun.dll` of [wintun-0.14.1.zip](https://www.wintun.net/builds/wintun-0.14.1.zip), unchanged. `install` takes no other ([THIRD_PARTY.md](./THIRD_PARTY.md)). Then, in a command prompt that runs as administrator for the first and the last line:

```
iogrid-vpn install
"C:\Program Files\ioGrid VPN\iogrid-vpn.exe" on gb-london
"C:\Program Files\ioGrid VPN\iogrid-vpn.exe" off
"C:\Program Files\ioGrid VPN\iogrid-vpn.exe" uninstall
```

While it is on, all is as on a Mac, with these differences:

| | |
|---|---|
| How the internet comes back | The card, its routes and name servers, and the filters hang on the process of the service. Windows takes them away when that ends, in whatever way. There is nothing to empty at the next start. So when somebody ends the service by force, this computer is at its own address for about two seconds, until the service has come again and is on |
| **When it is ended by force** | Windows itself can stop then, and start again: once in about seventy times, when we did it again and again under traffic. It is a fault of the card's driver (Wintun 0.14.1). Its makers have repaired it, but there is no signed version with that yet. `off` leaves the card there, and `uninstall`, an update and the end of the service in order wait for the driver first: 203 times, and it did not happen |
| What may go past | the service itself, and ioGrid's program: each known by its file and its account together. Nothing else of the system |
| Other network cards | closed too. With cable and Wi-Fi at once nothing goes out at the other one |
| **Printers and disks beside you** | open in a network that Windows calls private, closed in one that it calls public. Windows calls each new network public, also at home. Is it yours, then say so once: Settings, Network and internet, the network, "Private network". It counts at once, also while the VPN is on. In a strange network this keeps somebody there from naming a proxy that your browser would take, past the tunnel. In a private one that is still possible. We never change this setting |
| The card "ioGrid VPN" | stays while the service runs, also while the VPN is off. It has the address of nobody then (192.0.0.8) and comes last, so nothing goes there |
| Names | asked in the tunnel. Windows would ask the name servers of all cards at the same time; the others are closed for that, also over https |
| **A word without a dot**, like `printer` | asked in the local network, as before. Printers and disks at home are found in that way, and whoever sits in the same network can see the word |
| After "Shut down" | Windows often only sleeps then ("fast startup"), so the VPN may be on afterwards where it was. After "Restart" it is off. Nobody has tried either |
| Virtual machines and WSL | What goes through this computer goes into the tunnel or to the local network. Machines with a card of their own in the network (bridged, mirrored) have not been looked at |
| What stays after `uninstall --forget` | The name "ioGrid VPN" in Windows' list of networks, and at most two files in Windows' own `Temp` until the next restart: Windows does not delete a program that is running |

**ioGrid's program goes past by itself.** Windows has no rule that sends packets of one program another way. So `iogridd` asks Windows which card leads outside and binds its sockets there, for as long as the tunnel takes the traffic (`daemon/crates/routing/src/beside_vpn.rs`), and the filters let it. At the tunnel's card they refuse it. So an `iogridd` from before this has no connection while the VPN is on, and never sends a customer through it. Two things of it go through the tunnel all the same: names, for Windows asks for those of all programs, and its update, which `curl.exe` fetches.

## Trying it

`go test ./...` needs no Mac. [`test/on-a-mac.sh`](./test/on-a-mac.sh) does everything above on a real macOS, against the live service, and says for each point whether it is so. It changes the system, so run it only on a Mac that is thrown away afterwards. [`test/on-windows.ps1`](./test/on-windows.ps1) is the same for Windows.

## Linux

Everything but one interface is the same: `system` in [`computer/system.go`](./computer/system.go). Linux needs a file with it, as `system_darwin.go`, and one with `Install` and `Uninstall`. Until then the program builds there and says that it is not on this system yet.

Kept twice, so a change belongs in both places: the disguise, the calls to our server, when a computer counts as silent, and the words for what went wrong. The iPhone has them in `mobile/`, because its engine is built with WireGuard's own for Apple.
