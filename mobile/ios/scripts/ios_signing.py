#!/usr/bin/env python3
"""Signing preflight for mobile-ios-ci (TestFlight release).

The team has ONE set of Apple Distribution certificates and every sibling app
signs with it. The profiles of all its apps lie side by side in one list. This
script therefore only ever READS at Apple: it creates, changes, deletes and
revokes nothing.

  ios_signing.py verify-cert <out.p12>
      Decodes IOS_DIST_CERT_P12, checks that it opens with
      IOS_DIST_P12_PASSWORD, holds the private key, is an Apple Distribution
      certificate of APPLE_TEAM_ID, is in date, and is live in App Store
      Connect. Writes the .p12 and exports DIST_CERT_ID (the App Store Connect
      resource id) and DIST_CERT_SHA1 to $GITHUB_ENV.

  ios_signing.py fetch-profile <bundle id> <out.mobileprovision>
      Writes the App Store profile that PROFILES names for one of our bundle
      ids. It must have exactly that name and belong to exactly that id.

  ios_signing.py verify-profile <profile.plist> <bundle id>
      Checks that a decoded provisioning profile is for that bundle id and
      contains the certificate in DIST_CERT_SHA1.

  ios_signing.py check-groups <bundle id>
      Fails when a group of testers gets every build of the app by itself,
      because an upload would then replace the app on their phones.

  ios_signing.py match-entitlements <profile.plist> <app.entitlements>
      Takes the rights of OPTIONAL_RIGHTS that the profile does not grant out
      of the app's entitlements.

On failure it exits 1 and names the GitHub secret to refresh, or says what a
person has to do at Apple.
"""
import base64
import binascii
import datetime
import hashlib
import http.client
import json
import os
import plistlib
import re
import sys
import time
import urllib.error
import urllib.parse
import urllib.request

ASC = "https://api.appstoreconnect.apple.com"
ASC_SECRETS = ("APP_STORE_CONNECT_KEY_ID", "APP_STORE_CONNECT_ISSUER_ID",
               "APP_STORE_CONNECT_PRIVATE_KEY")
# Our bundle ids and the names of their profiles. add-network-extension-target.rb
# tells Xcode the same names.
PROFILES = {
    "io.iogrid.app": "iogrid App Store",
    "io.iogrid.app.PacketTunnelProvider": "iogrid PacketTunnelProvider App Store",
}
# Rights that the app works without, and what a person then misses.
OPTIONAL_RIGHTS = {
    "com.apple.developer.applesignin": "Sign in with Apple",
    "com.apple.developer.associated-domains": "links to iogrid.org that open the app",
}
REFRESH = ("Export a live 'Apple Distribution' certificate together with its private key "
           "(docs/runbooks/mobile-ios-testflight-bootstrap.md, step 2)")


class SigningError(Exception):
    """secrets: the GitHub secrets to refresh; empty when none is at fault."""

    def __init__(self, message, *secrets):
        super().__init__(message)
        self.secrets = secrets


def require_env(names):
    missing = [n for n in names if not os.environ.get(n, "").strip()]
    if missing:
        raise SigningError(f"not set: {', '.join(missing)}. {REFRESH}.", *missing)


def load_p12(p12_b64, password):
    """Returns (p12 bytes, certificate)."""
    from cryptography.hazmat.primitives.serialization import pkcs12
    try:
        data = base64.b64decode("".join(p12_b64.split()), validate=True)
    except (binascii.Error, ValueError):
        raise SigningError("IOS_DIST_CERT_P12 is not base64. Set it to the output of `base64 -i dist.p12`.",
                           "IOS_DIST_CERT_P12")
    if data[:1] != b"\x30":
        raise SigningError("IOS_DIST_CERT_P12 decodes to something that is not a .p12 (PKCS#12) file.",
                           "IOS_DIST_CERT_P12")
    try:
        key, cert, _ = pkcs12.load_key_and_certificates(data, password.encode())
    except ValueError:
        raise SigningError("IOS_DIST_P12_PASSWORD does not open the file in IOS_DIST_CERT_P12 "
                           "(wrong password, or the file is damaged).",
                           "IOS_DIST_P12_PASSWORD", "IOS_DIST_CERT_P12")
    if key is None or cert is None or key.public_key() != cert.public_key():
        raise SigningError("IOS_DIST_CERT_P12 holds no certificate with its private key. "
                           "In Keychain Access export the identity (the certificate with the key "
                           "under it), not the certificate alone.",
                           "IOS_DIST_CERT_P12", "IOS_DIST_P12_PASSWORD")
    return data, cert


def not_after(cert):
    # not_valid_after_utc came with cryptography 42; the naive form is deprecated.
    if hasattr(cert, "not_valid_after_utc"):
        return cert.not_valid_after_utc
    return cert.not_valid_after.replace(tzinfo=datetime.timezone.utc)


def check_cert(cert, team_id, now):
    from cryptography.x509.oid import NameOID
    def attr(oid):
        found = cert.subject.get_attributes_for_oid(oid)
        return found[0].value if found else ""
    name, team = attr(NameOID.COMMON_NAME), attr(NameOID.ORGANIZATIONAL_UNIT_NAME)
    # The project signs with CODE_SIGN_IDENTITY = "Apple Distribution".
    if not name.startswith("Apple Distribution:"):
        raise SigningError(f"IOS_DIST_CERT_P12 holds '{name}', not an 'Apple Distribution' certificate.",
                           "IOS_DIST_CERT_P12", "IOS_DIST_P12_PASSWORD")
    if team != team_id:
        raise SigningError("the certificate in IOS_DIST_CERT_P12 belongs to a different team than "
                           "APPLE_TEAM_ID.", "IOS_DIST_CERT_P12", "IOS_DIST_P12_PASSWORD")
    expires = not_after(cert)
    if expires <= now:
        raise SigningError(f"the certificate in IOS_DIST_CERT_P12 expired on {expires:%Y-%m-%d}. {REFRESH}.",
                           "IOS_DIST_CERT_P12", "IOS_DIST_P12_PASSWORD")
    if expires - now < datetime.timedelta(days=30):
        print(f"::warning::the distribution certificate expires on {expires:%Y-%m-%d}: "
              "refresh IOS_DIST_CERT_P12 and IOS_DIST_P12_PASSWORD before then")


def asc_token():
    import jwt
    try:
        key = base64.b64decode(os.environ["APP_STORE_CONNECT_PRIVATE_KEY"])
        now = int(time.time())
        token = jwt.encode(
            {"iss": os.environ["APP_STORE_CONNECT_ISSUER_ID"], "iat": now, "exp": now + 600,
             "aud": "appstoreconnect-v1"},
            key, algorithm="ES256",
            headers={"kid": os.environ["APP_STORE_CONNECT_KEY_ID"], "typ": "JWT"})
    except Exception:  # the parser's own message could quote key material
        raise SigningError("APP_STORE_CONNECT_PRIVATE_KEY is not a base64-encoded .p8 key.",
                           "APP_STORE_CONNECT_PRIVATE_KEY") from None
    return token.decode() if isinstance(token, bytes) else token


def apple_errors(http_error):
    """Apple's own 'CODE: detail' text for a refused request; '' if there is none."""
    try:
        errors = json.loads(http_error.read())["errors"]
        text = "; ".join(f"{e.get('code')}: {e.get('detail') or e.get('title')}" for e in errors)
    except Exception:  # an outage page or an empty body is not JSON
        return ""
    return " ".join(text.split())  # a line break would cut the ::error:: annotation


def asc_get(resource, query, attempts=4, pause=5):
    """Apple's answer to a GET, the only kind of request in this script."""
    url = f"{ASC}/v1/{resource}?" + urllib.parse.urlencode(query, safe="[],", quote_via=urllib.parse.quote)
    req = urllib.request.Request(url, headers={"Authorization": f"Bearer {asc_token()}"})
    for attempt in range(1, attempts + 1):
        try:
            with urllib.request.urlopen(req, timeout=30) as r:
                return json.load(r)
        except urllib.error.HTTPError as e:
            apple = apple_errors(e)
            problem = f"HTTP {e.code}" + (f", Apple says: {apple}" if apple else "")
            if "REQUIRED_AGREEMENTS_MISSING_OR_EXPIRED" in apple:
                raise SigningError("Apple wants an agreement accepted first. No secret is at fault: the "
                                   "team's Account Holder must accept it at developer.apple.com/account or "
                                   f"in App Store Connect under Business, then re-run the job ({problem}).")
            if e.code in (401, 403):
                raise SigningError("App Store Connect refused the API key: it is revoked, wrong, or lacks "
                                   f"access to certificates and profiles ({problem}).", *ASC_SECRETS)
        except (OSError, http.client.HTTPException) as e:
            problem = str(e)
        if attempt < attempts:
            time.sleep(pause)
    raise SigningError(f"App Store Connect did not answer ({problem}). No secret is at fault: "
                       "re-run the job later.")


def list_distribution_certs():
    """The team's live distribution certificates. Apple leaves revoked ones out."""
    return asc_get("certificates", {"filter[certificateType]": "IOS_DISTRIBUTION,DISTRIBUTION",
                                    "limit": 200})["data"]


def find_live_cert(der, live):
    """The App Store Connect id of the certificate, or an error if it is not live."""
    for c in live:
        if base64.b64decode(c["attributes"].get("certificateContent") or "") == der:
            return c["id"]
    listed = ", ".join(f"{c['id']} (expires {(c['attributes'].get('expirationDate') or '?')[:10]})"
                       for c in live) or "none"
    raise SigningError("the certificate in IOS_DIST_CERT_P12 is not among the team's live distribution "
                       f"certificates, so it has been revoked. Live ones: {listed}. {REFRESH}. "
                       "Do NOT revoke a live certificate to make room: sibling apps sign with it.",
                       "IOS_DIST_CERT_P12", "IOS_DIST_P12_PASSWORD")


def verify_cert(out_path):
    from cryptography.hazmat.primitives.serialization import Encoding
    require_env(("IOS_DIST_CERT_P12", "IOS_DIST_P12_PASSWORD", "APPLE_TEAM_ID") + ASC_SECRETS)
    data, cert = load_p12(os.environ["IOS_DIST_CERT_P12"],
                             os.environ["IOS_DIST_P12_PASSWORD"].rstrip("\n"))
    check_cert(cert, os.environ["APPLE_TEAM_ID"].strip(), datetime.datetime.now(datetime.timezone.utc))
    der = cert.public_bytes(Encoding.DER)
    cert_id = find_live_cert(der, list_distribution_certs())
    with open(os.open(out_path, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600), "wb") as f:
        f.write(data)
    with open(os.environ["GITHUB_ENV"], "a") as f:
        f.write(f"DIST_CERT_ID={cert_id}\nDIST_CERT_SHA1={hashlib.sha1(der).hexdigest().upper()}\n")
    print(f"distribution certificate {cert_id} is live, expires {not_after(cert):%Y-%m-%d}")


def choose_profile(answer, name, bundle_id, now):
    """Our profile in Apple's list, which may hold those of other apps of the team."""
    owners = {i["id"]: i["attributes"]["identifier"] for i in answer.get("included", [])
              if i["type"] == "bundleIds"}
    by_hand = ("This job makes, changes and deletes no profile. Make a new App Store profile for "
               f"{bundle_id} by hand, beside those that are there and under a new name, and write that "
               "name into PROFILES in scripts/ios_signing.py and into "
               "scripts/add-network-extension-target.rb.")
    # Apple's name filter also finds longer names, so compare name and owner here.
    named = [p for p in answer["data"] if p["attributes"]["name"] == name]
    ours = [p for p in named if owners.get(p["relationships"]["bundleId"]["data"]["id"]) == bundle_id]
    if not ours:
        raise SigningError(f"the profile '{name}' belongs to another app of the team. {by_hand}" if named
                           else f"there is no profile '{name}' at Apple. {by_hand}")
    for profile in ours:
        about = profile["attributes"]
        expires = datetime.datetime.fromisoformat(re.sub(r"[+]0000$|Z$", "+00:00", about["expirationDate"]))
        if (about["profileType"], about["profileState"]) == ("IOS_APP_STORE", "ACTIVE") and expires > now:
            return about
    raise SigningError(f"the profile '{name}' cannot be used: {about['profileType']}, "
                       f"{about['profileState']}, expires {expires:%Y-%m-%d}. {by_hand}")


def fetch_profile(bundle_id, out_path):
    if bundle_id not in PROFILES:
        raise SigningError(f"{bundle_id} is not an app of this repository. Its profiles are not ours to use.")
    name = PROFILES[bundle_id]
    answer = asc_get("profiles", {"filter[name]": name, "include": "bundleId", "limit": 200})
    profile = choose_profile(answer, name, bundle_id, datetime.datetime.now(datetime.timezone.utc))
    with open(out_path, "wb") as f:
        f.write(base64.b64decode(profile["profileContent"]))
    print(f"profile '{name}' expires {profile['expirationDate'][:10]}")


def check_groups(bundle_id):
    answer = asc_get("apps", {"filter[bundleId]": bundle_id, "include": "betaGroups", "limit": 200,
                              "limit[betaGroups]": 50})
    app = next((a for a in answer["data"] if a["attributes"]["bundleId"] == bundle_id), None)
    if app is None:
        raise SigningError(f"App Store Connect has no app {bundle_id}: a person has to make it first.")
    ours = {group["id"] for group in app["relationships"]["betaGroups"]["data"]}
    at_once = [i["attributes"]["name"] for i in answer.get("included", [])
               if i["id"] in ours and i["attributes"].get("hasAccessToAllBuilds")]
    if at_once:
        raise SigningError(f"these groups of testers get every build of {bundle_id} by themselves, in place "
                           f"of the one they have installed: {', '.join(at_once)}. Take that right from them "
                           "in App Store Connect (TestFlight) first; a person decides who gets a build.")
    print(f"an upload of {bundle_id} reaches no tester by itself")


def match_entitlements(plist_path, entitlements_path):
    with open(plist_path, "rb") as f:
        granted = plistlib.load(f)["Entitlements"]
    with open(entitlements_path, "rb") as f:
        wanted = plistlib.load(f)
    for right, what in OPTIONAL_RIGHTS.items():
        if right in wanted and right not in granted:
            del wanted[right]
            print(f"::warning::this build has no {what}: our profile does not grant {right}")
    with open(entitlements_path, "wb") as f:
        plistlib.dump(wanted, f)


def verify_profile(plist_path, bundle_id):
    with open(plist_path, "rb") as f:
        profile = plistlib.load(f)
    app_id = profile["Entitlements"]["application-identifier"].split(".", 1)[1]
    if app_id != bundle_id:
        raise SigningError(f"profile '{profile['Name']}' is for {app_id}, not {bundle_id}")
    sha1s = {hashlib.sha1(c).hexdigest().upper() for c in profile["DeveloperCertificates"]}
    if os.environ["DIST_CERT_SHA1"] not in sha1s:
        raise SigningError(f"profile '{profile['Name']}' does not contain the certificate we sign with")
    print(f"profile '{profile['Name']}' matches {bundle_id} and the signing certificate")


def main(argv):
    try:
        if len(argv) == 3 and argv[1] == "verify-cert":
            verify_cert(argv[2])
        elif len(argv) == 4 and argv[1] == "fetch-profile":
            fetch_profile(argv[2], argv[3])
        elif len(argv) == 4 and argv[1] == "verify-profile":
            verify_profile(argv[2], argv[3])
        elif len(argv) == 3 and argv[1] == "check-groups":
            check_groups(argv[2])
        elif len(argv) == 4 and argv[1] == "match-entitlements":
            match_entitlements(argv[2], argv[3])
        else:
            print(__doc__, file=sys.stderr)
            return 2
    except SigningError as e:
        title = f"Refresh secret {' + '.join(e.secrets)}" if e.secrets else "iOS signing"
        print(f"::error title={title}::{e}")
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
