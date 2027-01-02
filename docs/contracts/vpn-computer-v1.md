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

The service asks the system who is at the other end, for each line; anybody else hears `{"error":"not_allowed"}` and the connection ends. On a Mac the socket belongs to the person at the screen, so anybody else does not even get a connection (`EACCES`): that means `not_allowed` too. A second after somebody else has sat down it is theirs.

Each account has places of its own, so nobody can take those of somebody else: at most 16 connections, then the one that has said nothing for the longest time ends, and at most 8 that wait for the system to say who they are, then one more ends without a word. Try again after a moment.

**In a container** ([ADR 0037](../adr/0037-the-vpn-as-a-container.md)) the program is `/usr/bin/iogrid-vpn`, the socket is `/var/lib/iogrid-vpn/iogrid-vpn.sock` in the same folder, the log is what `docker logs` shows, and only the account that the service runs as may use it: whoever may say `docker exec`.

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
| `{"do":"on","place":"gb-london"}` | the status, at once: it is `connecting` then. Ask for the status until it is something else. Without `place`: the last one, else the nearest. Two letters are a country: the nearest one there. While it is on, another place moves it there. Where nobody is signed in: `failed` with `signed_out`, and our server is not asked. While somebody else of this computer uses it (`other` is `uses`): nothing changes, whatever the place |
| `{"do":"off"}` | the status, at once. Everybody who may ask may say it, also while somebody else uses it. Ask until it is `off`. A moment later the computer is on its own connection. `failed` with `broken`: the network could not be put back yet. The service goes on trying, and says `off` when it has worked |
| `{"do":"places"}` | `{"places":[{"id":"gb-london","computers":2}]}`: where computers are on now. It takes up to 15 seconds when the network is bad |
| `{"do":"sign-in","device":"0b9c…","customer":"5d1f…","key":"iog_…"}` | Not in a container. The status: this computer is that device of the person's account from now on. All three come from `POST /api/v1/vpn/devices` of [the contract of the account](./account-app-v1.md), and have to be there. It does not switch the VPN on. Another device was signed in: its VPN goes off and its key is gone. The same one again: nothing changes. `broken`: it could not be written down, and everything is as before. `{"error":"not_allowed"}`: somebody else sits at the screen, and the key would be theirs to use. An administrator is refused here too |
| `{"do":"sign-out"}` | Not in a container. The status, also when nobody was signed in. The VPN goes off as after `off`, and the key is gone here. The app ends the key at our server before this. `broken`: it could not be written down, the key is still here, so try again. While somebody else uses the VPN: nothing changes. `{"error":"not_allowed"}`: somebody else sits at the screen |
| `{"do":"month","code":"7K3M-…"}` | Only in a container. The status, once our server has answered: this computer uses the paid month that has this code, as [the contract of the month](./vpn-month-v1.md) says. The code as a person types it, or as the QR code says it. Without `code`: once more with the one that is here. Five devices use it already: `{"error":"month_full","devices":[{"device":"3f0c…","kind":"iphone","this":false}]}`. Let the person choose one, take it off with the next line, then send the code again. `month_over`: the service keeps the code, because the next month can be paid with it, unless another month counts here |
| `{"do":"month-off","device":"3f0c…"}` | Only in a container. The status: that device is off the month whose list it stood in. A device that this service has not shown since its start: `not_understood`. Without `device`: this computer, and the service forgets the code |
| anything else, also a field that is not named here, and a line that is not for this computer | `{"error":"not_understood"}` |

## The status

```json
{"state":"on","place":"gb-london","since":"2027-01-01T12:00:00Z","reason":"","used_bytes":1310000000,"free_bytes":2147483648,"paid_until":"","devices":0,"month_reason":"","version":"0.1.0","closed":false,"signed_in":false,"device":"","available":"","price_per_gb":"","was_on":false,"other":""}
```

Every field is always there.

| Field | |
|---|---|
| `state` | `off`; `connecting`; `on`; `failed`: it is off, and `reason` says why |
| `place` | where it goes out, or is on the way to; while it is off, the last one. Empty: none yet |
| `since` | since when the person is protected. Empty while they are not. `connecting` with a `since`: the way is being changed or repaired, and until it is there nothing leaves the computer past the VPN |
| `reason` | a code from below, empty when all is well. `off` with `signed_out`: our server has ended the key while the VPN was off; also: nobody has signed in since a version came that asks for it. `off` with `month_ended`: the month of before has just ended while the VPN was off. `on` with a reason: the other place did not work, and it has stayed where it was. `connecting` with a reason: it keeps trying, until the person switches it off. `connecting` with a reason and without a `since`: meanwhile the computer is on its own connection, and whoever shows the state has to say that |
| `used_bytes`, `free_bytes` | on the number of this computer: what it has used this month, and what is free each month. Both 0: not known yet, or there is an account. The service asks for it at most once a minute, in a container every ten minutes, while somebody asks for the status |
| `paid_until` | the end of the paid month, empty without one. With it and `signed_in` `false` outside a container: this computer still runs on the month that was paid before there were accounts, and nobody is asked to sign in yet |
| `devices` | how many devices use the paid month whose code is here, with this computer. 0: there is none |
| `month_reason` | why that month does not count here (any more): `month_over`, `taken_off`, `month_full` or `month_worn_out`. In a container also `no_month`: our server does not know the code in the file. Else empty |
| `version` | of the service |
| `closed` | `true` in a container: while the VPN is off or looks for a way there is no internet, so "its own connection" is not true there. A program that does not find the field takes it as `false` |
| `signed_in` | the person who sits here (or who asks, where nobody sits at a screen) has signed in, and their key is here. Always `false` in a container. A program that does not find the field takes it as `false` |
| `device` | the `id` of this computer in their account, as `sign-in` has said it. Empty while `signed_in` is `false` |
| `available`, `price_per_gb` | their balance and what a GB costs, as texts of [the contract of the account](./account-app-v1.md): thousand-millionths of a GRID. Empty: not known yet. The service asks for it at most once a minute: while the VPN is on, and while somebody asks for the status |
| `was_on` | the VPN was on when a version came that asks for an account, and nobody has signed in since. Always `false` in a container. A program that does not find the field takes it as `false` |
| `other` | another person of this computer stands in the way of the one who asks. `uses`: both have a screen, and the key that is here is the other one's. `signed_in` is `false`, and `state` and `place` are of their VPN. To use it oneself: sign in, and `sign-in` puts the other one's key out. `sits`: the one who asks does not sit at the screen (over ssh, as root), and cannot sign in or out here. Else empty, and a program that does not find the field takes it as empty |

**The VPN asks for an account,** everywhere but in a container. Nobody switches it on before they have signed in, and whatever goes through it is paid from their balance. The service gets a key of its own for that, never the sign-in of the person. The key lies in `state.json` in its folder, for the system alone, and on Windows it is sealed there, so that only the service of this computer can open it; nobody gets it back over the socket, and neither the log nor a message has it. When our server does not know the key any more, the VPN goes off, the key is gone here, and the reason is `signed_out`, until somebody signs in. The service never goes on with the number that this computer had before. `balance_empty` and `account_frozen` end the VPN too, at the next try or about a minute after it happened, and it does not go on by itself when there is more: whoever switched it on did not ask for it to come back an hour later. `used_bytes`, `free_bytes` and `devices` are 0 then, `month_reason` is empty, and the two commands for a month are `not_understood`.

The key belongs to the account of the system that has brought it. That is the person at the screen, because nobody else is heard while one sits there. Where there is no screen, or several people have one each, it is whoever asks. Somebody else who sits down has their own: for them `signed_in` is `false`, their `on` is `signed_out`, and they see nothing of the balance. When they sign in, the key of the one before is gone here.

**Two people who are signed in, each with a screen** (remote desktop on a server of Windows): the VPN is that of the one whose key is here. For the other one `other` is `uses`. Their program takes nothing by itself, or two windows would take it from each other for ever. It says that somebody else uses the VPN, and gets a key of its own only when its person asks for it.

A Mac with a version from before the account (until 0.1.24) had a number and a free amount. After the update its VPN is off and says `signed_out`, also when it was on: then `was_on` is `true`, and the panel asks once for the sign-in. Its number stays in the file with the code of its month, because one may be paid on it and only our server knows; nothing is asked with it.

**Windows and Linux after such a version: whoever has paid keeps it until its end.** At the first start the service asks our server once whether a month is paid on the number, also with the codes that are there. While one is, the VPN goes on as before, `paid_until` says until when, and `signed_in` is `false`. When it is over, or nothing was paid, the number is not used any more, and the VPN asks for an account; if it was on, it goes off with `month_ended` or `signed_out`. Only our server ends it: with an answer that has no `paid_until`, or with a 401 that has our code `unauthenticated` in it. The clock of this computer and the 401 of a network in between end nothing. And the number with its codes is put aside then, not deleted: until somebody has signed in here the service asks about it once at each start and at most once an hour, and when our server says that it is paid after all, it counts again. It does not switch the VPN on by that. As long as our server has not answered, nothing is decided, and the VPN does not go on. The chosen place stays. Until the end the service takes no key: the answer to `sign-in` has `signed_in` `false` and `paid_until` then, or is `service_down` while nobody knows yet, and the app ends the key that it has just made.

The next two paragraphs are about that number, which a container still has.

**The free amount and a paid month belong to the number of this computer.** The service makes it at its first start and keeps it in `state.json` in its folder, for the system alone. Without that file it is a new computer, and the paid month is lost to it. So `uninstall` (the line "To take it away" above) leaves the file there with the number alone until somebody has signed in on this computer, and takes the keys, the codes and the key of the account out of it. A month that is paid then goes on after a new installation. Where somebody has signed in the whole file goes. Before that, on Windows and Linux, `uninstall` takes this computer out of their account, or says that it is still in it. Whoever installs or removes the service must not delete the folder. Only the same with `--forget` takes the number away too, or `apt purge` of the package, or the box in the window of Windows' package. A file that cannot be read is kept beside the new one, and the log says so.

**The code of a paid month** lies in the same file. Nobody gets it back over the socket, and it never stands in the log. Our server gets a fingerprint of it. The service asks with it at its first look, then about once an hour, and when the free amount is used up. When a person enters another code, it keeps the one before as well, until our server has said that nothing more is paid with that one.

**A network with a page to sign in, as in a hotel** (`sign_in`, always with `connecting`). When the tunnel gets no answer (on the way to "on", in another network, or about twenty seconds after something was sent, in some networks a minute or two), the service asks at the network card for the page with which macOS looks for such a network, `http://captive.apple.com/hotspot-detect.html`. When something else answers in its place, nobody gets out before they have signed in: the service takes its routes, names and firewall back. It tries the tunnel again every 30 seconds, whatever the page says, and at once when the page is gone, in another network and after a sleep. A menu opens the same address in the browser; the network answers with its own page.

**When nothing answers** and the computer is on its own connection already (a hotel whose page goes silent, our server away, a place where nobody is), the wish stays. The service tries again after 5 seconds, then after twice as long each time, at most every two minutes; in another network, after a sleep and when somebody asks for "on" at once. Only the person ends that, with `off`, or another person who sits down. The very first try of a person is the exception: when it does not work it is `failed`, and they decide. While the firewall is closed it stays closed.

**When another person sits down** at the computer (they sign in, or the user is changed), the VPN goes off within five seconds (`failed`, `other_person`). They have not asked for it, and it would be paid from the balance of somebody else. When the same person signs out and in again it stays on. On a Linux computer without a screen nobody sits down, and it stays on.

**The log** is for the system alone, and as a file at most 256 KB long. It says when the VPN went on and off and what went wrong, and never which place it was.

**On a Mac a new version comes by itself** ([ADR 0035](../adr/0035-the-vpn-takes-its-next-version-itself.md)). While the service changes hands, for a few seconds, a connection ends and nobody may answer: try again after a second. A VPN that was on is `connecting` with a `since` until the new version has it on again, and nothing leaves the computer past it. `version` says which one runs. The version before asks the new one for its status, over this socket, and takes its place back when it does not hear the right `version` and a `state` that fits. So no later version may change the place of the socket, that line or these two fields.

## The codes

The words are those of the iPhone app; `iogrid-vpn` says the same.

| Code | In words |
|---|---|
| `nobody_there` | Nobody is there right now. The computer in this place is switched off. Pick another one. |
| `no_answer` | This place does not answer. Pick another place, or try once more. |
| `share_used` | Your free 2 GB are used up. They begin anew on the first of the month. |
| `stopped` | We have stopped your VPN. Questions? Write to support@iogrid.org. |
| `network_stopped` | No new free share is open from this network. A paid month works here. Or try from another network. |
| `offline` | You are offline. Look at your network, then try again. |
| `service_down` | ioGrid does not answer. Try again in a minute. |
| `many_new` | Many are joining right now. Try again in a few minutes, or from another network. |
| `no_way_beside` | The VPN cannot protect this computer. Another VPN or a firewall is in the way. Switch it off, then try again. |
| `sign_in` | This network wants you to sign in first. You are not protected until then. After that the VPN goes on by itself. |
| `other_person` | Another person has sat down at this computer, so the VPN has gone off. Switch it on if you want it. |
| `interrupted` | The VPN has stopped by itself. You are on your own connection now. Switch it on again. |
| `no_month` | No paid month has this code. Please look at it again. |
| `month_full` | Five devices use this month already. Take one of them off, then this one can use it. |
| `month_worn_out` | Ten different devices have used this month, and it takes no more. The next month does. |
| `month_over` | The paid month is over. The next one counts here too, once it is paid. If it has a new code, enter that one. |
| `taken_off` | This computer was taken off the month. To bring it back, enter the code again. |
| `signed_out` | Sign in to use the VPN. On a Mac: This Mac was signed out. Sign in again. |
| `month_ended` | Your paid month is over. Sign in to go on. |
| `balance_empty` | Your GRID is used up. |
| `account_frozen` | We have stopped your account. Questions? Write to support@iogrid.org. |
| `broken` | That did not work. Try once more. If it stays so, restart the computer. |

`many_new` is the 503 `too_many_new` of our server ([the contract of the month](./vpn-month-v1.md)). A service until 0.1.24 says `service_down` for it.

As `error` come `not_allowed` and `not_understood`, after `places` also `offline`, `service_down` and `broken`, and after `month` and `month-off` these three, `many_new` and those of a month. A program that does not know a code treats it as `broken`.

A new field or a new code may come in this version. A field that is here keeps its name and its meaning.
