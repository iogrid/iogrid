# iogrid iOS TestFlight bootstrap — operator runbook

> One-time operator setup to push the iogrid iOS app to TestFlight + invite
> the first beta tester. Pairs with #575 (Apple secrets) + #574 (TestFlight
> beta crew).
>
> After this runbook is complete, the workflow `mobile-ios-ci.yml` builds the app
> and uploads it to TestFlight whenever somebody starts it by hand. A merge does
> not start it.

## Prerequisites (founder must have access to)

| Item | Where to get |
|---|---|
| Apple Developer Program | https://developer.apple.com — paid, enrolled as iogrid |
| App Store Connect access | https://appstoreconnect.apple.com — same Apple ID |
| `io.iogrid.app` App ID with Network Extensions + App Groups + Personal VPN | Apple Developer Portal → Identifiers |
| `group.io.iogrid.app` App Group + linked to the App ID | Apple Developer Portal → Identifiers → App Groups |
| App Store Connect record for the bundle | App Store Connect → My Apps → + → iOS app |

If any of the above is missing, do that FIRST. Each step is ~5 min in the
Apple web UI; collectively ~25 min for a fresh setup.

## Step 1 — App Store Connect API key (3 min)

```
https://appstoreconnect.apple.com → Users and Access → Keys (Integrations tab)
→ Generate API Key
  Name:    iogrid-ci
  Access:  Admin (for first run; downgrade to Developer after smoke is green)
→ Download AuthKey_XXXXXXXXXX.p8   (Apple shows this ONCE — save it!)
→ Note the Key ID (e.g. XXXXXXXXXX) and Issuer ID (UUID at top of the page)
```

## Step 2 — Push the 6 secrets to GitHub Actions (5 min)

```bash
cd ~/repos/iogrid

# .p8 file must be base64-encoded so it survives the YAML quoting in CI
gh secret set APP_STORE_CONNECT_PRIVATE_KEY --repo iogrid/iogrid \
  < <(base64 -w0 < ~/Downloads/AuthKey_XXXXXXXXXX.p8)

gh secret set APP_STORE_CONNECT_KEY_ID    --repo iogrid/iogrid --body "XXXXXXXXXX"
gh secret set APP_STORE_CONNECT_ISSUER_ID --repo iogrid/iogrid --body "00000000-0000-0000-0000-000000000000"
gh secret set APPLE_TEAM_ID               --repo iogrid/iogrid --body "XXXXXXXXXX"

```

### The signing certificate (`IOS_DIST_CERT_P12` + `IOS_DIST_P12_PASSWORD`)

CI signs with the team's shared **Apple Distribution** certificate. It never
creates and never revokes one, so it needs the certificate **with its private
key**:

| Secret | Format |
|---|---|
| `IOS_DIST_CERT_P12` | base64 of a `.p12` (PKCS#12) file with one *Apple Distribution* certificate of team `APPLE_TEAM_ID` and its private key |
| `IOS_DIST_P12_PASSWORD` | the password chosen when exporting that file, as plain text; must not be empty |

1. On the Mac whose keychain holds the key: Keychain Access → login → **My
   Certificates** → *Apple Distribution: …* → right-click → **Export** →
   Personal Information Exchange (`.p12`). The entry must unfold to show a
   private key; without it the export is useless.
2. Set both secrets, then delete the file:

```bash
base64 -i dist.p12 | gh secret set IOS_DIST_CERT_P12 --repo iogrid/iogrid
gh secret set IOS_DIST_P12_PASSWORD --repo iogrid/iogrid   # prompts for it
rm dist.p12

gh secret list --repo iogrid/iogrid | grep -E "APPLE|APP_STORE|IOS_DIST"   # ✓ 6 entries
```

CI also needs the two **App Store provisioning profiles**, made by hand in the
Apple Developer Portal (Profiles → + → *App Store Connect*) with this
certificate:

| Profile name | App ID |
|---|---|
| `iogrid App Store` | `io.iogrid.app`, with Network Extensions, Sign In with Apple and Associated Domains |
| `iogrid PacketTunnelProvider App Store` | `io.iogrid.app.PacketTunnelProvider`, with Network Extensions |

CI reads them and never makes, changes or deletes one: the profiles of the other
apps of the team lie in the same list. When one has to be replaced, make the new
one beside it under a new name, and write that name into `PROFILES` in
`mobile/ios/scripts/ios_signing.py` and into
`mobile/ios/scripts/add-network-extension-target.rb`. If a profile lacks Sign In
with Apple or Associated Domains, the build leaves that part out and says so.

If nobody holds the private key of a live certificate, create one once: Keychain
Access → Certificate Assistant → *Request a Certificate From a Certificate
Authority* → Apple Developer Portal → Certificates → + → *Apple Distribution* →
install it → export as above. Apple caps these certificates per team. When the
cap is reached, a certificate has to be revoked by hand first. **Revoking one
expires every TestFlight build signed with it, in every app of the team**
(2026-06-18 incident), so revoke only one that nobody signs with. The
`asc-cert-diagnostic` workflow (read-only) lists the live ones.

Refresh both secrets when the certificate expires (yearly) or is revoked. The
release job checks this first and names the secret to refresh.

## Step 3 — EAS project init (one-time, 2 min)

```bash
cd ~/repos/iogrid/mobile/ios
git fetch origin main && git switch -c chore/eas-project-id origin/main
npx eas-cli login                  # sign in to Expo account
npx eas-cli init                   # writes extra.eas.projectId to app.json
git add app.json && git commit -m "chore(mobile/ios): EAS projectId from eas init"
git push -u origin chore/eas-project-id
gh pr create --repo iogrid/iogrid --base main --fill
```

Go on with Step 4 when the pull request is merged: the workflow builds `main`.

## Step 4 — First TestFlight upload

Start the workflow: `gh workflow run mobile-ios-ci.yml --repo iogrid/iogrid --ref main`. It:
1. Checks the certificate and the two profiles from Step 2, and stops with a
   sentence when one of them cannot be used, or when a group of testers is set to
   get every build by itself
2. Builds the bare iOS project via `expo prebuild`
3. Runs the `add-network-extension-target.rb` Ruby script to add the
   PacketTunnelProvider NE target + WireGuardKit SwiftPM dep
4. Runs Maestro smoke gate on the iOS simulator (4 flows)
5. xcodebuild archives, signs + exports the `.ipa`
6. `xcrun altool` uploads to TestFlight

The upload is all that it changes at Apple. No tester gets the build before
somebody does Step 5.

Watch the run:

```bash
gh run watch $(gh run list --workflow=mobile-ios-ci.yml --limit 1 --json databaseId -q '.[0].databaseId') --repo iogrid/iogrid
```

First build takes ~15 min cold. Subsequent: ~6 min (Pod cache warm).

## Step 5 — Invite the first external beta tester

After Step 4's `altool` upload completes, the build appears in App Store
Connect under TestFlight → iOS within 5-15 minutes (Apple's processing).
Once it shows up, add it to a group of testers (TestFlight → the group → Builds →
"+"), and for a group outside the team send it to the beta review
([how](../operator/574-app-store-privacy-and-external-beta.md)). A tester with
automatic updates then gets it in place of the installed one. Then invite:

### Option A — via App Store Connect web UI (recommended for first invite)

```
https://appstoreconnect.apple.com → TestFlight → iogrid → Internal Testing
→ "+" → Add Tester
  Email: <address of the tester's Apple ID>
  First name: <first name>
  Last name: <last name>
→ "Add"
```

Tester gets the TestFlight invite email; tap the link, install the
TestFlight app, install iogrid.

### Option B — via the App Store Connect API (scriptable)

After Steps 1-2 leave you with the `.p8` + Key ID + Issuer ID, you can
script the invite via the included helper:

```bash
cd ~/repos/iogrid/mobile/ios
# Requires: $ASC_KEY_ID, $ASC_ISSUER_ID, and the .p8 file at ~/private_keys/
./scripts/invite-testflight-tester.sh <tester's address> <first name> <last name>
```

### Option C — by a workflow that somebody starts

`asc-fix-testflight-access.yml` gives a build to our two groups and puts one tester into them.
`submit-existing-build-600.yml` sends a build to the beta review and names the same person to Apple
as the contact. The repository is public, so both read who that is from three secrets. They are
set since 24 December 2026. To name another person, set them again:

```bash
gh secret set TESTFLIGHT_TESTER_EMAIL      --repo iogrid/iogrid   # prompts for the value
gh secret set TESTFLIGHT_TESTER_FIRST_NAME --repo iogrid/iogrid
gh secret set TESTFLIGHT_TESTER_LAST_NAME  --repo iogrid/iogrid
```

## Step 6 — The tester verifies on an iPhone

1. Open the TestFlight invite email on iPhone (signed in with the invited Apple ID)
2. Tap "View in TestFlight"
3. Tap "Install" — installs the iogrid app
4. Open iogrid
5. ★ Toggle ON ★ → exit IP changes within ~3 seconds (Mullvad-style anon ID
   already generated in Keychain; coordinator picks the best region
   automatically)
6. Tap the region row → see the live list from `GET /v1/vpn/regions`
7. Tap Settings → see your 16-digit account number

When all 7 steps pass, EPIC #566 v1 is end-user verified. Screenshot all 7
and attach to the EPIC.

## What's NOT in this runbook (separate tracks)

- **Android app**: separate v1.1 EPIC
- **Compute customer features** (Docker / GPU / iOS-build): positioning only,
  no code in this EPIC
- **IAP / Stripe upgrade flow**: separate billing initiative once the free
  tier hits real-world usage
- **Sign in with Apple / Google ID-recovery flow**: cut from v1; add when
  anon-loss recovery becomes a real support pattern
