# ADR 0036 — One application: the VPN comes first, and the rest grows on it

Date: 2027-01-02. Refs #1207, #1222. Builds on [ADR 0032](./0032-the-vpn-for-a-computer.md) (the VPN as a service of the system),
[ADR 0011](./0011-a-mac-joins-without-the-terminal.md) (the browser connects a computer, and only its owner switches something on),
[ADR 0014](./0014-programs-on-somebodys-computer.md) (customers' programs) and [ADR 0029](./0029-a-linux-computer-updates-itself.md)
(whose program it is). What the parts say to each other: [`earn-computer-v1.md`](../contracts/earn-computer-v1.md).

Two words here: the **small one** is the VPN with its panel, which everybody has. The **big one** is `iogridd` with what it needs, for
whoever earns with the computer.

## Context

Somebody comes for the VPN. Later he may want to earn with his computer. Today that is a second program from another page, with a command
in a terminal. It is to be one application: the smallest possible one first, and each switch that he turns on adds what it needs.

The big one has its switches already: `configure`, the page on a Mac, the control socket. What does not exist is somebody who fetches it
for a person without a terminal, and a way to ask it which switches it has.

## Decision

1. **The panel shows a second page, "Earn with this computer".** One switch for each part that this computer can do. What it takes and what
   it gives stand there before anything is fetched. Who never opens the page has nothing of it: no
   program, no service, no question. *Pattern: progressive disclosure.*
2. **The VPN's own service learns nothing.** It is root and answers everybody at the screen, so it must never install. Each installation is a run
   of its own, `iogrid-vpn earn`, which the panel starts through the system's question for the administrator, and which ends when it
   is done. *Pattern: least privilege, a right for one action and no longer.*
3. **The system proves the program, on each system in its own way.** On Linux its package manager, with our signed repository. On a Mac Apple's signature
   and ours, on Windows that of the installer, as in ADR 0035. We never fetch a program ourselves and run it as root, and no
   caller names a package, a file or an address: he names a part, from a list that stands in the program. *Pattern: allow list.*
4. **The repository comes with the package.** The package of the small one brings the list file and our key. So the key reaches the computer once,
   with something that the person has installed himself, and never over the network again. A list file that is already there stays.
5. **gVisor and containerd become a package of ours, `iogrid-programs`.** The installer fetched them from their makers. Now our release
   does that once, holds them against the fixed checksums of `install.sh`, and our repository carries them. Its version is that of gVisor and
   containerd: a new version of ours does not bring 100 MB again.
6. **The big one runs as a service of the system in an account of its own,** `iogrid`, also when it is only one person's. A customer's work then has
   nothing to do with the files of the person, and it goes on when he signs out. The package `iogrid` brings the unit, and the one of the place for programs; both are off
   until this installation starts it, so whoever has used the package without it notices nothing.
7. **The control socket of the Mac is the interface on Linux too,** with the same lines. Two new questions: `modules`, which parts there are and how each is, and
   `switch`. Behind them are the settings that `iogridd configure` writes. Everybody at the computer may look. Changing is for root and
   for the person who set it up. The kernel says who asks. *Pattern: one port, an adapter for each system.*
8. **On means that it runs.** The panel never remembers a switch. It shows what the big one answers, and the big one looks at that moment whether the part
   answers. Between yes and on there is `starting`, `needs_account`, `waits` or `broken`, each with a sentence. *Pattern: the observed state, not the
   wanted one.*
9. **Off counts at once and asks nobody,** for the person who set it up. What runs ends as it does today with `configure`. The program stays until
   somebody takes it away.
10. **The account comes through the browser, as on a Mac.** The big one makes the address with a secret that counts once; the browser comes back to
    this computer with the permission of the account (ADR 0011). On Linux that was only possible with a command.
    Every account of a computer reads the command lines of the others, and a browser is called with its address on one. So the panel gives it
    an address of its own door, which leads on once and only for the person's own account. And the big one asks the kernel who brings the secret: it counts only
    for the account that wanted it, and for root. *Pattern: a permission bound to who asked for it, as an app's own redirect with proof (RFC 8252, 7636).*
11. **When nothing is switched on, the page offers to take the parts away.** Only what this way has installed goes, by a note that root keeps.
    Each thing is written into it just before it comes, and taken out again when it does not come. So what somebody brings himself later is his.
    If the computer has an `iogridd` that came in another way, nothing is added and nothing taken away, and the page says so.
    While the packages come, the note says that too. Who finds that in it knows that the power has gone: the next "on" takes those packages out and
    brings them anew, "take away" takes the halves too. *Pattern: a write-ahead note, with an undo for each step.*
12. **The VPN stays as it is.** The traffic of the big one goes out beside it, as with any `iogridd` (ADR 0032): on Linux the VPN knows it by its
    service, also when that comes while the VPN is on. The installation restarts nothing of the small one.
13. **A part has a switch only from the day on which it brings something.** Before that it stands there as coming, with a link that tells when it opens. Our service says
    what is open, in one public answer that is the same for everybody and comes from a setting, so the day needs no new version on any computer. No answer
    means closed. What is on is not touched by it. *Pattern: a switch for a feature, closed by default.*

For CAP: without our server nothing can be added, and everything that is there can be switched off and taken away.

### The parts on each system

| Part | Linux | Mac | Windows |
|---|---|---|---|
| `internet`, share my internet (ADR 0033) | `iogrid` | the package of ioGrid | the installer of ioGrid |
| `programs`, customers' programs, and the graphics card with them | `iogrid` and `iogrid-programs` | the program's own virtual machine (ADR 0027) | not yet |
| `models`, ioGrid's AI models (ADR 0019) | no: there they are programs like others | yes, with an Apple chip | no |
| `iphone`, `android`, builds and phones | no | yes, with an Apple chip | no |

A part that the installed `iogridd` does not know is not on the page. So `internet` appears with the version that brings it. The graphics
card has no switch of its own: the settings have none, and a card without programs does nothing.

### On a Mac

There it is one app, in Swift, that the person knows already from the top of his screen. The points above hold, but for these (Refs #1222):

- **1, 2:** No panel. The app asks `iogrid-vpn parts`, which is the VPN's own program as the person himself, and only `parts add` and `parts remove` are root's, each once,
  behind macOS's question for the administrator. The VPN's service still installs nothing.
- **3:** `parts add` takes no word at all. It fetches the package of exactly the version that it has itself, into a folder of root, and macOS says whose it is before anything of it is unpacked:
  Apple's notarization, and our team. `spctl` is asked before `pkgutil`, because only it reads Apple's ticket in the package, and Apple may not answer at that minute (measured on a Mac).
  Then Apple's installer puts it in place. The signed list of ADR 0035 is not asked: it is for versions that come while nobody looks, and here a person has asked.
- **7:** Three more questions. `join` puts this Mac into an account, `sizes` says what could stay, and a yes to a part needs `agreed`.
  Off needs no sign-in: the session of the app can end while a part is on, and its switch is there all the same.
- **10:** No browser. The person is signed in to the app, so the app gets a pairing token for his account, good once and for half an hour. It goes over the standard input and the socket,
  and never stands on a command line or in a log. *Pattern: a one-time permission instead of a shared secret.*
  A Mac that is in another account moves only after the person has read that before his yes, and what was on goes off first. The app compares the shortened addresses, so two that are
  shortened alike look like one person to it.
- **11:** No note of what was added: the whole ioGrid is one package, and it is there or not. Taking away is one question for all of it, the VPN and the app too.
  It offers to keep what took a day to download, and the key of this Mac in the account. A note of what stays is on the disk before the first file goes; nothing is moved. Without a word it keeps
  what it can, and when nobody can say what is there, the person is asked about everything. *Pattern: fail safe. What is not known is not deleted.*
  *Pattern: a write-ahead note. Keep first, delete after: whatever stops it in the middle loses nothing that was to stay.*
- **12:** The package that we publish brings iogridd and the app, and not the VPN's program. That one stays as it is, on or off, and it is the same version already:
  the app asks for no other. Of the app there is one, and both packages bring the same.

### One way through it, on Linux

1. The person turns on "Programs of customers", reads what that means and presses "Yes, add it".
2. The system asks for the administrator. No: nothing has changed.
3. A bar: our list, the packages by their size, the installation. The VPN is not touched.
4. The service starts. The installation writes down who has asked, and switches the part on for him.
5. If the computer is in no account, the browser opens once. Until that is done the switch stands between off and on, and a button
   opens the page again.
6. The switch stands on when the part answers.

Without a desktop: `sudo iogrid-vpn earn programs on` does the same, says the same, and shows the address for the browser.

## What somebody could do

| | Why not |
|---|---|
| A person without rights installs through us | The system asks for the administrator. The VPN's service, which answers everybody, cannot install |
| A program of the person calls the installer with something of its own | The same question appears. The installer takes one word from a list, no path, no name of a package, no address, and nothing from the surroundings of the caller |
| A wrong server or a wrong package in between | apt and dnf refuse a list or a package that our key has not signed. The key came with the package of the VPN |
| A person without rights switches on what is there | Only root and the person who set it up may. Everybody else hears `not_allowed`, and the page offers the administrator's question |
| The sign-in of one person lands at another | The address counts once and is given only to who may change something, and its secret counts only from that account of the computer (point 10). The page on the website shows the account before "Connect". A computer that is in an account refuses another one (ADR 0009) |
| Another account of the computer reads the secret on a command line, and brings it first | It stands on none (point 10). Who has it all the same is refused: his connection belongs to another account |
| Somebody else at the same computer reads whose account it is | He sees that it is set up, not by whom |
| A website switches something on | It can send a browser to the local page, and without the secret nothing happens (ADR 0011). `modules` and `switch` are only on the socket, which no browser reaches |
| The switch says on and nothing runs | Point 8, and a test that ends the place while the switch is on |
| Taking away takes what belongs to somebody | The note of point 11 holds only what was not there and came this way. Beside an ioGrid that came in another way, "take away" refuses |
| Somebody answers in the place of our service that a part is open | Only over TLS as `api.iogrid.org`. Even then it only shows a switch: the packages are still those that our key has signed |
| The power goes in the middle | Point 11. The disk is written out before the packages come, so the note and the packages are whole. Afterwards the person's own package manager works again, but for a package that was there before (below) |
| A person puts a program of his own where root starts `iogridd`, on a Mac whose `/usr/local` is his | Root looks first whose the program and every folder above it are, and starts nothing that others can change |
| A person without rights takes ioGrid off a Mac, or reads what was kept | `parts remove` is root's. What was kept is in a folder that only root opens, until the next installation |
| Somebody puts something else in the place of what was kept | He would have to be root. The next installation gives only our own names to the new `iogridd`, follows no link, and leaves a file with a second name to root. An image is used only when its sum is right, as ever |
| A yes from before comes back with the settings that were kept | Every part is off after a new installation, and sharing the internet connection needs its yes again |
| The one-time token for the account is read by another account of the Mac | It stands on no command line and in no log. The socket takes it only from root and from who set ioGrid up |

When an administrator types his password for somebody else, that person has set it up, and it is his account.

## What is not done

- The computer with a package manager other than apt or dnf. The page says that in one sentence, and the command of the website is still there.
- No part comes by itself. A newer version comes with the updates of the system, and on a Mac as [ADR 0035](./0035-the-vpn-takes-its-next-version-itself.md) says.
- A Windows computer: the contract has its side, the program comes next.
- On a Mac nothing takes only the big one away and leaves the VPN. `iogridd uninstall` in the Terminal does.
- A removal on a Mac that was stopped after its note: `iogridd` does not run again until the same removal goes on, or ioGrid is installed anew.
- The power goes while the packages come, or during "take away", and then the person sets ioGrid up again with the package alone, not with the website's command:
  a later "take away" takes that for ours, with its service. After a cut during "take away" that includes the account and the identity of the computer.
- The package `iogrid` was there before, and the power goes while this way brings its newer version. It is never taken away. The next "on" puts it right; who does
  not switch on again does that with the package manager: `dpkg --configure -a` on Debian and Ubuntu, `dnf reinstall iogrid` on a Red Hat system.
- Another account of the computer can be in the way: with a program of its own called `iogridd`, nothing is added or taken away while that runs. Nothing is harmed.

## Not chosen

- **The VPN's service installs, and asks polkit itself.** One program fewer, but then the service that everybody at the screen talks to can change the system.
- **PackageKit.** One interface for all package managers and with progress. Many systems come without it, and on some it lets a person at the screen
  install without a password, which would decide our first risk for us.
- **Snap or Flatpak.** Neither can hold a service of root that locks in programs.
- **Everything in the first package, switched off.** 130 MB more for everybody, and 300 MB on the disk, for something most never use.
- **The installer from the website, started by the panel.** It works, and it is a download of ours that runs as root.
- **What is open stands in the program.** Then the day on which a part opens waits for everybody's next update.
- **The switch is there, with the words that it earns nothing yet.** It was so at first. Who turns it on gives 300 MB of his disk and has nothing of it.
- **A switch that stays where it was put.** Simpler, and it says on when nothing runs.

**Status:** Accepted
