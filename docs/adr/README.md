# Architecture Decision Records (ADRs)

> **WHAT:** Immutable, append-only record of architectural decisions.
> **AUTHORITY:** Historical context. Once accepted, an ADR is never edited — superseded ones get a `**Superseded by:** ADR-NNNN` header.
> **POINTER:** Active decisions live in [`../ARCHITECTURE.md`](../ARCHITECTURE.md) / [`../BUSINESS-STRATEGY.md`](../BUSINESS-STRATEGY.md). In-flight proposals live in [`../proposals/`](../proposals/).

## How to add an ADR

1. Pick the next free number: `ls adr/ | grep -oE '^[0-9]+' | sort -n | tail -1`.
2. Copy the template (or write from scratch — frontmatter convention is `# NNNN - Title` heading).
3. Each ADR ends with `**Status:** Accepted | Rejected | Superseded by ADR-NNNN`.
4. Open a PR; merge after review. Never edit a merged ADR.

## Index

- [0001 — How iOS builds run on provider Macs](./0001-ios-build-isolation.md)
- [0002 — Keep our own identity service during the first install on the platform](./0002-own-identity-service-first.md)
- [0003 — How a build gets its source and secrets, and how its results come back](./0003-ios-build-delivery.md)
- [0004 — Builds are paid in advance, from a balance per workspace](./0004-paying-for-builds.md)
- [0005 — How a finished app gets from a build to the iPhone of its maker](./0005-install-links.md)
- [0006 — Trying an app in the browser: a relay of its own, a link that is a capability](./0006-demo-in-the-browser.md)
- [0007 — Android: a Linux machine per order, and the same order, queue, bill and link](./0007-android-builds-and-demos.md)
- [0008 — A phone in the browser stays: owner, name and data; the machine under it does not](./0008-phones-that-stay.md)
- [0009 — Providers earn: a share of every charged build, paid by a service that can do nothing else](./0009-providers-earn.md)
- [0010 — While ioGrid is closed, identity-svc lets in the people on a list](./0010-invited-only.md)
- [0011 — A Mac joins without the Terminal, over its owner's browser](./0011-a-mac-joins-without-the-terminal.md)
- [0012 — A Mac gets new versions from us, and we choose how firmly](./0012-a-mac-gets-new-versions-from-us.md)
- [0013 — A program uses a phone with the key of its workspace, one command at a time](./0013-an-agent-uses-a-phone.md)
- [0014 — A customer's own program runs on somebody's computer](./0014-programs-on-somebodys-computer.md)
- [0015 — The line: a computer connects outwards, and requests come back over it](./0015-the-line.md)
- [0016 — A team by invitation, and an account that goes for good](./0016-a-team-and-leaving.md)
- [0017 — One mail for one event, from the service that knows the address](./0017-mails-that-people-need.md)
- [0019 — AI on a Mac's own graphics chip](./0019-ai-on-a-macs-own-chip.md)
- [0020 — The VPN through one's own home](./0020-the-vpn-through-ones-own-home.md)
- [0021 — The pass of a room, and the closed envelope](./0021-the-pass-of-a-room.md)
- [0022 — What keeps a customer's content from the owner of a computer](./0022-what-keeps-content-from-the-owner.md)
- [0023 — A program asks for its key, and a person says yes](./0023-a-program-asks-for-its-key.md)
- [0024 — The VPN on the direct way: WireGuard straight to one's own computer](./0024-the-vpn-on-the-direct-way.md)
- [0025 — A second key for each VPN connection, against a quantum computer of the future](./0025-a-second-key-for-the-vpn.md)
- [0026 — The VPN through two countries: in at one computer, out at another](./0026-through-two-countries.md)
- [0027 — A customer's program on a Mac: one small Linux machine for each run](./0027-a-customers-program-on-a-mac.md)
- [0028 — The VPN in disguise: where a network stops WireGuard](./0028-a-vpn-in-disguise.md)
- [0029 — A Linux computer gets new versions as a Mac does, and our own key says whose they are](./0029-a-linux-computer-updates-itself.md)
- [0030 — A Windows computer gets new versions by itself, through a service of the system](./0030-a-windows-computer-updates-itself.md)
- [0031 — A finished app goes to TestFlight in the customer's own Apple account](./0031-to-the-customers-own-testflight.md)
- [0032 — The VPN for a whole computer: a service of the system, first on the Mac](./0032-the-vpn-for-a-computer.md)
- [0033 — "Share my internet": a home is a place of the VPN](./0033-a-home-is-a-place-of-the-vpn.md)
- [0034 — ioGrid as a container on Linux: what is offered in it, and what is not](./0034-iogrid-as-a-container.md)
- [0035 — The VPN of a Mac takes its next version by itself](./0035-the-vpn-takes-its-next-version-itself.md)
- [0036 — One application: the VPN comes first, and the rest grows on it](./0036-the-application-grows.md)
- [0037 — The VPN as a container: for some of the containers of a Linux computer](./0037-the-vpn-as-a-container.md)
- [0038 — Every service goes directly between two of our programs](./0038-every-service-goes-directly.md)
