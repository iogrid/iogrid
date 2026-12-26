# demo-gateway

Passes the picture of an iPhone app from the machine that runs it to the browser of a
visitor, and his touches back. What it is for and why it is a service of its own:
[ADR 0006](../../../docs/adr/0006-demo-in-the-browser.md). The messages:
[`docs/contracts/demo-v1`](../../../docs/contracts/demo-v1/README.md).

It has no database and writes nothing down. `build-gateway` owns the links, the demos, the
limits and the orders; this service asks it who may connect, and tells it when a picture came
and when somebody left. Pictures, touches, keys and text are never in a log, a metric or a trace.

The two may also find a direct way to each other. Then the pictures go past this service, and it only lets them find each
other and counts (`internal/relay/direct.go`). What the visitor does still comes here, and so does the end: when one of the two
sockets is gone, the direct way is too. No address is in a log or a metric.

| Listener | Path | Who |
|---|---|---|
| `:8080` | `/v1/demos/{id}/view` | the visitor's browser: `Origin` on the list, his key in the first message |
| | `/v1/demos/{id}/device` | the program in the VM: its key as Bearer, no `Origin` |
| | `/healthz`, `/readyz`, `/metrics` | inside the cluster only |
| `:8081` | `/internal/v1/demos/{id}/{viewer,device,device-again}` | another pod of this service, with the token: a socket that it got |
| | `/internal/v1/demos/{id}/moved` | the same: it has the demo now |

| Package | What it does |
|---|---|
| `internal/wire` | the messages: reads, checks and rewrites them; pictures and their place in the line |
| `internal/relay` | sockets, sessions, the line towards the visitor, passing on to the pod that holds a demo, the end |
| `internal/control` | the one call to `build-gateway`: take, renew and give back the lease |
| `cmd/demo-gateway` | settings (listed at the top of `main.go`) and the start |

## Try it without a Mac

`cd web && pnpm build && pnpm test:demo` starts `build-gateway`, this service, the website and
the made-up device, and goes the way of a visitor in a browser. It needs `DATABASE_URL` and an S3
server (`scripts/with-s3.sh` starts one). The device (`demo-device/internal/made-up-device`) plays a
recording and answers touches. Its direct way is the real one; with the browser on the same machine it
needs the tag `demo_inner` in both programs, or their addresses count for nothing.

`testdata/recording.bin` was drawn and encoded by Chromium itself with
`web/tests/demo/record.mjs`; there is no picture of a real app in it.

## What ends a phone, and what does not

The phone is in its machine. So a socket that breaks, a pod that stops and a `build-gateway` that is
away end none ([ADR 0006](../../../docs/adr/0006-demo-in-the-browser.md), section 13; `internal/relay/back.go`):

- **The line of the machine breaks:** it comes back with a key of its own, whenever that is. The phone keeps its place for as long as its
  order stands: `build-gateway` says when that is over. The page says that the line is away, and after two minutes that this may take a while.
  From when until when nobody could use the phone goes to `build-gateway` with the renewal of the lease.
- **The line is dead, and nobody says so:** the machine answers a `clock` every 2 s. After 6 s without a sign the visitor reads that the line is away, and what he does
  goes nowhere. The machine throws away what comes more than 2 s late.
- **`build-gateway` or its database is away:** the demos go on here for as long as that takes. New ones wait. Who presses "End" in that time ends his phone over the
  line of the machine. When that is away too, he reads that it has not ended yet, and it ends as soon as one of the two is back.
- **A roll-out:** a pod that is told to stop gives its demos back and closes both ends with 1012. They connect
  to the new pod. It is gone within seconds, and has `DEMO_GATEWAY_STOP_MINUTES` (five) for the case that
  `build-gateway` does not answer in that moment. `terminationGracePeriodSeconds` of the pod has to be a
  minute longer than that and the `preStop` hook.

A machine with a program from before this can do none of it: its phone ends with its line, and with the
five minutes of a pod that stops. So `build-gateway`, whose image has the program, is rolled out first.
