# 0020 - The VPN through one's own home

Date: 2026-12-27. Refs #20. Builds on [ADR 0011](./0011-a-mac-joins-without-the-terminal.md) (only the computer itself switches something on) and [ADR 0015](./0015-the-line.md) (the line). The messages: [`docs/contracts/vpn-v1.md`](../contracts/vpn-v1.md).

**It has never run with a real iPhone.** The first walk decides whether it is opened.

## Context

Somebody travels and wants to be in the internet as if they were at home. They have a phone and a computer at home, Windows, Linux or Mac. WireGuard would need an app, a public UDP port and, on the computer, the rights of an administrator.

## Decision

1. **Only one's own devices through one's own computer.** The same person on both ends, so no traffic of strangers. Free of charge. Sharing with others is another decision; nothing here offers it.
2. **Apple's settings for a relay, no app.** An iPhone, iPad or Mac takes them as a file from our page and then sends each connection as an HTTP/2 `CONNECT` over port 443.
3. **The way home is the line of ADR 0015**, one request for each connection. No protocol of our own. A computer has one line for all of it: it stands while its owner has said yes to this or to customers' programs.
4. **The yes is given at the computer** and kept there, apart from the yes to customers' traffic. Without it, or while the computer is paused, the way does not exist, whatever our server says. It is the word of the account in which the computer is: a computer that joins another one has said nothing yet.
5. **The guard at the computer is the last word**, and our door asks first. Both refuse mail, private addresses and our own machines.
6. **A pass for each device**: 256 random bits, shown once, kept as a hash, ended with one press, and everything that is open ends with it. One place decides who gets in, and it counts a connection in the same step: what the end, the limit of a day and the count do not know cannot be open. A device that was ended is deleted, and so are all when the account is.
7. **Who opens what is written down nowhere.** We count bytes for each device, because a limit of 10 GB a day protects the server that all share. The amount outlives its device until the day is over, and the next device that is added has it: so nobody gets a new one by ending and adding. A device that has used them up has no internet until the next day, and its owner reads that before the first one.
8. **Not offered where the law forbids it or wants a permit**: neither for a computer there nor to somebody whose device is set to the time there. A computer in a country that we do not know gets it neither. For the computer this counts at every moment and not only when a device is added: a laptop travels, and the list may grow. The time of somebody's device is only a word of that device, so it decides what the page offers and nothing else.
9. **A customer comes first on the line.** The owner's own devices have places of their own on it and take none that customers have paid for. When theirs are taken, a connection waits a moment for the next one, and between two devices the places are shared equally: whoever has the most gives up what has been silent the longest.
10. **A computer does not go out through itself.** The page gives no file to the Mac that is the computer at home; it asks, because a browser cannot tell.

## Pattern

Reverse tunnel. The pass is a capability for one device and one computer. Fail closed: no yes, no known home address or no known country means no connection. For what is open, availability before consistency: when the database is silent, connections go on, and a pass that was ended in this pod is ended all the same. The places on the line are a bulkhead between customers and the owner, with a queue in front that has an end.

## Rejected

- **WireGuard** now: see above. It is the way for Android, Windows and calls later.
- **An app of ours:** a second thing to keep alive, and nothing that the relay cannot do for the first ten people.
- **A second line for the VPN:** possible later, if programs and the VPN ever get in each other's way. Today a second line of the same computer takes the place of the first.
- **The old proxy way:** its streams share one connection with the orders and cannot slow a sender down.

## Consequences

- While the computer sleeps the device has no internet. That is right, for it must never go out through our server instead. The page says how to switch it off at the device.
- Apple has marked this form of the settings as outdated from iOS 27 and macOS 27 on, in favour of one for managed devices. It still works there; when Apple takes it away, an app has to take its place.
- Calls and whatever else needs UDP do not go through.
- Every byte passes our server twice.
- Our server sees the name of each website while it passes the connection on. It keeps none, and the page says so before the file. The direct way ([ADR 0024](./0024-the-vpn-on-the-direct-way.md)) does not show us any.

**Status:** Accepted
