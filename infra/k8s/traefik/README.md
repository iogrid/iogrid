# Traefik Phase 0 shim

The iogrid.org public surface is fronted by the OpenOva mothership's
Traefik instance (in `kube-system`) — see `docs/PHASE0-UNBLOCK.md`. The
canonical routing intent lives in `infra/k8s/gateways/` (Cilium Gateway
+ HTTPRoute), but until the mothership migrates to Cilium Gateway we
translate that intent into Traefik `IngressRoute` objects here.

This directory is **applied directly to the iogrid namespace** of the
mothership cluster (not via Flux) so the manifests can be cherry-picked
quickly without a reconcile loop. A follow-up PR wires them into the
Flux Kustomization once the dispatch chain is stable.

## What's in here

These are the **live Traefik IngressRoutes/Middlewares/Certs captured from the
working prod runtime on 2026-06-03** (the routing intent `base` references when
the Flux unsuspend gates clear — see `infra/k8s/flux/README.md`).

| File | Purpose |
|---|---|
| `serverstransport-long-lived.yaml` | Disables Traefik→backend idle-conn / read / write timeouts so Connect-RPC bidi streams (`WorkloadDispatchService.Dispatch`) can stay open for the lifetime of a paired daemon (minutes-to-hours). Also enables h2 PING keepalive on the Traefik→backend leg: a pod that is gone is found after 30 s. #271 |
| `serverstransport-plain-calls.yaml` | For calls that have an end (`vpn-svc`, and the pairing calls of `providers-svc`): the edge gives up on a pod it cannot reach after 5 s and on an answer after 25 s. Needs `scheme: http`; Traefik 3.6 keeps neither limit for `h2c`. |
| `ingressroutes.yaml` | All HTTP IngressRoutes. Highlights: `api.iogrid.org` → `gateway-bff` (with per-prefix routes to identity-svc / providers-svc / vpn-svc / workloads-svc, the last referencing the long-lived `ServersTransport` for the daemon dispatch stream); `iogrid.org` apex → `web`, and `www.iogrid.org` → the `redirect-www-to-apex` middleware; `admin.iogrid.org` → the **separate `admin` Service**; `releases.iogrid.org` → redirects to the GitHub releases of the provider program, with no server behind it; and `app.iogrid.org` → a `redirect-app-to-apex` middleware that **301s the dropped `app` subdomain to the `iogrid.org` apex**. |
| `ingressroutes.yaml`, `observability` | The rules for `/v1/programs/{id}/http` and for `/v1/sign-in-help/` have no access log and no trace: behind `/http` the path is the customer's own, and the place leads to somebody's own Mac. **Traefik 3.3 or newer and its CRDs of the same version.** An older CRD drops the field without a word, and then the edge writes the paths down: after an apply `kubectl -n iogrid get ingressroute build-iogrid-org -o yaml` must still show it. |
| `middlewares.yaml` | CORS + the `redirect-app-to-apex` and `redirect-www-to-apex` redirects + the three `releases-*` redirects referenced by `ingressroutes.yaml`. |
| `certificates.yaml` | cert-manager `Certificate` objects for the iogrid hostnames. |
| `ingressroutetcp-proxy-passthrough.yaml` | `proxy.iogrid.org:443` → `proxy-gateway:443` (TLS passthrough, NOT termination). proxy-gateway speaks SOCKS5-over-TLS; Traefik must NOT terminate TLS at the edge or the SOCKS5 framing gets parsed as HTTP and the customer connection hangs. The Cilium Gateway form of the same intent already lives in `infra/k8s/gateways/tlsroute-proxy.yaml`; this IngressRouteTCP is the live Traefik materialisation until the mothership cuts over. #350 |
| `ingressroutetcp-own-home-vpn.yaml` | `home.iogrid.org:443` → `program-gateway:8443`, TLS passed through, with its certificate. Not in `kustomization.yaml` before the name has its DNS record ([the order](../../../docs/contracts/vpn-v1.md#7-what-an-installation-sets)) |

> **Domain model (canonical):** `iogrid.org` is the apex; `app.iogrid.org` has
> been **dropped** and 301-redirects to the apex; `admin.iogrid.org` is a
> **separate** Next.js app (its own `admin` Deployment + Service), NOT a Host
> alias of `web`.

## Why these exist (issue #271)

After #260 (Service `appProtocol: kubernetes.io/h2c`) and #261 (server
`h2c.NewHandler`) shipped, the daemon's TLS handshake to the coordinator
succeeded but the bidi `Dispatch` stream still died within ~5-10 seconds
before the `DaemonHello` frame reached `workloads-svc`. The investigation
in #271 traced this to Traefik's default `ServersTransport` settings:

* `forwardingTimeouts.idleConnTimeout: 90s` — pool-level idle close
* `forwardingTimeouts.readIdleTimeout: 0s` — but Go's HTTP/2 transport
  may still h2-PING and reset on missed pongs
* No explicit `responseForwarding.flushInterval` — defaults to 1s for
  non-SSE responses, which holds the `CoordinatorHello` frame in the
  proxy's write buffer past the daemon's 10s ack timeout

(Measured with Traefik 3.6.7: for `h2c` it keeps neither `idleConnTimeout` nor
`dialTimeout` and `responseHeaderTimeout`, and its pings do not end a healthy
stream. What ends every stream after 60 s is the entry point's own
`respondingTimeouts.readTimeout`, see `docs/RUNBOOKS.md`.)

The `ServersTransport` here disables those timeouts and the `Middleware`
forces an immediate flush on every server-sent frame. With both applied
the daemon stays connected for the lifetime of `iogridd` and
`DaemonHello` is registered in the dispatcher on the first attempt.

## Apply

```
kubectl -n iogrid apply -f infra/k8s/traefik/
```

The objects are idempotent; re-applying is safe.

## Mothership Traefik static config — XFF + source-IP preservation (#381)

The dynamic objects in this directory route traffic; they do not
configure the underlying Traefik entrypoint. Three pieces of static
config on the **mothership** Traefik Helm release are required for
iogrid to function correctly end-to-end:

| Static knob | Why we need it | Symptom when missing |
|---|---|---|
| `ports.websecure.http2.enabled: true` | h2c bidi streams (`WorkloadDispatchService.Dispatch`, `SchedulingService.StreamHeartbeats`) | Daemon sees `HTTP 505 / grpc-status header missing` on stream open. Surfaced in #271. |
| `ports.websecure.forwardedHeaders.insecure: true` | `X-Forwarded-For` actually reaches providers-svc so the GeoIP2 path (PR #378) can resolve the provider's country + region | `providers.country_code / region_name / public_ip` columns stay NULL despite a healthy heartbeat stream. Diagnosed in #381 (PR #378 shipped the lookup code but the geo cells never populated for a daemon on 2026-05-21). |
| `service.spec.externalTrafficPolicy: Local` + `deployment.replicas: 2` | Hetzner LB forwards the **real client public IP** to Traefik instead of SNAT-rewriting it to the cluster gateway IP (`10.42.0.1`) | `providers.country_code` populates as a near-by-cluster country (or NULL when the GeoIP db has no entry for `10.42.0.1`) instead of the actual provider geolocation. Resolved in #381 (this PR) — once ETP=Local landed, the LB→Traefik hop preserved source IP, `XFF` was filled with the real public IP, and GeoIP resolved correctly. |

### Why ETP=Local is safe on a single-node Phase-0 mothership

Kubernetes `externalTrafficPolicy: Local` instructs the LoadBalancer
to ONLY route to nodes that have at least one healthy Pod for the
Service. On a single-node cluster all pods land on that one node so
the LB's health-check probes succeed for it; on a multi-node cluster
the LB's healthCheckNodePort gates per-node traffic correctly.

The `replicas: 2` bump exists so that during a Traefik pod rollout
(image bump, config change) one Pod stays Ready while the other
restarts — without it, the LB's per-node healthcheck flaps and traffic
briefly drops for every Traefik upgrade.

### What the services believe of `X-Forwarded-For`

With `forwardedHeaders.insecure: true` Traefik keeps what a client wrote into
`X-Forwarded-For` and adds the address it saw itself at the end. So only the last
entry counts, and the services read no other (`ClientIP` in
`coordinator/shared/server/server.go`). `externalTrafficPolicy: Local` makes that
entry the real address of the client.

A second proxy in front of Traefik, for example a CDN, adds one more entry: set
`TRUSTED_PROXY_HOPS=2` for the services then, or every client counts as the CDN,
and homes cannot learn their own address. The number is that of the proxies that
add an entry: a balancer that only passes the connection on adds none and does
not count. From providers of three owners under
one public address on, providers-svc tells none of these homes an address, so that
they go off offer, and logs `provider.shared_address`. A carrier's NAT, which many
homes really share, is named in `CARRIER_NAT_ADDRESSES`
(`infra/k8s/base/providers-svc/configmap.yaml`).

With `TRUSTED_PROXY_HOPS=2`, Traefik must take calls from that second proxy only.

An entry in front that does not pass the caller's address on leaves an inside
address there: private, loopback, link-local, of a carrier's NAT or unique-local
(`FromOutside`, beside `ClientIP`). All such callers together have one larger
limit in each service, which writes one line to its log when that begins
(`callers come without an address of their own`). One caller is one IPv4 address
or one IPv6 network (/64):

| Service | What is limited | For one caller | For all without an address |
|---|---|---|---|
| identity-svc | sign-in codes an hour, at the website; besides, 5 for one mailbox and 100 in all, counted in the database | `MAGIC_LINK_PER_IP_PER_HOUR`: 30 | `MAGIC_LINK_UNKNOWN_IP_PER_HOUR`: 300 |
| identity-svc | sign-in mails an hour, at the API and at the website each; over it only addresses with an account get one; besides, 3 for one e-mail address | `MAGIC_LINK_PER_IP_PER_HOUR`: 30 | `MAGIC_LINK_UNKNOWN_IP_PER_HOUR`: 300 |
| identity-svc | addresses left at `/ask` and with "Tell me when" an hour; besides, 20 for one mailbox and 500 new ones in all | `MAGIC_LINK_PER_IP_PER_HOUR`: 30 | `MAGIC_LINK_UNKNOWN_IP_PER_HOUR`: 300 |
| gateway-bff, each replica | requests a second without a login, and at once | `ANONYMOUS_RATE_PER_SEC`: 10, `ANONYMOUS_BURST`: 20 | `ANONYMOUS_UNKNOWN_IP_RATE_PER_SEC`: 100, `ANONYMOUS_UNKNOWN_IP_BURST`: 200 |
| telemetry-svc, each replica | subscriptions to the status page a minute | 60 | 300 |

`infra/k8s/base/identity-svc/configmap.yaml` sets `MAGIC_LINK_UNKNOWN_IP_PER_HOUR` to 3000.

vpn-svc counts two more things by the line of the internet, which for IPv6 is a whole /56 there: tries to join a device to an account, ten
at once and then one in six seconds, and ten times as many for all without an address; and the hours in which a home was there for
others (ADR 0033, decision 9). Without an address no hour counts for anybody, so nobody gets a free month for sharing until the
entry passes it on.

The common limits are for an entry that does not pass the address on. With one
that does, every caller has a limit of its own.

### Apply

Because the mothership Traefik is managed by **k3s's HelmChart
controller** (the `HelmChart/traefik` CR in `kube-system` is the
durable source-of-truth), direct `helm upgrade` calls are not stable
across k3s restarts — the helm-controller will re-roll the chart with
whatever `spec.valuesContent` is in the CR. Always patch the
HelmChart CR `spec.valuesContent` to make changes durable; the
in-cluster Helm release is just a downstream materialisation.

The canonical fragment of `HelmChart/traefik.spec.valuesContent` that
satisfies all three knobs above:

```yaml
deployment:
  replicas: 2
ports:
  websecure:
    forwardedHeaders:
      insecure: true
service:
  spec:
    externalTrafficPolicy: Local
```

Verify post-roll with a sample `kubectl -n iogrid logs deploy/providers-svc` —
every `heartbeat: stream opened` line should now carry a non-empty
`client_ip=<real public IP>` (NOT `10.42.0.1` and NOT empty). The
corresponding provider row's geo columns populate within ≤ 24h
(immediately on the first heartbeat of a fresh stream, per the
`LastGeoLookupAt`-zero short-circuit in `scheduling.go`).
