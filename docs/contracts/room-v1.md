# The room, version 1: its pass and the closed envelope

How a customer's content reaches one piece of work on somebody's computer so that nobody on the way can read it, and how the customer knows what kind of computer it is.
Why it is so, and what can go wrong: [ADR 0021](../adr/0021-the-pass-of-a-room.md). The tests in Go, Rust and TypeScript read [`room-v1/vectors.json`](./room-v1/vectors.json). A format changes there first.

**State:** the formats, the table and the libraries are there. **No service signs a pass, no computer asks for one, and nothing is closed with it yet.** Nobody can get a level above `standard`: there is no proof that we could check.

| End | Code |
|---|---|
| Checks a pass and closes an envelope: our doors, the order tool | `coordinator/shared/room`, `cmd/iogrid/room.go` |
| The same in a browser | `web/src/lib/room.ts` |
| Checks proofs and signs passes | `coordinator/services/providers-svc/internal/proof` |
| The room: makes its key, asks for passes, opens | `daemon/crates/pass` |

## 1. The words

- A **room** is the place for one piece of work on one computer: one run of a program, one build, one phone. Its disk is encrypted with a key that exists only in memory. It is gone when the work ends.
- The **key of the room** is a pair of keys (X25519) that the room makes when it begins. The private half never leaves it.
- A **proof** is what the computer shows of itself, made by its hardware or its system and not by us.
- A **pass** is our signed answer: this key belongs to the room of this run, on a computer of this level, for the next 10 minutes. *Pattern: passport model of RFC 9334, section 5.1.*
- A **door** is everybody who decides something by a pass: our own services, the customer's tool, the customer's key service. A door checks a pass by itself and asks nobody.
- An **envelope** is content that is closed for one key. *Pattern: envelope encryption.*
- Ids of orders and runs have 32 hex digits, in small letters. `base64url` is always without `=`, and there is one way to write each value: any other is refused.

## 2. The levels

| Level | What the computer has shown | What its owner can still do |
|---|---|---|
| `standard` | **Nothing.** It says itself that it has a room, and which version of our program it runs | With knowledge and effort, read what is running |
| `sealed` | By a proof from its hardware: the protection of its system is on, and our unchanged program looks after the room | What a fault in the system allows that is not repaired yet, and laboratory work on the hardware |
| `encrypted-memory` | All that `sealed` asks for, and by a proof from its processor that the memory of the room is encrypted with a key that the owner does not have | Laboratory work on the hardware. **Reserved: nothing is built** |

Each level includes the one before it. A room keeps its level: it can neither rise nor fall while the room lives. What the levels promise, and what has to be measured before one is offered, is decided in [ADR 0022](../adr/0022-what-keeps-content-from-the-owner.md).

**`checked` stands beside the level and says something else:** ioGrid knows the person who owns the computer. It is a fact about a person, the level is one about a machine. For something private ask for both. Settings and keys go to `checked` or `sealed` computers only.

## 3. What a pass does not prove

A door says this to the customer in its own words, before the order:

1. **At `standard` it proves nothing about the computer.** Also the version is only what the computer says.
2. It is as good as the maker of the proof. Our server asks for a lowest version of the computer's system and raises it when a fault is repaired. The pass does not name that version.
3. It is as good as we are. Whoever has our signing key can sign a pass for a key of their own.
4. It is up to 10 minutes old.
5. It does not say who or where the owner is, on purpose: the owner has privacy, too.
6. It does not say that a result is right, or that the computer stays.
7. It says nothing about the customer's own program and what that sends out.
8. An envelope hides content. It does not hide how long the content is, when it was sent and for which order.

## 4. The pass

A signed text of RFC 7515 with three parts: `<head>.<body>.<signature>`, each in base64url, at most 2048 characters together. The signature is Ed25519 (RFC 8037) over `<head>.<body>`.

**The head is exactly these bytes**, with the id of the key (43 characters) in it. A door compares and does not choose anything by it:

```
{"alg":"EdDSA","kid":"<id of the key>","typ":"iogrid-pass+jwt"}
```

**The body** is one JSON object. Every field is needed, and one that comes twice is refused. Names are compared to the letter, and a time is written with digits only. One that a door does not know is left out; one that it has to understand will come with another `typ`.

| Field | |
|---|---|
| `iss` | `iogrid` |
| `jti` | the id of the pass: 32 random hex digits |
| `iat`, `exp` | from when and until when, in whole seconds since 1970. At most 600 apart |
| `order` | what was ordered: the id of the program, the build or the phone |
| `run` | the piece of work: one run of it on one computer |
| `level` | section 2 |
| `checked` | `true` or `false` |
| `version` | of our program on that computer: three numbers, `0.1.10`. Compared as numbers |
| `room` | the public key of the room, 32 bytes in base64url |

There is nothing in it that names the computer or its owner.

**What a door does,** in this order. The first word that fits is its answer. It reads the body only when the signature is good:

| Word | Refused because |
|---|---|
| `form` | it is not a pass of this version: another head, a field that is missing or wrong, more than 600 s long |
| `signature` | none of our keys has signed these bytes |
| `early` | `iat` is more than 60 s ahead. So much the clocks of two computers may differ |
| `old` | the time is `exp` or later. Here no second is given |
| `order` | it is for another order. **Every door compares it**: another customer can get a good pass for an order of their own, and show it at the wrong door |
| `run` | it is for another run, where the door knows which |
| `key` | it has another key than the room that the door talks to, where it knows one |
| `level` | the level is lower than needed |
| `checked` | a checked computer is needed |
| `version` | the version is lower than needed |

Whoever hands a pass over (a server, a relay, the computer) needs no trust: a wrong one is refused.

## 5. How a computer gets one

With the computer's credential, as for its other calls. `{run}` must be a run that this computer has now.

| Route | |
|---|---|
| `POST /api/v1/providers/{id}/rooms/{run}/challenge` | `{"challenge": "<32 random bytes>"}`. Good once, for this run, for 2 minutes. Only for a computer that has something to prove |
| `POST /api/v1/providers/{id}/rooms/{run}/pass` | `{"room": "<public key>", "version": "0.1.10"}`, and with a proof `"proof": {"kind": …, "challenge": …, "evidence": "<base64url>"}`. The answer is `{"pass": …}` |
| `GET /v1/rooms/keys` | Our public keys, for everybody, without a credential. Section 7 |

**A proof is bound to the room.** Its maker signs, as the one free field that all of them have, this value (`bindings` in the vectors):

```
SHA-256( "iogrid proof 1" 00 | challenge, 32 bytes | run, 32 letters | public key of the room, 32 bytes )
```

So a proof of yesterday, of another computer or for another key is worth nothing. Level and version of the pass come from the proof and not from the question; if the question names another version, it is refused.

A refusal is `{"code": …, "message": …}`. **Only these codes are final**; everything else is no answer:

| Refused with | Then the computer |
|---|---|
| `400 bad_ask` | closes the room: our program has a fault |
| `403 proof_refused` | closes the room. It never goes on with a lower level |
| `404 no_run` | closes the room: the run is over, or belongs to another computer |
| `409 other_room` | closes the room: this run has a room with another key or level |
| `410 room_over` | closes the room: it was not renewed in time |
| any other, or no answer | asks again, until its pass is over. Also after `409 old_challenge` (it was used, or is older than 2 minutes), with a new challenge; `401`; `503` |

**Renewal.** *Pattern: lease.* The room asks again with the same key when half of the time is over, and after a failure every 10 s with a random part. When the pass has ended and no new one is there, **the room closes: it wipes its key and ends the work.** That waits for nothing, also not for an answer of ours or a proof that is still being made; a pass that comes after the end is not taken. It counts the time on a clock of its own that also runs while the computer sleeps, and from the moment at which it sent the question. Changing the time of the computer changes nothing. A run whose room was closed gets a new one only as a new run.

## 6. The envelope

HPKE (RFC 9180) in base mode: DHKEM(X25519, HKDF-SHA256), HKDF-SHA256, AES-256-GCM: `0x0020`, `0x0001`, `0x0002`. There is no choice in version 1, so nobody can talk two ends into something weaker.

| Bytes | |
|---|---|
| 8 | `IOGRIDR1`: content for a room. `IOGRIDK1`: the key of an order, for a room. `IOGRIDO1`: content for an order. Section 8 |
| 32 | for which key: the SHA-256 of the whole text of the pass. For an order: its public key |
| 32 | the encapsulated key of HPKE |
| the rest | the pieces |

Whoever closes one checks the pass first. A public key of small order (`cannot_close` in the vectors) closes nothing: with it everybody would know the secret.

- **`info` of HPKE** is `iogrid envelope 1 room` `00` | run, 32 letters | the 32 bytes above. For the key of an order: `iogrid envelope 1 key` `00`, and the same. For an order: `iogrid envelope 1 order` `00` | order, 32 letters | the 32 bytes above. So an envelope opens only in the room, for the run and with the pass that it was closed for. If somebody shows the customer a pass of another level than the room has, nothing opens.
- **Pieces** hold 16,384 bytes of content each, the last one what is left, and 16 bytes more. They are closed one after the other in one HPKE context, which counts them. The additional data (`aad`) of a piece is one byte: `00` if another one follows, `01` for the last. An empty piece stands only alone, for empty content.
- **What has been opened counts only when the last piece has been opened.** Before that the end can be missing. Until then nothing acts on it.
- A room opens an envelope for each pass that it has had, as long as its present pass is good.
- **It opens one only as what it expects.** The key of an order never comes out as content, and content is never taken for that key. Otherwise somebody on the way could bring the key to the program as its input, and what a program prints is not closed yet. Whoever adds a use of an envelope (settings, a file, a call) that must not be mixed up with another one adds a mark and words of its own.
- **Whole envelopes can be held back, brought twice or in another order.** Only the pieces inside of one are counted. Whoever sends several that depend on each other numbers them, inside.

**An envelope does not say who closed it.** Everybody who has the pass can close one, also we. So what works together belongs into **one** envelope: which program, its arguments and its settings. Whoever puts a file into one of its own writes the SHA-256 of the file into the first. Otherwise a foreign program could get the customer's settings.

## 7. Our keys

`GET /v1/rooms/keys` answers with a key set of RFC 7517, `Cache-Control: public, max-age=300`:

```
{"keys":[{"kty":"OKP","crv":"Ed25519","alg":"EdDSA","use":"sig","kid":"…","x":"<public key>"}]}
```

- The id is the thumbprint of the key (RFC 7638). A door calculates it and leaves out a key with another id.
- A door reads them again after 5 minutes, and at once for a pass with an id that it does not know, at most once in 10 s. If we do not answer, the keys it has count for one hour.

**The signing key** is in a mounted folder, in files of the form PEM (PKCS #8). The service reads the folder every minute, so a change needs no restart.

| File | |
|---|---|
| `current.pem` | signs, and is published |
| `next.pem` | is published only. May be missing |
| `previous.pem` | is published only; the public half is enough. May be missing |

**A change without an outage:** 1. put the new key into `next.pem`, wait 15 minutes. 2. The new key into `current.pem`, the public half of the old one into `previous.pem`. 3. After 15 minutes take `previous.pem` and `next.pem` away.
**When the key was exposed:** only the new one, as `current.pem`, and nothing else. All rooms get a new pass at their next question. A door can go on with the old one for 5 minutes, and for one hour if it does not reach us.

## 8. When nobody knows the computer yet

Somebody orders, and only later a computer takes the work. Until then there is no room to close anything for. Three ways, the best one first:

| | How | Who can read it | Without the customer |
|---|---|---|---|
| **1. The customer's tool** | It stays there, waits for the pass, checks it and closes the envelope then | the customer and the room | does not begin, and does not begin again |
| **2. The customer's key service** | Content is closed at once, for a key of the order. The private half lies with a service of the customer, which gives it out against a pass | the customer and the room | works |
| **3. Our key keeper** | The same, but the private half lies with us | **the customer, the room, and we: whoever has power over our server could read it.** We say so before the order | works |

**Ways 1 and 2 are as good as our signature** (section 3, point 3). We could read the content only with a false pass, signed for a key of our own. Whoever has closed something holds that pass, with our signature on it, as evidence. And a page of our website is a tool that we deliver anew each time: who does not want to rely on that takes the order tool.

**The key of an order** is another X25519 pair, made by the customer's tool. The big envelope (`IOGRIDO1`) is closed for it once and can lie anywhere. Whoever keeps the private half checks a pass (order, level, checked, version, as the customer has said at the order) and closes this for the room, in an envelope `IOGRIDK1`:

```
{"order":"<id of the order>","key":"<private half, base64url>"}
```

The room opens it, compares the order with that of its pass, and opens the big one.

**A question to the customer's key service** goes over our server: `POST <address> {"pass": …}`, the answer is the envelope as it is. We cannot open it, and the customer does not see the address of the owner's home.

A copy of a program that begins again at night needs way 2 or 3.

## 9. Not in version 1

- **The way back:** results that the room closes for the customer. It will be the same envelope, for a key that lies in the customer's own one, with words of its own in `info`.
- **A computer of the far future** that breaks X25519 can read what somebody has kept until then. HPKE has a combination with ML-KEM for that. It gets letters of its own at the beginning of the envelope when the libraries of all three languages and the browsers have it.
- **Why a room was closed** (somebody looked in, a debugger, sleep) as a message to us.
