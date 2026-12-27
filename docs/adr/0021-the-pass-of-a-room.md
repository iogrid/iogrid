# 0021 - The pass of a room, and the closed envelope

Date: 2026-12-27. Refs #20. Builds on [ADR 0014](./0014-programs-on-somebodys-computer.md) (runs and places). The formats: [`docs/contracts/room-v1.md`](../contracts/room-v1.md). Which levels there are and what each one promises is decided in [ADR 0022](./0022-what-keeps-content-from-the-owner.md).

**Everything here is switched off.** The formats, a table and the libraries exist. No service signs a pass, no computer asks for one.

## Context

What a customer brings (code, settings, sound, text) goes from the customer over our door, our store and our relay to a computer that belongs to somebody else. On each of these ways it is encrypted, but each end of a way can read it, also we. And nobody who sends something knows what kind of computer receives it: we may have looked at it once, but the owner can have changed it since.

Two questions belong together: *for whom do I close this*, and *what is that*. An answer to only one of them is worth little. A key without a level can be the key of anybody, and a level without a key does not say where to send.

## Decision

1. **A room has a key pair of its own**, made when a piece of work begins, held in locked memory, wiped at its end. It is never used for a second piece of work.
2. **A pass binds the key to what the computer has shown.** The computer shows its proof to one service of ours, `providers-svc`, which signs a pass for one run: key, level, version of our program, `checked`, from when, until when. *Pattern: passport model (RFC 9334, 5.1).* Everybody who decides something by it checks it alone, with our public keys.
3. **It is good for 10 minutes and is renewed.** *Pattern: lease.* A room without a pass closes itself. A mark in a table would be old when it is used: the owner starts the computer again with the protection off, and still has the mark.
4. **A proof covers the key, the run and a random challenge.** So it cannot be used again, for another key or by another computer.
5. **Content is closed for the key of the room** with HPKE (RFC 9180), in one suite without a choice: X25519, HKDF-SHA256, AES-256-GCM. The run and the whole pass are bound into it. *Pattern: envelope encryption.*
6. **The pass is a JWT, signed with Ed25519, and its head is fixed to the byte.** Customers can check it with any library for JWT. Our own doors compare the head and choose nothing by it, so the known traps of this form (no algorithm, another algorithm, a token of another kind) have no place to stand.
7. **The pass names the order as well as the run.** Otherwise another customer could order something, get a good pass for it, and show that at the key service of somebody else.
8. **It names neither the computer nor its owner.** The owner has privacy, too.
9. **When nobody knows the computer yet** there are three ways, in this order: the customer's tool waits and closes then; a key service of the customer; our key keeper. With the last one we could read the content. We say so before the order.
10. **No level above `standard` can be given.** The list of proofs that `providers-svc` can check is empty, and nothing outside its package can add to it. The proof that the tests use is in a test file and in no program.

**When the network is divided** a room without us closes after 10 minutes at most: consistency before availability, on purpose. A roll of `providers-svc` takes seconds and the first question comes after 5 minutes, so it closes nothing.

## The libraries

No cryptography of our own. Each one was chosen because it is there already, or is the smallest one that does this and nothing else.

| Where | What for | Library | Licence | Why this one |
|---|---|---|---|---|
| Go | HPKE, Ed25519, X25519 | the standard library of Go 1.26 (`crypto/hpke`, `crypto/ed25519`, `crypto/ecdh`) | BSD-3-Clause | kept by the Go team, no package from outside |
| Rust | HPKE | `hpke` 0.15 with `aes-gcm` 0.11, `x25519-dalek` 3 | MIT or Apache-2.0; BSD-3-Clause | the only one that is kept and has RFC 9180 alone. It wipes its secrets. Tested with the vectors of the RFC; a review by a large user, no paid audit |
| Rust | Ed25519, SHA-256 | `ring` 0.17 | Apache-2.0 and ISC | in our program already, for TLS |
| Rust | locked memory, wiping | `region` 4, `zeroize` 1 | MIT; MIT or Apache-2.0 | Linux, macOS and Windows in one; `zeroize` is what the others use |
| TypeScript | HPKE | `hpke` 1.1 | MIT | from the author of `jose`, no other package behind it, uses the cryptography of the browser |
| TypeScript | the signature of the pass | `jose` 6 | MIT | in our website already |

In Go and Rust we take the text of a pass apart ourselves: three parts, a head that is compared, and a signature that the library checks. A package for JWT brings RSA, HMAC and a choice between them, which is what we do not want at this place.

## Threats (STRIDE)

| | Threat | Answer | What is left |
|---|---|---|---|
| **S** | Somebody signs a pass of their own | Only our keys count, known by their thumbprint | Whoever has our signing key. It can be changed without an outage, contract section 7 |
| **S** | We ourselves sign a pass for a key of our own, to read what a customer sends | Whoever closes something holds that pass, with our signature on it | It is evidence afterwards and no lock. A public list of the passes would show it to everybody |
| **S** | A computer says that it is more than it is | A level comes from a checked proof only, and the proof covers the key, the run and our challenge | A fault in the proof of a maker |
| **S** | A good pass of another order is shown | Every door compares the order | |
| **T** | A pass or an envelope is changed on the way | The signature; every piece of an envelope, its place and its end are authenticated | |
| **T** | Somebody on the way puts another envelope in the place of the customer's | **An envelope does not say who closed it.** What works together goes into one envelope | A room that gets only a foreign envelope works on foreign content. It never gets the customer's |
| **T** | The computer's time is changed, to make a pass last | The room counts on a clock that nobody sets and that runs during sleep | |
| **R** | An owner denies that a room was theirs | We keep which computer had which room, with key, level and times, for 30 days, and nothing of its content | |
| **I** | Our door, store or relay reads the content | It is closed for the room | The length, the time and the order are seen. With our key keeper we could read it |
| **I** | Somebody records everything and gets the key of a room later | The key exists for one run and only in memory | A computer of the far future could break X25519 |
| **I** | The signing key gets into a log | It is read from a file, the type that holds it prints nothing, and no error has a part of it | |
| **I** | A customer learns who the owner is | The pass does not say it, and a question to a customer's key service goes over our server | |
| **D** | Passes are refused, or we do not answer | The room asks again every 10 s for the 5 minutes that are left | Without us all rooms close after 10 minutes |
| **D** | Somebody asks our key service again and again with bad texts | A text that is no pass asks nobody; an unknown key at most once in 10 s | |
| **E** | An old version of our program with a known fault gets content | The door names the lowest version it takes | At `standard` the version is what the computer says |
| **E** | A room goes on with a lower level than it began with | A room keeps its key and its level; a refused proof closes it | |

**Who bans.** Nothing here does. A false proof is written down, with the computer. An account is closed only for that, or after a person has looked (ADR 0022).

## Rejected

- **A stored mark that is asked for at each door.** It is old when it is used, and each door needs a way to us. A stored level may help the queue to choose a computer. It never hands out a key.
- **TLS up to the room, and nothing else.** It protects a connection. What waits in our store, or passes a door that has to end TLS, is open there.
- **A format of our own for the envelope, or a password.** HPKE is that, reviewed, and in three languages.
- **`age` as the format.** Good and close to this, but it has no place for the run and the pass in what is authenticated.
- **PASETO in place of a JWT.** The cleaner form. Fewer languages have it, and customers shall be able to check a pass with what they have.
- **A certificate (X.509) for the room.** Everybody has a parser for it, and those parsers have most of the faults. Ten minutes are short for it, too.
- **Signing with the key inside OpenBao.** Better, because the key never leaves it. It makes each renewal depend on one more service. It stays possible: only the signer changes, and no door notices it.

## Consequences

- `providers-svc` becomes a service that running work depends on. More than one copy of it is needed before the lease is switched on.
- An answer that closes a room (a run that is over, a key that is another one) is final. A fault of ours there ends work.
- Whoever changes a format changes the vectors first. Three languages read them.
- The results on their way back to the customer are not closed yet. That is the next version.

**Status:** Accepted
