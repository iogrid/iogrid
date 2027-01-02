# Public API — who may call what

Every method that answers on a public host, who calls it from outside the
cluster, and what it asks of the caller. Routes:
[`infra/k8s/traefik/ingressroutes.yaml`](../../infra/k8s/traefik/ingressroutes.yaml).
`scripts/check-public-routes.py` checks them against this list in CI.

**Adding a method:** publish exactly its path with the middleware
`from-outside` (without it the service takes the service token from anybody who
has a copy, and believes who the user is), add its caller to the service's
`guard.go`, and add it here and in the script. A route without a rule in
`guard.go` takes the service token only. A new gateway-bff handler that takes an
id or a map from the client goes into [its own table](#gateway-bff-what-a-login-may-reach).
Each method also stands in `coordinator/tests/startup/testdata/published.txt`, with
what it answers while the databases are away.

## Credentials

| Credential | Held by | Checked by |
|---|---|---|
| Login: `Authorization: Bearer <JWT>` | signed-in user | gateway-bff `internal/auth/auth.go`, identity-svc `internal/server/middleware/middleware.go` |
| API key: `Authorization: Bearer <key>`, `X-API-Key` (vpn-svc), `X-Iogrid-Api-Key` (build-gateway) | customer: CLI, SDKs, iOS app | billing-svc `ValidateApiKey`. build-gateway asks it as well, and knows the keys in its own settings, which the operator gives out. A key made on the website opens there only what its scope names: `builds`, `programs` or `ai` |
| Provider credential: `Authorization: Bearer iogridp1.<provider id>.<signature>` | paired daemon: the signature is made with `key.pem` from its state directory | `coordinator/shared/providerauth`, against the public key stored at pairing |
| Service token: `Authorization: Bearer $IOGRID_SERVICE_TOKEN` | coordinator services, web, admin; inside the cluster only | `coordinator/shared/svcauth`, constant time; refused with `X-Iogrid-From-Outside`, which the edge sets |
| Token of the pod: `X-Iogrid-Workload` | gateway-bff, build-gateway, workloads-svc, web, admin, the transparency report; beside the service token | `coordinator/shared/workload`: counted, nobody is refused because of it. The edge takes it out of a request from outside |
| Dispatch token: `X-Iogrid-Dispatch-Token` | workloads-svc and build-gateway, each towards the other | build-gateway `internal/server/routes.go`; workloads-svc `internal/server/guard.go`, for an iOS build and for a workload with a `build_id` label |
| Token of the demos: `Authorization: Bearer $DEMO_GATEWAY_TOKEN` | demo-gateway, towards build-gateway and between its pods; inside the cluster only | build-gateway `internal/demos/http.go`, demo-gateway `internal/relay/hub.go`; refused with `X-Iogrid-From-Outside` |
| Keys of a demo in the browser: the reference of a link, the key of the visitor, the key of the device; 256 random bits each | whoever has the link; one tab; one virtual machine | build-gateway `internal/demos`, against their hashes ([ADR 0006](../adr/0006-demo-in-the-browser.md)) |

A service without its token, or without the address it checks a credential at,
refuses the call (503). There is no switch that turns a check off.

The provider credential does not expire. It ends when the provider is
deactivated or suspended (other services notice within a minute; an open stream
runs on until it reconnects), when its owner removes the machine (then the stream
ends too), or when the host is paired with a new `key.pem`. After a removal the
one thing it still opens is the poll for builds, whose answer is that the machine
has none any more: with that its program ends the virtual machines that run.
While providers-svc cannot be reached, the other services go on with the last
key they got, for up to 15 minutes.
The client certificate from pairing is not used: TLS ends at the edge, and
providers-svc makes a new CA at every start.

## What an answer says about a fault

An answer never has the text of an error that a driver, a library or another
service has written: such a text may name a host, an address, a user or a table. A
caller hears what is wrong with his request in our own words (4xx). Everything
else is a fault, and the answer is one sentence with a number:

    this did not work just now, and it is not your fault: please try again in a moment (fault 3f9a01c2)

- **503**, in Connect `unavailable`: something that the service asks, for example
  its database, gives no answer. The same call may work in a moment.
- **500**, in Connect `internal`: the fault is in the service.

To find the reason, search the logs of the service for the number: one line has it
as `fault`, with the route and the whole error. A fault that a service behind
gateway-bff has answered keeps its number, so the line stands in the log of that service.

`coordinator/shared/fault` decides this for every service, in JSON and in Connect.
`TestNoAnswerSaysWhatIsInside` (`coordinator/tests/startup`) asks every published
method while the databases, Valkey, NATS or the other services are away, and looks
for such words in the answers.

## api.iogrid.org

| Method | Outside caller | Asks for |
|---|---|---|
| **workloads-svc** | | `internal/server/guard.go` |
| `WorkloadDispatchService/Dispatch` (stream) | daemon `transport/src/lib.rs` | provider credential; hello, status and tunnel frames only for its own attempts |
| `GET /v1/providers/{id}/assigned-workloads` | daemon `workload-ios/src/build_poller.rs` | that provider |
| `POST …/{attempt}/status`, `…/logs` | same | that provider, own attempts |
| `GET …/{attempt}/source` | same | that provider, own attempt that is not over; the provider is marked as trusted |
| `PUT …/{attempt}/artifacts/{name}`, `…/artifacts-on-failure/{name}`, `…/statement` | same | that provider, own attempt that is not over |
| **providers-svc** | | `internal/server/guard.go` |
| `POST /api/v1/providers/pair` | daemon `transport/src/identity.rs` | pairing token (single use, at most 1 h) |
| `GET /api/v1/providers/address` | daemon `routing/src/egress.rs` | open: the address the caller is seen under |
| `POST /api/v1/providers/{id}/capabilities` | daemon `core/src/capability_report.rs` | that provider |
| `POST /api/v1/providers/{id}/program` | daemon `core/src/program.rs` | that provider |
| `GET`, `POST /api/v1/providers/{id}/ai` | daemon `core/src/run_ai.rs` | that provider |
| `SchedulingService/StreamHeartbeats` (stream) | daemon `transport/src/lib.rs` | provider credential, own heartbeats |
| **program-gateway** | | build-gateway `cmd/program-gateway` |
| WebSocket `GET /v1/line` | daemon `line/src/lib.rs` | provider credential, in the `Authorization` of the upgrade. Then the line carries only our requests to the programs that run there ([the contract](../contracts/line-v1.md)). 503 while programs are off |
| **vpn-svc** (`/v1/vpn`) | | `internal/server/guard.go` |
| `GET /regions` | iOS app, CLI | open: region names and counts; while `VPN_HOMES` is on, in `homes` the countries in which a home has room; while `VPN_DIRECT` is on, `own_home`: an app can offer somebody's own computer at home; and in `kinds` how many of the computers that are on are in a home and how many in a data center ([what an internet connection counts as](../ARCHITECTURE.md#114-settings-of-a-machine)) |
| `GET /regions/{r}/providers` | iOS tunnel, CLI, CI | open, but only the count. Note 2 |
| `POST /sessions`, `/sessions/mobile` | iOS app, CLI, SDKs | API key in the body. `"kind": "home"` or `"datacenter"` takes only such a computer, now and at a failover; without it any. None there: 503, never the other kind. A new number from a network that an administrator has stopped: 403 `network_stopped`. A phone may send `mlkem768_key` and hears `mlkem768_answer` ([ADR 0025](../adr/0025-a-second-key-for-the-vpn.md)). With the key of a signed-in device the balance of its person pays, and `/sessions` is not for it: 402 `balance_empty`, 403 `account_frozen` ([the contract](../contracts/account-app-v1.md)) |
| `POST /sessions/home` | iOS tunnel (a place that is a home) | API key in the body, as for `/sessions/mobile`. The answer is a credential for the line `/way`, for one day and for one home that is somebody else's ([ADR 0033](../adr/0033-a-home-is-a-place-of-the-vpn.md)). 405 while `VPN_HOMES` is off |
| `GET /sessions/{id}`; `confirm`, `refresh`, `terminate`, `failover`, `bind-customer-wg-key` | iOS app, CLI, Go SDK | API key of the session's customer. The session of a signed-in device is for the key of that device alone |
| `POST /sessions/{id}/heartbeat` | iOS tunnel, at the end of a session | API key of the session's customer |
| `POST /sessions/{id}/bind-provider` | daemon `routing/src/peer_binder.rs` | the provider the session is assigned to. It may answer the phone's question for a second key here, once |
| `/providers/{id}/register`, `candidates`, `health`, `offline`, `assigned-sessions`, `bound-sessions` | daemon `routing/src/{health,ice,peer_binder}.rs` | that provider. `register` and `health` only for a computer of an account in `VPN_EXITS_OF`, for all others 403 `not_an_exit` |
| `GET /providers/{id}/bad-hosts` | daemon `core/src/bad_hosts.rs`, where the owner shares | that provider. The hosts that no guest reaches, and how old the list is. With `?have=<hash>` only the age when it is still the same. 503 while there is none: then the home lets in nobody |
| `GET /customers/{id}/sessions`, `POST …/terminate-all` | CLI | that customer, but no signed-in device. Without the sessions of such devices, which only our own services see and end here |
| `GET /customers/{id}/plan` | iOS app | that customer: until when he has paid, what he has used of the free share, and why his VPN is stopped if we have stopped it. A signed-in device reads its balance instead of the free share |
| `POST /months` | iOS app, 2.4 and later; the programs for a Mac and for Android | API key in the body, and the secret of a month that is paid. billing-svc says whether it is, and it counts once. Whoever has the secret is on the month: five devices at the same time, ten in all ([the contract](../contracts/vpn-month-v1.md)) |
| `POST /months/take-off` | the same | API key in the body, and the secret: whoever has it takes off any device of that month, or himself. Without a place there 404 |
| `POST /forget` | the page `/vpn/delete` of the website | open: the number of a device, in the body, is all that its owner has. It deletes the number, makes its connections nobody's, and ends one that goes out through somebody's home. A paid month that runs and a stop stay, so nobody takes a month from somebody else with it ([ADR 0004](../adr/0004-paying-for-builds.md), section 10) |
| WebSocket `GET /way` | daemon `home-vpn/src/server.rs`, the program on a person's own device `vpn/way` | provider credential, the credential of the device, or that of a connection from `/sessions/home`. Then the line brings the two ends of one account together, and somebody with such a connection to the one home it is for, when that home's owner shares ([the contract](../contracts/vpn-way-v1.md)). A customer's program shows a pass, which names the one computer that it may go to ([direct-v1](../contracts/direct-v1.md)). It carries no packets of theirs. 404 while `VPN_DIRECT` is off, but for programs and computers not once `VPN_WAY_PASS_KEYS` is set |
| `POST /devices` | `vpn/way` | a code from the owner's page: 10 minutes, one device. The answer is its credential, once. The same 404 |
| **identity-svc** | | `internal/server/handlers/handlers.go` |
| `/v1/auth/magic-link/request`, `/complete` | user, from the e-mailed link | open; so many mails an hour for an address, apart from those of the website and of the admin console; single-use token. While ioGrid is closed only an [invited](../RUNBOOKS.md#closed-website) address gets a mail and a session; the answer is the same for all, and so many questions an hour from one caller |
| `/v1/auth/code`, `/code/use` | the app on an iPhone | open; the limits and the equal answers of the codes of the website ([ADR 0010](../adr/0010-invited-only.md#signing-in-with-a-code)); a code of six digits, good once, for ten minutes and with the secret that asked for it. 404 where no codes are mailed. The end is a session, as after a link |
| `/v1/auth/refresh`, `/sign-out` | holder of a refresh token | refresh token in the body; while ioGrid is closed only of an invited address |
| **gateway-bff** (`/healthz`, `/api/v1/*`, `/status/*`) | web, API users | `/api/v1/*` needs a login; ids and maps in a request: [next section](#gateway-bff-what-a-login-may-reach). `internal/server/anonymous_test.go` lists the exceptions: sign-in, sign-out, `offramp/providers`, `webhooks/offramp` (partner signature), `webhooks/ping`, `payments/{id}`, `wallet-proofs`, `ask`, `tell-me`, `earn/open`. `/healthz`, `/status/*` are open. Only where `BUILDS_OFF` is set, the paths of `build-gateway` answer 403 `builds_off` to everybody |

`POST /api/v1/ask` and `/tell-me` take a mail address and what its owner wants: an invitation, or one
mail on the day something opens. Anybody can type any address, so the answer is the same for all, a
row proves nothing, and nothing is mailed. identity-svc counts: 30 an hour for a caller (the limit
of the sign-in links), 20 for a mailbox, 500 new ones in all. The operators read the list
([Closed website](../RUNBOOKS.md#closed-website)).

`GET /api/v1/earn/open` says which parts of the application a person can switch on today to earn
([the contract](../contracts/earn-computer-v1.md)). It is the setting `IOGRID_EARN_OPEN`, the same for everybody.

`POST /api/v1/wallet-proofs` takes the proof that a Ping wallet has signed an ask of ours: at most
4 KB, 60 for a caller in 10 minutes and 10 for an ask in a minute, on each replica. billing-svc
checks it, and the wallet is nobody's before the person who asked says yes on his own page
([ADR 0009, section 5.1](../adr/0009-providers-earn.md#51-a-wallet-that-is-connected-with-ping)).

`POST /api/v1/webhooks/ping` takes the messages of Ping, the payment service: at most
1 MiB, passed on byte for byte to billing-svc, which checks the signature
(Standard Webhooks) and the time, and then asks Ping itself what is true. `401`: not
from Ping. `404`: this installation is not connected to Ping. `503`: send it again,
also when our own connection is broken.

Every service answers a body above 64 KB with 413, also before a login, and a compressed one
with 415. What takes more is in `LargerBodies` in its `internal/server/routes.go`: the report
and the log of a Mac (4 MB), an order (1 MB), the webhook of a partner (1 MB), the schedule of a
home with its list of addresses (1 MB), and what counts for itself: files, and the services of
Connect in workloads-svc and providers-svc, with 4 MB for each message.

Note 1: the released iOS app sends no key with this call and now gets 401. It
sends it once, ignores the answer, and got an error before as well: the call
needs a $GRID escrow, and `/sessions/mobile` never opens one.

Note 2: the list has the id, key and home IP addresses of every provider. An API
key does not open it, because anybody can get one; it takes the service token.
No released client sends a key here. A customer learns the address of a provider
from his own session, and only while that session lasts. The provider's id in
those answers is not a secret: nothing accepts it as proof.

### gateway-bff: what a login may reach

Every handler that takes an id or a free-form map from the client, and what it
is held against. All other handlers take the user from the login and nothing
else. Handlers are in
`coordinator/services/gateway-bff/internal/handlers/`.

| Route under `/api/v1` | From the client | Check |
|---|---|---|
| `POST /customer/workloads` | workspace id | member of the workspace |
| | workload id, submitting user | ignored, set by us |
| | `labels` | `build_id`, `dispatched_*` and `result_*` are refused (400), and removed from the answer. workloads-svc itself takes `build_id` only with the dispatch token |
| | type iOS or Android build, or the payload of one | refused (400), with a text that names `POST /v1/builds` of `build.iogrid.org`, the only way in for builds. workloads-svc itself takes one only with the dispatch token |
| | `docker.env`, `gpu.env` | none needed: they go into the customer's own container, no service reads them |
| `GET /customer/workloads`, `/customer/usage` | workspace id | member of the workspace |
| `GET /customer/workloads/{id}/events` | workload id | member of the workload's workspace |
| `POST`, `GET`, `DELETE /customer/builds/{id}/install-links`, `DELETE …/{link}` | workspace id | member of the workspace |
| `GET`, `POST /customer/phones`, `GET`, `POST …/apps`, `GET`, `PATCH`, `DELETE …/{id}`, `POST …/{id}/open`, `…/pause`, `…/tell`, `…/bring-back`, `…/apps`, `DELETE …/{id}/apps/{app}` | workspace id | member of the workspace to see them; its owner or an admin for everything else, because the workspace pays for the minutes. For anybody else the workspace is not there (404) |
| `GET`, `POST /customer/links`, `DELETE …/{id}`, `DELETE …/{id}/visits/{visit}` | workspace id | member of the workspace to see them; its owner or an admin to make and end one, because the workspace pays for its visitors. For anybody else the workspace is not there (404). Only the answer to `POST` has the address of a link |
| `GET`, `POST /customer/programs`, `GET`, `DELETE …/{id}`, `GET …/{id}/logs` | workspace id | member of the workspace to see them; its owner or an admin to start and stop one, because the workspace pays. For anybody else the workspace is not there (404). 503 `programs_off` while programs are off |
| `POST /customer/connect/look` | the code that a program shows | any person who is signed in and has the code, 20 calls in ten minutes. It says what the program calls itself, what it asks for and, for `programs`, what they may cost in a day ([ADR 0023](../adr/0023-a-program-asks-for-its-key.md)) |
| `POST /customer/connect` | the code, yes or no, workspace id with a yes | the same; a yes only by the owner or an admin of the workspace, because it pays. The key goes to the program, never to this caller |
| | who orders | ignored, set by us |
| `GET /customer/builds` | workspace id | member of the workspace; for anybody else it is not there (404). Without the address of the code, the command and the settings of an order |
| | build id, name of a result, id of a link | build-gateway answers only for builds and links of that workspace, anything else gets 404 |
| `GET /customer/builds/{id}`, `…/shown/{name}` | workspace id | member of the workspace; for anybody else it is not there (404). `shown` gives films and pictures only, never the app |
| `GET`, `POST /customer/builds/{id}/testflight`, `GET`, `PUT`, `DELETE /customer/apple-key` | workspace id | member of the workspace to see how it stands; its owner or an admin to send an app and to give or delete the Apple key ([ADR 0031](../adr/0031-to-the-customers-own-testflight.md)). The key itself is in no answer. **Nothing at the edge may keep the body of the `PUT`** |
| `GET`, `POST /customer/api-keys` | workspace id | member of the workspace to see them; its owner or an admin to make one. identity-svc writes down who makes it before anybody gets it |
| `DELETE /customer/api-keys/{id}` | workspace id, key id | owner or admin of the workspace, and the key is one of its newest 200 |
| `GET /customer/credit`, `/customer/billing/balance` | workspace id | member of the workspace; to which wallet something was sent, with which transfer and why it came back only its owner or admin |
| `GET /customer/billing/topups` | workspace id | member of the workspace; who is not its owner or admin gets an answer that nothing is sold |
| | `returned`, the id of an order | only an order of that workspace is read again; any other id changes nothing and shows nothing |
| `GET /payments/{id}`, open | id of an order and workspace id, both out of the address a buyer comes back to | the two belong together, else 404; the answer is the state and the number of tokens, nothing else |
| `POST /customer/billing/topups` | workspace id | owner or admin of the workspace |
| | `id`, made by the page | the same id is the same order; with other content or for another workspace 409 |
| | `units` | whole GRID, 10 to 1,000 for one payment; the price and the amount are ours |
| `POST /customer/billing/topups/{id}/cancel` | workspace id | owner or admin of the workspace |
| | id of an order | only an order of that workspace that nobody has paid ends; any other id changes nothing and gets the same answer as an order that is paid |
| `POST /customer/billing/vpn-months` | workspace id | owner or admin of the workspace. 404 while no month is sold |
| | `paid`, a fingerprint made by the app | the same one is the same month; of another workspace 409 |
| | `most` | what the buyer has seen as the price: when a month costs more, 409 and nothing is taken |
| `POST /customer/billing/vpn-months/paid` | workspace id | owner or admin of the workspace |
| | `paid`, as above | yes or no: whether a month is paid with it. Not by whom, and not whether it is used |
| `GET /customer/billing/sends` | workspace id | member of the workspace; who is not its owner gets an answer that nothing can be sent, an admin with `owner_only`. The rest is about the user himself: his last one, his limits |
| `POST /customer/billing/sends` | workspace id | the owner of the workspace; an admin gets 403 `owner_only` |
| | `id`, made by the page | the same id is the same transfer; with another amount, by somebody else or for another workspace 409 |
| | `amount` | at least 1 GRID, at most what is available, within the limits of the day |
| | `wallet`, the number of the wallet that the page showed | it goes to the wallet of the login. Any other number: 409, and nothing is sent. An address is refused as an unknown field |
| `GET /vpn/account` | workspace id | member of the workspace |
| `GET /vpn/config-for-platform` | customer id | the user himself, or member of that workspace |
| `GET /vpn/home` | nothing | the user from the login: his computers, as providers-svc knows them, and his devices at program-gateway. `{"on": false}` while it is switched off. `stopped`: why we have stopped his VPN over the computers of others, if we have |
| `POST /vpn/home/devices` | `computer`, a provider id | one of the user's own providers, else 404. program-gateway asks providers-svc again whose it is and in which country, and the computer itself whether its owner has said yes. The answer is the settings file with the pass, once |
| | `name` | one line of at most 64 letters, shown to the user alone |
| `DELETE /vpn/home/devices/{id}` | id of a device | program-gateway ends it only for its owner, anybody else gets 404 |
| `GET /vpn/own` | nothing | the user from the login: his computers, and which of them lets his own devices out now, and his phones at vpn-svc. `{"on": false}` while `VPN_DIRECT` is off |
| `POST /vpn/own/codes` | nothing | the code is for the account of the login; it works once, for 10 minutes, and whoever has it goes out through a computer of this account |
| `DELETE /vpn/own/devices/{id}` | id of a phone | vpn-svc ends it only for its owner, anybody else gets 404 |
| `GET`, `POST /vpn/devices`, `GET /vpn/balance` | nothing but the name of a device, 1 to 60 characters | the user from the login, and the oldest workspace that they own: the key is made for that one, and paid from it. A workspace in which they only work never pays. At most 20 new keys an hour. The gift is made once for each person, by billing-svc |
| `DELETE /vpn/devices/{id}` | id of a device | one of the keys for the VPN in that same workspace, anything else gets 404 |
| `GET /provide/dashboard`, `/schedule`, `/audit/stream` | provider id | one of the user's own providers |
| `GET /provide/earnings`, `/earnings/builds` | state, payout id, build id to go on from | the owner is the user from the login; billing-svc answers only with his earnings |
| `GET`, `POST /provide/earnings/wallet`, `POST /provide/earnings/wallet/ask`, `/undo` | wallet, number, signature; id of the change | the owner is the user from the login, and the mail about a change goes to his address. Asking needs a sign-in of the last five minutes; setting needs the signature of the wallet over the text of billing-svc |
| `POST /provide/earnings/wallet/connect`, `GET`, `POST`, `DELETE …/connect/{id}`, `POST /provide/earnings/wallet/disconnect` | id of the ask, id of the wallet | the user from the login, a member of anything or not. An ask is only his who made it: with another login its id is too old. Making one needs a sign-in of the last five minutes |
| `POST /provide/schedule` | provider id in `config` | one of the user's own providers |
| `POST /provide/pairing-tokens` | nothing, or `account_id`, the one that the page has shown | the owner is the user from the login, and another `account_id` gets 409 `another_account`; ten per user and hour; the token works once, for 30 minutes |
| `GET /provide/pairing-tokens/{id}` | id of a token, not the token | providers-svc answers only its owner (`GetPairing`), anybody else gets 404 |
| `PUT /provide/primary-provider` | provider id | providers-svc changes it only for its owner (`SetPrimaryProvider`) |
| `POST /provide/terms` | a version of the terms for owners, `yes` true or false | providers-svc keeps it for the person who is signed in, and for nobody else (`AnswerTerms`). Without a yes to the version of 2026-12-28 or a later one the machines of this person get no programs of others and no calls for AI; a no takes those away that run there |
| `POST /provide/machines/{id}/build-check` | provider id, version of the terms | providers-svc stores the question only for the owner of the machine (`AskForCheck`), anybody else gets 404. It changes nothing about what the machine may get: only an administrator answers |
| `POST /provide/machines/{id}/pause` | provider id, `on` true or false | providers-svc keeps it only for the owner of the machine (`SetPaused`), anybody else gets 404. The machine gets nothing new until he takes it back; a build goes to its end, and an open phone is told, saved and closed within some minutes. It ends no pause that somebody has made at the machine itself, and no stop by ioGrid |
| `POST /provide/machines/{id}/program` | provider id, a version or `always` | providers-svc keeps it only for the owner of the machine (`ProgramWanted`), anybody else gets 404. The machine takes only a version that ioGrid wants there, signed and newer than its own |
| `POST /provide/machines/{id}/switch-off` | provider id, `ios` or `android` | workloads-svc notes it only for the owner of the machine (`SwitchOff`), anybody else gets 404. There is no route that switches something on: only the Mac can |
| `DELETE /provide/machines/{id}` | provider id, `same_as` the id of another one | providers-svc removes it only for its owner (`RemoveProvider`), anybody else gets 404. A machine that ioGrid has stopped stays stopped. With `same_as` both have to be his, and the page has to ask him whether they are one (`SameComputer`): the other one then gets the name, stays paused if this one was, stays stopped by an administrator if this one was, and gets nothing else of this one |
| `POST /provide/machines/{id}/other-computer` | provider id | providers-svc keeps it only for the owner of the machine (`OtherComputer`), anybody else gets 404. It ends that question |
| `/workspaces/{id}`, `/workspaces/{id}/members`, `…/{userID}` | workspace id, user id | identity-svc `workspace.go`: member to read, ADMIN to change, OWNER to delete |
| `GET`, `POST /workspaces/{id}/invitations`, `DELETE …/{invitation}` | workspace id, mail address, role | identity-svc `team.go`: its owner or an admin, and only for a role below their own. The answer never says whether the address has an account |
| `GET /invitations`, `POST`, `DELETE /invitations/{id}` | id of an invitation | identity-svc: it was sent to an address that the user has proven |
| `GET`, `POST`, `DELETE /me/leaving` | amount that is given up | only about the user from the login. `DELETE /me` answers 410 and names it |
| `GET /me/wishes`, `DELETE /me/wishes/{what}` | name of a thing that is not open yet | what the address of the login is told of on the day it opens, and no other address: nobody can name one |
| `POST /me/identifiers` | e-mail or account that is stored as verified | service token only. The web's server calls it after the sign-in |
| `DELETE /me/identifiers/{id}` | identifier id | identity-svc: one of the user's own |
| `DELETE /account/sessions/{id}` | session id | identity-svc: one of the user's own |
| `POST /account/wallets`, `/wallets/challenge`, `DELETE /wallets/{address}` | wallet address | the wallet's signature; to remove one, bound to the user |
| `POST /account/notifications` | map `prefs` | none needed: stored for the user, given back to him. identity-svc reads `email` of the four kinds of mail that can be switched off, and nothing else |
| `POST /onboard/customer` | workspace handle | not taken by another user. identity-svc makes the workspace, for the user from the login. `POST /workspaces` makes one too. Who owns 20 gets 409 `too_many_workspaces` from both |
| `POST /offramp/start` | wallet address, return URL | passed on to the partner; the request is stored for the user from the login |
| `GET /offramp/status/{id}` | request id | started by the user |
| `GET /admin/providers/{id}/earnings`, `/audit/stream` | any id | ADMIN role |
| `POST /admin/providers/list` | page | ADMIN role. All computers with their owners' ids. It changes nothing; the look is in the log of what administrators do |
| `POST /admin/credit/money`, `…/{id}/book`, `…/{id}/close` | signature of a transaction, amount, sender; number of an entry, workspace id; `reason` | ADMIN role. billing-svc takes a transaction once and one decision about it; the workspace must have had credit before |
| `GET /admin/credit/accounts/{id}/balance` | any workspace id | ADMIN role. What its members see of it, without the wallets. The log of gateway-bff says who has opened whose, and when |
| `POST /admin/people/find` | an address, whole, in the body | ADMIN role. Who has an account with it, that person's own workspace, and whether it is invited; nothing for a part of one. No log has the address |
| `GET /admin/requests`, `GET`, `POST /admin/people/{id}/requests` | any user id; `kind`, `arrived`, `reason` | ADMIN role. Who wants to see what we keep about them, or that we erase it, with what was done about it. A request of a person who is erased has only a number |
| `POST /admin/people/{id}/requests/{request}/file` | user id and number of one of that person's requests | ADMIN role. Everything that the services keep about the person, in the answer and nowhere else. Never where a connection went, never a secret or the hash of one, never who else was in it |
| `POST /admin/people/{id}/requests/{request}/erase`, `/keep`, `/end` | as above; `gives_up`, `how`, `reason` | ADMIN role. Erasing is the deletion of `POST /me/leaving`: seven days, in which the owner can keep the account. They get a mail about it, and `mailed` says whether one leaves. `/keep` takes back in these days what an administrator has set, never what the person has set alone. All are in the log of what administrators do and among the steps of the request |
| `GET /admin/misuse`, `/admin/misuse/{id}`, `/{id}/exit` | number of a report | ADMIN role. Who has told us of a misuse, and which computer had the exit at that time, with who used it then. Never what a customer visited, and nothing from longer ago than a month |
| `POST /admin/misuse` | `arrived`, `happened`, `address` of the exit, `port`, `order`, `mail` of who told us, `says` | ADMIN role. A report that came by mail. The log of what administrators do has neither the address nor the mail nor the words |
| `POST /admin/misuse/{id}/computers/{machine}/stop`, `/customers/{workspace}/stop`, `/vpn/{customer}/stop`, `/end`, `/forget` | number of the report, a computer, a workspace or a customer of the VPN; `how`, `reason` | ADMIN role. The same stops as `PUT /admin/providers/{id}/stop`, `POST /admin/credit/accounts/{id}/freeze` and `PUT /admin/vpn/customers/{id}/stop`, and each is a step of the report, which is only added to |
| `POST /admin/credit/takebacks` | `id`, made by the page; workspace id, amount, `reason` | ADMIN role. Once per id, and never more than the workspace was given |
| `POST /admin/credit/receipts/{id}/book`, `/close` | number of a receipt, workspace id, `reason` | ADMIN role. billing-svc books a receipt once, and refuses what no person may decide |
| `GET /admin/programs`, `POST /admin/programs/orders` | version, way, share, machine ids | ADMIN role. Each order is stored with the administrator's id, and refused for a version without a signed package |
| `POST /admin/providers/{id}/removal` | any id | ADMIN role. Takes a computer that is gone out of the list of its owner, who can add it again. The act is in the log of what administrators do |
| `PUT /admin/providers/{id}/stop` | any id; `stopped`, `reason` | ADMIN role. The computer gets nothing new until it is let go on, also after it was added again with the same key, under whatever account, or set up again; its owner reads the reason. The act is in the log of what administrators do and in the provider's audit log |
| `GET`, `PUT /admin/vpn/customers/{id}/stop` | any number of a customer of the VPN; `stopped`, `reason` | ADMIN role. The VPN of this customer ends within two minutes and does not come back until it is let go on, also not with a key that they have made for another workspace. The answer has the stops from before too, each with who, when and why. Only the customer reads the reason, never the others in a workspace of theirs, and never who did it. An administrator who may only look cannot change it. The act is in the log of what administrators do |
| `PUT /admin/network/stops` | `network`, an address on the internet; `stopped`, `for`, `why`, one of three words | ADMIN role. No number that the VPN does not know yet gets a free share there until the stop ends. Numbers that exist, accounts and paid months go on. The address is deleted when the stop is lifted or over. The act is in the log of what administrators do, without the address |
| `GET`, `PUT /admin/providers/{id}/build-trust` | any id; `trusted`, `reason`, `looked_at` | ADMIN role. The change is in the provider's audit log, with the administrator's id. A yes for a machine that was set up again must name what was looked at |
| `GET /admin/earnings/{id}`, `/builds`, `POST /admin/earnings/{id}/stop` | any user id; `stopped`, `reason` | ADMIN role. The stop is stored with the administrator's id |

### Not published

| Method | Asks for |
|---|---|
| `WorkloadSubmissionService/*`, `WorkloadDispatchService/AckAssignment`, `GetAssignment` | service token |
| `ProviderRegistrationService/*`, `SchedulingService/*` except the stream, `DashboardService/*` | service token |
| `/iogrid.identity.v1.*` | a login; `CompleteSiwsBinding` is closed |
| `/v1/auth/siws/*` | `user_id` must be the signed-in user |
| `/v1/auth/google/*`, `/v1/auth/step-up/*` | no outside caller |
| `/v1/vpn/sessions/{id}/settle` | API key of the session's customer |
| `/metrics`, `/readyz`, `/internal/*` of any service, and all else that stands in no table here | reachable inside the cluster only. The check in CI is red for a route that lets anything of it through, also for one that nobody has thought of |

## Other hosts

| Host | Methods | Asks for |
|---|---|---|
| `build.iogrid.org` | `/v1/builds`, `/v1/builds/{id}`, `…/logs`, `PUT …/source`, `…/lease`, `…/artifacts/{name}`, `…/artifacts-on-failure/{name}` | API key for builds, made on the website (scope `builds`) or given out by the operator; builds of the key's workspace only. Builds enter nowhere else. An order for Android is refused as long as `BUILD_GATEWAY_ANDROID` is off |
| | `GET /v1/builds/credit` | the same API key: what its own workspace has left to build with |
| | `/v1/builds/{id}/demo-links`, `…/demo-links/{link}` | API key given out by the operator |
| | `GET /v1/demos`, `DELETE /v1/demos/{id}` | the API key of the links; the phones of the links of its workspace that run |
| | `POST /v1/demos` | the reference of a link, in the body. From a web page only the website's own, by its `Origin` |
| | `POST /v1/demos/{id}/state` | the key that the start gave to this visitor |
| | WebSocket `/v1/demos/{id}/view` (demo-gateway) | the same key in the first message, within 5 s, and the `Origin` of the website |
| | WebSocket `/v1/demos/{id}/device` (demo-gateway) | the key of the device, once; no `Origin` |
| | `POST /v1/device/code`, `POST /v1/device/token` | nobody has a key here: this is how a program gets one, after a person has said yes on the website ([the contract](../contracts/device-v1.md)). 404 while `BUILD_GATEWAY_DEVICE` is off |
| | `POST`, `GET /v1/programs`, `GET`, `DELETE /v1/programs/{id}`, `GET …/logs` | the same API key, or one from the website that is good for `programs`; the programs of its workspace only ([the contract](../contracts/programs-v1.md)). 503 `programs_off` while `BUILD_GATEWAY_PROGRAMS` is off, and for every workspace that is neither in `BUILD_GATEWAY_PROGRAMS_OURS` nor in `BUILD_GATEWAY_PROGRAMS_FOR` |
| | any method on `/v1/programs/{id}/http` and below (program-gateway) | the same key as in the line before, which does not go on to the program. The rest of the path is the customer's own: **whatever writes down requests at the edge must leave it out** |
| | `POST /v1/ai/chat/completions`, `…/audio/transcriptions`, `…/audio/speech`, `GET …/models` (program-gateway) | the same API key. 503 `programs_off` while `PROGRAM_GATEWAY_AI` is off ([the models](ai-models.md)); `GET /v1/ai/models` is free and names each model's `ready`. Questions, sounds and answers are in no log and no table: **nothing at the edge may keep bodies** |
| | `POST /v1/direct/passes` (program-gateway) | the same API key: a pass of ten minutes with which the customer's program goes straight to one computer ([the contract](../contracts/direct-v1.md)). 503 `programs_off` while `PROGRAM_GATEWAY_DIRECT` is off. The answer is the pass: **nothing at the edge may keep bodies** |
| | `GET /v1/direct/start`, `…/keys` (program-gateway) | nobody: what a program has to know before it asks, and the public keys that the passes are signed with |
| | `POST /v1/direct/receipts` (program-gateway) | the credential of a computer: what was used with the passes to this computer. Each receipt is signed by the customer's program. It is taken also while the passes are off |
| | `POST /v1/sign-in-help/{place}/join`, `…/ask` (program-gateway) | no key: the Mac at the end of the line that has this place checks a signature, and lets an iPhone in only with the code on its own screen ([the contract](../contracts/sign-in-help-v1.md)). 503 `mac_gone` while `PROGRAM_GATEWAY_SIGN_IN_HELP` is off. A minute: 60 questions for a place, 120 from an address, 6000 in all; those for a place that nobody has count apart. A question has 1 KB and 3 s to arrive. The place says which Mac and is in no log and no trace of ours. **Do not switch on an access log at the edge for these paths** |
| | `POST /v1/sign-in-help/find` (program-gateway) | no key: an iPhone that has no Mac signs its question, and gets one whose owner has switched on that other people may come ([the contract](../contracts/sign-in-help-find-v1.md)). It needs a pass that the server of the app has signed ([how passes are switched on](passes-for-a-mac.md)), or a ticket that is in `SIGN_IN_HELP_FIND_TICKETS` of `build-gateway-config`, `<SHA-256 of its 32 bytes in hex>=<how many iPhones>,<until, as 2027-01-31T18:00:00Z>`, several with spaces between them. Both empty, the default, or wrong: 503 `none_free` for everybody, and for a wrong value one line at error level at the start, without the value. An iPhone that came with one is in the table `sign_in_help_phones`, by its SHA-256, and stays let in when the ticket or the pass is over: to shut it out, delete its row; one that came with a pass gets a new one, so lock its seat (that takes no Mac away: the same page says what it does not do). A minute: 120 questions from an address, 6000 in all, 30 of them with one seat, and those without such a ticket or pass count apart. An iPhone with one may ask 3 times in 30 seconds, and 30 times in an hour a Mac is asked for it; then 429 with `Retry-After` |
| | `/v1/phones`, `/v1/phones/apps`, `/v1/phones/{phone}`, `…/apps`, `…/open`, `…/pause` | the API key of a workspace, as for a build. It reaches only phones that were made with a key of the same workspace, never one that a person has made ([ADR 0013](../adr/0013-an-agent-uses-a-phone.md)) |
| | `PUT /v1/phones/apps/{id}` | a permit that gateway-bff gave to somebody who is signed in, or this service to a program with an API key: for one file of this size, in his workspace, good for 15 minutes. From a web page only the website's own, by its `Origin` ([ADR 0008](../adr/0008-phones-that-stay.md)) |
| | `/v1/phones/{phone}/openings/{number}/begin`, `…/data`, `…/apps`, `…/done` | the key that the order of this one opening brings to its machine, good for `begin` once; then a key that the machine has made itself. Both end with the opening ([the contract](../contracts/phones-v1/README.md)) |
| | `POST`, `GET`, `DELETE /v1/builds/{id}/install-links`, `DELETE …/{link}` | the same API key, builds and links of its workspace only |
| | `POST`, `GET /v1/builds/{id}/testflight` | the same API key: sends a finished app of its workspace to TestFlight with the workspace's own Apple key, and says how it stands ([ADR 0031](../adr/0031-to-the-customers-own-testflight.md)) |
| | `GET`, `PUT`, `DELETE /v1/apple-key` | the same API key. `PUT` takes the Apple key, at most 10 in a minute for a workspace; no answer ever has it, only its ID. **Nothing at the edge may keep the body** |
| | `PUT /v1/builds/{id}/signed/{result}` | the same API key. The body has to be the result of that build with a signature added, else 422 ([the contract](../contracts/builds-v1/README.md#7-the-install-link)) |
| | `POST /v1/install-links/download` | no account: the reference of a link for an Android app, in the body, as in the next row. It gives five addresses in 24 hours. Only the origin of the website may read the answer in a browser |
| | `GET`, `HEAD /v1/install-files/{secret}/{name}.apk` | the address itself: 256 random bits, one file, ten minutes. The browser of a phone sends no key with a download, so this one right stands in the path. It is in no log and no trace of ours. **Do not switch on an access log at the edge for these paths.** 300 requests per address and minute |
| | `POST /v1/install-links/lookup`, `POST /v1/installs` | no account: the reference of a link in the body, 256 random bits, 24 hours, used once; the same `attempt` again gets the same answer ([ADR 0005](../adr/0005-install-links.md)). 300 requests per link and minute; no limit by address. Only the origin of the website may read the answer of the first one in a browser, that of the second none. With the row below at most 4 of them ask the database at a time, the others wait |
| | `GET /v1/installs/current/app`, `…/rights` | the installation key that `POST /v1/installs` gave; one file only. 300 requests per key and minute |
| | `GET /v1/installs/current`, `POST /v1/installs/events` | the same key. A report is checked and not kept |
| | `DELETE /v1/installs/current` | the same key. It forgets that installation. Every key in the right form hears `204`, also one that never was |
| | `GET /v1/xcode-versions` | open: a static list |
| | not published: `/internal/v1/builds/*`; `/internal/v1/demos/*` of both services | dispatch token; token of the demos |
| | not published: `/internal/v1/workspaces/*`, `/internal/v1/owners/*`, `/internal/v1/ai/health` | service token |
| `proxy.iogrid.org:443` | SOCKS5 or HTTP CONNECT inside TLS | API key (`proxy-gateway/internal/proxy/proxy.go`) |
| `home.iogrid.org:443` | HTTP CONNECT inside TLS, which ends in program-gateway | the pass of one device. It gets into the internet through its owner's own computer only, and the owner has said yes there ([the contract](../contracts/vpn-v1.md)). Closed while `PROGRAM_GATEWAY_VPN` is off. **No access log at the edge or in the pod may keep where a device goes** |
| `iogrid.org`, `www`, `app` | web pages; `/api/*` | `/api/*`: the user's session cookie (`web/src/lib/bff-proxy.ts`) |
| `admin.iogrid.org` | everything but the sign-in page | session of an address in `IOGRID_ADMIN_EMAILS` (`admin/src/middleware.ts`) |
| `releases.iogrid.org` | installer downloads | open: redirects to the GitHub releases, no server behind it |
| UDP 3478 (`vpn-svc-stun`), 51820 (`vpn-gateway-wireguard`) | STUN, WireGuard | STUN is open by design; WireGuard needs a registered key |

## Upgrading daemons

A daemon built before this change sends no credential. The coordinator refuses
all its calls until the host is upgraded; there is no transition period.

- **Paired host** (has `cert.pem`, `key.pem` and a `provider_id` in
  `config.toml`): install the new `iogridd` and restart it. No new pairing, the
  provider id stays.
- **Unpaired VPN host** (started with `--vpn-svc` and `--provider-id`, or with a
  `provider_id` file in its state directory): it has no key the coordinator
  knows. Upgrade, pair it
  ([how to get a token](../runbooks/vpn/operator-paired-daemon.md#getting-a-pairing-token)),
  and remove `--provider-id` / `IOGRID_PROVIDER_ID` from its service unit. It
  gets a new provider id.
- `iogridd` logs `no provider credential, the coordinator will refuse this host`
  when it has no usable key. A `key.pem` that is not an ECDSA P-256 key must be
  deleted before pairing again.
