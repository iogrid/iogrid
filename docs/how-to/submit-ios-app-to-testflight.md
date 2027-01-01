# Send an app from a build to TestFlight

For customers of `build.iogrid.org`. ioGrid sends the app that a build has made to **your own** Apple account, with your own key.
You need no Mac and none of Apple's programs. How to build comes first: [submit-ios-build.md](./submit-ios-build.md).

**Your key reaches no Mac.** Our service uses it and speaks to Apple directly; the Macs belong to other people. It is stored
encrypted, nobody can read it again, we neither show nor send it anywhere, and you can delete it at any time
([what holds against what](../adr/0031-to-the-customers-own-testflight.md)).

## What you need

- A paid Apple Developer account, and the app in App Store Connect (Apps, "+", New App) with the identifier of your project.
- An **Apple Distribution** certificate and a provisioning profile for **App Store Connect**. They sign the app during the build, on a
  Mac that we trust: [Signing](./submit-ios-build.md#signing) says how to pass them and who could see them.
- A key for the App Store Connect API, below.

## 1. Make a key at Apple

| | Team key | Individual key |
|---|---|---|
| Who makes it | an Admin of your Apple account | you, for yourself |
| Where, in App Store Connect | Users and Access, Integrations, App Store Connect API, Team Keys, "+" | your own profile, Individual API Key |
| What it can see | every app of the account | the apps that you can see |
| What ioGrid needs | the file (`.p8`), the key ID, the issuer ID above the list | the file (`.p8`), the key ID |

**The role `Developer` is enough.** Take no larger one. Apple gives you the file only once.

You can end the key at Apple whenever you want: in the same list, "Revoke". From then on nobody can use it, also not we.

## 2. Give it to ioGrid

On the website: open "Builds", choose the build, and fill in the form under "TestFlight". Or with the tool:

```bash
iogrid build apple-key --file AuthKey_ABC123DEFG.p8 --issuer 57246542-96fe-1a63-e053-0824d011072a
iogrid build apple-key --file key.p8 --individual --key-id ABC123DEFG
iogrid build apple-key              # which one is there
iogrid build apple-key --delete
```

ioGrid asks Apple at once whether the key is good and keeps it only then. There is one key for an account of ioGrid, and a new one
takes the place of the old one. Never put the file into your project: the tool refuses to send it.

## 3. Build and send

```bash
iogrid build --testflight \
  --command 'xcodebuild -scheme App -archivePath build/App.xcarchive -destination "generic/platform=iOS" archive \
    CODE_SIGN_STYLE=Manual CODE_SIGN_IDENTITY="Apple Distribution" PROVISIONING_PROFILE_SPECIFIER="<name of the profile>" &&
    xcodebuild -exportArchive -archivePath build/App.xcarchive -exportPath build/ipa -exportOptionsPlist ExportOptions.plist' \
  --secret IOS_CERTIFICATE_P12 --secret IOS_CERTIFICATE_PASSWORD --secret IOS_PROVISIONING_PROFILE \
  --result 'build/ipa/*.ipa'
```

In `ExportOptions.plist`: `method` is `app-store-connect`, `signingStyle` is `manual`, `teamID` and `provisioningProfiles` are yours.
**Every build needs a new build number** (`CFBundleVersion`): Apple takes each one once.

For a build that is finished already:

```bash
iogrid build testflight BUILD_ID
```

The tool waits until Apple has decided. That takes from some minutes to some hours; Ctrl-C ends only the waiting, and `--no-wait` does
not begin it. The exit code is 0 only when the app is ready in TestFlight. It is 122 when the build is good but the app did not get
there, or Apple waits for an answer of yours.

On the website it is the button "Send to TestFlight" on the page of the build.

## What you read

| | |
|---|---|
| uploading | the app is on its way to Apple |
| Apple is checking it | nothing to do; it goes on without you |
| Apple asks a question | whether your app uses encryption. Answer it in App Store Connect, at this build under TestFlight. To be asked no more, put `ITSAppUsesNonExemptEncryption` into the `Info.plist`. You read this also when Apple does not show us whether a question is open: then look there |
| ready in TestFlight | Apple has said so. In App Store Connect, under TestFlight, you choose who may test it |
| it did not work | the reason in plain words, and Apple's own words beside them |

Send it again when it did not work: what Apple has already is not sent twice. After a fault in the app itself raise the build number and
build again.

ioGrid only uploads. It invites no testers, and it gives nothing to the App Store: that stays with you.

## With the API

```bash
curl -X POST -H "Authorization: Bearer $IOGRID_API_KEY" https://build.iogrid.org/v1/builds/BUILD_ID/testflight
curl -H "Authorization: Bearer $IOGRID_API_KEY" https://build.iogrid.org/v1/builds/BUILD_ID/testflight
```

- The first one sends the app: `202`, or `200` if it is there already. With several apps in one build name one of them:
  `{"file": "App.ipa"}`.
- The second one says how it stands: `{"uploads": [{"file", "state", "message", "reason", "apple_says", "version", "build_number", …}]}`.
  `state` is `uploading`, `checking`, `question`, `ready` or `failed`. Ask every ten seconds at most.
- `PUT /v1/apple-key` takes `{"key_id", "issuer_id", "private_key"}`, without `issuer_id` for an individual key; `GET` says which one is
  there, and `DELETE` deletes it.
- A no has a code in `error` and a sentence in `message`: `no_apple_key`, `build_not_finished`, `not_from_trusted_mac`,
  `not_for_testflight` (not signed, or only for single iPhones), `no_app`, `several_apps`, `apple_refuses_key`, `apple_key_changed`
  (somebody deleted or replaced the key while you gave yours), `apple_away`.

## If you want to upload it yourself

Then ioGrid needs no key of yours. Take the `.ipa` out of `iogrid-results/`, and on a Mac:

```bash
xcrun altool --upload-app -f App.ipa -t ios --apiKey "$ASC_KEY_ID" --apiIssuer "$ASC_ISSUER_ID"
```

Apple's app Transporter does the same with a window.
If you have built without a signature, [sign it on your side](./submit-ios-build.md#signing) first.
