# Security

> **WHAT:** What ioGrid does to protect customers, the homes of people who share a machine, accounts and its own services.
> **AUTHORITY:** Canon. Each line names the file that does it. A line without a file does not belong here, and neither does a plan.
> **POINTER:** Threats per kind of work: [`ARCHITECTURE.md`](./ARCHITECTURE.md) §9. Legal risk and acceptable use: [`BUSINESS-STRATEGY.md`](./BUSINESS-STRATEGY.md) §6. The same in short for everybody: `/help` on the website.

Read in the code on 26 December 2026. Whoever changes one of these files changes the line here in the same pull request.

---

## 1. Work of customers on somebody's Mac

| What we do | Where |
|---|---|
| Each build of a customer and each phone in the browser runs in a virtual machine of its own, which is deleted afterwards. Only the owner's own builds may run without one, and only when he says so | [`daemon/crates/workload-ios`](../daemon/crates/workload-ios/src/lib.rs), [ADR 0001](./adr/0001-ios-build-isolation.md) |
| The virtual machine cannot reach the Mac or the home network. A Mac that cannot make sure of that takes no builds in virtual machines | [`mac.rs`](../daemon/crates/workload-ios/src/mac.rs), [`vm_host.rs`](../daemon/crates/workload-ios/src/vm_host.rs) |
| Source, settings and secrets go into the virtual machine over standard input. They are never a file on the Mac or a part of a command line | [`daemon/crates/workload-ios`](../daemon/crates/workload-ios/src/lib.rs) |
| Private work goes only to Macs that we have checked | [ADR 0003](./adr/0003-ios-build-delivery.md) |
| A customer's secret is stored encrypted, given to the one Mac that runs the build, and deleted when the build ends | [`build-gateway`](../coordinator/services/build-gateway/internal/store/postgres.go) |
| The Mac signs what it has built, together with the order. `iogrid build verify` checks both | [how to](./how-to/submit-ios-build.md) |

## 2. The home behind a machine

| What we do | Where |
|---|---|
| Customers use the connection of a machine only when its owner has switched that on, on the machine itself. Off is the normal state and counts at once, also for what is open ([more](./ARCHITECTURE.md#114-settings-of-a-machine)) | [`egress.rs`](../daemon/crates/routing/src/egress.rs) |
| Customers' traffic reaches the public internet only: not the machine, not its network, not the router, not the home's own public address | [`egress.rs`](../daemon/crates/routing/src/egress.rs) |
| As long as the program does not know the home's own address, nothing leaves | the same file |
| The ports of protocols that home routers take part in, and the port of mail servers, are closed | the same file |
| A name is looked up once, and the address that was checked is the one that is connected to | the same file |
| The owner sees what passes through the machine and can stop the program at any time | `/macs/reports` |

## 3. Accounts and keys

| What we do | Where |
|---|---|
| Signing in goes through the mail address or through an organization's own sign-in. ioGrid stores no password | [`identity-svc`](../coordinator/services/identity-svc/internal/auth/service.go) |
| An access token is good for 15 minutes. It is signed with Ed25519 or RS256, and whoever checks it takes the algorithm from the key, never from the token. Changing the key: [runbook](./runbooks/jwt-keypair-rotation.md) | [`tokens.go`](../coordinator/services/identity-svc/internal/tokens/tokens.go) |
| A refresh token is good for 30 days and for one use. Only its SHA-256 is stored | [`service.go`](../coordinator/services/identity-svc/internal/auth/service.go) |
| Everybody sees where he is signed in and can end each other sign-in | `/you#sessions` |
| The wallet that gets the $GRID can be changed only in the first five minutes after a sign-in with a code or a link by mail, not after one with Google or Apple | [`earnings_wallet.go`](../coordinator/services/gateway-bff/internal/handlers/earnings_wallet.go) |
| What Google and Apple give us for the sign-in is typed in by one person whom the operator has named, in the first five minutes after a sign-in by mail. It is stored sealed and never shown again, and the page is gone when both are stored | [`sign-in-keys.ts`](../web/src/lib/sign-in-keys.ts), [ADR 0010](./adr/0010-invited-only.md#who-stores-what-google-and-apple-give-us) |
| An API key made on the website is shown once. Only its SHA-256 is stored, and its owner can revoke it | [`api_keys.go`](../coordinator/services/billing-svc/internal/server/api_keys.go) |
| The Apple key with which a customer's app goes to TestFlight is stored encrypted, bound to its workspace, and used by one service only. It never goes to a Mac and is never shown again. The customer deletes it at any time, and it goes with the account | [`key.go`](../coordinator/services/build-gateway/internal/testflight/key.go), [ADR 0031](./adr/0031-to-the-customers-own-testflight.md) |
| Links that show or install an app have 256 random bits in the part of the address that a browser sends to nobody. Only their SHA-256 is stored | [ADR 0005](./adr/0005-install-links.md), [ADR 0006](./adr/0006-demo-in-the-browser.md) |
| A provider's machine makes its own key pair when it is added, and signs who it is with every call | [`providerauth.go`](../coordinator/shared/providerauth/providerauth.go), [public API](./operator/public-api.md) |

## 4. Our services

| What we do | Where |
|---|---|
| The website and the API are reached over TLS, with certificates of Let's Encrypt that are renewed 30 days before they end | [`iogrid-org-cert.yaml`](../infra/k8s/certificates/iogrid-org-cert.yaml) |
| One NetworkPolicy per workload opens the connections of one table and no others. CI holds the policies against the table | [`connections.yaml`](../infra/k8s/connections.yaml), [`check-network-policies.py`](../scripts/check-network-policies.py) |
| Services show each other which one is calling | [ARCHITECTURE §5.4](./ARCHITECTURE.md#54-which-service-calls) |
| Every service of our own runs without administrator rights, without Linux capabilities, on a file system that it cannot change and with the default seccomp profile. The namespace refuses pods that want more | [`infra/k8s/base`](../infra/k8s/base) |
| Credentials of the services lie in this repository only encrypted, as Sealed Secrets. On the OpenOva platform they come from OpenBao as mounted files | [ARCHITECTURE §1.3](./ARCHITECTURE.md#13-where-the-present-installation-departs-from-the-platform-standard), [RUNBOOKS §5](./RUNBOOKS.md#secrets-as-files) |

## 5. What we take from others

| What we do | Where |
|---|---|
| Each pull request is red when it brings a package with a known hole of the degree "high" or worse | [`dependency-review.yml`](../.github/workflows/dependency-review.yml) |
| All packages are checked for known holes once a day | [`known-holes.yml`](../.github/workflows/known-holes.yml), [`known-holes-services.yml`](../.github/workflows/known-holes-services.yml) |
| The images of our own services are named by their SHA-256 in the manifests, so an image cannot change under its name | [`infra/k8s/base`](../infra/k8s/base) |
| The installer compares the provider program with its SHA-256 before it installs it | [`install.sh`](../installer/install.sh) |

## 6. You have found a hole

Write to `security@iogrid.org` what you did and what happened, so that we can repeat it, and tell nobody else before it is repaired. Do not open an issue for it. Try it with your own account and your own machine only: the machines of others stand in their homes. Do not try to overload the service.
