# iogridd-statusbar

ioGrid on a Mac: its window, and the icon at the top of the screen with the quick switch. A small Swift app. It is a program of
its own, so that a fault in it cannot stop the provider program (`iogridd`), and it is part of the
`.pkg` only: `installer/macos/Makefile` builds it on a Mac, and the LaunchAgent
`../launchagents/io.iogrid.statusbar.plist` starts it at login. A Mac that was set up in the
Terminal gets it with the first new version that comes by itself, once: whoever throws it away does
not get it back.

## The window

Where the VPN is on a Mac (`/Library/LaunchDaemons/io.iogrid.vpn.plist`, from `../vpn` or the whole ioGrid), ioGrid has a window
(`Window.swift`): the sign-in alone, and behind it a sidebar with the pages (`Pages.swift`). As long as this Mac works for
others, "This Mac" stands beside the sign-in, and the panel has a line for it: off needs no account. While the window is open the
app is in the Dock and has its menus. A click on the icon opens the quick switch (`Panel.swift`) with the same globe, words and switch.

The colours, the globe, the sentences and the places are those of the iPhone app; `Place.swift` and `land.bin` are its files, and
the CI compares them. The window shows what the service says, never what was clicked.

**Who is signed in** (`Account.swift`, `SignIn.swift`): an email and the code that goes to it, as on the iPhone. Then this Mac gets
a key of its own from our server ([the calls](../../../docs/contracts/account-app-v1.md)). The key goes to the VPN service, and
this app keeps it nowhere. The session lies in the Keychain of the person. Signing out ends the key at our server first, then
at the service, and the session last: so no copy of a key stays good. When our server does not answer, the person stays
signed in and can try again.

Each renewal of the session uses the last one up, so the app never asks for two at a time. When a session has ended, the VPN goes
on with its own key, and the app asks for a new sign-in. When somebody else signs in then, the VPN goes off and that key out of
the service first, and it goes on again with a key of the new person only.

After an update from a version without a sign-in the VPN is off. If it was on, the window opens once and says so.

The whole ioGrid brings this app along with its own update, so the VPN beside it can be an older one for a while. That one knows
no account and no parts: its switch works without a sign-in, and the panel says "Update the VPN". What this Mac does for others
the app then hears from the whole ioGrid itself, and the line in the panel opens the pages that switch it off: the website's, or
the one on this Mac.

In a network that wants a sign-in first, as in a hotel, it says "Not protected now" and has a button for the page of that
network. The service goes on by itself after that.

The service fetches its next version by itself
([ADR 0035](../../../docs/adr/0035-the-vpn-takes-its-next-version-itself.md)). When it has, "Updated" stands in the panel for a
minute, the first time that it is open. The app keeps the version that was seen in its own preferences.

**This Mac** (`Parts.swift`, `MacPage.swift`): what the Mac can do for others, a switch for each part that somebody can use today.
The page is not there while that is nothing. The app starts the program of the VPN service with `parts …`
([the answers](../../../docs/contracts/earn-computer-v1.md)) and shows what it says. What the person agrees to comes from there
too, and is shown each time that a part goes on. Before the whole ioGrid comes, the app says what that is and what it tells our
server. Only adding it and the uninstall need root: `osascript` asks for the password then, and nothing of the app's environment
goes along. This Mac joins the account with a permission of our server that counts once; it goes over standard input,
because everybody on a Mac can read a command line. When it works for somebody else, the person reads before the yes that it
moves, and what was on goes off first. Signing out of this Mac switches all parts off first, and does not happen while nobody
can say what is on.

**The uninstall** (`Uninstall.swift`): choose what may stay, confirm, done. Without anything that could stay it begins with the
question. After it the app ends the key of this Mac at our server, forgets the session, says that it is done, and takes its own
LaunchAgent out of launchd when it ends.

The app talks to the service over `/var/run/iogrid-vpn.sock`, one line of JSON each way (`VPN.swift`): `status`, `places`,
`on` with a place, `off`, `sign-in` with a key, `sign-out`.

`installer/test/mac-menu.sh` builds and tests it on a Mac against stand-ins for the service and for our server
(`../vpn/stand-in.swift`), and takes a picture of every page, light and dark, into `build/pictures`.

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
