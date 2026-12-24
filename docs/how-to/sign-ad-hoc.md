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

**State on 25 December 2026: run against Apple once with `--make`.** It made three identifiers
with two capabilities, and three profiles. [Look at this in the first dry
run](#look-at-this-in-the-first-dry-run) says what to read before the first run of another team.

Build it into a folder of its own, **outside of every repository**. The plan and the profiles
name people's iPhones, and this repository is public:

```bash
mkdir -m 700 ~/adhoc
(cd cmd/adhoc && go build -o ~/adhoc/adhoc .)
cd ~/adhoc && ./adhoc help
```

The program refuses a plan and a folder for results inside of a Git work tree, of any repository.
`.gitignore` names these files too, and `iogrid build` does not send them (tools after
`v0.1.4-cli`).

## What it cannot do

A distribution certificate signs all apps of a team. Whoever revokes it stops every app that is
signed ad hoc with it, on every iPhone at once. Other tools can do that or make new ones:
`fastlane match nuke` revokes them, `fastlane cert` and Xcode's automatic signing make one when
they find none that they can use. This one can do neither; for the rare day on which the team needs one more
there is [a program of its own](#one-more-certificate). Everything that it sends goes through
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
  "devices": ["Test iPhone"],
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
| `devices` | the iPhones of the one person who tries the app, one or two, each by its name at Apple, letter by letter. Not its number (UDID), and there is no way to say "all". A name that is not there, one that two devices have, an iPad, and a device that is switched off: it stops before it makes anything |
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

### Which iPhones are registered

```bash
cd ~/adhoc && ./adhoc iphones --out iphones      # their names are then in iphones/apple-says.txt
```

It makes nothing, prints only how many there are, and never asks for their numbers. **Take only the
iPhones of the person who tries the app**: others that are registered belong to other people.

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
because Apple may make a profile without it before that.

**It looks into each finished profile, new or old, before it writes it down:**

| In the profile | It has to be |
|---|---|
| `application-identifier` | the ten signs of the team and the identifier of this entry. Not one for every app (`*`) |
| `com.apple.developer.team-identifier` | the same team |
| `get-task-allow` | `false`: `true` lets a debugger in and is for development |
| `beta-reports-active` | not there: it is for TestFlight |
| the rights for `APPLE_ID_AUTH`, `APP_GROUPS`, `ASSOCIATED_DOMAINS`, `NETWORK_EXTENSIONS`, `PUSH_NOTIFICATIONS` | there if the plan has the capability, and not there if it has not |
| the right for `NETWORK_EXTENSIONS` | holds `packet-tunnel-provider` |
| the iPhones | those of the plan and no other: Apple's list names the same ones, and the profile holds as many |

If something of it is wrong, it says what, does not write that profile down, and **does not begin
with the entries that come after it** in the plan. For each profile that is good it prints one line,
with the day on which it ends and the number of its iPhones.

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
that stopped halfway has made (also after Ctrl-C or a closed terminal). After a look it says how many
certificates your team has, of which kind each is and when it ends. The folder has to be new
or empty, so that no profile of an earlier run is taken for a new one. **Both kinds of file
can hold the numbers or the names of iPhones. Never publish them**, also not as an artifact of a
workflow in a public repository.

Whoever signs may want the profiles under other names, such as `App.mobileprovision` beside
`App.entitlements`: rename them.

What it prints names no person, no device and no key. **It does name the identifiers and the
profiles of the plan.** If an app is not public yet, its identifier is not either: where everybody
reads the log, run it only in the way of the next part.

### On GitHub

The workflow [`adhoc-profiles`](../../.github/workflows/adhoc-profiles.yml) does the same with the key
that lies in the secrets of this repository. Everybody can read its log and its artifacts. So the log
holds only an exit code and numbers, and all the rest is locked for one receiver:

```text
made: exit 0
identifiers: 2 made, 0 there already, 0 unknown
capabilities: 3 made, 0 there already, 0 unknown
profiles: 2 made, 0 there already, 0 unknown
```

**Once: the receiver's pair of keys**, made on the receiver's own machine. The key never leaves it.
The certificate is public, and so is the name in it: take no real one.

```bash
mkdir -m 700 ~/adhoc-key && cd ~/adhoc-key && umask 077     # so key.pem has the mode 600
openssl req -x509 -newkey rsa:3072 -nodes -days 30 -subj /CN=adhoc -keyout key.pem -out recipient.pem
gh variable set ADHOC_RECIPIENT --repo OWNER/REPOSITORY < recipient.pem   # never key.pem
tr -d '\n' < ~/adhoc/adhoc-plan.json | gh secret set ADHOC_PLAN --repo OWNER/REPOSITORY
```

The plan goes there as one line, because GitHub hides a secret in a log only as a whole.

Without the plan, with a certificate that `openssl` does not take, or with one that has ended or has a
weak key, the job stops before it asks Apple.

**Then four runs, and each one only after somebody has read what the last one saw.** The first needs
no plan yet. All that its log says is `listed: exit 0`. If the receiver cannot open its artifact, go
no further.

```bash
gh workflow run adhoc-profiles --repo OWNER/REPOSITORY -f iphones=true  # 1. the names, for the plans
gh workflow run adhoc-profiles --repo OWNER/REPOSITORY                  # 2. looks, with the plan for a look
gh workflow run adhoc-profiles --repo OWNER/REPOSITORY                  # 3. looks, with the real plan
gh workflow run adhoc-profiles --repo OWNER/REPOSITORY -f make=true     # 4. makes what is missing
```

**Run 2 is for the time before the first `make`, and again if Apple has changed something.** When all
identifiers of a plan are new, a look at them ends with 0 and has never read one with capabilities. If
Apple's answer about those has another form than we read in its documentation, only `make` would
find out, and leave an identifier half finished. So look first with a plan of its own that names an
identifier of your team which is there already and has capabilities. Never start that plan with
`make`. Read `errors.txt`:

| It says | |
|---|---|
| `have no name that this program can read`, `Apple shows it` ... `times`, `comes without its` ... , `shows only` ... `of its` ... `entries`, or `Apple answers 400` | **no `make`.** The program has to be changed first. `apple-says.txt` has what Apple has shown |
| nothing, exit code 0 | the program reads it as it is. Go on |
| `is there with other capabilities than in the plan` | it can read them. Correct the plan for the look by what stands behind "Missing" and "More", and look again until it ends with 0: only then it reads the profiles, too. If "More" names one that nobody has chosen, see `byApple` in the table [below](#look-at-this-in-the-first-dry-run) before any `make` |

`output.txt` then says `a profile that is there can be read: yes` with the number of its certificates and
devices: the program has read one profile of your team in the same way as it will read the new ones.
Does it say 0 certificates, look at that profile on Apple's website before any `make`.

Then put the real plan into `ADHOC_PLAN` again.

There is an artifact after every run, also after one that failed, was cancelled or took too long. It
is there for three days. The receiver opens it:

```bash
gh run list --repo OWNER/REPOSITORY --workflow adhoc-profiles   # the number of the run, for RUN
mkdir ~/adhoc-key/RUN && cd ~/adhoc-key/RUN && umask 077
gh run download RUN --repo OWNER/REPOSITORY --name adhoc-profiles
openssl cms -decrypt -binary -inform DER -in adhoc-profiles.cms -inkey ../key.pem -recip ../recipient.pem -out result.tar
tar -xf result.tar
```

| In `result/` | |
|---|---|
| `output.txt`, `errors.txt` | what the program said. Read both: the log says only the exit code |
| `iphones/apple-says.txt` | the names of the registered iPhones, after the first run |
| `profiles/` | the profiles, and `apple-says.txt` |
| `shell.txt` | what the shell of the job complained about, or that the program was not started |

**If a number stands before "unknown", or the exit code is 3: do not start it with `make` again.**

1. Open the artifact. `errors.txt` says what to look at on Apple's website, and what each thing that
   you may find means.
2. Look there. Switch on by hand what is missing on an identifier that is yours. Delete nothing.
3. Start the job without `make`. If it ends with 0, start it with `make`: it uses what is there.

"no numbers" means that it stopped before it had read everything at Apple, so it has made nothing. With
exit code 137 it was ended by force and could not say what it had made: do the same three steps, and
look on the website for everything in the plan.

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

## One more certificate

For when the team needs a second distribution certificate, for example because nobody has the private
key of the first one any more. [`cmd/onecert`](../../cmd/onecert) orders **one** certificate of the kind
Apple Distribution. It is a program of its own, so that `cmd/adhoc` keeps its promise never to make one.

| It can | It cannot |
|---|---|
| read the list of certificates, and with `--make` send one order for one certificate | revoke, delete or change one. Nothing that is there changes, and what it has signed goes on |
| read afterwards whether the certificate is there, if Apple's answer is not clear | send a second order in the same run, whatever Apple says. [`gate.go`](../../cmd/onecert/gate.go) lets the order out once |
| read a signing request, which is public | read, make or ask for a private key. It refuses a file that holds one |

**Is a place free?** Apple gives a team only a few, and says how many only when it refuses. Others report
three, shared by the kinds for iPhone apps. After a look `apple-says.txt` has all certificates of the
team, each with its kind and its last day. `DISTRIBUTION_MANAGED` is one that Apple keeps for the team,
and seems to take a place, too. If no place is free, Apple refuses the order and nothing changes. Which one could
go is a question for a person, never for a program: whoever revokes one stops every app that is
signed ad hoc with it.

**This is for one second certificate and no further one.** The program orders only if the team has exactly
one for distribution. Apple Distribution, iOS Distribution and `DISTRIBUTION_MANAGED` count, also if they
have ended and Apple still shows them. The number is fixed in [`order.go`](../../cmd/onecert/order.go) and no
option, so that nobody takes a place by a second start.

**1. The pair of keys**, on the machine of whoever will sign, and nowhere else. It asks for a password.
Apple puts its own names into the certificate, so take no real one here.

```bash
umask 077 && mkdir -p ~/onecert && cd ~/onecert &&
  if [ -s distribution.key ]; then echo "There is a key already, and it stays."; else
    openssl req -new -newkey rsa:2048 -subj /CN=onecert -keyout distribution.key -out request.pem
  fi
```

It asks whether there is a key because `openssl` does not: it writes a new one over the old one, and then
the certificate of the old one is worth nothing. Never make a second pair because a run ended badly. If there
is a key and no `request.pem`: `openssl req -new -key distribution.key -subj /CN=onecert -out request.pem`.

`request.pem` is public. `distribution.key` never leaves that machine: without it the certificate is
worth nothing, and with it anybody can sign in the name of the team.

**The sum says which request it is.** A secret on GitHub cannot be read back, so look and order print the
SHA-256 of the public key in the request. The first line computes the same 64 signs from the request, and
the second one from the private key. If they are not the same, the two do not belong together.

```bash
openssl req -in request.pem -noout -pubkey | openssl pkey -pubin -outform DER | openssl dgst -sha256 -r
openssl pkey -in distribution.key -pubout -outform DER | openssl dgst -sha256 -r
```

**2. The request goes where the program runs**, together with its sum, which its owner sends on another
way. The steps are the same on a machine of your own and on GitHub. On GitHub it is the workflow
[`one-certificate`](../../.github/workflows/one-certificate.yml). It runs only on main, takes the key for
Apple from the secrets, and locks all that comes out for the receiver of [the other job](#on-github),
whose variable `ADHOC_RECIPIENT` it uses. Its log has one line, such as `looked: exit 0`.

```bash
(cd cmd/onecert && go build -o ~/onecert/onecert .)                     # here, or
gh secret set ONECERT_REQUEST --repo OWNER/REPOSITORY < request.pem     # on GitHub. Never distribution.key
```

**3. Look, and read what it says.** It makes nothing.

```bash
cd ~/onecert && ./onecert --request request.pem --out look              # here, or
gh workflow run one-certificate --repo OWNER/REPOSITORY                 # on GitHub, and then
gh run download RUN_ID --repo OWNER/REPOSITORY --name one-certificate
openssl cms -decrypt -binary -inform DER -in one-certificate.cms -inkey ~/adhoc-key/key.pem | tar -xf -
```

Go on only if all of this is so:

| | |
|---|---|
| `SHA-256 of its public key` | is the sum that the owner of the key has sent. Otherwise it is another request. The order needs it |
| `Certificates of the team before this run`, in `apple-says.txt` | are the ones that you expect, of each kind |
| `The team in them`, in `apple-says.txt` | is yours. The key for Apple decides at which team the order is |
| `this program would refuse --make now` | `no`. It orders only for a team that has exactly one certificate for distribution |

**4. Only then order, once**, with that sum in the place of `SUM`. Without it, or with another one, nothing is
ordered: so an order is never for another request, also if somebody has changed the secret since the look.

```bash
./onecert --request request.pem --out made --make --sum SUM
```

or on GitHub, and never both:

```bash
gh workflow run one-certificate --repo OWNER/REPOSITORY -f make=true -f sum=SUM
```

| Exit code | |
|---|---|
| 0 | after a look: one more can be ordered, as far as can be seen. After an order: the certificate is in `certificate.cer` |
| 1 | nothing was made. If Apple has refused, its words are in `apple-says.txt`. Also when a certificate with the key of this request is there already: then it is in `certificate.cer`, and if this request was ever ordered, the work is done |
| 2 | the call, the request or the key for Apple is wrong, or the job has refused an order: its log says why. Apple was not asked |
| 4 | the certificate is made, and a file could not be written. A look with the same request writes it down and ends with 1 |
| 3; and also 2, one above 4 or none at all, if it has said `the order goes out now` (in the job in `output.txt`) or nobody can read what it has said | **nobody can say whether a certificate was made. Do not start it again**, and not with "Re-run jobs" either. Keep `request.pem` and its key. Look at Apple's website (Certificates) first. If there is a new one, a look with the same request finds it by its key, writes it down and ends with 1. If there is none, look again the next day, there and with the program. Only then a person decides about another order, with the same request and never with a new one |

**The job sends no second order within a day.** Apple's list may not show at once what an order has made, and
until then the program cannot see it. So before an order the job asks GitHub whether an earlier run has come
that far within the last day. If one has, or if GitHub gives no clear answer, it sends none, also if the
earlier one has made nothing. So start one run at a time: one that is cancelled before it begins, also by a
newer start behind it, costs the day, too. To delete a run does not help: a gap in their numbers is no clear
answer. "Re-run jobs" does nothing at all. A look is free at any time. On a machine of your own only the folder of the first order
remembers it: the same line again stops, because `made` is not empty. Do not take another name for it.

**After exit code 0, and with `certificate.cer` in your hand, take the request away from GitHub.** Nobody needs
it there any more, and without it every later start stops before Apple is asked. Not after 3 or 4: the look that finds the certificate needs the same
request.

```bash
gh secret delete ONECERT_REQUEST --repo OWNER/REPOSITORY
```

It orders nothing if a certificate with the key of the request is there already, of whatever kind, if the
team has none or more than one for distribution, or if it cannot see all certificates.

**5. In the same hour, write down** the serial number, the last day and where the private key lies, in the
place where your team keeps that, and tell whoever watches the certificates. Otherwise somebody takes the
new one for a stranger's and revokes it. The owner of the key checks that the certificate belongs to the key
and that Apple has issued it.

**6. Use it.** `apple-says.txt` has Apple's id and the serial number of the new certificate, one of which
belongs into the plan for `adhoc profiles`. Profiles name their certificate, so those of the first one
stay as they are, and the new one needs profiles of its own.

**State on 25 December 2026: tested against a stand-in for Apple only.** Nobody has run it against Apple.
Read in Apple's documentation: the address, the fields and the status codes. Read in answers that others
have published: the words with which Apple refuses one more, and the kind `DISTRIBUTION_MANAGED`. Not
known before the first look: whether Apple gives the content of every certificate in its list. If not,
the program stops before it orders anything.

## Look at this in the first dry run

Read in Apple's documentation: the addresses, the fields and their values, the token, the
paging, the status codes and the form of an error. Read in real answers that others have published
(`cmd/adhoc/recorded_test.go` names them), and not in the documentation: beside an entry of a list
Apple writes `"total": 0` for what belongs to it, however many there are, so the program reads the
capabilities of an identifier and the certificates and devices of a profile as lists of their own.
Neither says the following; only Apple's answers to you do. The program is built so that a wrong
guess makes it stop, not make something wrong. "Dry run" is the call without `--make`; what only an
order can show is in the second table.

| In the dry run | What it means |
|---|---|
| It ends with 0 and says "yes" for the certificate and the iPhones | the addresses, the fields, the paging and the key are as we read them |
| `Apple answers 400` | Apple does not take a question as we ask it. Nothing can be made. The program has to be changed |
| `Apple takes a token that can only read: no` | Apple reads the scope of a token in another way than we. The program goes on with a token without one, and still sends no order without `--make`. No reason to stop |
| `Apple shows only ... of its ... entries` | a list is shorter than Apple's own number for it, also after a minute. Nothing can be made: a list that is cut could hide that two iPhones have one name. If it stays so, the number means something else than we think, and the program has to be changed |
| `Apple does not say how many entries` ... , or `Apple says that` ... `has 0 entries, and shows` ... in `apple-says.txt` | then the program cannot see whether a list is cut. Compare the names of the iPhones with Apple's website (Devices) before `--make` |
| `a profile that is there can be read: none is active` | your team has no valid profile yet. Whether the program can read one shows only after it has made the first |
| `your own team has ... already` | an identifier in other capital letters is there. Whether Apple takes both is not known. Use the one that is there |
| an identifier is there `with other capabilities`, and "More" names some that nobody has chosen | Apple switches on more by itself than In-App Purchase and Game Center, the two that the program knows. Then every new identifier would stop with "which nobody has ordered". Add it to `byApple` in `plan.go` |
| `a profile that fits is there: yes` for an app with capabilities | the program can read the rights in a real profile |
| the profile ... `is in a form that this program cannot read` | the list in a real profile does not stand there as plain text in one piece. The program has to be changed; another profile would not help |
| the profile ... `is at Apple, but without the right for` ... | either it lacks it, or the rights do not stand in a real profile as plain text in one piece. Get that profile from Apple's website and look: `security cms -D -i FILE` on a Mac. If the right is there, the program reads it wrongly and has to be changed; another profile would not help |

| When something is made for the first time | What it means |
|---|---|
| `Apple answers 409 ... The identifier is not free` | another team has it, or somebody of yours has made it a moment ago and Apple's list is late: look on the website first. We expect `ENTITY_ERROR.ATTRIBUTE.INVALID (/data/attributes/identifier)`. With another code the reason may be another one: read `apple-says.txt` before you take another identifier |
| `Apple answers 409` for a capability | perhaps it is on already. The program asks only for what the list does not show, so the list was late. Look on the website; if it is on, run it again |
| `the answer to POST ... is 200, and Apple documents only 201` | Apple does it in another way than it says. Look on the website what is there now. The program has to be changed before the next `--make` |
| `Apple took it, but does not show it as it was ordered` | Apple's lists are later than a minute. For a profile: run it again in some minutes. For an identifier: look on the website and switch on by hand what is missing, then run it again |
| `Apple answers 409` for a profile | two profiles cannot have one name, and somebody was quicker. Run it again: it takes a free name |
| the first new profile is `without the right for` | half a minute was too short, or see the last line of the table above. Look into the profile before you make another one |

One more thing that no answer of Apple shows: which names it refuses. The program takes fewer signs
than Apple. And of the kinds of Network Extensions it looks only for `packet-tunnel-provider`, and
for no value of the other rights: the signing side has to compare the profile with the entitlements
before it signs.
