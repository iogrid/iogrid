# ADR 0012 — A Mac gets new versions from us, and we choose how firmly

Date: 2026-12-26

## Context

A new version reached a Mac only when its owner ran the install command again. We cannot ask
that of many people, and a repair that everybody needs has to arrive. Two things make it hard: a
customer may be at work on that Mac, for days with an open phone, and whoever can put a program
on every Mac could put his own there.

## Decision

**Three ways, chosen by us for each version, changeable at any time,** for a share of the Macs,
for all, or for named ones:

| Way | What the owner sees | What the Mac does |
|---|---|---|
| `offer`, the usual one | "Version X is there", a sentence or two, one button | nothing until he presses it, on "Your machines", at the icon, or with `iogridd update`. Pressed on the website, the answer says so (`asked`) |
| `self` | "updates by itself when nobody uses it" | gets it when no customer is there |
| `must`, from a time on | the same, and the time | until then as `self`. From then on it gets no new order until it has the version. With our second word `now`, for a real danger, it also ends what runs there |

An owner can choose "always update by itself" for his Mac; then every offer is `self`.

Of all that comes to a Mac the highest version counts, so a repaired one reaches the Macs that must have
the one before; the time of the `must` stands. **No order goes to all at once by mistake:**
`providers-svc` wants a version first on a Mac that we name, then on a few of 100, then on all; one that
has failed on a Mac, or has silenced one, or that was stopped goes no further; many Macs by name count as a share; and an
order that would end another one for machines that need it says so. It takes anything else only from
somebody who insists, and that stays in the log. This is a brake for us, no protection from a Mac that
says a wrong version.

**We name a version and a way, never a command.** The program asks `providers-svc` at its start
and once a minute, with the credential of its machine: `POST /api/v1/providers/{id}/program`. It
says its version, how far a new one is, how many customers it waits for, and why something failed.
The answer says which version it should have. Nothing listens on the Mac, and nobody has to open
anything at home. A Mac that was off hears it when it is back. An older server answers 404, and
then nothing happens. Any other refusal is no answer: the Mac goes on with the last one.

**No customer is cut off** (but with `now`). First the Mac loads and checks the new version while its
customers go on. Then it takes nothing new: no build, no phone, no traffic. When the last customer has
ended, it changes. A build goes to its end. A phone could stay for weeks, so it does not hold a version
up for ever: when the owner has pressed the update himself, or runs the installer, it is told, saved and
closed at once, and with a version that comes by itself after a day ([below](#a-phone-that-has-to-go)).
A program that a customer lets run without an end goes on for that day in each case. With
`now` an open phone is saved and closed, however far the new version is on that Mac, also where it does
not come or has failed, because the server takes all away ten minutes after it: its customer opens it on
another Mac, and a build goes to another Mac; the change begins at the latest a little over four minutes
after it has heard that word. Customers of the VPN are not counted: their connection stops for the seconds of the
restart and goes on. An image for builds that is being prepared is not waited for: that begins again.

#### A phone that has to go

Its Mac is needed: its owner updates it, pauses it, switches that kind off or runs the installer. An
administrator's stop is none of these: a phone that is open stays there. The Mac says it in its next poll
for work (`renews`, at most ten seconds later), and the rest is ours. `build-gateway` writes down when the
phone ends, 70 seconds on, and `demo-gateway` tells the page (`warning` with `moving`), which counts the
seconds down. If the Mac takes it back in that time, the phone stays. At the end the opening is closed with
the reason `moving`, and nothing is charged from then on. A phone that stays is then saved, for up to ten
minutes, and only after that its machine ends and the change begins; with `now` it has three minutes for
that. Its page opens it again by itself, on a Mac that is free or in the line for one, which costs
nothing. If nobody is at the page the phone is paused, with its data, and one press opens it. A phone
without data is gone, the page says so, and offers a new one.

A choreography: each service follows the state that the one before it has written, and none waits for an
answer. What is saved counts in one transaction, so a cut at any step leaves the version before
([ADR 0008](0008-phones-that-stay.md)).

While root makes the change nobody can come, also when we stop the version meanwhile. The new program
takes its first order when it has proved itself: until then root may take it away again.

**The change is made by root, not by the account that runs customers' work.** `iogridd` writes one
line into its folder, `fetch 0.1.8` or `install 0.1.8`, and a service of its own,
`org.iogrid.update`, is started by launchd when that file changes. It is our program under a second
name. It takes nothing but such a line:

1. **fetch.** Is there room (1000 MB)? It builds the address itself,
   `https://releases.iogrid.org/v<version>/iogrid.pkg`, loads it into a folder that only root can
   open, and checks it. A line that breaks goes on where it was. Then it looks for room again: what is
   "ready" can begin, and customers are not kept away for nothing.
2. **install.** It looks for room and checks again, saves the old program, the icon (if it is ours and
   can be copied; the rest works without it) and the files of the services, and runs the installer that
   the new, signed program carries. So a new version can bring a new service. The installer keeps every
   choice and switches nothing on: a service that the settings do not name is off. A Mac that has
   never had the icon gets it now, once, because there its owner finds what is new without the
   Terminal; whoever has thrown it away does not get it back. If the new program then goes back, that
   icon stays: it works with an older program too.
3. **prove.** The new program has to run for a minute AND have an answer from our service that knows
   this machine, within ten minutes. While this Mac does not reach our service at all, or our service
   says to the program that it cannot answer now (5xx or 429; our edge says it for one that hangs, after
   25 seconds, and the program waits 30), the clock stands still. A new version that brings our service
   to such an answer waits there until we have repaired our side; after an hour it takes orders
   meanwhile.
4. **go back.** Otherwise the old version is put back, and the owner and we read why. That needs no
   room on the disk: nothing is copied. A version that failed on this Mac is not tried there again,
   only a newer one.

What is in the middle stands in a journal. After a power cut in the middle the old version comes
back and it is tried again; the third time it counts as failed. The old `org.iogrid.update` stays
until the new version has proved itself, so what goes back is a program that has worked. After a
change, or after a way back, that process ends: only the program that is there now takes the next
line.

**Nothing leaves a Mac without a program for ever.** On the way back each step is done, whatever went
wrong before it, and `iogridd` is started in any case. What did not work is tried again after 10, 20,
40 and then every 80 minutes, and at once when the Mac starts: launchd starts the job every ten
minutes, and it ends at once when nothing is left to do. A word like "installing" that no job stands
behind any more becomes "it broke off".

**What may pass does not count against a version.** When the installer cannot begin, or says that
something is in its way before it has changed anything (a port in use, for example), the old program just
goes on, and it is tried again after 10, 20, 40 minutes and so on, twelve times in all. After a file that is not ours
the pause doubles too, from an hour up to a day, because each try loads all of it.

**Whose a file is, macOS says.** Before anything is unpacked, `pkgutil --check-signature` has to say
that Apple has accepted the package (notarized) and that it is of our team. Then
`codesign --verify --strict` with one requirement (Apple's certificate for developers, our team, our
name) for the program and for the icon. Then the program itself says its version, so an older one
under a newer name is refused. The version must be higher than the one that runs; only going back
after a failure on that Mac does otherwise. Our team is built into the program. One that is built
without it refuses every update, and `installer/macos/signed.sh` makes no package of such a program.

**No second key.** It would protect only against somebody who has our signing service, and it would be
one more secret that somebody has to keep and can lose, after which no Mac could be reached.

### What somebody could do

| Who has | can | cannot |
|---|---|---|
| our download server | hold updates back; serve another file, which is refused and shown to us | run anything of his, or bring an older version |
| our API | press Macs to a genuine, newer version, also to one that we have taken back, let them take no orders, end what runs with `now` | name an address, a file, an older or a foreign version; switch a service on |
| the account `_iogrid` of a Mac | ask root for a genuine newer version at a bad moment; say a wrong version | become root, put another program there, or open root's folder |
| the network | hold updates back | anything else: TLS, and the signature is in the file |
| our signing service | everything, as before with every download | |

A version is what a program says of itself. Nothing proves what runs on somebody else's computer, so
`must` stops an old program and not a dishonest one. What a dishonest one could do to a customer is
limited by the rules of [ADR 0001](./0001-ios-build-isolation.md), not by this.

### What must stay the same between versions

The program that makes the change is the OLD one, so these are for ever:

- the address `https://releases.iogrid.org/v<version>/iogrid.pkg`;
- in the package: `iogrid-component.pkg` with `usr/local/iogrid/package/iogridd` (signed as
  `org.iogrid.daemon`) and `Applications/iogridd.app` (`org.iogrid.statusbar`), and beside them, in
  `Scripts`, `io.iogrid.statusbar.plist`: without it a Mac without the icon stays without;
- `iogridd version` begins with `iogridd <version> `;
- `iogridd installer` prints the installer, which begins with `#!/bin/sh`, and
  `install.sh update <folder>` does the change and ends with 0 only when it is done;
- the socket answers `{"cmd":"status"}` with `machine.version`, `machine.reached`, `machine.up` and
  `machine.away`;
- the job of root is `iogrid-update update-host`, it reads `update-wanted` and can read the journal and
  the other files that an older one has left in its folder;
- an older version starts with the settings that a newer one has written: it skips what it does
  not know.

Tests hold those of the program, the installer and the socket. A change of our team at Apple needs a version in between that trusts both.

## Consequences

- People run the install command once more, for the first version with this. Programs before it never
  ask, and stand in our view as "needs the command once".
- A release is not over when it is published: we give it to one Mac, to some, to all
  ([RUNBOOKS 11](../RUNBOOKS.md#11-new-versions-of-the-provider-program)).
- **Linux and Windows** ask and show the same. There is no Apple there to say whose a program is, and the
  change needs a job of its own: [ADR 0029](./0029-a-linux-computer-updates-itself.md) and
  [ADR 0030](./0030-a-windows-computer-updates-itself.md).
- A version that has failed on a Mac hides a lower one that would run there, as long as it is ordered:
  it has to be stopped.
- While a service of the old version does not start after a way back, no other version comes to that Mac:
  what is saved of the old one is needed first. If a restart does not help, the install command does.
- The pauses after a file that is not ours are kept by `iogridd` alone. Whoever has the account `_iogrid`
  can let root load the package again and again: that costs line and disk, and gives no rights.
- Not here: a time of day that the owner chooses, updates of macOS or of the images for builds, and
  Macs that are in no account.

## Not chosen

- **Sparkle or another framework in the icon:** it runs as the person at the screen. Many of these
  Macs have nobody there, and it does not know our customers.
- **The program changes itself:** it runs as the account that is nearest to customers' work, which
  then could change the program.
- **macOS installs the package** (`installer -pkg`): there is no way back in it, and its answer says
  nothing about whether the program works.
- **Our own manifest with our own key:** see "No second key".
