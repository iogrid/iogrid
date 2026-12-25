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
| `:8081` | `/internal/v1/demos/{id}/{view,device}` | another pod of this service, with the token |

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

## A roll-out

A pod that is told to stop takes no new socket. It goes on with the demos that have a device, and
closes the others with 1012, so that the page connects to the new pod. It is gone when its last demo
has ended, after `DEMO_GATEWAY_STOP_MINUTES` (seven days) at the latest: a phone that still runs then
is cut off. `terminationGracePeriodSeconds` of the pod has to be a minute longer than that and the
`preStop` hook. To make one stop sooner, end its phones: their owners see them in `GET /v1/demos`.
