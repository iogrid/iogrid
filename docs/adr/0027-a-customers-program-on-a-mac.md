# 0027 - A customer's program on a Mac: one small Linux machine for each run

Date: 2026-12-30. Refs #864. Builds on [ADR 0014](./0014-programs-on-somebodys-computer.md) (programs, places), [ADR 0001](./0001-ios-build-isolation.md) (Tart, and who starts it), [ADR 0015](./0015-the-line.md) (how a request comes) and [ADR 0022](./0022-what-keeps-content-from-the-owner.md) (guard 1, and point 3: the machine makes the key). What a place has to hold: [`programs-v1.md`](../contracts/programs-v1.md), section 8.

It was number 0025 at first. The sources of the disk `program-machine-4` still say so: a test compares them with what the disk was made of, so they change with the next disk.

## Decision

The place "tart" starts one Linux machine for each run and deletes it afterwards. Its own kernel is the lock. launchd starts it, as it starts the machines of builds; it is never a child of iogridd.

1. **iogridd fetches the image, the machine unpacks it.** The code that fetches for Linux fetches here too, with the guard that keeps every registry out of this home. The layers go, checked by their digests, into one archive, and the machine gets it as a disk that it can only read. So no byte of a stranger's archive is unpacked on the Mac, and the machine needs no network. The archive stays for a day after the last run that needed it, or until its space is needed: so much of the disk stays free as builds need (40 GB, `ios_min_free_gb`), as the owner's page says, and a program begins only with 15 GB more. When somebody else fills the disk, the archives go first, and then the program ends.
2. **The machine is Debian's own kernel and one program of ours.** Debian 13's `cloud` kernel and boot loader for arm64, its modules for the disk, for encryption and for the socket between machine and Mac, its `mke2fs` and `dmsetup`, and `iogrid-machine` as the first and only process: one disk of 79 MB, no shell, no account, no service. `machine/release.sh` makes it from packages that are pinned by checksum at snapshot.debian.org, the same byte for byte each time, and it is a public release of its own (`program-machine-4`). iogridd has its name and SHA-256 compiled in, as with the phone for Android. A Mac fetches it once, after the owner's yes, checks it when iogridd starts and every hour, and fetches it again when it is damaged. For each run Tart makes an empty machine, and iogridd puts a copy of that disk in, which the machine can only read. The checksum of this copy is checked too, before the machine starts. The base of the Android machine would have done as well, with 635 MB to fetch, a whole system with its services, and a driver for the network card.
3. **One socket, frames with a length, and our side believes nothing.** `tart run` passes each connection to `control.sock` on to port 8080 of the machine's own socket (vsock). `iogrid-machine` (Rust, static) listens there in the place of Tart's agent. One connection starts the program, brings what it writes and at last how it ended; the requests to its port share the others (see "Lines that stay open"). A frame has a kind and at most 64 KB. An unknown kind, a longer frame or a number out of its range ends the run. The machine sends 16 KB at a time: above 32 KB Linux hands a packet to the other side in several parts, and not every other side reads them (seen in the emulator, where the packets were lost). Arguments and settings go only this way and never to a disk. The first connection is the machine's lease: iogridd says on it every ten seconds that it is there. The machine switches itself off when the connection ends or when a minute goes by without a word. The end alone would not do, for `tart run` goes on when iogridd has died and does not pass that on.
4. **A program takes its place in the same room as a build.** That room has as many places as the owner allows machines at a time, and the memory without the 4 GB that stay his. A machine gets the memory of the order, and beside it 192 MB and a sixteenth for its kernel; inside, a control group holds the program at what was ordered. It gets exactly the processors of the order, and two of the Mac's stay free. So the offer is:

| Mac | Without anything else on it | While one build, phone or program runs |
|---|---|---|
| 8 GB | up to 3.5 GB | nothing |
| 16 GB, one at a time | up to 11 GB | nothing |
| 16 GB, two at a time | up to 11 GB | what the other one leaves |

A build does not end a program, it waits for its place as it does for another build; so does a new version of iogridd. Neither waits for ever: where the owner also takes builds or phones, only a program that ends within an hour comes (`program_stays=false` in the poll), though another such one may come after it, and when a new version has waited for a day, one without an end goes to another computer. ioGrid's own model leaves its memory to a program as to a build. What ends a program is its order, its customer, and the owner: when he pauses his Mac, switches programs off, or needs its battery or memory. Then its copy goes to another computer. An image that is late gives its place back; when it is here at last and the place is taken, the copy goes to another computer.

**Off until the owner switches it on at his Mac,** by a switch of its own (`programs_of_others`) below the one for ioGrid's models, on the same page and in `iogridd configure`. His yes to these models was given to a text that says "never of a customer", so it does not count here, and a no to them takes this one back too. Without it nothing is fetched, and a no deletes the machines, the images and the disk. Beside it the service wants his yes to the terms, as on Linux. Who wants customers' programs and none of ioGrid's models says `iogridd configure --programs true --programs-of-others true --ai-models false`: then no model is fetched or measured, and what was here of them is deleted. Where builds run straight on the Mac and not in machines, no program comes: nobody counts what such a build takes. None comes to a Mac before macOS 26 either, and the page says so: an older one has another Softnet, and `real-mac.sh` was not green there yet.

## No network, although there is a card

Tart has no way to start a machine without a network card: `userSpecifiedNetwork(vmDir: vmDir) ?? NetworkShared()` (`Run.swift`, 2.32.1). So three things stand in its place: the machine has no driver for the card and loads no module after its start; the program is in a network of its own with nothing but its loopback; and Softnet, in front of the card, refuses every address (`0.0.0.0/0`). Each of the first two is enough alone. Softnet is not quite: before it looks at its list, it lets the machine ask which hardware has which address (ARP), and the version for macOS 14 and 15 (0.23.0) also lets it ask macOS for an address (DHCP). Neither leads further than the network between this Mac and its machines.

The socket to the Mac (vsock) belongs to no network that could be taken away. It leads to nobody: Tart asks the machine and registers no listener of its own (`VM.swift`). But the process at its other end is Apple's, and it broke down on a real Mac (macOS 26.7.4) when a program tried some hundred ports at once. So a program gets no such socket: a filter for system calls answers that there is no such kind (`EAFNOSUPPORT`), and `io_uring`, which opens sockets past the filter, is off for the whole machine. Both are so in the place on Linux too.

All that a Linux computer can show of this, `daemon/crates/program-machine/tests/emulator.sh` tries with the real disk in an emulator. What only a Mac can show, `daemon/crates/workload-program/tests/real-mac.sh` tries on one, with one command: it takes the words that the running Softnet was started with and speaks as a card with a second one, which has to be silent, and with a third one without them, which has to answer.

## Lines that stay open

Tart 2.32.1 has two faults on this socket. Later versions repair both, but they come under the licence that ADR 0001 refuses. All of this was measured on a rented Mac (macOS 26, M4) on 30 December 2026.

- **When the machine closes a connection, Tart can end, and the machine with it.** It closes the number of its file twice: SwiftNIO does, and later `VZVirtioSocketConnection` once more. If a new connection got the same number in between, that one loses its file and SwiftNIO ends the program (SIGTRAP in `fcntl`, `getsockname` or `kevent`). With eight visitors side by side it took seven to ten connections, one after another between a few hundred and many thousand. It does not matter who had sent something before.
- **When iogridd closes a connection, Tart does not tell the machine.** One file each stays open in Tart and in Apple's process for the machine, and that one ends at about 250.

So a line, as we call such a connection, is never closed while the machine is on. iogridd keeps the lines of a machine in a **connection pool** and lends them to one visitor after another. The pool grows to as many lines as there were visitors at once, at most 160: with so many Apple's process had 165 files open. What used to be the end of a connection is a word: each side says when it has nothing more to say about a visit.

- **Nothing of one visit reaches the next.** A line goes back to the pool when both sides have said their last word about the visit, and after that word neither sends anything. If the machine does not say it within 30 seconds, or does not even open the way, the line is used up: it stays open, keeps its place among the 160 and is never lent again. When all 160 are used up iogridd ends the run with a reason of this computer's, and the queue begins the program anew elsewhere.
- **A visitor who leaves in the middle** can be stuck behind a program that reads nothing. Then iogridd says on the line of the program which visit is over, and the machine breaks off the connection to the program.
- **The end of the machine needs no order.** The machine goes off or its job is ended, all of Tart goes with it, and only then the lines are closed.
- **iogridd ends while a machine runs.** An update waits until the last program has ended, and programs that never end go on on another computer first. At an orderly end iogridd ends its machines itself. When it is killed, Tart says nothing to the machine, so the lease does it: after a minute without a word the machine goes off. An iogridd that comes back sooner ends what it finds and takes no line over.
- **Tart ends all the same**: iogridd sees it at once, for its first line breaks. The run ends with the reason that macOS gives (`SIGTRAP`), as a fault of this computer, and the program begins anew elsewhere.

A program that has taken its machine over can still close a line and end its own Tart. That harms nobody else: every machine has a Tart of its own.

The stand-in for Tart (`stand_in::Tart`) has both faults, and worse than the real one: it ends each time that a machine closes a line. All tests with and without the emulator go through it.

## What it writes

It writes to a disk that is made for the run and deleted with it. The machine encrypts that disk with a key that it makes at its start and that is nowhere else. Deleting a file on a Mac does not take it out of the snapshots of Time Machine; without the key they hold noise.

## How much a machine may ask

A machine is a stranger. It cannot keep iogridd from ending it by talking without a pause, and at most 160 lines lead into it beside the first one. macOS gives each program that it starts 256 open files. A line takes two in Tart, one in Apple's process for the machine and more in iogridd. So iogridd and Tart ask for 8192 at their start (`setrlimit`); Apple's process we cannot change, and with 161 lines it stays below its 256. The entry in the plist that looks made for this, `NumberOfFiles`, changes the limits of the whole Mac for a service of the system (launchd.plist(5)).

## Patterns

Virtual machine as bulkhead, one for each tenant. Anti-corruption layer at the socket. Connection pool, whose connections are lent again only after both sides have said the end. Lease: without iogridd a machine lives for a minute. Crypto-shredding. Admission control with one semaphore for all kinds of work. No new framework; new in the build are the crates `tar`, `flate2` and `ruzstd` (MIT or Apache), all in the machine only. Debian's parts are under the GPL and may be given on; their sources lie in the same release (`sources.tar`).

## Not in this version

The internet (`offer().internet` is false), a graphics card, images for Intel, and a machine that goes to sleep.
