# Bring a signed app to a tester through TestFlight, without a Mac

[`cmd/testflight`](../../cmd/testflight) hands one signed iPhone app to Apple and gives it to one tester. It talks to
Apple's API only, so any computer can run it. The key for that API lies in this repository's secrets, so it runs as a job:
**Actions → testflight → Run workflow**, on `main`.

| Step | What it does at Apple |
|---|---|
| `look` | nothing: it writes down builds, groups of testers, roles, identifiers, profiles and certificates |
| `identifiers` | makes the identifiers of the plan that are not there, with the capabilities that the plan names |
| `profiles` | makes the App Store profile for each identifier of the plan, for the plan's certificate alone |
| `upload` | uploads the file and waits until Apple has looked through it |
| `declare` | gives the plan's answer to Apple's questions about encryption |
| `invite` | gives the build to a group of testers in which the plan's tester is alone |

Each step can be started again: it takes what is there already.

**What it cannot do:** revoke or make a certificate, delete or change a profile, register an iPhone, rename or delete an
identifier, switch a capability off, make a group for people from outside of the team, remove a tester or a build, or send an
app to the App Store. The list is in [`apple.go`](../../cmd/testflight/apple.go), and a test holds it. An upload stops when a
group with other people in it gets every build by itself.

`look` names no person and no other app of the team: it counts people, and gives the other apps numbers. When the app has no
entry yet, it says so and shows the rest.

## The plan

The secret `TESTFLIGHT_PLAN`. It names a person, so it lies in no file of a repository.

```json
{
  "targets": [
    { "identifier": "org.example.app", "profile": "Example App Store 2" },
    { "identifier": "org.example.app.tunnel", "profile": "Example Tunnel App Store 2" }
  ],
  "serial": "0123456789ABCDEF",
  "version": "2.0.0",
  "build": "1000",
  "sha256": "of the signed file",
  "group": "First testers",
  "internal": true,
  "tester": "sam@example.com",
  "country": "FRA",
  "encryption": { "description": "What the app encrypts, and with what", "proprietary": false, "thirdParty": true, "france": false }
}
```

`country` is optional: `look` then says whether Apple offers the app there. The first target is the app: its identifier has to have an entry in App Store Connect, which only a person can make, on
Apple's website. `internal` is for a member of the team: Apple then reviews nothing. **Whoever writes `encryption` answers
for it**; when the app itself says it (`ITSAppUsesNonExemptEncryption`), the step is not needed. For an algorithm of one's
own, and for standard ones in France, Apple gets a declaration. For the rest it takes none, and the build is marked as one
that needs no document ([Apple's table](https://developer.apple.com/help/app-store-connect/reference/app-information/export-compliance-documentation-for-encryption)).

## An app that Apple does not know yet

Give each target of the plan a name and its capabilities:

```json
{ "identifier": "com.example.app", "name": "Example App", "capabilities": ["NETWORK_EXTENSIONS"], "profile": "Example App Store" }
```

1. `identifiers` makes them. It reads everything first, and makes nothing when an identifier is there with another name or
   for another platform, or when a new capability would make a profile invalid. If Apple refuses something, the result says
   what is made and what is not.
2. A person makes the entry on Apple's website (**Apps → + → New App**) and chooses the identifier there.
3. `profiles`, then sign the app with them, then `upload`, `declare` when it is needed, and `invite`.

## The file

The signed app travels locked, as the file `app.bin` of a release that stays a draft:

```bash
openssl enc -aes-256-cbc -pbkdf2 -iter 600000 -salt -pass file:key.txt -in app.ipa -out app.bin
gh release create testflight-app app.bin --draft --title testflight-app --notes "A locked file on its way."
```

`key.txt` holds one line of random letters, and the same line is the secret `TESTFLIGHT_FILE_KEY`:
`gh secret set TESTFLIGHT_FILE_KEY < key.txt`. Take the draft away when the app has arrived.

## The result

The log says `exit 0` or not. What Apple has said, and the profiles, are in the artifact `testflight`. It opens with the
key that belongs to the variable `ADHOC_RECIPIENT`:

```bash
openssl cms -decrypt -inform DER -in testflight.cms -inkey key.pem | tar -xv
```
