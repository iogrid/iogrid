# One paid month of the VPN for several devices, version 1

Whoever has paid a month uses it on **five devices at the same time**: iPhone, iPad, Mac, Windows, Android, Linux. He carries a code from one to the other. Why it is so: [ADR 0004, section 10](../adr/0004-paying-for-builds.md#10-a-month-of-the-vpn). The server's end is `coordinator/services/vpn-svc/internal/server/month.go`. The iPhone app had its end until version 2.5; since 2.6 it asks for the sign-in instead ([account-app-v1](account-app-v1.md)).

## 1. The code

20 letters of `0123456789ABCDEFGHJKMNPQRSTVWXYZ`, from the system's source of randomness: 100 bits. An app shows them in groups of four (`7K3M-…`) and as a QR code of `iogrid-month:` and the 20 letters. Whoever types may use small letters, spaces and dashes, `O` for `0`, `I` and `L` for `1`.

`fp(what, x)` is SHA-256, as 64 small hex letters, of `ioGrid VPN month, `, `what`, a line feed and `x`.

| | |
|---|---|
| The secret of the first month | `s1 = fp("code", code)`, the code in capital letters without dashes |
| Of each month after it | `s2 = fp("next", s1)`, and so on, up to 120 |
| With which month *n* is paid | `fp("paid", fp("open", sn))` |

To check a program: the code `0123456789ABCDEFGHJK` gives `s1` = `86e286c9f691e82c03ff0058b133cf503db7865f552633f83fbf2caa1bcdae0e`, `s2` = `010e0b84123ef4da3d54aa07b2bd72ad9db343570bf23294ac2c1d90806d02a2`, and the first month is paid with `7c887656f2785f4cdca309d28cdbeba1259d3b8e72672884c2de6f456af8068f`.

A device keeps the code for ever, where the system keeps passwords, and shows it only to its owner. A code with which a month was paid on this device stays there, also when its owner enters another one or somebody takes the device off. The device asks with it too, and drops it only when the answer is `404`, or `"complete": true` and no `devices`: then no month of it runs or begins later. So a payment whose answer was lost is opened in any case. Somebody who wants a new code pays his next month as the first one of it; the month that runs keeps its own. It goes to us in no form: we get `s1`, in the body of the two calls below and nowhere else.

The website sells a month too (`iogrid.org/balance/vpn`, `web/src/lib/month.ts`) and is no device. It makes the code in the browser and sends only what a month is paid with: no code, no `s1`, and nothing to the two calls below. A browser may lose what it keeps, so its buyer keeps the code himself before the button that pays is there.

## 2. The calls

Both to `https://api.iogrid.org`, with the device's own key for the VPN as `api_key`. Never with the sign-in of a person.

**`POST /v1/vpn/months`** `{"api_key", "secret": s1, "kind"}`: when somebody enters a code, at every start of the program, and after a payment. `kind` is `iphone`, `ipad`, `mac`, `windows`, `android` or `linux`, and always there: without it our server takes the app for version 2.4, whose month is for one device.

| Answer | Meaning |
|---|---|
| `200` | `paid_until` (missing when no day is paid), `used_bytes` and `free_bytes` of the free share, `months`: how many are paid of this code, so the next one is paid with month `months + 1`; `complete`: `false` while we do not know whether one more is paid; `devices`: `[{"device", "kind", "this"}]`. `device` is a name for its place on the month that runs, in the next month it is another one, and nothing follows from it. No `paid_until`, an empty `devices` and `"complete": true`: the month of this code is over, and whoever enters it has to hear that. An empty `devices` and `"complete": false`: nobody knows whether it goes on, so the app changes nothing and says that we do not answer |
| `404` | Nobody has paid a month with this code |
| `409` `taken_off` | This device was taken off. Stop using the code; only whoever has paid with it keeps it. When a person enters it again, send `"back": true` |
| `409` `month_full` | Five use it. `devices` says which: let the person choose one to take off, then ask again |
| `409` `month_worn_out` | Ten different ones have been on this month. The next month takes new ones |
| `503` `too_many_new` | The key is new, and too many others from the same network have begun just now. Nothing is wrong with the phone or the code. Say: "Many are joining right now. Try again in a few minutes, or from another network." A paid month is not refused this way, except for a code with which a program makes keys without end. `POST /v1/vpn/sessions/mobile` has the same answer. It can also say `403` `network_stopped`: we give no new free share to this network for a time. Say: "No new free share is open from this network. A paid month works here." These two calls never say it, and after a `200` the device connects |

Each refusal is JSON with a `code`, and a `message` to show. That of the `404` is `not_found`; a `404` without it is not ours and says nothing about the month. The same call again changes nothing.

**`POST /v1/vpn/months/take-off`** `{"api_key", "secret": s1, "device"}`: takes that one off, and without `device` the one that asks. `204`, also when it was off already; `404`: it was never on this month. Its connections end at once.

A device on a month has three connections at most. With a fourth one the oldest ends.
