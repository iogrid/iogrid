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
`adhoc profiles` against Apple. [Look at this in the first dry run](#look-at-this-in-the-first-dry-run)
lists what the first runs will show.

Build it into a folder of its own, **outside of every repository**. The plan and the profiles
name people's iPhones, and this repository is public:

```bash
mkdir -m 700 ~/adhoc
(cd cmd/adhoc && go build -o ~/adhoc/adhoc .)
cd ~/adhoc && ./adhoc help
```

The program refuses a plan and a folder for results inside of a Git work tree, of any repository.
`.gitignore` names these files too, and `iogrid build` does not send them (tools after
`v0.1.3-cli`).

## What it cannot do

A distribution certificate signs all apps of a team. Whoever revokes it stops every app that is
signed ad hoc with it, on every iPhone at once. Other tools can do that or make new ones:
`fastlane match nuke` revokes them, `fastlane cert` and Xcode's automatic signing make one when
they find none that they can use. This one can do neither. Everything that it sends goes through
one place with a fixed list, [`gate.go`](../../cmd/adhoc/gate.go):

| | certificates | devices | identifiers | capabilities | profiles |
|---|---|---|---|---|---|
| read | yes | yes | yes | with the identifier | yes |
| make | **no** | **no** | with `--make` | with `--make` | with `--make` |
| change, delete, revoke | **no** | **no** | **no** | **no** | **no** |

It talks to `api.appstoreconnect.apple.com` only, over HTTPS, and follows no redirect. What it
sends to read carries a token that can only read, so that Apple, too, would refuse anything else.
If Apple does not take such a token, it says so and goes on with one without that limit.

## Profiles

### The plan

The plan is a JSON file, for example `~/adhoc/adhoc-plan.json`. It names people's iPhones, so
**keep it out of every repository**.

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
cd ~/adhoc
./adhoc profiles --plan adhoc-plan.json                        # only reads, and says what is missing
./adhoc profiles --plan adhoc-plan.json --out profiles --make  # makes it, and writes the profiles
```

It reads everything first. If one thing is not as the plan says, it makes nothing at all. One
thing it can learn only while it makes: whether another team has an identifier. Then the entries
before that one are made already.

| What it finds | What it does |
|---|---|
| no such identifier | makes it, with the capabilities of the plan |
| the identifier with the same capabilities | uses it, and says whether it has the name of the plan. If not, it may be somebody else's: look before `--make` |
| the identifier with other capabilities | says which, and stops. It never changes one |
| an identifier of your team that differs only in capital letters | says so and stops |
| another team has the identifier | says so and stops |
| an ad hoc profile for exactly this certificate and these iPhones, still valid | uses it, whatever its name is |
| a profile of that name that does not fit | leaves it alone, and makes one with a number behind the name |

So a second run makes nothing. After it has switched on a capability it waits half a minute,
because Apple may make a profile without it before that. It looks into each profile for the right
that belongs to the capability (for `APPLE_ID_AUTH`, `APP_GROUPS`, `ASSOCIATED_DOMAINS`,
`NETWORK_EXTENSIONS` and `PUSH_NOTIFICATIONS`) and does not write one down that lacks it.

### When it stops halfway

**Only what Apple's own answer 201 to this run names is ours.** If an answer is lost, or Apple
answers 500, an identifier that is there afterwards may be the one of a colleague who was quicker. Nobody
can tell from the outside. The program does not touch it.

It says by name what it has made, and what it may have made:

```text
certainly made: 0 identifiers, 0 capabilities, 0 profiles
unknown: these may have been made
  identifier org.example.app with the name "Example App"
```

| Exit code | |
|---|---|
| 0 | with `--make`: everything is there and written down. Without: nothing is in the way. What is missing stands in the output |
| 1 | something is not as it has to be. What was made is named |
| 2 | the call or the plan is wrong. Apple was not asked |
| 3 | **nobody can say who has made something at Apple.** Look at it on Apple's website first. The program says where, and what each thing that you may find means |

| Apple's answer to an order | What the program does |
|---|---|
| a refusal (400, 403, 409 ...) | stops: nothing was made |
| too many requests (429): refused, too | waits, looks whether somebody else has made it by now, and if not, sends it again |
| any other than 201 with the new entry in it, such as 200, 202 or a redirect | stops with 3, also when it names an entry: nobody knows what it means |
| none, or 500 and above, for an identifier or a capability | waits and looks. If an identifier is there now, it stops with 3. If not, it sends it again: Apple can hold it only once |
| the same for a profile | looks and stops with 3. It does not send it again, because Apple may take two profiles of one name. The next run uses the one that is there, if it fits |

An identifier that this run has made and that lacks capabilities is not finished by the next run:
that one cannot know whose it is. Switch them on by hand, then run it again. **Nothing ever has to
be deleted**: a profile that is of no use does no harm.

### What comes out

In the folder of `--out`, readable for you alone: `<identifier>.mobileprovision` for each
entry, and `apple-says.txt` if there is more to read, such as Apple's own words, or what a run
that stopped halfway has made (also after Ctrl-C or a closed terminal). The folder has to be new
or empty, so that no profile of an earlier run is taken for a new one. **Both kinds of file
can hold the numbers or the names of iPhones. Never publish them**, also not as an artifact of a
workflow in a public repository.

Whoever signs may want the profiles under other names, such as `App.mobileprovision` beside
`App.entitlements`: rename them.

What it prints names no person, no device and no key. **It does name the identifiers and the
profiles of the plan.** If an app is not public yet, its identifier is not either: then do not run
this where everybody reads the log.

## Package

Order the build with an unsigned archive, and put the entitlements beside it. For an app with
the extension `Tunnel.appex`:

```bash
iogrid build --command '
  xcodebuild -scheme App -destination generic/platform=iOS -archivePath build/App.xcarchive \
    archive CODE_SIGNING_ALLOWED=NO &&
  cp App/App.entitlements Tunnel/Tunnel.entitlements build/ &&
  /usr/libexec/PlistBuddy -c "Add :application-identifier string TEAM123456.org.example.app" build/App.entitlements &&
  /usr/libexec/PlistBuddy -c "Add :application-identifier string TEAM123456.org.example.app.tunnel" build/Tunnel.entitlements' \
  --result build/App.xcarchive --result 'build/*.entitlements'

~/adhoc/adhoc package --results iogrid-results --commit "$(git rev-parse HEAD)" --out ~/adhoc/package
```

`App.entitlements` is always the one of the app. The one of an extension has the name of its
folder in `PlugIns`. A part of the project without such a file needs one all the same: leave it
out of the `cp`, and `PlistBuddy` makes a new file for it.

**The entitlements in a project are not the whole list.** Xcode adds some when it signs, and here
it does not sign:

| | |
|---|---|
| `application-identifier` | the ten signs of the team, a point, and the identifier of the part. Whoever signs needs it, and a build without a signature does not add it. `package` refuses a file that lacks it, and one with the identifier of another app |
| `com.apple.developer.team-identifier` | the ten signs of the team. `package` says when it is not there: then whoever signs has to add it. Another team than in `application-identifier` is refused |
| `get-task-allow` | lets a debugger in and is for development. `package` refuses it, unless it is `false` |
| `keychain-access-groups` | only if the project has some. Write out `$(AppIdentifierPrefix)`. `package` takes the groups of this app (`TEAM123456.org.example.app`, its extensions, and what begins with that and a point) and refuses every other one: such a group opens what another app has stored |

It prints the names of all entitlements of each part. Compare them with what the app needs.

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
profile in it, links, odd file names, two files that a Mac takes for one, more than 500 MB or
100,000 files and folders, an app inside of the app (such as one for a watch), entitlements that
are missing or that belong to no part, and those with a variable such as
`$(AppIdentifierPrefix)`. A framework that its maker
has signed is allowed and named: whoever signs the app replaces that signature.

## Look at this in the first dry run

Read in Apple's documentation: the addresses, the fields and their values, the token, the
paging, the status codes and the form of an error. It does not say the following; only Apple's
real answers do. The program is built so that a wrong guess makes it stop, not make something
wrong. "Dry run" is the call without `--make`; what only an order can show is in the second table.

| In the dry run | What it means |
|---|---|
| It ends with 0 and says "yes" for the certificate and the iPhones | the addresses, the fields, the paging and the key are as we read them |
| `Apple answers 400` | Apple does not take a question as we ask it, most likely `limit[bundleIdCapabilities]`. Nothing can be made. The program has to be changed |
| `Apple takes a token that can only read: no` | Apple reads the scope of a token in another way than we. The program goes on with a token without one, and still sends no order without `--make`. No reason to stop |
| `your own team has ... already` | an identifier in other capital letters is there. Whether Apple takes both is not known. Use the one that is there |
| an identifier is there `with other capabilities`, and "More" names some that nobody has chosen | Apple switches on more by itself than In-App Purchase and Game Center, the two that the program knows. Then every new identifier would stop with "which nobody has ordered". Add it to `byApple` in `plan.go` |
| `a profile that fits is there: yes` for an app with capabilities | the program can read the rights in a real profile |
| the profile ... `is at Apple, but without the right for` ... | either it lacks it, or the rights do not stand in a real profile as plain text in one piece. Get that profile from Apple's website and look: `security cms -D -i FILE` on a Mac. If the right is there, the program reads it wrongly and has to be changed; another profile would not help |

| When something is made for the first time | What it means |
|---|---|
| `Apple answers 409 ... The identifier is not free` | another team has it, or somebody of yours has made it a moment ago and Apple's list is late: look on the website first. We expect `ENTITY_ERROR.ATTRIBUTE.INVALID (/data/attributes/identifier)`. With another code the reason may be another one: read `apple-says.txt` before you take another identifier |
| `Apple answers 409` for a capability | perhaps it is on already. The program asks only for what the list does not show, so the list was late. Look on the website; if it is on, run it again |
| `the answer to POST ... is 200, and Apple documents only 201` | Apple does it in another way than it says. Look on the website what is there now. The program has to be changed before the next `--make` |
| `Apple took it, but does not show it as it was ordered` | Apple's lists are later than a minute. For a profile: run it again in some minutes. For an identifier: look on the website and switch on by hand what is missing, then run it again |
| `Apple answers 409` for a profile | two profiles cannot have one name, and somebody was quicker. Run it again: it takes a free name |
| the first new profile is `without the right for` | half a minute was too short, or see the last line of the table above. Look into the profile before you make another one |

Two more things that no answer of Apple shows: which names it refuses (the program takes fewer
signs than Apple), and which kinds of Network Extensions a profile allows. The program looks
whether the right is there, not what it says. The signing side has to compare the profile with the
entitlements before it signs.
