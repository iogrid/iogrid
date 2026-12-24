# iogridd-statusbar

The menu bar icon of iogrid on macOS: a small Swift app with "Open iogrid.org",
"About" and "Quit iogrid". It is a program of its own, so that a fault in it
cannot stop the provider program (`iogridd`), and it is part of the `.pkg` only:
`installer/macos/Makefile` builds it on a Mac, and the LaunchAgent
`../launchagents/io.iogrid.statusbar.plist` starts it at login.

## How it talks to iogridd

One line of JSON each way over the Unix socket
`/Library/Application Support/iogrid/run/iogridd.sock`. The other end is
`daemon/crates/core/src/control.rs`; `iogridd status`, `pause` and `resume` use it too.
iogridd asks the kernel who is there and stops only for an administrator or for the
person who installed it.

| Direction | Line | Meaning |
|---|---|---|
| app to iogridd | `{"cmd":"quit"}` | stop, until the Mac starts again |
| iogridd to app | `{"ok":true}` | accepted, iogridd stops |
| iogridd to app | `{"ok":false,"error":"..."}` | refused |
