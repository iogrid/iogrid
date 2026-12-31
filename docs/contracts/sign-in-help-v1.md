# Help with signing in, version 1

This is the Mac of one's own person. An iPhone that has none can [find one](./sign-in-help-find-v1.md) whose owner lets other people in too; sections 3 to 5 hold for it as they stand here.

An iPhone asks the Mac of its own person for nine values that signing in to Apple needs. It asks through ioGrid, and **ioGrid cannot read the answer**. The tests of all ends read [`sign-in-help-v1/vectors.json`](./sign-in-help-v1/vectors.json); this text explains it.

| End | Code |
|---|---|
| The Mac's | `daemon/crates/sign-in-help` |
| Between them | `coordinator/services/build-gateway`, over [the line](./line-v1.md) |
| The iPhone's | the app on the iPhone. The tests of `daemon/crates/sign-in-help` hold a small one |

All keys and random bytes are base64url without `=`. In what is signed, `|` puts bytes one after the other and `00` is one zero byte; keys, the secret and the nonce are their raw bytes, `place` is its 32 letters, and a number has 8 bytes, the highest first.

The iPhone calls `https://build.iogrid.org`.

## 1. Keys

| Key | Whose | Where |
|---|---|---|
| Ed25519, `mac` | the Mac | made when the owner switches the service on, gone when he switches it off |
| Ed25519, `phone` | the iPhone | in its Keychain, this device only. With `place` and `mac` all that it keeps |
| X25519, `fresh` | the iPhone | new for **each** question, in memory only. So nobody can open a kept answer later |

`place` is 32 hex digits in lower case, drawn when the service is switched on. It says which Mac, and nothing about it. Off and on again is a new beginning: a new key, a new place, and nobody is let in.

## 2. Letting an iPhone in

The switch, the list of the iPhones and the QR code stand on one page that only the Mac itself can open. No server of ours and no page of our website can switch it on. Only the person who installed ioGrid can, from his own account there; for macOS a program that runs in that account is that person ([ADR 0011](../adr/0011-a-mac-joins-without-the-terminal.md)), so the icon at the top of the screen says when something was switched on. The code is good for five minutes and once, and a newer one ends it:

```
iogrid-help:1:<place>:<mac>:<secret, 32 random bytes>
```

`POST /v1/sign-in-help/<place>/join`

```json
{"v": 1, "phone": "...", "proof": "..."}
```

`proof` = HMAC-SHA256(secret, `iogrid sign-in help 1 join` `00` | place | mac | phone). ioGrid never has the secret, so it cannot put a key of its own in the place of one of the two.

The answer is `{"v": 1, "sig": "..."}`, signed by `mac` over `iogrid sign-in help 1 joined` `00` | place | phone. The iPhone keeps `place` and `mac` only when that is right.

An answer can get lost on the way. So the Mac gives the same answer again to the same `phone` with the same `proof`, until the five minutes of the code are over, unless the iPhone has been taken out meanwhile. That lets nobody else in and changes nothing in the list. Another `phone` gets nothing with a used code. The Mac knows this of the last iPhone that it has let in, in memory only.

A wrong proof does not end the code. The Mac takes five iPhones. Its page shows each with the day, and one click takes it out.

## 3. A question

`POST /v1/sign-in-help/<place>/ask`

```json
{"v": 1, "phone": "...", "time": 1798542000, "nonce": "...16 bytes", "fresh": "...", "sig": "..."}
```

`sig` is by `phone` over `iogrid sign-in help 1 ask` `00` | place | time | nonce | fresh.

The Mac looks at these in this order and answers when all of them hold:

1. The service is on, the Mac is not paused, and `place` is its own. Else `off`.
2. The question has at most 1 KB, `v` is 1, and all its fields are there and of the right length. Else `bad_question`. A field that the Mac does not know is left out.
3. The iPhone is let in and the signature is right. Else `not_let_in`.
4. `time` is at most 30 s from its own clock. Else `clock`.
5. The nonce is new. It is kept for 2 minutes, and not over a restart of the Mac's service. Else `mac_failed`.
6. This iPhone has asked fewer than 40 questions within 30 minutes from the first one. Else `enough`: after the 40th it waits 10 minutes, and then a new count begins. A question that comes later than 30 minutes after the first begins a new count too, but not during that wait.

Before it answers it looks again whether the service is on and the iPhone still let in: off, a pause and taking out count at once.

## 4. The answer

`200`, `application/octet-stream`:

| Bytes | |
|---|---|
| 8 | `IOGRIDH1` |
| 32 | the encapsulated key of HPKE, base mode, `0x0020 0x0001 0x0002` as in [`room-v1`](./room-v1.md) |
| 64 | Ed25519 by `mac` over `iogrid sign-in help 1 answer` `00` \| place \| nonce \| fresh \| the 32 bytes above \| the closed bytes below |
| the rest | one closed piece |

`info` of HPKE = `iogrid envelope 1 sign-in help` `00` | place | nonce | fresh. There is no additional data.

Inside is JSON, nine texts and two numbers:

| Field | |
|---|---|
| `one_time_password`, `machine_id` | from Apple's own framework on this Mac. The first is another one every 30 seconds |
| `serial_number`, `machine_number` | of this Mac |
| `model`, `macos`, `build`, `cfnetwork`, `darwin` | what the Mac says about itself to Apple |
| `time` | when they were read, in seconds since 1970 |
| `version` | 1 |

**The iPhone checks the signature first, opens, uses it for at most one minute, in memory only, and wipes it.** Nothing of it goes to the Keychain, the disk, a log or the text of an error.

## 5. When there is no answer

`{"error": {"code": "...", "message": "..."}}`; the message is a sentence for the person.

| | `code` | From | |
|---|---|---|---|
| 503 | `mac_gone` | ioGrid | The Mac sleeps, is off, or does not help any more. ioGrid cannot tell these apart, because it keeps no list of the Macs that help |
| 403 | `not_let_in` | Mac | This iPhone has to be connected at the Mac again. Only this one says so |
| 409 | `clock` | Mac | The clock of the iPhone or of the Mac is wrong |
| 423 | `off` | Mac | Switched off or paused at the Mac |
| 426 | `macos` | Mac | This macOS does not give it. The Mac's program knows macOS 15 to 26 |
| 429 | `enough` | Mac or ioGrid | Again in ten minutes |
| 400, 408, 413 | `bad_question` | Mac or ioGrid | The question did not arrive whole, cannot be read, or is too long. The Mac says 400 for all of these |
| 502 | `mac_failed` | Mac or ioGrid | The Mac could not say it. Never why: a reason could hold a value. Also when its owner has not signed in at the Mac since its last start |

ioGrid repeats no question. A question has at most 1 KB, an answer 8 KB. ioGrid's own limit is 60 questions in a minute for each `place`.

## 6. What stands where afterwards

| | Keeps |
|---|---|
| ioGrid | while the Mac is connected and in memory only: which `place` it is. In the log: that a question came, when, and which row of the table above it ended with. No `place`, no key, no nonce, no address of the iPhone |
| The Mac | its own key and `place`; the public keys of the iPhones that are let in, with the day, and of those that were removed; the minute in which it helped last. All of it is gone when the service is switched off or the program is taken away |
| The iPhone | its key, `place`, `mac` |

## 7. Between ioGrid and the Mac

The line of [`line-v1`](./line-v1.md), with the field `help` in its `hello`: the `place`, only while the service is on. ioGrid asks the Mac with `POST /v1/help/<place>/join` or `/ask` on that line, body and answer unchanged. When the switch changes, the Mac opens a new line. While one Mac has a `place`, another one that names it does not get it.

## 8. Not in version 1

A Mac of somebody else: that is [an addition](./sign-in-help-find-v1.md) of its own, with a switch of its own. While that is off there is no way to be let in but the QR code at the Mac itself.
