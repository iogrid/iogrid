# iogridd-statusbar

The menu bar icon of iogrid on macOS: a small Swift app with "Open iogrid.org",
"About" and "Quit iogrid". It is a program of its own, so that a fault in it
cannot stop the provider program (`iogridd`), and it is part of the `.pkg` only:
`installer/macos/Makefile` builds it on a Mac, and the LaunchAgent
`../launchagents/io.iogrid.statusbar.plist` starts it at login.

## How it talks to iogridd

One line of JSON each way over the Unix socket `~/.iogrid/run/iogridd.sock`. The
other end is `daemon/crates/core/src/ipc_mac.rs`.

| Direction | Line | Meaning |
|---|---|---|
| app to iogridd | `{"cmd":"quit"}` | stop |
| iogridd to app | `{"ok":true}` | accepted, iogridd stops |
| iogridd to app | `{"ok":false,"error":"..."}` | refused |
