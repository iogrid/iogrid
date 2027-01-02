# ioGrid for the iPhone

The VPN app: Swift and SwiftUI, iOS 18 and later. It replaces `mobile/ios`.

| Folder | What is in it |
|---|---|
| `App/` | The screens, the VPN as the app sees it, the wallet |
| `Tunnel/` | The program that iOS runs while the VPN is on. It asks our server for a computer, brings WireGuard up, and finds another computer when one goes away. It goes on when the app is closed |
| `Widgets/` | Home Screen, Lock Screen, Control Center, Dynamic Island |
| `Common/` | App and widgets: the globe, the places, the colours |
| `Shared/` | All three: places, orders to the tunnel, our server, whether the VPN is on, the words in six languages |
| `engine/` | Go: WireGuard to a place of ours and the way to a home, as one library for the tunnel |

- **One sign-in** for the VPN and the wallet: an address and six digits (`App/Account.swift`,
  [account-app-v1](../../docs/contracts/account-app-v1.md)). The iPhone then has a key of its own for the VPN. The tunnel gets
  the key and never the session, and keeps it in its own keychain: nothing of it is in the settings that iOS keeps of a VPN.
- **A paid month of version 2.5** goes on with its old number until it is over (`Who` in `App/Session.swift`). No new number is made.
- **App and widgets share nothing.** The three programs have no app group: what a widget shows it finds out by itself, and its
  buttons run in the app (`Common/Buttons.swift`). The tunnel tells the widgets and the control to look again when it has started and
  when it ends, and sends the notification "The VPN is off" when nobody has switched it off (`Tunnel/Ending.swift`). A tunnel that
  falls tells nobody: a widget says "Protected" for half an hour at most, and the control until it is used or told (`Shared/Sight.swift`).
- **WireGuard** is the copy in `mobile/ios/vendor/wireguard-apple-swift6`, with two parts of ours in
  `Sources/WireGuardKitGo/entry`: the way through two countries ([ADR 0026](../../docs/adr/0026-through-two-countries.md))
  and the disguise for networks that stop a VPN ([ADR 0028](../../docs/adr/0028-a-vpn-in-disguise.md)). Their tests need no Mac.
- **A home is a place like any other**, while our server names countries with one
  ([ADR 0033](../../docs/adr/0033-a-home-is-a-place-of-the-vpn.md)). The way there is `vpn/way`, the same as in the apps for
  computers, and the home does not see the address of the phone (`Tunnel/HomeLine.swift`).
- **The second key** of a connection, against a quantum computer of the future: `Shared/SecondKey.swift`,
  [ADR 0025](../../docs/adr/0025-a-second-key-for-the-vpn.md).

## Building

On a Mac with Xcode 26, or with `iogrid build`:

```
bash scripts/build.sh pictures              # for the simulator, with a picture of every scene (App/IoGridApp.swift)
COMMIT=$(git rev-parse HEAD) bash scripts/build.sh phone   # for an iPhone, not signed: build/to-sign/
```

Both build `tests/main.swift` first and run it. The simulator has no VPN: whether it connects shows only a real iPhone.

The sign-in and the wallet are tried without a Mac: `web/tests/journey/iphone-app-buys.journey.ts` makes the calls of
`App/Account.swift`, `App/Wallet.swift` and `Shared/Coordinator.swift` to the real services. It keeps what they answer in `tests/answers`, and `tests/main.swift` reads that with
the types of the app. After a change on purpose, `IPHONE_ANSWERS=write pnpm test:journey journey/iphone-app-buys` in `web/`
writes the answers again.

A pull request that changes the app runs the first on a Mac of GitHub and keeps the pictures
([`iphone-app.yml`](../../.github/workflows/iphone-app.yml)).
