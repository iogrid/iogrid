# demo-device

Shows an iPhone app to a visitor in a browser. It runs on a Mac, in the virtual machine that is there for one demo:
it starts a simulated iPhone, installs the app, sends the screen as H.264 and gives the visitor's touches and keys to
the phone. The other end is `demo-gateway`. The messages between them are in
[docs/contracts/demo-v1](../docs/contracts/demo-v1/README.md).

```
demo-device (Go)  --WebSocket, outwards only-->  demo-gateway  -->  the visitor's browser
   |  xcrun simctl: start the phone, install and open the app, clipboard
   +- screen (Swift): picture out of the simulator's memory -> H.264; fingers, keys, turn -> the phone
```

**Why two languages.** The program is Go, as the other end is, with the same WebSocket library: so the protocol, the order
of what a visitor does and the back-pressure are tested without a Mac. Swift is only what needs Apple's frameworks. It is
compiled in the machine by the Xcode that is there, beside the first steps, so no built program lies in the repository
and it always fits its simulator. When it does not compile, the demo ends at once: the first error stands in the log, all
that the compiler said in `build/compile.txt`. No other dependency, no telemetry.

## What it does

1. It connects and says `hello` at once. The visitor sees how far it is, and the key is used up before the app, which is not
   ours, runs on this machine.
2. It starts the newest plain iPhone, installs the app and opens it once. The image of the machine should have the shared
   cache of iOS (`simctl runtime dyld_shared_cache update --all`); where it is missing it is made here. Measured with
   Xcode 26.5 on macOS 26, 4 processors: the first start takes 422 s without it, 53 s with it, and making it 80 s.
3. It waits until the machine is quiet, 90 seconds at most. Only then come the pictures and `running`.
4. It ends with exit code 0 when the relay closes with 1000 or answers 410, and by itself 60 s after `DEMO_SECONDS`.

- **Pictures:** 800 x 1744, 30 a second while something moves, none while nothing does. A key frame only when somebody asks.
- **Slow connection:** a picture that has waited half a second is dropped, with all others up to the next key frame. The
  bits go down to 70 %, and slowly up again. The key frame is asked for when the connection takes something again.
- **Text** that an American keyboard has goes in by keys, everything else by the clipboard and Cmd+V. So do quotes and
  double dashes: iOS makes other signs of them when they are typed.
- **A quiet phone:** services that no app needs (Siri, photo analysis, news and others, `services.go`) are switched off
  before the phone starts. Push, StoreKit, Sign in with Apple, HealthKit and what else an app uses stay on.
- **Keychain:** an app that was built with `CODE_SIGNING_ALLOWED=NO` lacks the rights that the keychain asks for
  (error -34018). `internal/rights` writes them into the program and signs it with the local signature. No certificate
  and no account is involved. An app that Xcode has signed has them already and stays as it is.
- **The log** can be read by the maker of the app. No text, key or place of a touch goes into it, only their number.

**Not there:** the message `keyboard` is never sent; the keyboard of glass is part of the picture instead. To know
that a text field is in use, code has to be loaded into the visitor's app or a test runner attached to it (tapflow has done
both), and we do neither. No sound.

## Checks

| | |
|---|---|
| `bash check.sh` | everything that needs no Mac, with stand-ins for Apple's programs |
| `bash kit.sh kit.tar.gz` | the kit for `BUILD_GATEWAY_DEMO_KIT`, on Linux |
| `bash kit.sh --try <folder>`, then on a Mac `bash try.sh` | the whole device with a small app against a stand-in for relay and visitor: start, touch to picture, text, two fingers, turning, pictures a second, a slow visitor, JPEG, restart, a second start. Before that the types of all Swift files (`build/types.txt`), and when the visitor cannot get the phone, the steps that need no screen program (`mac_test.go`). Results in `build/results.json`; the exit code is 1 when something is wrong or too slow. As an order of a build: `bash try.sh \|\| true`, because results only come back from a command that ends with 0 |
