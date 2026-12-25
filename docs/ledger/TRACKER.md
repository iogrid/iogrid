# Tracker: what works, what is being built, what is planned

State of 25 December 2026, by the code on `main`, the merged pull requests and the open issues. A pull request that
changes a row changes it here too. The complete list is always [the open issues](https://github.com/iogrid/iogrid/issues).
Older entries, until 24 December 2026, are in Git's history: `git log -- docs/ledger/TRACKER.md`.

**In the code** means: it is on `main` and its tests run in CI. It does not mean that a person has used it on the
running service; walks of that kind are recorded in [TRUST.md](./TRUST.md).

## Works today

| What | How far | Where |
|---|---|---|
| Installation on empty databases | Every service starts by itself, waits for its message broker and makes its own tables | [#880](https://github.com/iogrid/iogrid/pull/880) |
| A new customer | From the sign-in link in a mail to a workspace and an API key; tested in a browser in CI | [#880](https://github.com/iogrid/iogrid/pull/880) |
| Sign-in at the installation's own issuer | The website and the admin console offer it where an OpenID Connect issuer is set; tested in CI at a small issuer of the test | [#886](https://github.com/iogrid/iogrid/pull/886) |
| Sign-out | A sign-out holds on the website and in the admin console; a session ends 30 days after the sign-in | [#882](https://github.com/iogrid/iogrid/pull/882) |
| Adding a machine | One command for macOS, Linux and Windows installs, connects, updates and goes back. A first real Mac joined with the public command; taking it from the website and seeing the machine there has run only in tests | [#881](https://github.com/iogrid/iogrid/pull/881), [#859](https://github.com/iogrid/iogrid/issues/859) |
| iPhone builds on a home Mac | The checks of a project send the source, a virtual machine made for this one build builds it and is deleted, and the app comes back. Five projects of our own have done it, private ones among them; others cannot order yet. One Mac so far, with a program that is not released yet, so one build at a time | [#887](https://github.com/iogrid/iogrid/pull/887), [#890](https://github.com/iogrid/iogrid/pull/890), [#885](https://github.com/iogrid/iogrid/pull/885), [#861](https://github.com/iogrid/iogrid/issues/861) |
| A provider's share | Recorded and shown in test tokens without value. Nothing pays out | [#879](https://github.com/iogrid/iogrid/pull/879) |
| VPN command line for Linux | Published as [`v0.1.4-cli`](https://github.com/iogrid/iogrid/releases/tag/v0.1.4-cli), the same program as the order tool. It says "established" only after a handshake with the provider's machine | [#850](https://github.com/iogrid/iogrid/pull/850) |
| New images of the services | The job that brings them does not depend on the website any more | [#877](https://github.com/iogrid/iogrid/pull/877) |
| Known holes in dependencies | Asked for the Go services, the provider program and the websites when a dependency changes, and by a daily run. On 25 December the packages were renewed: of 332 reports two were left, by our own count | [#878](https://github.com/iogrid/iogrid/pull/878), [#898](https://github.com/iogrid/iogrid/pull/898) |
| Network rules | One NetworkPolicy per workload, held against one table in CI | [#883](https://github.com/iogrid/iogrid/pull/883) |
| New versions of the services behind the public address | The old version answers until no new calls reach it. Measured from outside at one roll-out of four services (builds, machines, VPN, account): no failed call. The running website is set the same way since 24 December, its manifest in this repository is not yet; nobody has measured it there. Home machines move to the new version in about a second instead of six (median; the slowest took three): measured in a test with 200 simulated ones, not on the running service yet | [#894](https://github.com/iogrid/iogrid/pull/894), [#900](https://github.com/iogrid/iogrid/pull/900), [#920](https://github.com/iogrid/iogrid/pull/920) |
| "Ready" means ready | The website and the admin console say that they are ready only after their database has answered once and has the tables of a sign-in, and the VPN configuration says what is missing | [#899](https://github.com/iogrid/iogrid/pull/899) |
| Services show each other who they are | On nine connections between services (the table is in ADR 0004) the caller sends a short-lived token of the cluster, and the called service checks and counts it. It refuses nobody yet: that comes after one day in which each of these callers has shown itself to each of its receivers and nothing else was counted | [#903](https://github.com/iogrid/iogrid/pull/903), [ADR 0004](../adr/0004-paying-for-builds.md) |
| Ad hoc profiles for an iPhone app | A program and a job, started by hand, make the identifiers and profiles for registered iPhones at Apple. They cannot make or revoke a certificate and cannot delete anything. It has made something once so far, on 25 December: three identifiers with two capabilities, and three profiles. A second program can order one certificate for a request that somebody else has made; it only looks unless it is told to order, and it has not run at Apple yet | [#908](https://github.com/iogrid/iogrid/pull/908), [#910](https://github.com/iogrid/iogrid/pull/910), [#918](https://github.com/iogrid/iogrid/pull/918) |
| Order tool for iPhone builds | Published as [`v0.1.4-cli`](https://github.com/iogrid/iogrid/releases/tag/v0.1.4-cli); the action takes this version, held to its checksum | [#897](https://github.com/iogrid/iogrid/pull/897), [#907](https://github.com/iogrid/iogrid/pull/907) |
| A link that brings a finished app to an iPhone | The maker orders a link for a build; it works once and for 24 hours. The app that installs it shows the link and gets the file for the iPhone, and what the maker takes back ends. The app that installs can also ask what the iPhone has, report that an app was installed or renewed, and say that it is gone; that installation is then forgotten for good. Live since 25 December: links were walked the whole way from outside, and the file that came was the one that was built; no real iPhone has done it yet | [#901](https://github.com/iogrid/iogrid/pull/901), [#928](https://github.com/iogrid/iogrid/pull/928) |
| TestFlight builds | One job, started by hand, instead of eleven that had each done one thing once. It has not run yet | [#916](https://github.com/iogrid/iogrid/pull/916) |
| Events that cannot be stored | An event about usage or a block that can never be stored is put aside whole, with the reason, an alarm tells the operators, and they can play it in again. The running services do this since 25 December; none has been put aside so far | [#913](https://github.com/iogrid/iogrid/pull/913) |
| Installation without iPhone builds | The address for builds says that they are switched off, instead of "not found". Off by default, and not tried in a cluster | [#914](https://github.com/iogrid/iogrid/pull/914) |
| Size and time of a request | The body of a request has a largest size on every route of the services and of both websites, 64 KB unless the route needs more. It has 20 seconds to arrive at both websites and at the services for builds, machines and work; at the other services the whole request has 30 seconds. Files and the open lines of home machines have rules of their own. Live since 25 December, measured from outside | [#919](https://github.com/iogrid/iogrid/pull/919), [#924](https://github.com/iogrid/iogrid/pull/924), [#930](https://github.com/iogrid/iogrid/pull/930) |
| Mails with a sign-in link | One service counts for the website, the console and the API: an address gets three an hour at each of them, and a mail that could not be sent does not count. Without an answer from that service the website and the console send no link. Live since 25 December | [#927](https://github.com/iogrid/iogrid/pull/927) |
| Checks that say what is so | Six checks that went red by chance are repaired. A timed check of the running service that goes red opens an issue. The start-up tests of all services run side by side, in about two minutes instead of ten | [#909](https://github.com/iogrid/iogrid/pull/909), [#917](https://github.com/iogrid/iogrid/pull/917), [#921](https://github.com/iogrid/iogrid/pull/921), [#923](https://github.com/iogrid/iogrid/pull/923), [#926](https://github.com/iogrid/iogrid/pull/926) |

## Being built

| What | What is missing | Where |
|---|---|---|
| Residential proxy | The gateway, its limits and the counting of traffic are in the code. It is not switched on: it needs a store of its own for the counts first | [#880](https://github.com/iogrid/iogrid/pull/880), [gateway](../../coordinator/services/proxy-gateway/README.md) |
| More Macs for iPhone builds | The release of the Mac program that builds each app in a virtual machine of its own | [#885](https://github.com/iogrid/iogrid/pull/885), [#861](https://github.com/iogrid/iogrid/issues/861) |
| Signed iPhone apps | A run with a real certificate, up to TestFlight. The code already takes a certificate as a secret of the build | [#861](https://github.com/iogrid/iogrid/issues/861) |
| A finished app installed from the iPhone alone | The page that a browser shows for such a link, which is written and whose checks are green, not merged yet; and the app that installs, a project of its own | [#929](https://github.com/iogrid/iogrid/pull/929), [#866](https://github.com/iogrid/iogrid/issues/866) |
| The app in the browser, for people without an iPhone | The whole trial ran on a real Mac on 25 December with a test app and with our own: touches, letters, scrolling and turning are right, a touch changes the picture after 19 ms (median of 20, on that Mac), and after ten minutes it still sends 30 pictures a second. The visitor is to use the app and nothing else of the phone; that is still in trial. Missing: that; the page on a real iPhone; a start in a new virtual machine that takes less than the present three and a half minutes; the first person who opens a link. It is switched off | [#862](https://github.com/iogrid/iogrid/issues/862), [#912](https://github.com/iogrid/iogrid/pull/912) |
| A failed iOS build that a program can read and repair | Machine-readable reasons of a failure | [#869](https://github.com/iogrid/iogrid/issues/869) |
| Builds paid in advance from a balance | The balances, the page where operators give credit, and the alarms are in the code, with a test token. Builds do not draw from a balance yet | [#892](https://github.com/iogrid/iogrid/pull/892), [#868](https://github.com/iogrid/iogrid/issues/868) |
| A Mac that joins without a person at its screen | A way that needs no desktop session, for iOS builds only | [#863](https://github.com/iogrid/iogrid/issues/863) |
| VPN app for iPhone (closed beta test) | Proof that a phone's traffic goes through the tunnel; renewal of an old key. In the code since 24 December: the app says "Connected" only while answers come back through the VPN | [#895](https://github.com/iogrid/iogrid/pull/895), [#813](https://github.com/iogrid/iogrid/issues/813), [#815](https://github.com/iogrid/iogrid/issues/815), [#789](https://github.com/iogrid/iogrid/issues/789) |
| Website texts | Some sentences on paying, speed and links are not true yet | [#872](https://github.com/iogrid/iogrid/issues/872) |
| New images of the website | They are brought to the running website by hand | [#876](https://github.com/iogrid/iogrid/issues/876) |

## Planned

| What | Depends on | Where |
|---|---|---|
| Containers and GPU jobs | They do not run at all today. One program, whose owner chooses the kinds of work | [#864](https://github.com/iogrid/iogrid/issues/864) |
| iOS tests in the simulator as a ready option, TestFlight in the customer's name | Results that also come back when a test fails ([#869](https://github.com/iogrid/iogrid/issues/869)); signed apps ([#861](https://github.com/iogrid/iogrid/issues/861)) | [#862](https://github.com/iogrid/iogrid/issues/862) |
| iOS builds for other companies | Apple's licence: one Mac per customer for at least 24 hours | [#865](https://github.com/iogrid/iogrid/issues/865) |
| Paying providers: $GRID, cash, a free VPN, a donation | Payouts that cannot happen twice; the token on the main network | [#814](https://github.com/iogrid/iogrid/issues/814), [#665](https://github.com/iogrid/iogrid/issues/665) |
| Sign-in with Google | An own application at Google | [#646](https://github.com/iogrid/iogrid/issues/646) |
| VPN command line for macOS and Windows | Routes: on these systems it cannot send the traffic through the tunnel yet, so it refuses to connect | [client](../../sdks/go/vpn/tunnel_route_other.go) |
| Top-up in the iPhone app through Ping's payment service | The person signs one amount, once; the approve page goes away | [#884](https://github.com/iogrid/iogrid/issues/884) |
| iPhone app in the App Store, app for Android | A public beta test first | [#574](https://github.com/iogrid/iogrid/issues/574) |
| Android: builds by order, and the emulator in the browser | The iPhone part comes first | [#904](https://github.com/iogrid/iogrid/issues/904) |
