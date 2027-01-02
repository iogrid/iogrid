# direct-v1: from the customer's program straight to the computer

Version 1, 2027-01-02. Refs #1222. Why: [ADR 0038](../adr/0038-every-service-goes-directly.md). Nothing of it is switched on.
It adds to [`vpn-way-v1.md`](./vpn-way-v1.md) (the way), [`line-v1.md`](./line-v1.md) section 5 (the form of a request) and
[`programs-v1.md`](./programs-v1.md) section 7 (the units). What is not said here is as it is said there.

**Words.** The *door* is our program beside the customer's program. The *computer* is the provider's, with `iogridd`. The
*desk* is the part of `iogridd` that answers the door. A *pass* lets one door to one computer. A *receipt* says what the door owes.

[`direct-v1/vectors.json`](./direct-v1/vectors.json) has for each format good and bad examples with fixed keys, and examples of the units.
Go (`coordinator/shared/direct`) and Rust both test against it. A bad one is refused with one of four words: `form`, `signature`, `early`, `old`.

## 1. The door asks for a pass

First, once and without a key: `GET /v1/direct/start` → `{"stun": ["host:port", "host:port"], "oldest_door": "1.0"}`. With these it measures `reach` and `v6`.

Then `POST /v1/direct/passes`, with the customer's API key as today (`Authorization: Bearer iog_...`). All of `/v1/direct` is program-gateway's, at `https://build.iogrid.org`.

```json
{"kind": "ai", "model": "whisper-small.en", "key": "<WireGuard key>", "signs": "<Ed25519 key>", "reach": "usual", "v6": false, "not": ["<jti>"]}
```

| Field | |
|---|---|
| `kind` | `ai` with `model`; `program` with `program`; `build` with `build`; later `web` with `country` |
| `key`, `signs` | public keys that the door made at its start and holds only in memory; base64url without padding, 32 bytes |
| `reach`, `v6` | section 3 |
| `not` | passes whose computer the door does not want: it did not answer, or the door has it already and wants a second one. At most 8. Only passes of the same API key count, and being named here ends no pass |

`201`:

```json
{"pass": "<text>", "computer": "<WireGuard key>", "way": "wss://api.iogrid.org/v1/vpn/way", "run": "<run>", "expires_at": "2027-01-02T15:10:00Z", "most": 1000}
```

| Answer | Reason in `error` | The door |
|---|---|---|
| `400` | `bad_request`, also without the header `Iogrid-Door` (section 8); `door_too_old` | says it and stops |
| `401`, `402`, `403`, `429` | as the same call says today (`programs-v1.md` section 6) | passes it on |
| `429` | `too_many_passes`: the limit below | passes it on |
| `403` | `receipts_missing`: computers of three other owners miss the receipts of this workspace (section 6) | passes it on |
| `503` | `model_not_ready`, `model_busy`: as today | passes it on |
| `503` | `no_direct_way`: computers are there, but none that can be reached from this network and is open to this door (section 6). `"through": true` says that the old way is still there | takes the old address while `through` is true, else passes it on |

An error has the form of all of `/v1/ai`, so the door can hand it on as it is: `{"error": {"code": "no_direct_way", "message": "...", "type": "...", "param": null}, "through": true}`.

At most 16 ways for one API key and one `kind` at the same time. A way is one door (`signs`) to one `run`, and it ends with its last pass.
So a renewal takes no second place, and two models on two computers each are four. Nothing of this answer names the computer or its owner.

**Which computer.** One to which this door has a pass already, of several the one whose pass ends first: so a renewal keeps its computer,
and the tunnel stays. Else one that can be reached directly before one over a computer that passes on. A computer with a pass is not
taken from others: it does one call after the other, as today. One that misses receipts comes after the others, or is left out (section 6).

**`most`** is a quarter of the customer's free credit, at least 20 units and at most 1,000, so that the next pass and another order find
something too. A new way also leaves 20 units for each of the 16 that may still come: with 320 units all 16 work. When less than 20 are
free it is `429` `credit_in_use` while other work of the customer holds the rest, else `402`.

**While it is off**, `start`, `keys` and `passes` say `503` `programs_off`. Receipts are still taken, and passes from before are settled.

## 2. The pass

A JWT with Ed25519. Its head is compared byte for byte: `{"alg":"EdDSA","kid":"<kid>","typ":"iogrid-direct+jwt"}`. At most 2,048
characters. Any other field, a field twice, or a missing one: refused.

| Field | |
|---|---|
| `iss` | `iogrid` |
| `jti` | 32 hex digits; it is the number of the call in the ledger too |
| `iat`, `exp` | seconds; `exp - iat` at most 600. A reader whose clock is up to 60 s behind `iat` takes it. From `exp` on nobody does |
| `from`, `signs` | the two keys of the door |
| `to` | the WireGuard key of the computer |
| `to_id` | which computer that is, in 32 hex digits: the first 16 bytes of SHA-256 over `iogrid computer 1`, a zero byte, `jti` and the computer's id. It tells the id to nobody who does not know it. vpn-svc looks at it: any computer can name the key of another one, but only with its own credential |
| `kind`, `run` | what the door may ask there, and for which run. For `web`, `run` is empty |
| `most` | units (`ai`), bytes (`web`), 0 where time is charged (`program`, `build`) |
| `own` | true: the customer's own computer. Free, no receipts, and `most` does not end it |
| `for` | the mark of the customer that the computer gets today as `Iogrid-For` |

The public keys: `GET /v1/direct/keys`, a JWK set, `Cache-Control: max-age=600`. A reader keeps the last good set for 24 hours.
**Whoever checks a pass** checks head, signature, time, `to` = own key, and that the other end has proved `from` (the WireGuard
handshake does that). A pass for other keys is worth nothing to whoever finds it.

**Renewed** at 5 minutes, or when 80 of 100 of `most` are signed: the door asks for another pass with the same `key` and `signs`
and lays it down through the tunnel (section 5). The tunnel stays. Each pass has its own account and its own receipts.

## 3. The introduction (added to `vpn-way-v1`)

The door opens `way` with `Authorization: Bearer <pass>`. vpn-svc checks the pass and brings it to the one computer with the
key `to` and the mark `to_id`. The line ends with the pass: the door comes again with its next one, and what goes directly stays.

| Word | From | New fields |
|---|---|---|
| `home` | computer | `reach`, `v6`; `customers` = true: its owner has agreed (ADR 0038); `carries` = true: it passes on for others |
| `device` | device, guest, door | `reach`, `v6` |
| `meet` | us to the computer | `pass`: the whole text. The computer checks it again itself |
| `via` | us to both ends | `conn`, `leg`, `psk`: another way for `conn`, over a computer that passes on |
| `carry` | us to that computer | `legs`: two of `{leg, psk}`, `until` |
| `no` | us | `why` also `no_direct_way`, `pass` |

`reach` is measured with the two STUN addresses of today: `usual` = the same outer port for both, `hard` = a port for each,
`none` = no answer. `v6` = it has a public IPv6 address. Without the field: `usual`, `false`.

| The two ends | How |
|---|---|
| both `v6`; or not both `hard`, and none is `none` | directly |
| both `hard` | over a computer that passes on |
| one is `none` | not at all: `no_direct_way`. A network without UDP is told so when the door starts |
| said directly, and not open after 5 s | over a computer that passes on; the direct way is tried again as in `vpn-way-v1` |

**Our server carries no packets.** In binary messages it passes on only what begins with `iog1` after the head of 6 bytes, each at
most 1,024 bytes, at most 64 KB a minute for one `conn`. The rest is dropped and counted in `vpn_way_refused_total`. The one exception is our
own visit (`vpn-way-v1` section 7). This is so for doors from the first day, and for own devices and guests before `VPN_DIRECT` goes on.

## 4. A computer that passes on

It opens one UDP socket for each `carry` and makes the way to each end as a home does today: the same sealed words, with `leg` and
its `psk` in place of `conn`. When both are open, it sends each datagram from one end that does not begin with `iog1` to the
other, unchanged. It answers nothing to an address that has not shown the right tag.

- It has no key of the tunnel, so it can neither read nor change anything. It sees two addresses, sizes and times.
- At most 4 pairs, 20 Mbit/s together, 50 GB a month, each up to `until` (10 minutes, renewed by `carry`).
- It never belongs to the owner of one of the two ends. It earns nothing in version 1.
- A guest who hides (`hide`) always goes over such a computer, and never directly.

## 5. What the door says to the desk

HTTP/1.1 inside the tunnel, to `198.18.111.1:80`. Nothing else is open to this door there; only with `kind` `web` does the computer
make ways into the internet too, with the lists and limits of guests.

| Request | |
|---|---|
| `PUT /v1/pass` | the text of the next pass: `204`, or `403` with the reason. It must name the same `from`, `to`, `kind` and `run` |
| `ANY /v1/runs/<run>/http/<path>` | as in `line-v1` section 5, with its limits; for `ai` and `program`. Another run than the one of the pass: `404` |
| `PUT /v1/receipt` | section 6: `204`; `409` when it is lower than one before; `400` when it is not signed right |
| `GET /v1/status` | `{"jti", "counted", "signed", "expires_at"}` |
| `PUT /v1/builds/<run>/source` | with `Content-Range`; `HEAD` says how much is there. At most 300 MB, SHA-256 as ordered |
| `GET /v1/builds/<run>/artifacts/<name>` | with `Range`; `202` while it is not there yet |

Without a pass that is still good: `401 pass_over`. Running answers are finished for 60 more seconds.

## 6. The receipt

```text
1.<jti>.<amount>.<signature, base64url>      signed: "iogrid receipt 1" 00 | jti, 16 bytes | amount, 8 bytes, big endian
```

`amount` is everything that was used under this pass up to now, never only the last call. So a lost receipt costs nothing: the
highest one counts.

**The door** signs what it has counted itself, right after each answer. It counts with the units of `programs-v1` section 7: characters
that it sent, length of the sound that it sent, and for an answer in words what the computer says, but never more than one
token for each byte in or out and 256 tokens of its own for each call. It never signs more than `most`.

**The computer** counts too. While an answer that ended more than 5 seconds ago is not in a receipt, it takes no new one: `402
receipt_missing`. For `web` the measure is 16 MB instead of 5 seconds. At `most` it takes nothing new: `402 pass_used_up`.
It refuses a call of which it can see that it does not fit into the rest of the pass with the same `402 pass_used_up`, before it does
anything for it, and the door then asks for a new pass. A door asks for the next pass before the rest is too small for its call.

**The computer hands in** the highest receipt: `POST /v1/direct/receipts` at program-gateway with the computer's own credential,
`{"receipts": [{"receipt": "1...", "counted": 41, "ended": false}]}` → `204`. Once a minute while the amount grows, and at the end of
each pass with `ended`. Until it is taken it is tried again, up to 5 hours after `exp`, also after a start.

- A pass under which no receipt came is handed in with its number: `{"jti": "<jti>", "counted": 3, "ended": true}`. Only so do we know
  that somebody used a computer and signed nothing. One that nobody used ends with `"counted": 0`, and the customer gets its hold back at once.
- At most 100 in one request. One that is wrong, or of a pass to another computer, is passed over, and the others count. `503` is the only
  answer after which the same is sent again.
- After `ended` nothing more counts for this pass. An own computer hands in nothing.

**program-gateway** opens one hold in the ledger for each pass (`jti`, `most`) before it signs the pass, and closes it with the highest amount
that is signed by `signs`: at `ended`, or 15 minutes after `exp`, or 15 minutes after it is back when it was away. Without any receipt it
closes with 0. Who gets how much of it is as today.

- The sum is fixed first and told to the ledger after that, until the ledger has taken it. So it is the same sum each time, and it counts once.
- The ledger gives up such a hold by itself after 6 hours, for 0. So nobody loses anything while program-gateway is away for less than that.
- **A pass whose receipts are missing** is over, and the computer counted something and less than half of it is signed. Each counts for 24 hours:

  | Missing | What happens |
  |---|---|
  | one, of this workspace at this computer | the computer is chosen for this workspace only when no other one can do the work |
  | two | it is not chosen for this workspace |
  | at computers of three different owners; whoever asks, and everybody who has asked for this workspace, is none of them | the workspace gets `403` `receipts_missing` |
  | one computer says it of three workspaces | it is chosen last for everybody, and our log names it |

- **What a door has not signed** at one `run`, of the passes that stand and of those that ended in the last 24 hours, is at most 2,000 units: above
  that this door gets no pass to it. A pass that stands counts with everything that is not signed yet. So a door that never signs is through after three passes.
- Who closes the workspace, or leaves, ends its passes at once. What was signed until then counts. The computer hears nothing of it:
  the pass still opens it until `exp`, free of charge.

## 7. How the door looks to the customer's program

`iogrid-door` listens on `127.0.0.1:8087`, `IOGRID_DOOR_LISTEN` changes that, and never on an address that others reach unless it is
told so. It has no key of its own: each request brings its `Authorization`, as today.

| Before | With the door |
|---|---|
| `https://build.iogrid.org/v1/ai/...` | `http://127.0.0.1:8087/v1/ai/...`: same paths, same bodies, same answers |
| `https://build.iogrid.org/v1/programs/<id>/http/...` | `http://127.0.0.1:8087/v1/programs/<id>/http/...` |
| `iogrid build` | the same command; the door is in it |

- `GET /v1/ai/models` and the orders of programs it passes on to us: that is no content.
- Every answer has `Iogrid-Way: direct`, `passed-on` or `through`. `GET /healthz` says whether UDP works here and how many ways stand.
- It keeps a tunnel for 10 minutes after the last call. With more than 4 calls a minute it holds a pass for a second computer ready. When the first
  does not answer before the first byte of an answer, the call goes once to the second, as our server does today.
- For one API key and one model it uses one computer as long as that answers.

## 8. Versions

The door says `Iogrid-Door: <version>` with each question for a pass. A computer whose `home` has no `customers` gets no door. New fields may come in `201`,
`home`, `device` and `meet`, and are passed over by whoever does not know them. A change of the pass or of the receipt is version 2.
