# The VPN service of a computer, version 1

What a menu, a window or a script says to the VPN of the computer it runs on. The service runs as the system's own and does the work; whoever sits at the computer switches it. The code: `vpn/computer`, and `vpn/cmd/iogrid-vpn`.

| | macOS | Linux | Windows |
|---|---|---|---|
| Program | `/usr/local/bin/iogrid-vpn` | `/usr/bin/iogrid-vpn` from the package, `/usr/local/bin/iogrid-vpn` after `iogrid-vpn install` | `C:\Program Files\ioGrid VPN\iogrid-vpn.exe` |
| Where it listens, to a stream of lines | the socket `/var/run/iogrid-vpn.sock` | the socket `/run/iogrid-vpn/iogrid-vpn.sock` | the pipe `\\.\pipe\ProtectedPrefix\Administrators\iogrid-vpn` |
| Folder, for the system alone | `/Library/Application Support/iogrid-vpn` | `/var/lib/iogrid-vpn` | `C:\Program Files\ioGrid VPN\Data`, for administrators too |
| Log | `/var/log/iogrid-vpn.log` | `journalctl -u iogrid-vpn`; on Alpine `/var/log/iogrid-vpn.log` | `service.log` in that folder |
| Who may use it | the person who sits at the screen, and the administrator (root) | the same. Where no screen is, also who is in the group `iogrid-vpn`; nobody is in it by itself | the person whose session is shown on a screen now, also over remote desktop, and a program that runs as administrator |
| To take it away | `sudo /Library/PrivilegedHelperTools/io.iogrid.vpn uninstall` | the package, or after `install`: `sudo iogrid-vpn uninstall` | `"C:\Program Files\ioGrid VPN\iogrid-vpn.exe" uninstall`, as administrator |

Windows can have the folder for programs in another place: ask it for `FOLDERID_ProgramFiles`.

The service asks the system who is at the other end, for each line; anybody else hears `{"error":"not_allowed"}` and the connection ends. Each account has places of its own, so nobody can take those of somebody else: at most 16 connections, then the one that has said nothing for the longest time ends, and at most 8 that wait for the system to say who they are, then one more ends without a word. Try again after a moment.

Each line is one JSON object, at most 256 bytes long, and gets one line back, in order. A connection may stay open for more lines; after 30 seconds without one the service ends it. No connection: the service is not installed or is just starting, so try again after a second.

**On Windows a program lets the service see who it is,** or it hears `not_allowed`: `SECURITY_SQOS_PRESENT | SECURITY_IDENTIFICATION` for `CreateFile`, with the rights `0x12019b` (to read and to write). In .NET:

```
new NamedPipeClientStream(".", @"ProtectedPrefix\Administrators\iogrid-vpn", PipeDirection.InOut, PipeOptions.None, TokenImpersonationLevel.Identification)
```

Only an administrator can make a pipe with such a name, so what answers there is the service.

## Ask

| Line | Answer |
|---|---|
| `{"do":"status"}` | the status, at once |
| `{"do":"on","place":"gb-london"}` | the status, at once: it is `connecting` then. Ask for the status until it is something else. Without `place`: the last one, else the nearest. While it is on, another place moves it there |
| `{"do":"off"}` | the status, at once. Ask until it is `off` |
| `{"do":"places"}` | `{"places":[{"id":"gb-london","computers":2}]}`: where computers are on now. It takes up to 15 seconds when the network is bad |
| anything else, also a field that is not named here | `{"error":"not_understood"}` |

## The status

```json
{"state":"on","place":"gb-london","since":"2027-01-01T12:00:00Z","reason":"","used_bytes":1310000000,"free_bytes":2147483648,"paid_until":"","version":"0.1.0"}
```

Every field is always there.

| Field | |
|---|---|
| `state` | `off`; `connecting`; `on`; `failed`: it is off, and `reason` says why |
| `place` | where it goes out, or is on the way to; while it is off, the last one. Empty: none yet |
| `since` | since when the person is protected. Empty while they are not. `connecting` with a `since`: the way is being changed or repaired, and until it is there nothing leaves the computer past the VPN |
| `reason` | a code from below, empty when all is well. `on` with a reason: the other place did not work, and it has stayed where it was. `connecting` with a reason: it keeps trying |
| `used_bytes`, `free_bytes` | what this computer has used this month, and what is free each month. Both 0: not known yet. The service asks for it at most once a minute, while somebody asks for the status |
| `paid_until` | the end of the paid month, empty without one. Until then the free amount does not matter |
| `version` | of the service |

**The free amount and a paid month belong to the number of this computer.** The service makes it at its first start and keeps it in `state.json` in its folder, for the system alone. Without that file it is a new computer, and the paid month is lost to it. So `uninstall` leaves it there, and whoever installs or removes the service must not delete the folder. Only `uninstall --forget` takes it away, or `apt purge` of the package. A file that cannot be read is kept beside the new one, and the log says so.

**The log** is for the system alone, and as a file at most 256 KB long. It says when the VPN went on and off and what went wrong, and never which place it was.

## The codes

The words are those of the iPhone app; `iogrid-vpn` says the same.

| Code | In words |
|---|---|
| `nobody_there` | Nobody is there right now. The computer in this place is switched off. Pick another one. |
| `no_answer` | This place does not answer. Pick another place, or try once more. |
| `share_used` | Your free 2 GB are used up. They begin anew on the first of the month. |
| `stopped` | We have stopped your VPN. Questions? Write to support@iogrid.org. |
| `offline` | You are offline. Look at your network, then try again. |
| `service_down` | ioGrid does not answer. Try again in a minute. |
| `no_way_beside` | The VPN cannot protect this computer. Another VPN or a firewall is in the way. Switch it off, then try again. |
| `interrupted` | The VPN has stopped by itself. You are on your own connection now. Switch it on again. |
| `broken` | That did not work. Try once more. If it stays so, restart the computer. |

As `error` come `not_allowed` and `not_understood`, and after `places` also `offline`, `service_down` and `broken`. A program that does not know a code treats it as `broken`.

A new field or a new code may come in this version. A field that is here keeps its name and its meaning.
