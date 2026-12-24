# Per-incident playbooks

> **WHAT:** One-off, incident-specific playbooks (e.g. "what to do if X regional LB falls over on the 14th of October").
> **AUTHORITY:** Tactical. Generic operator how-tos live in the canonical [`../RUNBOOKS.md`](../RUNBOOKS.md).

## How to add a playbook

Filename convention: `<YYYY-MM-DD>-<incident-slug>.md` (date = first-trigger date, not creation date). Open with a 1-sentence summary of the failure mode + a TL;DR remediation block, then walk through the diagnosis steps in order.

If a playbook here gets re-used across 2+ incidents, **lift it into [`../RUNBOOKS.md`](../RUNBOOKS.md)** and `git rm` the dated file (Git's history keeps it).

## Index

### Operational runbooks (reusable)

| Runbook | Covers |
|---|---|
| [`join-user-ids.md`](./join-user-ids.md) | Joining the two user ids of one person |
| [`jwt-keypair-rotation.md`](./jwt-keypair-rotation.md) | Rotating the JWT signing keypair without logging users out |
| [`mobile-ios-testflight-bootstrap.md`](./mobile-ios-testflight-bootstrap.md) | Bootstrapping the mobile iOS app to TestFlight |
| [`vpn/`](./vpn/) | VPN subsystem: customer onboarding, test on the cluster, a machine as VPN exit, DERP relay |

### Dated, one-off playbooks

| Playbook | First trigger |
|---|---|
| [`2026-05-24-admin-auth-bootstrap.md`](./2026-05-24-admin-auth-bootstrap.md) | admin.iogrid.org auth bootstrap |
| [`2026-05-24-harbor-mirror-bypass.md`](./2026-05-24-harbor-mirror-bypass.md) | Harbor mirror bypass |
| [`2026-05-24-solana-local-validator.md`](./2026-05-24-solana-local-validator.md) | Local Solana validator for devnet work |
| [`2026-06-04-coredns-starvation-cascade.md`](./2026-06-04-coredns-starvation-cascade.md) | DNS of the cluster fails and takes other services with it |

> Deploy reminder: iogrid is **not** Flux-wired. Roll images with [`scripts/reroll-iogrid-deployments.sh`](../../scripts/reroll-iogrid-deployments.sh) (image-only). Do not `apply -k` the prod overlay — the manifests have drifted from live and a full apply crashloops core services and mutates the DB.
