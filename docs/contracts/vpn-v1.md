# The VPN through one's own home, version 1

An iPhone, iPad or Mac goes into the internet through a computer of the same person at home. Websites then see that home. Why it is so: [ADR 0020](../adr/0020-the-vpn-through-ones-own-home.md).
The tests of both ends read [`vpn-v1/vectors.json`](./vpn-v1/vectors.json). A message changes there first.

**State:** built, off, and never tried on a real iPhone. Section 7 says what it takes to switch it on, and section 8 what only a real device can show.

```
iPhone ──HTTP/2, CONNECT──▶ program-gateway ──the line──▶ the computer at home ──▶ the website
        with its pass                         POST /open     its guard
```

| Part | Code |
|---|---|
| The door for the devices, the passes, the settings file | `coordinator/services/build-gateway/internal/vpn` |
| The computer's end and its guard | `daemon/crates/line/src/own_devices.rs`, `daemon/crates/routing/src/egress.rs` |
| Who asks, and where a computer stands | `coordinator/services/gateway-bff/internal/handlers/vpn_home.go` |
| The page | `web/src/app/(mine)/use/vpn`, `web/src/components/vpn` |

## 1. The words

- A **device** is one iPhone, iPad or Mac that has a settings file.
- A **pass** lets one device through one computer. It has 43 letters, stands in the settings file, and we keep only its SHA-256.
- The **yes** is the owner's, given at the computer itself: on a Mac on the page that its ioGrid sign opens, everywhere with `iogridd configure --own-devices yes`. No server of ours can give it. It belongs to the account in which the computer is, and ends when the computer gets another id.

## 2. The settings file

Apple's settings for a relay (`com.apple.relay.managed`, from iOS 17 and macOS 14 on), with one address of ours for HTTP/2, the pass in the header `Iogrid-Pass`, and our own website left out, so that the page can always be reached.
It is made with the pass, goes out in the answer to that one `POST`, and is kept nowhere. There is no way to get it a second time: a new one is a new pass.

## 3. From the device to us

HTTP/2 over TLS on port 443, at a name of its own, which the edge passes on without opening it.

```
:method CONNECT
:authority shop.example:443
iogrid-pass <43 letters>
```

`200` and then the bytes of the connection in both directions. Anything else is a refusal, with `Proxy-Status` (RFC 9209):

| Status | `error=` | When |
|---|---|---|
| `403` | `http_request_denied` | no pass, a pass that was ended, the computer is somebody else's by now or in a country where we do not offer it, or today's amount is used up |
| `403` | `destination_ip_prohibited` | a target that is refused, here or at the computer |
| `400` | `http_request_error` | no target |
| `502` | `dns_error` | there is no such name |
| `503` | `destination_unavailable` | the computer is silent, asleep, paused or switched off |
| `503` | `connection_limit_reached` | no place was free within 10 s, or the device has 128 connections open and waiting (section 4). With `Retry-After: 1` |
| `504` | `connection_timeout` | the website does not answer |

No other method, no HTTP/1.1. No UDP in version 1: calls and some games do not go through.

Whatever ends a pass, its computer or its amount ends what is open as well, at once in the program that hears of it and within 10 s in any other. Whose the computer is and in which country it stands is asked again every 10 s while something is open; the answer of providers-svc counts for a minute. A computer that is taken to a country where we do not offer it carries nothing there, and carries again when it is back: the pass stays.

## 4. From us to the computer

One request over [the line](./line-v1.md) for each connection, to the run `6f776e2d646576696365732d76312d31` ("own-devices-v1-1"). No order ever has this id. Another kind of customer would get another id, and this version of the program does not know it.

```
POST /open
Iogrid-To: shop.example:443
```

The body of the request is what the device sends, the body of the answer is what the website sends. Both flow as they come, and HTTP/2 slows a sender down. The end of the request's body closes the way to the website and leaves the way back open.

`200` when the connection stands, else the word in `Iogrid-Why`:

| `Iogrid-Why` | Status | |
|---|---|---|
| `refused` | `403` | the guard lets nobody there |
| `not_found` | `502` | |
| `no_answer` | `504` | not within 10 s |
| `busy` | `503` | 128 are open |
| `not_yet` | `503` | the computer does not know yet under which address the home is seen, so it cannot tell what belongs to it |

Without the owner's yes, and while the computer is paused, the run is not there: `404` with `Iogrid-Line: no-run`.
A `POST /open` without a target asks only whether the yes stands. `refused` means that it does, `Iogrid-Line: no-run` that it does not.

**One line for all of the computer.** The same line carries the requests for customers' programs; the id of the run tells them apart (`own_devices::keep`).

**The owner's own devices never take a place of a paying customer.** A phone opens dozens of connections and leaves them open, so this run has places of its own, beside those of the customers and counted apart:

| | Open at once |
|---|---|
| Customers' programs, on one line | 128, and 16 for each run, as line-v1 says, whatever this run does |
| This run, on the same line | 128 beside them. So a line takes 256 requests of HTTP/2 |
| Our door, through one computer | 96, all devices of its owner together. What is left to 128 is for the question whether the yes stands, and for a connection that ends at the computer a moment later than at our door |
| One device | 128, open and waiting together |

**No device keeps all places.** Alone it may have them all. When another device of the same person comes and none is free, the device with the most gives one up, until both have the same number: the connection through which nothing has gone for the longest time ends, as if it had been cut.

**Full means wait, not stall.** A connection that finds no place waits for one at our door, up to 10 s. The next one goes to the device that has the fewest, and there to the connection that has waited longest. After that it is `503` with `connection_limit_reached` and `Retry-After: 1`. The same answer comes when the line or the computer says that it is full. Nothing waits in the line itself, where nobody would see it.

What the two share is the width of the home's internet: places keep a customer's request from being refused, not from being slower while the owner loads a film.

## 5. The guard at the computer

It is the last word: also a server of ours that has been taken over gets no further. It looks a name up once and connects to exactly the address that it has checked. Refused are

- every address that is not of the public internet, and all of IPv6;
- the networks of the computer, the address of the home and the 256 around it: the router answers on it from the inside;
- the address of our server: a device that comes through it would go round in a circle. (On [the direct way](./vpn-way-v1.md) it may.)
- names that only the home knows;
- the ports for mail (25, 465, 587, 2525) and those that routers take part in.

Nothing leaves before the home's address is known. When the yes is taken back, everything that is open ends at once.

**No target is written down**, neither at the computer nor by us: no log, no table, no trace. We keep for each device how many bytes went through, and when it was last used.

## 6. The routes for our page

At program-gateway, with the service token. gateway-bff says who asks.

| Route | Does |
|---|---|
| `GET /internal/v1/owners/{owner}/vpn?computer=…` | `on`, `not_offered_in`, `gb_a_day`; `lines`: which of these computers have said yes and are there; `devices` |
| `POST /internal/v1/owners/{owner}/vpn/devices` | `{"computer", "computer_name", "name"}`: `201` and the settings file, once. Whose the computer is and where it stands we ask providers-svc ourselves |
| `DELETE /internal/v1/owners/{owner}/vpn/devices/{id}` | `204`, or `404 not_found`. What is open ends at once, and nothing of the device is kept but the number of bytes that it has used that day, until the day is over |
| `DELETE /internal/v1/owners/{owner}/vpn` | `204`: all devices of somebody who deletes the account, what they have open, and those numbers. It may be called again, and also where the VPN is off |

Refusals: `503 vpn_off`, `403 not_offered` (the law of the country), `403 not_yours`, `409 no_line` (no yes yet, or asleep), `409 too_many` (10 devices), `400 bad_request`.

A device has 10 GB a day, both directions together, until midnight UTC. **Ending and adding one gives no new amount:** a device that is added after another one was ended the same day goes on with what that one had left, and what still arrives for the one that was ended counts there as well. After that it has no internet at all, for it must not go out through our server instead. The page says so before it gives the file, and when it has happened: until which hour, and how to take the settings away.

**Who sees what**

| | Which addresses are visited | Whose device, from where |
|---|---|---|
| The owner of the home | is the same person | |
| **We** | **yes, while a connection opens and stands**: its name and port, and what goes through it if it is not encrypted. In no table, no log and no trace | the device's internet address while it is here; the account |
| The home's internet provider | what it sees of every computer there | no: only that the computer has a line to us |
| The network that the device is in | no | that it has a connection to us |

The computer at home looks names up as every program on it does. We keep the name of the device and of the computer, the hash of the pass, when it was made and last used, and the bytes of today; nothing is paid for it, so no bill needs more. All of it goes when the device is ended, but the bytes when that day is over.

That our server can see the names is a gap. To close it the device would have to lock each connection for the computer at home and not for us. The direct way does that; whether Apple's settings can do it with two relays in a row, needs a trial with a real device. Until then the page says it before somebody gets the file.

## 7. What an installation sets

`PROGRAM_GATEWAY_URL` at gateway-bff. Without it the page says that the VPN is not open.

| Setting of program-gateway | |
|---|---|
| `PROGRAM_GATEWAY_VPN` | `on` or `off` (default). Off: no port is open, every route says `vpn_off`, and the page says so |
| `VPN_ADDRESS` | the name for the devices, for example `home.example.org` |
| `VPN_LISTEN_ADDR` | `:8443` |
| `VPN_CERT_PATH`, `VPN_KEY_PATH` | its certificate, as files. They are read again when they change |
| `VPN_OUR_DOMAINS` | our own domains, with commas: they go around the VPN, and nobody reaches them through it |
| `VPN_NOT_OFFERED_IN` | countries, in place of the list in `coordinator/shared/ownhome` |

And at the edge that name on port 443, passed on without opening TLS, to port 8443. A NodePort is never needed.

**The order to switch it on.** Until the last step nobody sees a difference.

1. The DNS record of the name, to the edge.
2. `infra/k8s/traefik/ingressroutetcp-own-home-vpn.yaml`: the route and the certificate. Wait until the Secret `iogrid-home-tls` is there.
3. program-gateway with one pod, `PROGRAM_GATEWAY_LINE=on` and `PROGRAM_GATEWAY_VPN=on`. It makes its table by itself. Its log names a setting that is missing, and it does not start then.
4. A version of iogridd that has this way, on the computers at home. Without the owner's yes there it opens nothing.
5. `PROGRAM_GATEWAY_URL` at gateway-bff. Now the page offers it.

Back: take step 5 away, then `PROGRAM_GATEWAY_VPN=off`. `PROGRAM_GATEWAY_URL` stays at gateway-bff as long as `vpn_devices` has a row: without it an account that is deleted leaves its devices there. The devices keep their settings and have no internet until these are taken away: the page has to say so before.

## 8. What only a real device can show

- Whether an iPhone takes the file as the answer to a form.
- **A Mac through itself.** The page gives no file to the Mac that is the computer at home, but somebody can say that it is another one, or carry the file over. Then everything goes to us and back for nothing, and the line of its own program may want to go through the relay that it carries. Try it once on a Mac, and see that the line comes back when the settings are taken away.
- Whether 96 places are enough for a phone, a tablet and a Mac at the same time.
- What the device does with `503` and `Retry-After`.
