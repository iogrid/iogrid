# ADR 0032 — The VPN for a whole computer: a service of the system, on the Mac, on Linux and on Windows

Date: 2027-01-01. Refs #1199, #1206, #1207. Builds on [ADR 0024](./0024-the-vpn-on-the-direct-way.md) (the direct way),
[ADR 0025](./0025-a-second-key-for-the-vpn.md) (the second key) and [ADR 0028](./0028-a-vpn-in-disguise.md) (the disguise).

## Context

The VPN is there for the iPhone. Somebody who shares a Mac earns with it and has no VPN on it. A Mac of ours is not a phone: ioGrid's
own program runs on it, and customers pay for the address of that home. A VPN that takes that program along would sell them the
address of somebody else.

## Decision

1. **A small service of its own, `iogrid-vpn`, runs as the system's.** Only what needs the system's rights is in it. It is no part of
   `iogridd`, so neither ends with the other. *Pattern: least privilege, one bounded context each.*
2. **It opens no port.** Whoever sits at the screen switches it over a local socket. The service asks the system who is at the other
   end, for each line, and does not rely on the rights of a file. On a Mac the file of the socket belongs to that person too: whoever may
   not ask cannot knock either, and so cannot keep the service busy. Over the socket come only on, off, status, places and the name of a place, and the code
   of a paid month: no path, no command, no address ([contract](../contracts/vpn-computer-v1.md)).
3. **For our server it is a phone.** The same calls, a number of its own, the same free amount and the same paid month. *Since January 2027 it is the key of a device in the account of its person ([account-app-v1](../contracts/account-app-v1.md)); the number is only for a month that was paid before, and for the container.*
   The service keeps the code of the month, not the menu: the month belongs to the number, and both lie in the one file that only the
   system can read. Nobody gets the code back from here.
4. **One loop compares what is wanted with what is there, and does the next step.** Nothing else changes the system. *Pattern: a
   level-triggered reconcile loop.*
5. **The next tunnel stands and has answered before it takes over,** and the one before ends after that. So another place never shows
   the person's own address in between. *Pattern: blue-green.*
6. **What is changed hangs on the process,** and macOS takes it back when that ends: routes on the card of the tunnel, name servers on a
   `scutil` that is held open. The rules of the firewall are the exception. They have a place of their own, and each start empties
   it before it does anything else, whether it knows of an earlier run or not. *Pattern: an idempotent start.*
7. **The tunnel's own sockets are tied to the network card,** found anew when the network changes. All other traffic goes in by routes
   that are more special than the default route, which stays untouched. They do not begin at `0.0.0.0`: macOS would take the first one
   for the default route of the tied sockets, and the tunnel could not send.
8. **ioGrid's program goes straight out by a rule of the firewall for its account,** not by a change in the program. The reasons are in
   the [README](../../vpn/README.md).
9. **The firewall closes what routes cannot.** Nothing public goes out at any network card except what this
   service and the account of ioGrid's program send, and only answers come in through the tunnel: at its other end is somebody's computer, and no router stands between.
   The rules stand before the tunnel's card has an address. *Pattern: defence in depth, deny by default.*
10. **Another VPN is left alone.** When it has a way for some of the internet, ours does not go on, says why, and deletes nothing of it.
11. **In a network with a page to sign in, as in a hotel, it lets go until the person has signed in.** Only when two things come
    together: the tunnel gets no answer there, and something else answers in the place of Apple's page for that question. The status
    says it before the firewall opens, the menu says "Not protected now", and it goes on by itself. The page alone keeps nothing open: the
    tunnel is tried again every 30 seconds whatever the page says, because some networks always answer in its place. Once it has let go,
    only the person ends the wish, not a silence of the network: the pause between two tries grows from 5 seconds to two minutes, for
    the sake of the battery. The firewall opens whole and not for one page: such a page brings parts from elsewhere, a payment or the
    sign-in of another company, and nobody knows from where.
12. **Go, with WireGuard's own code unchanged,** so that Windows and Linux need one more file each and not one more engine.
13. **When another person sits down at the computer, the VPN goes off.** The owner of the computer at the other end sees which websites are visited. Whoever has switched it on knows that; the next person at the same Mac has not been asked, and the sign at the top of the screen is only in the account that installed it. A sign for every account would tell them, and still decide for them.

## What is different on Linux

What is decided above is true there too: the same loop, the same lines over the socket, the same calls to our server. Only the
pieces behind the interface `system` are others, and two of them do the work better.

1. **Rules and a table of routes of our own, over netlink.** The default route and everything else of the person stays as it is. Before
   our table come the exceptions: the mark of the tunnel's own sockets, the account of ioGrid's program, the addresses of the card and
   those that an exit gives to others. What is for the local network goes on to the person's own routes, which our table does not know. A
   route that a network sends along (TunnelVision) is never asked.
2. **Tables of nftables that belong to the connection that made them** (`NFT_TABLE_F_OWNER`, Linux 5.12). No other program can
   change or empty them, also not `nft flush ruleset`, and Linux takes them away when the process ends. So on Linux nothing of the firewall
   can be left behind. *Pattern: a structured lifetime.* No `iptables`: it cannot do that, and Docker, firewalld and ufw keep their
   own tables, which ours stand beside. A packet has to pass all of them. Whoever is in the same network hears nothing of the address in the
   tunnel and cannot send to it: for Linux a packet belongs to a connection by its addresses, at whatever card it comes (CVE-2019-14899).
3. **The network card is closed for everything that is not named,** and with it each other card behind which a network begins. The
   containers of the person go into the tunnel by the same rules; the firewall answers their questions for names with our name server.
4. **ioGrid's program is known by its service.** As a service of a person it runs under that person's account, and a rule for the
   number would take the person along. The number of its own account is often 999, and so is that of many a program in a container. So the
   firewall knows its control group, which systemd names after the service. The programs of customers (`iogrid-programs`) are a service too
   and go straight out the same way. Only where services have no such groups (OpenRC) the account counts. The price: a program of a person
   can take that name on purpose.
5. **Names:** systemd-resolved is told over D-Bus that the card of the tunnel is for all names, and forgets it with the card. Without it
   `/etc/resolv.conf` and a file of ours change their places in one step, and back: a link stays the same link. Ours is on the disk before
   that, so a power cut leaves the one or the other and never an empty one. What another VPN writes there meanwhile does not take the place
   of what the person had.
6. **Two things can outlive the process, our rules and our `/etc/resolv.conf`.** Without our card the rules lead nowhere and the system
   goes on with its own. `ExecStopPost` takes both away the moment the process is gone, and each start does it again.
7. **Who may ask** is the person of an active session in front of the computer (logind), root, and who is in the group `iogrid-vpn`, for a
   computer without a screen. Nobody is in it by itself. Each account has places of its own at the service, and logind is asked beside the
   loop that lets connections in: nobody can keep root or the person at the screen out. *Pattern: bulkheads.*
8. **`CAP_NET_ADMIN` is the only right of the service.** It can write in its own folder, in `/run` and in `/etc`, where the file of the name
   servers changes its place. That keeps a fault small. It is no wall against somebody who has taken the service over, for root may write
   in `/etc`.
9. **A package of its own, `iogrid-vpn`,** in the same repositories for apt and dnf as `iogrid`. Removed, it leaves the number of the
   computer, as the program does on a Mac. `apt purge` takes it, for that is the word of the system for it.

## What is different on Windows

What is decided at the top holds there too. The engine is the same, and only `system_windows.go` and what belongs to it is new.

| | On the Mac | On Windows, and why |
|---|---|---|
| The card of the tunnel | one for each tunnel | One for all. Windows does not give two cards the same address, and every tunnel of a computer has the same. So the next tunnel stands and answers behind the card, and then the card changes over to it. It stays while the service runs, for each end of it is a moment in which its driver can stop Windows (below). While the VPN is off it has no route, no name server and the address of nobody (RFC 7600), and it is the last of all cards. Without an address Windows gives it one of 169.254 after six seconds, and as the first card it would get what programs send to everybody: a search for a television would end there. One thing changes, as with any second card: Windows goes to an address of 169.254 only where it has a route for it, that is, where another card has such an address too. It is Wintun 0.14.1, with the driver that its makers have signed: a driver of our own would need a signature from Microsoft |
| The firewall | rules that stay, emptied at each start | Filters in a dynamic session of the Windows Filtering Platform: Windows takes them away when the process ends. They come before those of other firewalls, and what one of those blocks is blocked all the same |
| Other network cards | open | closed too, all of them |
| The local network | open | **Open only where Windows calls the network private, or where it is that of a company's domain.** A network can name a proxy (WPAD, also by DHCP), and Windows and Edge take everything there, past the tunnel. Windows calls a new network public until the person says something else, at home too. So at first printers and disks are closed while the VPN is on, and the panel says so and has a button that opens Windows' own page for the network, where the person says that it is private. We never say it for them. When they change it, the filters follow at once, in both directions |
| A packet for our address that comes in at another card | never | Refused by a filter. While a computer hands packets on for others, or its cards answer for each other, Windows would take it, and somebody in the same network could speak into the connections in the tunnel |
| Names | one list for the computer | Windows asks the name servers of all cards at the same time, over https too if they can do that. At the other cards the filters refuse both |
| IPv6 | routes into the tunnel, and closed there | The filters alone, at every card. The tunnel's card has no IPv6, and a route into nothing would only make programs wait |
| The default route | not touched | A second one, at the tunnel's card: by that Windows sees that there is internet, and tells the programs |
| ioGrid's program | the firewall turns its packets round | **`iogridd` chooses the card itself** (`daemon/crates/routing/src/beside_vpn.rs`), and the filters let it past, by its file and its account together. Turning packets round takes a driver of our own on Windows; choosing the route by program exists only in the newest versions, and only after a switch for the whole computer. So each new place in `iogridd` that opens a connection has to think of it. What keeps customers from the wrong address is the filter: at the tunnel's card `iogridd` is refused, so a place that is forgotten, or an older `iogridd`, has no connection while the VPN is on |
| Who asks | the peer of the socket | The account behind the pipe, which the service asks Windows for, for each line. The pipe has a name that only administrators can make. Each account has places of its own, as on Linux |
| The switch | a program of the Mac's own | The program of the Linux desktop, with the sign of Windows and a window of WebView2. It is made without cgo: we call WebView2 by ourselves, and take only its loader from others. Nothing listens at a port, but where Windows has no WebView2: there the panel comes in the browser |
| The package | with ioGrid's | An `.msi` of its own. It never ends anything by force, for that can stop Windows (below): the switch and the service end in order, and a VPN that was on goes on after the update |
| The number and the log | `/Library`, `/var/log` | In one folder of the program, for the system and administrators. `ProgramData` is not taken: there anybody can make the folder first |

## What is measured

### macOS

On macOS 15.7.7 (arm64), on a machine that is thrown away, against the live service, by [`on-a-mac.sh`](../../vpn/test/on-a-mac.sh):

| What | Result |
|---|---|
| On, in another country | after less than a second |
| 20 MB through the tunnel, a page by its name | there |
| Another place, asked without a pause | never the own address, half a second between the two |
| IPv6 | a program hears after 0.03 s that it is closed |
| The account of ioGrid's program, TCP and UDP | the computer's own address; UDP keeps its port |
| A route of the network for one address, a program that asks for the card, a question to the router's name server | refused, nothing goes out at the card |
| A second card whose network leads to some of the internet | the VPN stays on, and nothing goes out there |
| An address of a private network that is not this Mac's own | nothing for it arrives at the other end, and nobody there can answer for it |
| A connection over QUIC that macOS runs outside its own network code, open when the VPN goes on | none begins at the card any more; one from before sent its last packets there in one trial, and nothing in three |
| Somebody at the other end who wants to come in | gets no answer; without the rules he would |
| Beside another VPN that has a way for half the internet | ours does not go on and says why; the other keeps its route |
| The network away for seven seconds, and back | it says so, and is on again at the same address |
| A made-up hotel, the VPN switched on there | it says so after three seconds, the page opens, and it goes on within five seconds after the sign-in |
| The same hotel, when the VPN is on already and somebody uses the Mac | it says so after 19 s. In a network that stops only what goes out it took 52 s to more than a minute: websites repeat for a while what they have sent last, and that counts as an answer. Nothing goes past the VPN meanwhile |
| A network that stops the tunnel once, and then only goes on answering in the place of Apple's page | the VPN is back after 25 s, while the page still answers |
| The hotel says nothing any more for two minutes | the computer stays on its own connection, and the VPN goes on trying, with longer and longer pauses: back between one and 77 s after the network, in 13 trials. In the last five a website that was asked for without its name answered within 0.2 s then, and in the five minutes after them each of 137 did. With its name it took 0.2 s in two of the five and 5 to 11 s in three, each time when the VPN was back within two seconds: our name server answers at once, but macOS asks it only later. Why is open. Before, it took 4, 15 and 16 s more in three of eight: when both ends begin to talk at the same moment, WireGuard for Go mixes the two up and begins again only after 15 s. So the service does not listen to the other end's first word while its own waits for an answer (`bind.go`) |
| A network that says nothing at all for two minutes, without a page, while the VPN is on | it says so after 33 s and does not say "on" before somebody answers; the firewall stays closed. Back 3 s after the network; once a website took 14 s more |
| The service stands still for 20 s, as in a sleep, and the computer is in the hotel afterwards | it says so after 22 s; at home again, it is on at once |
| Another account knocks at the socket twelve times at once, without an end | the person and root are heard each time, and it goes off. Where the socket was open to everybody, "off" did not reach the service |
| The name servers that the person or the network has set, as another VPN copies them to put them back later | while the VPN is on they are as before: ours are an entry of their own, in memory |
| Somebody in the same network sends packets for the address in the tunnel, and false answers to questions for names, whole or in pieces | nothing comes to a program, and the false answer does not count. macOS alone would take both: the first on a Mac that is a router for others, because it shares its internet or runs virtual machines, the second on every Mac |
| Answers over UDP that are larger than the tunnel takes at once, up to 9000 bytes, their pieces in any order | they arrive, but for the first two: macOS gets the memory to join them only then. What nobody has asked for stays outside, whole or in pieces |
| Another person at the screen | off within five seconds; the one who switched it on may sign out and in again |
| `kill -9` | it goes on by itself; the second time it stays off, with the own internet at once |
| An update over a service that hangs, and the new one does not start | it says so after about 10 s, and the network is as without a VPN |
| The service starts after a restart of the computer that was on (the restart itself is not tried) | off, and the network as before |
| Off, and uninstall while it is on | routes, names, firewall and cards as before |
| Uninstalled and installed again | the same number with a new key, and our server takes it |

What the table does not name is not measured. Not tried at all: other versions of macOS, a Mac with an Intel processor,
the disguise in a network that stops a VPN, the page of a real hotel, and two things that this machine cannot show because it is a
virtual one. macOS refuses to let it sleep ("Unable to sleep system"), and a restart ends the trial with it. So nobody has seen yet
how macOS itself starts the service before the network is there, and a network card that comes back after a sleep.

### Linux

By [`on-linux.sh`](../../vpn/test/on-linux.sh) against the live service, in whole arm64 systems that are made in software
([`on-qemu.sh`](../../vpn/test/on-qemu.sh)) and thrown away. Each line of the trial was right in the end, on each of them. Alpine has one line less: its kernel for
arm64 cannot end an open connection of a program, so that one hangs after "off" until it gives up by itself.

| System | Kernel | Names |
|---|---|---|
| Debian 13 | 6.12 | `/etc/resolv.conf` |
| Ubuntu 22.04 | 5.15 | systemd-resolved |
| Ubuntu 24.04 | 6.8 | systemd-resolved |
| Ubuntu 26.04 | 7.0 | systemd-resolved |
| AlmaLinux 9.9 | 5.14 | `/etc/resolv.conf` |
| AlmaLinux 10.3 | 6.12 | `/etc/resolv.conf` |
| Fedora 45 | 7.2 | systemd-resolved |
| Alpine 3.25, OpenRC | 7.3 | `/etc/resolv.conf` |

| What | Result |
|---|---|
| On, in another country | after one to three seconds |
| 20 MB through the tunnel, a page by its name, 2 MB into a container | there |
| Another place, asked without a pause | never the own address, at most four seconds between the two |
| IPv6 | a program hears at once that it is closed |
| ioGrid's program as a service of the system and of a person, and what it starts for customers | the computer's own address; UDP keeps its port. Another service of the same person goes into the tunnel (tried where systemd runs) |
| A route of the network for one address, a program that asks for the card, a question to the router's name server | nothing goes out at the card |
| Another program takes our rules and routes away, and empties the firewall | the rules are there again, our table stays, and nothing goes out at the card in between |
| Somebody at the other end who wants to come in | gets no answer |
| Who is not in front of the computer, and not in the group | may not switch it |
| Beside another VPN that has the way out | ours does not go on and says why; the other keeps everything |
| The network away for some seconds, and back | it says so, and is on again at the same address |
| An update while it is on | the own address for one to nine seconds, then it goes on |
| `kill -9` | the own internet after two to eleven seconds, then it goes on by itself; the second time it stays off |
| Off, the folder deleted, and uninstall while it is on | routes, rules, names, firewall and cards as before, and nothing left but the number |

The times are those of a computer in software, on a machine that had other work too. None is from a real computer.

The packages: installed, renewed, taken away and purged on Debian 13, Ubuntu 22.04 and AlmaLinux 9, and from signed repositories in
containers of Debian 12 and AlmaLinux 9.

Not tried at all: a real computer, an amd64 one as root, Arch, a desktop with its real sign-in, a change between cable and Wi-Fi, the
disguise in a network that stops a VPN, a real restart.

### Windows

On Windows Server 2025 (build 26100, x64, the same base as Windows 11 24H2), on a machine that is thrown away, against the live
service, by [`on-windows.ps1`](../../vpn/test/on-windows.ps1). Each look at the network card first had to see a name, a connection and IPv6
without the VPN:

| What | Result |
|---|---|
| On, in another country | after one to three seconds |
| 20 MB through the tunnel, a page by its name | there, at about 160 Mbit/s |
| Another place, asked without a pause | never the own address, less than a second between the two |
| IPv6 | a program hears at once that it is closed |
| `iogridd` under its account: a customer's connection, what it asks our server, a UDP socket | the computer's own address. Its file under another account, or after it is no longer installed, has no way past |
| A route of the network for one address, a program that asks for the card, a question to the router's name server, also over https | refused, nothing goes out at the card |
| Somebody at the other end who wants to come in | gets no answer; without the filters he would |
| Somebody in the same network who sends packets with a false sender for the address in the tunnel, while this computer hands packets on, or its cards answer for each other | nothing of it comes in. Without the filter a false answer, false data in a connection and a false name come in |
| The same while it shares its internet by Windows' own Internet sharing, in five arrangements | nothing of it comes in, and without the filter neither |
| A network whose DHCP names a proxy | without the VPN, Windows, PowerShell and Edge take everything there. In a network that is called public the proxy is out of reach while the VPN is on |
| Windows calls the network public, then private, then public | closed, open and closed again within a few milliseconds |
| Somebody switches the tunnel's card off | on again within three seconds, never the own address in between |
| Beside another VPN that has a way for half the internet | ours does not go on and says why; the other keeps its route |
| The network away for seven seconds, and back | it says so, and is on again at the same address |
| The service ended by force | the own address for about two seconds, then it goes on by itself; the second time it stays off, with the own internet at once |
| The person at the screen; another account; a service with few rights | may; may not; may not |
| Another account that knocks without a pause, 5,300 times in all | the person at the screen is heard each time |
| Another person sits down at the computer | the VPN goes off within seven seconds, and says why |
| A network that gets a page to sign in, while the VPN is on | it says so after 26 seconds. Switched on in such a network: at once. After the sign-in the VPN is on within four seconds |
| Off, and uninstall while it is on | routes, names, filters and cards as before, no driver and no file left but the number |

With a person signed in at the screen of such a machine, the switch beside the clock by
[`switch-on-windows.ps1`](../../vpn/test/switch-on-windows.ps1) and the package by [`msi-on-windows.ps1`](../../vpn/test/msi-on-windows.ps1):

| What | Result |
|---|---|
| The sign, its menu, the panel | on and off by each of them. Light and dark, on a screen at 100 % and at 150 % |
| The panel is closed, the switch is started a second time, the bar of Windows starts anew | the VPN goes on; one window, in front; the sign is there again |
| Windows without WebView2 | the panel comes in the browser. Another account does not get in, nor the same one without the key |
| The package over an older one, while the VPN is on: by clicks and by the line for PowerShell with the panel open, and without a window | on again at the same place. For three to six seconds a website sees the own address, or nothing |
| An update that fails, a first installation that fails | the older one is there again and on; nothing is left |
| An older package over a newer one, or beside an `iogridd` that would lose its internet | refused, nothing is changed. At the screen its page has the line that updates ioGrid, to copy, and opens PowerShell |
| The line for PowerShell, typed without the rights of an administrator | Windows Installer asks for the permission, and the VPN is there, off |
| A program that starts PowerShell with `iwr ... \| iex` in its command line, with Microsoft Defender's list of 1 January 2027 | refused four times of four as a trojan (`Commando.C!ml`). So nothing of ours does that |
| Taken away while it is on | only the number stays, or nothing with the tick for it. The own internet is back |
| The package comes from a browser and has no signature | Windows shows "Windows protected your PC" first, and it opens only by "More info" and "Run anyway" |

Not tried: Windows 10 and 11 themselves, arm64, sleep and a real restart, a computer with two cards in use, a virtual machine, the disguise
in a network that stops a VPN, a screen whose scale changes while the panel is open.

**One fault of the driver remains, and it can stop the whole computer.** Wintun 0.14.1, the newest that is signed, lets go of its memory as
soon as the last packet is back, and writes into it one step later. When its card goes in just that moment, Windows stops with the code 0x50
and starts again. The dumps of two stopped computers point to that one instruction. So at every end in order the service first ends the
connections through the tunnel, then waits until the driver has counted all of its packets, and only then takes the card away: 203 such ends
under traffic without a pause, and no stop. Before, it was twice in about ninety. And the card does not go at each "off" any more, but once,
when the service ends. **An end by force cannot wait:** somebody kills the service
or switches its card off. That stopped Windows once in about seventy times, under the same kind of traffic. The makers of the driver have
repaired it in their source (`dd05092`, February 2026), and there is no signed version with it yet. A driver of our own would need
Microsoft's signature. So: take the next signed Wintun as soon as it is out.

## What somebody could do

| Who | can | cannot |
|---|---|---|
| another account on the same computer | see that the VPN runs, and where the tunnel's card is | switch it, or ask it anything: macOS does not let it connect, and on Linux and Windows the service hears who it is from the system and ends the connection. Keep root or the person from the switch by knocking without an end |
| a program of the person at the screen | switch it on and off, and take this computer off its paid month, as the person can | give it a command, a path or an address; become administrator through it; read the code of the month |
| somebody in the same network | see that this computer uses a VPN. Send something to a program that listens at the card, as without one | find the address in the tunnel (not looked at on Windows), get into a connection there, or answer a question for a name |
| a network that means ill | stop the VPN, or keep the computer from a website. On Windows, in a network that the person has called private: name a proxy, and browsers go there past the tunnel | take traffic past the tunnel with a route or a name server of its own |
| a network that means ill, and pretends to have a page to sign in | stop the tunnel, answer in the place of Apple's page, and then see what it would see without a VPN: names, addresses, and what is not encrypted. It can do that for as long as it goes on stopping the tunnel, and the menu says all that time that this Mac is not protected | do it unnoticed: the status says it first. Do it with a page alone: while the tunnel answers nothing opens, and when it answers again the VPN is back within a minute, also where the page stays. Get into the tunnel: its keys are not in this, and our server proves who it is by its certificate |
| somebody who can write to `/usr/local/bin` | put another `iogrid-vpn` there, for people who call it | change what runs as the system: that is a copy in `/Library/PrivilegedHelperTools`. On Linux only root writes to the place of the program |
| a program of a person on Linux | start itself as a service with the name of ioGrid's (`iogridd.service`), and go out past the tunnel | do that by accident, or from a container, also not with the number of ioGrid's account |
| the owner of the computer at the other end | see which websites are visited and which names are asked for, and from which address this computer comes, as with the iPhone | read what is encrypted (https); reach what listens on this computer |
| a false answer of our server | send the traffic to a computer of its choice on the internet | reach a device at home; run something: keys, addresses and lengths are checked, everything else is thrown away |

On Windows two things differ. What the system's own account sends is no exception there: the filters know the service by its file and
its account together. And **an administrator can take a filter of ours away** with a program for that; the service looks at Windows' own list every
five seconds and puts it back, but until then something can go past.

## What is not done

- No entry in the network settings of macOS or Windows. On macOS that takes Apple's framework for network extensions, a signature and the consent of the
  person. Whether ioGrid's account could be left out there is not looked into.
- IPv6 is closed and not carried, as on the iPhone.
- Two countries, and one plan for all devices of a person.
- Nothing of ours for Windows is signed yet, neither the package nor the programs. So Windows warns about it. The driver has the signature
  of its makers.
- On Windows a word without a dot is asked in the local network, as before: that is how a printer is found by its name. Who sits in the
  same network can see such a word.
- A plain GNOME shows no sign beside the clock: there the list of programs opens the panel.
- On Windows a proxy that somebody names in a *private* network is not stopped. It can be named by DHCP or by a name, each program looks for
  it in a way of its own, and it stands at a local address like a printer: no single filter tells the two apart, and we change no setting of
  Windows for it. Somebody at home would have to do it.
- While the local network is closed, so is Remote Desktop from a computer beside this one. Switch the VPN off for that, or call the
  network private.

**Status:** Accepted
