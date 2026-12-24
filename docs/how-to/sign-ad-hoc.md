# Prepare an app for an ad hoc signature

ioGrid builds an iPhone app without a signature. To start on an iPhone it needs one. An
**ad hoc** signature is for a list of iPhones that are registered at Apple, without
TestFlight and without the App Store.

[`cmd/adhoc`](../../cmd/adhoc) prepares the two things that whoever signs needs. It signs
nothing itself.

| Command | What it does |
|---|---|
| `adhoc profiles` | at Apple: the identifier of the app and of each extension, and one ad hoc profile for each |
| `adhoc package` | from the results of a build: the unsigned app in one file, its SHA-256, the commit, the entitlements |

**State on 24 December 2026: tested against a stand-in for Apple only.** Nobody has run
`adhoc profiles` against Apple. [What is not known yet](#what-is-not-known-yet) lists what
the first run will show.

```bash
cd cmd/adhoc && go build -o adhoc . && ./adhoc help
```

## What it cannot do

A distribution certificate signs all apps of a team. Whoever revokes it stops each of them
on every iPhone at once. Tools that look after certificates by themselves (`fastlane cert`,
`match`, Xcode's automatic signing) may do that. This one cannot. Everything that it sends
goes through one place with a fixed list, [`gate.go`](../../cmd/adhoc/gate.go):

| | certificates | devices | identifiers | capabilities | profiles |
|---|---|---|---|---|---|
| read | yes | yes | yes | with the identifier | yes |
| make | **no** | **no** | with `--make` | with `--make` | with `--make` |
| change, delete, revoke | **no** | **no** | **no** | **no** | **no** |

It talks to `api.appstoreconnect.apple.com` only, over HTTPS, and follows no redirect.

## Profiles

### The plan

The plan is a JSON file. It names people's iPhones, so **keep it out of every repository**.

```json
{
  "certificate": { "serial": "0123456789ABCDEF0123456789ABCDEF" },
  "devices": ["A1B2C3D4E5", "Test iPhone 2"],
  "apps": [
    {
      "identifier": "org.example.app",
      "name": "Example App",
      "capabilities": ["NETWORK_EXTENSIONS"],
      "profile": "Example App ad hoc"
    },
    {
      "identifier": "org.example.app.tunnel",
      "name": "Example App Tunnel",
      "capabilities": ["NETWORK_EXTENSIONS"],
      "profile": "Example App Tunnel ad hoc"
    }
  ]
}
```

| Field | |
|---|---|
| `certificate` | the one certificate that will sign: `serial`, or `id` (Apple's id of it), or both. It has to be there, for distribution, and valid. No other one is ever taken in its place |
| `devices` | each iPhone by Apple's id of it or by its name there, 49 at most. Not its number (UDID). There is no way to say "all". An iPad, a device that is switched off, and a name that two devices have are refused |
| `apps` | one entry for the app and one for each extension |
| `identifier` | the bundle ID, without a wildcard |
| `name` | what Apple's website shows for it: letters, digits and spaces |
| `capabilities` | all that the identifier shall have, in the words of Apple's API: `NETWORK_EXTENSIONS`, `PUSH_NOTIFICATIONS` and so on. `[]` for none |
| `profile` | the name of the profile |

`APP_GROUPS`, `APPLE_ID_AUTH`, `APPLE_PAY`, `DATA_PROTECTION` and `ICLOUD` need more than being
switched on. For them make the identifier by hand on Apple's website; the program then uses it.

### The key

A team key of App Store Connect with the role Admin. The program finds it by these names, in
the environment or, with `_FILE` behind the name, in a file: `APP_STORE_CONNECT_ISSUER_ID`,
`APP_STORE_CONNECT_KEY_ID`, `APP_STORE_CONNECT_PRIVATE_KEY` (the `.p8` file, or the same as
base64). It never shows them, also not in an error.

### Look first, then make

```bash
./adhoc profiles --plan plan.json                       # only reads, and says what is missing
./adhoc profiles --plan plan.json --out new --make      # makes it, and writes the profiles
```

It reads everything first. If one thing is not as the plan says, it makes nothing at all.

| What it finds | What it does |
|---|---|
| no such identifier | makes it, with the capabilities of the plan |
| the identifier with the same capabilities | uses it |
| the identifier with other capabilities | says which, and stops. It never changes one |
| another team has the identifier | says so and stops. Apple tells this only when it is made |
| an ad hoc profile for exactly this certificate and these iPhones, still valid | uses it, whatever its name is |
| a profile of that name that does not fit | leaves it alone, and makes one with a number behind the name |

So a second run makes nothing. When Apple does not answer, the program tries again with
growing pauses, and before it sends an order again it looks whether the first one has worked.

After it has switched on a capability it waits half a minute, because Apple may make a profile
without it before that. It looks into each profile for the right that belongs to the capability
(for `APPLE_ID_AUTH`, `APP_GROUPS`, `ASSOCIATED_DOMAINS`, `NETWORK_EXTENSIONS` and
`PUSH_NOTIFICATIONS`) and does not write one down that lacks it.

If it stops between an identifier and its capabilities, it says so. Switch them on by hand,
then run it again: it cannot know its own half identifier from one of somebody else.

### What comes out

In the folder of `--out`, readable for you alone: `<identifier>.mobileprovision` for each
entry, and `apple-says.txt` if Apple refused something. **Both kinds of file can hold the
numbers or the names of iPhones. Never publish them**, also not as an artifact of a workflow in
a public repository.

Whoever signs may want the profiles under other names, such as `App.mobileprovision` beside
`App.entitlements`: rename them.

What it prints is harmless: counts, identifiers, yes and no.

## Package

Order the build with an unsigned archive, and put the entitlements beside it. For an app with
the extension `Tunnel.appex`:

```bash
iogrid build --command '
  xcodebuild -scheme App -destination generic/platform=iOS -archivePath build/App.xcarchive \
    archive CODE_SIGNING_ALLOWED=NO &&
  cp App/App.entitlements Tunnel/Tunnel.entitlements build/' \
  --result build/App.xcarchive --result 'build/*.entitlements'

adhoc package --results iogrid-results --commit "$(git rev-parse HEAD)" --out package
```

`App.entitlements` is always the one of the app. The one of an extension has the name of its
folder in `PlugIns`. If a part has none on purpose, say `--no-entitlements Tunnel`.

`package/` then holds:

| File | |
|---|---|
| `App.tar.gz` | the app. The same app always gives the same bytes: order, times, owner and rights are fixed. A program that another version of Go has built may pack it in other bytes |
| `App.entitlements`, `Tunnel.entitlements` | as they came |
| `COMMIT` | the commit that was named. The program cannot check it against the app |
| `SHA256SUMS` | of all of them |

Give the SHA-256 that it prints to whoever signs **on another way than the file**. Who can swap
the file could swap a checksum beside it.

It refuses a build for the simulator or for another processor, an app with a signature or a
profile in it, links, odd file names, two files that a Mac takes for one, more than 500 MB, an
app inside of the app (such as one for a watch), entitlements that are missing or that belong to
no part, and those with a variable such as `$(AppIdentifierPrefix)`. A framework that its maker
has signed is allowed and named: whoever signs the app replaces that signature.

## What is not known yet

Read in Apple's documentation: the addresses, the fields and their values, the token, the
paging, the status codes and the form of an error. It does not say the following. The program
is built so that a wrong guess makes it stop, not make something wrong.

- **What Apple answers for an identifier of another team.** We expect 409 with
  `ENTITY_ERROR.ATTRIBUTE.INVALID`. Any other 409 is told as "most likely another team has it", too.
- **Whether two profiles can have one name.** The program never tries.
- **Whether a list shows at once what was made a moment ago.** It asks up to six times.
- **Which names Apple refuses.** The program takes fewer signs than Apple.
- **Which capabilities a new identifier has by itself.** In-App Purchase, by Apple's help pages;
  Game Center, by older ones. Both are never counted as a difference.
- **Which kinds of Network Extensions the profile then allows.** The program looks whether the right
  is there, not what it says. The signing side has to compare the profile with the entitlements
  before it signs.
