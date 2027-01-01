# iogridd-statusbar

The ioGrid icon at the top of the screen of a Mac: a small Swift app. It is a program of its
own, so that a fault in it cannot stop the provider program (`iogridd`), and it is part of the
`.pkg` only: `installer/macos/Makefile` builds it on a Mac, and the LaunchAgent
`../launchagents/io.iogrid.statusbar.plist` starts it at login. A Mac that was set up in the
Terminal gets it with the first new version that comes by itself, once: whoever throws it away does
not get it back.

## The VPN

On a Mac that has the VPN (`/Library/LaunchDaemons/io.iogrid.vpn.plist`, from `../vpn` or the whole ioGrid) a click opens a
panel with the switch, the place and what is left of the free 2 GB (`Panel.swift`). It has the colours, the globe, the
sentences and the places of the iPhone app; `Place.swift` and `land.bin` are its files, and the CI compares them. The panel
shows what the service says, never what was clicked. Where `iogridd` is as well, what the menu below shows stands
under the VPN in the same panel.

Below the amount is the way to a page for a paid month of another device: a field for its code, who uses the month when it is
full, and "Take this Mac off". The code goes to the service and stays there; this app keeps it nowhere. Nobody can pay here.

Beside "ioGrid VPN" stands the version of the service, which fetches the next one by itself
([ADR 0033](../../../docs/adr/0033-the-vpn-takes-its-next-version-itself.md)). When it has, "Updated" stands there for a minute, the first
time that the panel is open. The app keeps the version that was seen in its own preferences.

In a network that wants a sign-in first, as in a hotel, the panel says "Not protected now" and has a button for the page of that
network. The service goes on by itself after that.

The app talks to the service over `/var/run/iogrid-vpn.sock`, one line of JSON each way (`VPN.swift`): `status`, `places`,
`on` with a place, `off`, `month` with a code, `month-off`.

`installer/test/mac-menu.sh` builds and tests it on a Mac against a stand-in for the service (`../vpn/stand-in.swift`), and
paints every state of the panel into `build/pictures`.

## What others get from this Mac

Without the VPN a click opens this menu at once. Its first item is the way to the page that connects this Mac with an account
([ADR 0011](../../../docs/adr/0011-a-mac-joins-without-the-terminal.md)):

| State | What the icon and its first item say |
|---|---|
| not connected | "Connect" beside the icon; "Not connected yet. Connect this Mac" |
| connected | "Choose what this Mac does for others" |
| `iogridd` does not answer | "iogrid does not run. It starts again with this Mac" |

Above it stand the account of this Mac (`al…@example.com`) and what it does for others. When that
is not what the person has seen there the last time, "Changed" stands beside the icon until the
menu was open. The app keeps what he has seen in its own preferences.

The item below it opens the page "What this Mac does": voice and other AI of ioGrid, and help with
signing in to Apple, each with its switch. It says "New: voice and help with signing in…" until one
of them is on. "Help with signing in…" opens the same page at that switch; the app on the iPhone
sends people to this name. For both the icon starts `/usr/local/iogrid/iogridd services`, in the
account of the person: that opens his browser, and puts the part that asks macOS into his session.
The two items are not there with an older `iogridd`, or before the Mac is connected.

Once, some minutes after it has started, the app asks by itself "May this Mac do AI work for ioGrid?",
with "Yes" and "Not now" (`Question.swift`). `iogridd` decides whether that is asked, and has the words
(`daemon/crates/core/src/services/question.rs`): not on a Mac that cannot do it or has no room, not
before it is connected, not where the owner has moved the switch himself, and not to a person who may
not move it. "Yes" is that switch. After "Not now", or when the window is closed, it does not come
again until the Mac goes to another account. It waits while a program keeps the screen on, at most two
hours, and it never takes the keyboard. Its buttons are grey for the first second, so that a click
that was meant for another program answers nothing.

Each click asks `iogridd` for a new address, so the item works today, after a restart and in
a year. Below them are "Open iogrid.org", "About iogrid" and "Quit iogrid".

## How it talks to iogridd

One line of JSON to the Unix socket `/Library/Application Support/iogrid/run/iogridd.sock`,
and lines of JSON back until the last one. The other end is
`daemon/crates/core/src/control.rs`; `iogridd status`, `pause`, `resume` and `connect` use it
too. iogridd asks the kernel who is there, and does more than say how it is only for an
administrator or for the person who installed it.

| Line of the app | What comes back |
|---|---|
| `{"cmd":"status"}` | how it is, in words, and the exit code of `iogridd status`: 0 connected, 4 not connected. With it the account and what is switched on |
| `{"cmd":"connect"}` | the address of the page, with a secret for this Mac. The app keeps it nowhere, and opens only `https://iogrid.org/connect#` |
| `{"cmd":"question"}` | the window with the question, if there is something to ask |
| `{"cmd":"question","yes":true}`, or `false` | the answer of the person. After a yes the next window; the app opens only `https://iogrid.org/macs/` from it |
| `{"cmd":"quit"}` | iogridd stops until the Mac starts again |
| any | `{"ok":false,"error":"..."}` where it refuses |
