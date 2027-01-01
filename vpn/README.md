# The VPN of a computer

`cmd/iogrid-vpn` is one program with two uses:

| Use | Commands | What it is |
|---|---|---|
| The whole computer goes out at another one of the ioGrid network | `on`, `off`, `status`, `places`; `month`, `month-off`; `install`, `uninstall` | a service of the system: `computer/`, [ADR 0032](../docs/adr/0032-the-vpn-for-a-computer.md). macOS and Linux |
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
sudo /Library/PrivilegedHelperTools/io.iogrid.vpn uninstall   # leaves only the number of this computer, without its key; with --forget nothing
```

**A paid month belongs to the number of the computer**, in `/Library/Application Support/iogrid-vpn`. So `uninstall` leaves the number there, and a new install goes on with the month that is paid. The key and the code go, and for a later month the code is entered again: the device that paid shows it. Without the file it is a new computer. `iogrid-vpn month` asks for the code of a month that another device has paid ([vpn-month-v1.md](../docs/contracts/vpn-month-v1.md)); nothing can be paid here.

| While it is on | |
|---|---|
| Connections over IPv4 | through the tunnel |
| Names | asked in the tunnel, at 1.1.1.1 and 1.0.0.1 |
| IPv6 | closed, as on the iPhone. A program hears that at once and takes IPv4 |
| Printer, router and other devices at home | as before |
| Private addresses outside the Mac's own network (a company's servers behind its router) | no answer. At the other end of the tunnel somebody could answer for them, so nothing for them goes there |
| What comes in through the tunnel | only answers to what this Mac has asked. Nobody at the other end reaches what listens here |
| ioGrid's own program on this Mac | out at this Mac's own address, see below |
| A computer that goes silent | the next one in the same place takes over. Until it does, nothing leaves the Mac past the VPN |

### Nothing goes past the tunnel

The routes lead everything into it, and the firewall lets nothing public out at any network card, and no question for a name. So neither a network that sends routes of its own along (DHCP option 121) nor a program that asks for a card gets past, also where the Mac has cable and Wi-Fi at once. Two may: the account of ioGrid's program (below), and this service, which the firewall knows by a group of its own. Every few seconds, and when something changes, the service reads the whole table of routes. When another VPN has a way of its own for some of the internet, ours does not say "on" but why (`no_way_beside`), and it does not touch that one's routes.

### How the internet comes back

The routes hang on the tunnel's card, and the name servers on a `scutil` that the service holds open. macOS takes both away when the service ends, in whatever way. Only the rules of the firewall would stay, and with them nobody gets out at the card: the next start takes them away before it does anything else, also when somebody has deleted the folder of the service. launchd starts the service again at once, and it goes on where it was. A restart of the Mac takes them away too. When it ends a second time within ten minutes it stays off and says so (`interrupted`).

### How a new version comes

By itself, from the service ([ADR 0035](../docs/adr/0035-the-vpn-takes-its-next-version-itself.md)). Every two to six hours it asks which one is the newest, loads that version, checks it ([`release.go`](./computer/release.go), [`update.go`](./computer/update.go)) and then becomes it ([`handover.go`](./computer/handover.go)). A VPN that is on is away for a few seconds, and nothing leaves the Mac past it. When the new version does not work within a minute, the old one is back, and the next try is a day later. On a Mac with the whole ioGrid the VPN takes the version that `iogridd` has got.

Only a program that a release has built does that: it knows our key, our team at Apple and its own number. One that is built as above says in its log that it takes no new version.

### A network with a page to sign in

A hotel lets nobody out before they have signed in on its page, and with the firewall closed that page does not open. So when the tunnel gets no answer, the service asks at the card for the page with which macOS looks for such a network ([`signin.go`](./computer/signin.go)). Its name is asked at the name server that the network has given, not at ours. When somebody else answers in its place, the service lets go and says so: "not protected now". It tries the tunnel again every 30 seconds, whatever the page says, and at once when the page is gone. So a network that always answers in the place of that page keeps the VPN away only for as long as it stops the tunnel itself. Where the tunnel answers in spite of the page, nothing changes.

When the network says nothing any more, the wish stays as well: it goes on trying, more and more rarely and at least every two minutes, until the person switches it off.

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
- **Devices at home with public addresses** (some universities) are not reached while it is on.
- **Connections that are open when it goes on** have to be made again. Programs hear at once that the old one is gone. macOS runs QUIC for some programs outside its own network code, where no firewall sees it. Such a connection does not go on either, and none begins at the card while our rules stand, but one from before may still say goodbye there, with the Mac's own address.
- **Names that ioGrid's program asks for** are asked in the tunnel, because macOS asks for them in the name of all programs. Its connections are its own.
- **Customers' virtual machines on this Mac have no connections while it is on.** The firewall refuses what they send, so nothing of theirs goes through the VPN of the person. Nothing goes straight out either: no rule may send every virtual machine past the VPN, because the person's own are behind the same kind of card. So ioGrid's program takes no builds and no phones meanwhile and tells the owner why; a build that runs when the VPN goes on ends, and its customer reads that the machine has no internet now. Nobody else hears that it is a VPN.
- **When another program switches the firewall off or takes our rules away**, it is open for the few seconds until the service looks again. Then it puts them back, or says `no_way_beside`.
- **A company's VPN for some addresses may stop while ours is on**, and the person's own virtual machines have no internet: the firewall refuses both.
- **What comes through the tunnel in pieces does not arrive.** The firewall cannot tell to which connection a piece belongs. Websites are not hit, only UDP packets that are larger than the tunnel takes at once. What this Mac sends may be larger.
- **The card of another VPN that leads only to private addresses** is not closed. Whoever is at its other end could send a false answer to a question for a name, as without our VPN.
- **When another person sits down at the Mac it goes off.** They have not asked for it, and the sign at the top of the screen is not in their account.
- **After a restart of the Mac it is off**, as on the iPhone.

## On Linux

The package `iogrid-vpn` is in the repositories of ioGrid for apt and dnf ([how to add them](../installer/README.md)). It stands beside `iogrid`, and neither needs the other.

```
sudo apt install iogrid-vpn      # or: sudo dnf install iogrid-vpn
iogrid-vpn places
iogrid-vpn on gb-london
iogrid-vpn off
sudo apt remove iogrid-vpn       # leaves only the number of this computer; "purge" nothing
```

Where there is no package of ours (Arch, Alpine), the program makes itself a service of systemd or OpenRC: `sudo ./iogrid-vpn install`, and `sudo iogrid-vpn uninstall`. It is one file that needs no library, for amd64 and arm64, and Linux 5.12 or newer.

The person in front of the computer may switch it, and root. On a computer without a screen also who is in the group `iogrid-vpn`: `sudo usermod -aG iogrid-vpn <name>`, and sign in anew.

**Whoever works on a distant computer over ssh loses that connection when the VPN goes on**, unless both are in the same network: everything else of the computer goes into the tunnel. Restart the computer to get it back; the VPN is off then.

The table of the Mac is true here too. What is different:

| | |
|---|---|
| The way into the tunnel | rules of our own (`ip rule` 5200 to 5209) lead into a table of routes of our own (26983). The person's routes, also the default route, are not touched, and a route that the network sends along counts for nothing |
| The firewall | two tables of nftables of our own, `inet iogrid-vpn` and a small `arp iogrid-vpn`, and no iptables. They belong to the service: no other program can change or empty them, and Linux takes them away when the service ends, in whatever way |
| Who is in the same network | does not learn our address in the tunnel, and what he sends to it is thrown away. So he cannot speak into a connection (CVE-2019-14899). An answer about a name that he sends to the computer's own address is thrown away too |
| Every card that leads outside is closed | not only the one with the internet. What is not known is closed too |
| Names | where systemd-resolved runs it hears that our name servers are for everything. Else `/etc/resolv.conf` changes its place with a file of ours in one step, and what was there, a file or a link, comes back whole |
| The person's containers and virtual machines | go through the tunnel, and their questions for names too, whatever name server they were told. They need a network inside this computer, as Docker, Podman and libvirt make one |
| ioGrid's program | goes straight out, known by the name of its service, be it one of the system or one of a person. Where services have no control groups (OpenRC), by its account `iogrid`. On a computer that is an exit for others too, those go out as before |
| Customers' programs (`iogrid-programs`) | straight out as well, by the name of their service |
| Rights | `CAP_NET_ADMIN` and no other, in the closed doors of systemd ([`iogrid-vpn.service`](./computer/iogrid-vpn.service)). OpenRC takes the others away too. That keeps a fault small; it is no wall against somebody who has taken the service over, for root may write in `/etc` |
| Who may ask | each account has places of its own. However often another account knocks, root and the person at the screen get through |

### How the internet comes back on Linux

The card of the tunnel goes with the process, and with it our default route: the rules then lead on to the routes of before. The firewall goes with it too, and systemd-resolved forgets a card that is gone. Only the rules stay, and our `/etc/resolv.conf`. Both are known by what they are, without a note that could get lost. systemd takes them back the moment the process is gone (`ExecStopPost`, `iogrid-vpn put-back`), and the next start does it before anything else.

What was connected through the tunnel ends then, and its program hears that at once and begins anew. Otherwise it would wait for minutes, and what it still sends would show the network where it was connected. Only for the computer itself: a container's old connection still sends something at the card, until its program gives up. A few kernels cannot end it, as the small one of Alpine for arm64: a program there hangs until it gives up by itself.

### Why the firewall marks, and does not send

ioGrid's program of a person begins its connections with the address of the tunnel, because Linux chooses that before the firewall can say anything. The firewall then marks the packet, Linux looks for its way once more, and it leaves at the card with the address of the card. For the answers many systems ask whether the sender would be reached at the same card (`rp_filter`), and there the tunnel's address says no. So the firewall writes a type of service into the answer that nobody else uses, and a rule for it says yes.

### What it does not do on Linux

- What the Mac's list says about a hotel, devices with public addresses, connections from before and a restart is true here too.
- **Nobody reaches this computer from the internet** while it is on, not even by ssh, and no web server on it answers outside. Its own network reaches it as before.
- **A container with a card of its own in the home network** (macvlan, or a virtual machine on a bridge over the card) is another computer for us. It goes out as before. But where the module `br_netfilter` is loaded, as Docker does it, a virtual machine on such a bridge has no internet while the VPN is on.
- **A container that has the network of the computer** (`--network host`) goes into the tunnel, with one exception: under the number of the account `iogrid`, often 999, it has no internet while the VPN is on.
- **ioGrid's program of a person has no IPv6** while it is on. As a service of the system it has.
- **An update while it is on** takes the tunnel away for some seconds, and the computer is on its own connection for that time.
- **When ioGrid's program starts while it is on**, what it asks in its first second may go into the tunnel.
- **A program of a person can go past it on purpose:** whoever starts a service named `iogridd` of their own is taken for ioGrid's program.
- **Names that only the router knows** are not found. They are asked in the tunnel.
- **The names that ioGrid's program asks for** are asked in the tunnel too, where systemd-resolved does it for the whole computer. What it connects to goes straight out.
- **Another VPN** is known by its card (WireGuard, tun). One of another kind is not, and then nothing but our tunnel goes out. One that leads only to a company stays as it is, and the questions for that company's names go to it.
- **Another VPN that writes `/etc/resolv.conf` too,** without systemd-resolved: switch off first what was switched on last. In the other order the name servers of the other one can stay there after both are off.
- **After a second crash within ten minutes it is off,** and only `iogrid-vpn status` says so: there is no sign on the desktop yet.
- **`/etc/resolv.conf` that nobody can change** (`chattr +i`) and no systemd-resolved: it does not go on.

## Trying it

`go test ./...` needs no Mac. [`test/on-a-mac.sh`](./test/on-a-mac.sh) does everything above on a real macOS, against the live service, and says for each point whether it is so. It changes the system, so run it only on a Mac that is thrown away afterwards.

[`test/updates-on-a-mac.sh`](./test/updates-on-a-mac.sh) does the same for the way from one version to the next, with real packages: what has to be refused, what has to go back, and a change with the VPN off, on, and beside the whole ioGrid.

[`test/on-linux.sh`](./test/on-linux.sh) does the same on Linux. [`test/on-qemu.sh`](./test/on-qemu.sh) runs it in a Linux of its own, an arm64 one made in software, and nothing changes on the computer you start it on:

```
bash test/on-qemu.sh ubuntu                                                 # with systemd-resolved
bash test/on-qemu.sh debian                                                 # without
bash test/on-qemu.sh alma-9 build/on-linux-arm64 -test.v -test.run OnLinux  # only the tests in a network of their own
```

## Windows

Everything but one interface is the same: `system` in [`computer/system.go`](./computer/system.go). Each system needs a file with it, as `system_darwin.go` and `system_linux.go`, and one with `Install` and `Uninstall`. Until then the program builds there and says that it is not on this system yet.

Kept twice, so a change belongs in both places: the disguise, the calls to our server, when a computer counts as silent, and the words for what went wrong. The iPhone has them in `mobile/`, because its engine is built with WireGuard's own for Apple.
