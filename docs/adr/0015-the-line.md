# 0015 - The line: a computer connects outwards, and requests come back over it

Date: 2026-12-27. Refs #20. Builds on [ADR 0006](./0006-demo-in-the-browser.md) (whose rules it takes, not its messages) and [ADR 0014](./0014-programs-on-somebodys-computer.md). The messages: [`docs/contracts/line-v1.md`](../contracts/line-v1.md).

## Context

A customer sends a request to his program on a computer at somebody's home. No home takes connections from outside, and we do not ask an owner to change his router. Requests are not pictures: none may be dropped, many come at once, a slow reader must slow the sender. Phones and builds run for real people today, through demo-gateway and build-gateway.

## Decision

1. **The computer opens one WebSocket to port 443, and in it speaks HTTP/2 with the roles turned round:** we ask, it answers. Pattern: reverse tunnel. HTTP/2 brings many requests at once and holds back a sender that is too fast, each for itself; the WebSocket passes every proxy and our own edge as it is.
2. **Who has the line is decided by a number that only grows, from the database** (a fencing token). A key that is spent at once tells a program that comes back from a second one with the same credential.
3. **A sign of life every 2 s, gone after 6 s.** Then requests are refused at once instead of waiting.
4. **A new version hands over:** the old pod says `move`, the computer opens its second line, the old one ends what is open for up to 30 s.
5. **A program of its own holds it, `program-gateway`: the second program in the image of build-gateway, with a Deployment of its own.** It reads who has which run from build-gateway's database, for it is the same bounded context. It holds the doors for customers and for AI as well, for only the pod with the lines can use them.
6. **One pod.** A second one needs a way from pod to pod; that comes when one is not enough.

## Which service

| | New published package | When it falls or rolls |
|---|---|---|
| **A second program in build-gateway's image** | none | requests to programs only |
| In build-gateway's own process | none | also orders and reports of builds and phones |
| In demo-gateway | none | also every open phone |
| In workloads-svc | none | also the queue of all builds |
| A service with an image of its own | one, to be made public by hand | requests to programs only |
| In proxy-gateway | none | nothing today, but it is off and stays so |

The price of the first row: a new build of build-gateway also rolls program-gateway, and the handing over has to be good.

## Rejected

- **gRPC streams with our own frames:** flow control for each request would be ours to write.
- **QUIC:** UDP is closed in many networks, and our edge ends it.
- **WireGuard to each computer:** an address in our network for each home, and a driver at the owner.
- **A finished tunnel (frp, Cloudflare):** a second identity for each computer, and another company in the middle of every request.

## Consequences

- When the pod falls without a word, all programs are out of reach until the computers are back, some seconds later. The programs themselves run on.
- The VPN can become the second user of the line.
- What the edge writes down of a request must leave out the path below `/http`: it is the customer's. Traefik cannot leave out a part of a path, so that rule has no access log at all (`infra/k8s/traefik/ingressroutes.yaml`), and `scripts/check-public-routes.py` refuses one that has.

**Status:** Accepted
