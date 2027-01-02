# The VPN of a computer

`cmd/iogrid-vpn` is one program with two uses:

| Use | Commands | What it is |
|---|---|---|
| The whole computer goes out at another one of the ioGrid network | `on`, `off`, `status`, `places`; `sign-in`, `sign-out`; `install`, `uninstall` | a service of the system: `computer/`, [ADR 0032](../docs/adr/0032-the-vpn-for-a-computer.md). macOS, Linux and Windows |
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

**The VPN goes on for whoever is signed in** ([account-app-v1.md](../docs/contracts/account-app-v1.md)): on a Mac in the app, on Windows and Linux in the window or with `iogrid-vpn sign-in`. The service gets a key for this computer and nothing else of the person. On Windows and Linux the sign-in lies with the person, in a file that only they can open ([`account/`](./account), [`secret/`](./secret)). Signing out ends the key at our server first. Whoever brings the key has to be the one at the screen, so an administrator cannot sign in over ssh for somebody else. Where two people have a screen each, the second one hears that somebody else uses the VPN of this computer now, and takes it over with a press or with `iogrid-vpn sign-in`: never by itself.

Until 0.1.24 a computer was only a number for our server, and a month could be paid on it. On Windows and Linux such a month goes on until our server says that it is over, and only then the sign-in is asked ([`computer/number.go`](./computer/number.go)). The number is put aside then, and is gone when somebody has signed in. So until then `uninstall` leaves it there. In a container nobody can sign in: it has its number, and `iogrid-vpn month` there asks for the code of a month ([vpn-month-v1.md](../docs/contracts/vpn-month-v1.md)).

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
- **The first two packets that come in pieces are lost.** UDP packets that are larger than the tunnel takes at once, as in some games and calls, come in pieces, and macOS joins them. It gets the memory for that only when the first of them come, after a restart for example. From the third on they arrive. Websites are not hit.
- **The card of another VPN that leads only to private addresses** is not closed. Whoever is at its other end could send a false answer to a question for a name, as without our VPN.
- **When another person sits down at the Mac it goes off.** They have not asked for it, and the sign at the top of the screen is not in their account.
- **After a restart of the Mac it is off**, as on the iPhone.

## On Linux

The package `iogrid-vpn` is in the repositories of ioGrid for apt and dnf ([how to add them](../installer/README.md)). It needs nothing of `iogrid`, and can add it: see "Earn with this computer" below.

```
sudo apt install iogrid-vpn      # or: sudo dnf install iogrid-vpn
iogrid-vpn sign-in               # asks for your email, and then for the code from the mail
iogrid-vpn places
iogrid-vpn on gb-london
iogrid-vpn off
iogrid-vpn sign-out
sudo apt remove iogrid-vpn       # leaves only a month that was paid before there were accounts; "purge" takes that too
```

Taking it away takes this computer out of the account that is signed in here: root starts the program as that person, because only their own sign-in can do it ([`cmd/iogrid-vpn/takeout_linux.go`](./cmd/iogrid-vpn/takeout_linux.go)). Where our server cannot be reached it says that this computer is still in the account.

Where there is no package of ours (Arch, Alpine), the program makes itself a service of systemd or OpenRC: `sudo ./iogrid-vpn install`, and `sudo iogrid-vpn uninstall`. It is one file that needs no library, for amd64 and arm64, and Linux 5.12 or newer.

For some containers of a computer, and not for all of it, the same program is [an image for Docker and Podman](../installer/README.md#the-vpn-as-a-container) ([ADR 0037](../docs/adr/0037-the-vpn-as-a-container.md)). What is different there is in the files `container*.go` and in [`keeper/`](./keeper).

The person in front of the computer may switch it, and root. On a computer without a screen also who is in the group `iogrid-vpn`: `sudo usermod -aG iogrid-vpn <name>`, and sign in anew.

**Whoever works on a distant computer over ssh loses that connection when the VPN goes on**, unless both are in the same network: everything else of the computer goes into the tunnel. So `on` asks first when somebody is here over ssh, and without an answer nothing changes. It looks at its own shell, at the connections that stand, and at the sessions of `loginctl`: a shell in tmux was there before its person came back from elsewhere. `iogrid-vpn on --yes` does not ask. Restart the computer to get it back; the VPN is off then.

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
- **After a second crash within ten minutes it is off.** The panel, the sign and `iogrid-vpn status` say so; on a computer without a screen nobody is told.
- **`/etc/resolv.conf` that nobody can change** (`chattr +i`) and no systemd-resolved: it does not go on.

## On Windows

Made for Windows 10 and 11, x64, and tried on a Windows Server 2025, which has the same base as Windows 11. Nobody has run it on Windows 10 yet, nor the build for arm64.

The package `iogrid-vpn-windows-x64.msi` brings everything: the program, the driver of its card, the switch beside the clock and the licences. Open it and click "Agree and install", and a newer one over it is the update ([`installer/README.md`](../installer/README.md)). Nobody has signed it yet, so Windows warns about it. Beside an ioGrid that is older than the VPN it says "Update ioGrid first" and installs nothing: that one would have no internet while the VPN is on.

Without the package:

```
GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "-X main.version=0.1.0" -o iogrid-vpn.exe ./cmd/iogrid-vpn
```

`wintun.dll` has to lie beside it: the file `bin/amd64/wintun.dll` of [wintun-0.14.1.zip](https://www.wintun.net/builds/wintun-0.14.1.zip), unchanged. `install` takes no other ([THIRD_PARTY.md](./THIRD_PARTY.md)). Then, in a command prompt that runs as administrator for the first and the last line:

```
iogrid-vpn install
"C:\Program Files\ioGrid VPN\iogrid-vpn.exe" sign-in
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
| **Printers and disks beside you** | open in a network that Windows calls private, closed in one that it calls public. Windows calls each new network public, also at home. Is it yours, then say so once: the panel says that they are closed, and its button opens the page (Settings, Network and internet, the network, "Private network"). It counts at once, also while the VPN is on. In a strange network this keeps somebody there from naming a proxy that your browser would take, past the tunnel. In a private one that is still possible. We never change this setting |
| The card "ioGrid VPN" | stays while the service runs, also while the VPN is off. It has the address of nobody then (192.0.0.8) and comes last, so nothing goes there |
| Names | asked in the tunnel. Windows would ask the name servers of all cards at the same time; the others are closed for that, also over https |
| **A word without a dot**, like `printer` | asked in the local network, as before. Printers and disks at home are found in that way, and whoever sits in the same network can see the word |
| After "Shut down" | Windows often only sleeps then ("fast startup"), so the VPN may be on afterwards where it was. After "Restart" it is off. Nobody has tried either |
| Virtual machines and WSL | What goes through this computer goes into the tunnel or to the local network. Machines with a card of their own in the network (bridged, mirrored) have not been looked at |
| What stays after `uninstall --forget` | The name "ioGrid VPN" in Windows' list of networks, and at most two files in Windows' own `Temp` until the next restart: Windows does not delete a program that is running |

**ioGrid's program goes past by itself.** Windows has no rule that sends packets of one program another way. So `iogridd` asks Windows which card leads outside and binds its sockets there, for as long as the tunnel takes the traffic (`daemon/crates/routing/src/beside_vpn.rs`), and the filters let it. At the tunnel's card they refuse it. So an `iogridd` from before this has no connection while the VPN is on, and never sends a customer through it. Two things of it go through the tunnel all the same: names, for Windows asks for those of all programs, and its update, which `curl.exe` fetches.

## The panel with the switch

[`app/`](./app) is what a person sees: one page with the sign-in, the switch, the places and the GRID that is left, in the words and the look of the panel on the Mac (`installer/macos/statusbar`). It is the same page on Linux and on Windows. It speaks [the contract](../docs/contracts/vpn-computer-v1.md) with the service, and shows what the service says, never what was clicked. The program runs as the person, without rights of its own. It alone asks our server to sign them in; the page gets their address and what is left, and no key.

### On a Linux desktop

The package brings `iogrid-vpn-app` ([`app/`](./app), [`cmd/iogrid-vpn-app`](./cmd/iogrid-vpn-app)). It needs no library, and nothing of it runs on a computer without a screen.

| | |
|---|---|
| The sign beside the clock | over D-Bus (`org.kde.StatusNotifierItem`, and `com.canonical.dbusmenu` for its menu): KDE, Xfce, Cinnamon, MATE, LXQt, the bars of Sway, and GNOME with the extension AppIndicator, which Ubuntu has. Its menu switches the VPN on and off and has the last five places, so all of it goes without a window. Where ioGrid's own program runs too, the menu says what this computer does for others, and a note comes when that has changed ([`app/others_linux.go`](./app/others_linux.go)) |
| Plain GNOME, as on Fedora and Debian | shows no such sign. There "ioGrid VPN" in the list of programs opens the panel, and everything is in it. When a bar comes later, the sign does too |
| When it starts | at the sign-in, by `/etc/xdg/autostart/iogrid-vpn.desktop`, with the sign alone (`--sign`). The settings of the desktop can switch that off for one person. It runs once for each person: a second start opens the panel of the first |
| The panel | a window of its own in Chrome, Chromium, Edge, Brave and Vivaldi, when one of them is the person's browser. In Firefox and others it is a tab |
| "Quit" | switches the VPN off first. Without the sign hardly anybody would find the switch |
| What it keeps | the last places, in `~/.local/state/iogrid-vpn/places` |
| After an update | the program that runs takes the new one within a minute, once the panel is closed |

**Who may open the panel:** the person who runs it, and nobody else. The page comes from 127.0.0.1, where every account of the computer and every website in the browser can knock. So the port is another one each time and closes three minutes after the last look, and before a byte goes out Linux is asked whose account the connection belongs to (`/proc/net/tcp`). The address has a key that opens once, and then there is a cookie that no script can read and no website of the internet can send along. `Host`, `Origin` and `Sec-Fetch-Site` are checked at every request. The address that connects a computer to an account goes the same way: the browser gets one of this door, which leads on once, because every account of the computer can read the command line of a browser.

The same the other way round: once the program has ended, its port is free for every account, and a page that is still open must not believe who answers there. So the page gets a secret when it opens, new each time. With each request it sends a random question, and the answer proves (HMAC-SHA256 of the question) that it comes from who has that secret. A page without such an answer says that it has ended, and asks nobody any more; what it showed last is gone after five seconds at most, and the address and the code of a sign-in go out only right after a proof, and sealed with the secret (AES-GCM). A browser sends an order again by itself when the connection breaks, and then somebody else may have the port. What stays: whoever loads the page anew after its program has ended sees what is at the port then. So the page says to open the program again.

Another program of the same person can do all of this too, as it can with the command `iogrid-vpn`.

### "Earn with this computer"

The same application can do more, and gets it only when its person wants it ([ADR 0036](../docs/adr/0036-the-application-grows.md), [the contract](../docs/contracts/earn-computer-v1.md)). The page has a switch for each part that this computer can have: customers' programs, on Linux. It says first what the part does, takes and gives. A part that is not open yet, as this one today, stands there as coming, without a switch: `GET /api/v1/earn/open` of our service says what is open, and no answer means nothing. Then the system asks for the administrator, apt or dnf fetches the packages from our repository with a bar on the page, and the browser opens once to connect the computer to an account.

| | |
|---|---|
| What installs | `iogrid-vpn earn` ([`earn/`](./earn), [`cmd/iogrid-vpn`](./cmd/iogrid-vpn)), started through `pkexec`. Neither the panel nor the service of the VPN can do it |
| Without a desktop | `sudo iogrid-vpn earn programs on`, and `iogrid-vpn earn` says what is there. It shows the address that connects the computer, or takes a code |
| Who may switch it then | who has set it up, without a password, and root. Everybody else sees whether it runs, and not whose account it is |
| What the switch shows | what `iogridd` says at this moment. It stands on only when the part runs, and an answer older than five seconds counts for nothing |
| The VPN | runs on all the time, and what earns goes straight out beside it |
| Taking away | offered when everything is off. Only what was added here goes, and who had `iogrid` before, or has set it up himself since, keeps it. It also clears up when the power went while the packages came |
| Where it is not possible | no apt and no dnf, no systemd, or ioGrid was set up in another way: the page says which, in one sentence. On a Mac and on Windows the link leads to iogrid.org until the parts can be added there |

### On Windows, beside the clock

The package brings `iogrid-vpn-app.exe`. It is the same program, made without cgo.

| | |
|---|---|
| The sign | the same as on Linux, with the same menu. It can be told from a light bar and from a dark one. Windows 11 puts a new sign behind the arrow: who pulls it beside the clock has it there for good |
| The panel | a window with [WebView2](https://learn.microsoft.com/microsoft-edge/webview2/), which Windows 11 has and most of Windows 10. Nothing listens at a port for it. We speak to WebView2 directly, and only the small loader that finds it is somebody else's: that of [go-webview2](https://github.com/wailsapp/go-webview2) (ISC, parts MIT) |
| A Windows without WebView2 | the panel comes in the browser, as on Linux. Windows is asked which program has the other end of the connection, and whose it is |
| When it starts | at the sign-in, with the sign alone. The Task Manager can switch that off under "Startup apps". It runs once for each person who is signed in: a second start shows the panel of the first |
| Closing the window | ends nothing. "Quit" in the menu switches the VPN off first |
| Printers and disks here are closed | the panel says so while the VPN is on in a network that Windows calls public, and its button opens Windows' own page for this network |
| What it keeps | the last places and the files of its window, in `%LOCALAPPDATA%\ioGrid VPN`. They go with the package |
| An update | ends it in order and starts it again for everybody who is signed in |

### How a window shows it, without a port

`app.Panel(app.This())` is an `http.Handler`. A window hands the requests of its page over to it inside the program, and nothing listens anywhere:

| | For WebView2 |
|---|---|
| The address | one that exists nowhere, so that nothing ever leaves: `https://iogrid-vpn.invalid/`. Set `AddWebResourceRequestedFilter("https://iogrid-vpn.invalid/*", ...)` before you go there |
| `WebResourceRequested` | make an `http.Request` of the method, the path and the content, hand it to `ServeHTTP`, and give the status, **all headers** and the body back. Take a deferral and do it in a goroutine: a list of places may take 15 seconds and a sign-in 40, and "off" must not wait for them |
| `NewWindowRequested`, and `NavigationStarting` to another address | the links of the page. Open `https://` and `http://` addresses in the person's browser, and never in this window |
| The size | `app.Width` and `app.Height`. The page scrolls when it has less |
| Light or dark | the page asks `prefers-color-scheme`, which follows Windows |
| Closed or hidden | the page asks nobody while it is hidden. One that is closed needs no goodbye |

| Request | Answer |
|---|---|
| `GET /` and the files beside it | the page |
| `POST /ask` with one line of the contract | the answer of the service as it is, or `{"error":"silent"}` where none answers |
| `GET /here` | `{"north":47.4,"east":8.5}`, roughly where this computer is, by its time zone; or `{}` |
| `GET /earn`, and `POST /earn` with an order | the parts, [as the contract says](../docs/contracts/earn-computer-v1.md); `{}` where none can be added |
| `GET /beside` | `{"closed":true}` while the printers and disks beside this computer are closed; `{}` where they never are |
| `POST /settings` | `{}`. It opens the page of the system where the person can change that |

`app.SignOf(status)` has the words and the picture of the sign beside the clock for each state; `nil` where no service answers. `Picture(size)` is an `*image.NRGBA`. The panel does not look at who asks: whoever serves it at a port has to, as `app/door.go` does.

## Trying it

`go test ./...` needs no Mac. [`test/on-a-mac.sh`](./test/on-a-mac.sh) does everything above on a real macOS, against the live service, and says for each point whether it is so. It changes the system, so run it only on a Mac that is thrown away afterwards.

[`test/updates-on-a-mac.sh`](./test/updates-on-a-mac.sh) does the same for the way from one version to the next, with real packages: what has to be refused, what has to go back, and a change with the VPN off, on, and beside the whole ioGrid.

[`test/on-linux.sh`](./test/on-linux.sh) does the same on Linux. [`test/on-qemu.sh`](./test/on-qemu.sh) runs it in a Linux of its own, an arm64 one made in software, and nothing changes on the computer you start it on:

```
bash test/on-qemu.sh ubuntu                                                 # with systemd-resolved
bash test/on-qemu.sh debian                                                 # without
bash test/on-qemu.sh alma-9 build/on-linux-arm64 -test.v -test.run OnLinux  # only the tests in a network of their own
```

Both need `SIGN_IN` for the VPN itself, as the trials on Windows below.

[`test/on-windows.ps1`](./test/on-windows.ps1) does it on a Windows that is thrown away afterwards, as administrator. [`test/switch-on-windows.ps1`](./test/switch-on-windows.ps1) does it for the switch and [`test/msi-on-windows.ps1`](./test/msi-on-windows.ps1) for the package, both with the mouse of a person at the screen, and with pictures. [`test/for-windows.sh`](./test/for-windows.sh) fills a folder with all that they need. The sign-in is tried against our server as [`test/standin`](./test/standin) plays it; the VPN itself goes on where `SIGN_IN` is a file with the sign-in line of a test account of ours ([`test/helpers.ps1`](./test/helpers.ps1)), and without it they say what they have not tried. All three at GitHub:

```
gh workflow run vpn-computer-ci.yml --ref <branch> -f what=windows
```

[`app/walk.mjs`](./app/walk.mjs) goes through the panel in Chromium: every state, light and dark, with the keys alone, with what axe finds, and with a hostile website in the same browser. [`app/stranger.mjs`](./app/stranger.mjs) lets somebody else take the port, also in the middle of a sign-in. Our server is played ([`account/standin`](./account/standin)). In a folder with `npm install playwright @axe-core/playwright` and a copy of the two:

```
PANEL_WALK=<that folder> go test -run 'TestInABrowser|TestSomebodyElse' ./app
```

For the container it is [`installer/test/vpn-container.sh`](../installer/test/vpn-container.sh).

## On another system

Everything but one interface is the same: `system` in [`computer/system.go`](./computer/system.go). Each system has a file with it (`system_darwin.go`, `system_linux.go`, `system_windows.go`), and one with `Install` and `Uninstall`. On any other the program builds, and says that it is not on this system yet.

Kept twice, so a change belongs in both places: the disguise, the calls to our server, when a computer counts as silent, and the words for what went wrong. The iPhone has them in `mobile/`, because its engine is built with WireGuard's own for Apple.
