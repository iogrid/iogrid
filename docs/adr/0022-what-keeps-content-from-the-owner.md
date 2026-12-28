# 0022 - What keeps a customer's content from the owner of a computer

Date: 2026-12-27. Refs #20. Builds on [ADR 0001](./0001-ios-build-isolation.md) (a machine for each build), [ADR 0014](./0014-programs-on-somebodys-computer.md) (programs, places), ADR 0016 (the direct way) and [ADR 0021](./0021-the-pass-of-a-room.md) (the pass and the envelope).

**The levels are decided here, the formats in [`room-v1.md`](../contracts/room-v1.md). Only `standard` exists. `sealed` is offered when what stands under [Before `sealed` is offered](#before-sealed-is-offered) is measured.**

## Context

A customer's work runs on a computer that belongs to somebody else. Until now the lock protected the owner from the work. The other direction rested on an agreement: work with settings goes only to computers whose owner we know. Customers need to know what is protected by technique, what by an agreement, and what is not.

An administrator controls an ordinary computer. No program can keep a secret from the administrator of the system it runs on, unless something below that system vouches for it.

## Decision

1. **Three levels, and every order names one.**

| Level | What the computer has shown | What the customer is told |
|---|---|---|
| `standard` | nothing | the files are encrypted and deleted at the end. The owner of the computer can, with knowledge and effort, read what is running |
| `sealed` | by a proof from its hardware: the system's protection is on, and our unchanged program looks after the room | the owner is kept out as well. Left are faults in the system that are not repaired yet, and laboratory work on the hardware |
| `encrypted-memory` | all that `sealed` asks for, and by a proof from its processor that the memory is encrypted with a key the owner does not have | reserved. Server processors only. Nothing is built |

   The page says "encrypted" only for a service that has its room (point 3).

2. **"Checked" stays beside the level.** It says that we know the owner. An order can ask for both. Settings and keys go to `checked` or `sealed` computers only.
3. **Everything that belongs to one piece of work lies in a room**: storage with a random key that exists only in memory. It begins before the image is fetched and ends with the work. Where the work runs in a virtual machine, the machine makes the key and the computer holds encrypted blocks.
4. **Nothing of content outside the room:** not in swap, a core dump, a log, a file name or an error text. The owner sees the kind of work, how long, how much, and what it earned.
5. **A pass for each piece of work, short and renewed** (ADR 0021). Without renewal the room closes, ten minutes after the last pass at the latest. The level of a room does not change while it lives. A stored level helps to choose a computer and never opens a key.
6. **On a Mac the proof is App Attest**, macOS 27 or newer. We ask no owner for a management profile. Older versions are `standard`. Our server asks for a lowest version of the system before it signs a pass, and raises it when a fault is repaired. The pass does not name that version.
7. **A `sealed` Mac starts virtual machines with a program of ours**, signed and part of the proof, that offers no shell, no shared folder and no copy of the machine's memory.
8. **A `sealed` PC starts a system of ours** that has no login, and proves its start with the TPM in its processor. A Windows or Linux computer in daily use stays `standard`.
9. **When a room is disturbed it closes at once** and that run is not paid. An account is closed only for a false proof or after a person has looked. We watch our own room and our own programs, and nothing else on the computer.
10. **The page, the tool and the price say the level**, with what is left, before the order. The words "perfect" and "nobody can" are not used.

## Pattern

- **Remote attestation, passport model** (RFC 9334): the computer shows its evidence once and carries a result that every door can check.
- **Lease:** what is not renewed is over, so a computer that goes silent loses its keys without being asked.
- **Envelope encryption** and **crypto-shredding:** deleting the key deletes the work.
- **Defence in depth:** the lock for the owner, the room for the customer, the proof for both.
- **Least astonishment:** a level is a promise in one sentence.
- **CAP:** for keys consistency comes first. No pass, no key.

## Threats (STRIDE)

| | Threat | Answer |
|---|---|---|
| S | a computer claims a level | the level comes from a proof that our server has checked, never from the computer's word |
| S | a computer without a chip of its own claims one | refused. How well the maker's proof tells it is measured first, see below |
| T | our program is changed | the signature is part of the proof. On `standard` it is not provable, and the customer is told |
| R | an owner denies having disturbed a run | we keep which computer had which room, and when it closed, for 30 days. Nothing of what was in it |
| I | the owner reads the work | `standard`: made harder, not prevented. `sealed`: prevented as far as the system holds |
| I | our own server reads the work | the envelope of ADR 0021. Where a door still reads, or our key keeper has the key, the page says so before the order |
| D | an owner ends the work | always possible. Copies on other computers go on |
| E | the work breaks out to the owner | unchanged: ADR 0001 and ADR 0014 |

## Rejected

- **A management profile on owners' Macs.** It proves the same for older versions, and gives us power over a private computer.
- **A small virtual machine for each program on Linux, against the owner.** The system below reads its memory too. As a wall between customers it stays possible.
- **Shielded virtual machines of Windows.** They are for servers, and their maker takes them out.
- **Hiding the fault instead of naming it.** A customer who learns it later has been deceived.
- **Closing accounts automatically.** Backups and virus scanners look like curiosity.

## Before `sealed` is offered

- The proof is given to our program on a real Mac, and refused when the protection is off and in a virtual machine.
- An administrator is refused the memory of a machine that our program has started, and the same steps succeed on a program that permits it.
- It is measured what the proof says on a computer without a chip of its own.
- A room is gone ten minutes after the last pass at the latest, also when the computer slept or its time was changed.
- A word that a test puts into the work is found nowhere on the computer afterwards.

## Consequences

- ADR 0001 says that the isolation of a Mac's memory cannot be attested. From macOS 27 on that no longer holds in this form. What ADR 0003 says about the owner of a Mac stays true for `standard`.
- A customer who wants `sealed` finds fewer computers and may wait.
- The maker of the Mac learns that a Mac runs our program.
- The release of the Mac program needs a profile and more rights in its signature.
- Between a fault in a system and its repair a `sealed` computer is a `standard` one. We then stop giving passes for that version.

**Status:** Proposed. It is accepted when the list above is measured
