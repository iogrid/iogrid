#!/usr/bin/env python3
"""Signing preflight for mobile-ios-ci (TestFlight release).

The team has ONE set of Apple Distribution certificates and every sibling app
signs with it. This script therefore only ever READS certificates: it never
creates one and never revokes one.

  ios_signing.py verify-cert <out.p12>
      Decodes IOS_DIST_CERT_P12, checks that it opens with
      IOS_DIST_P12_PASSWORD, holds the private key, is an Apple Distribution
      certificate of APPLE_TEAM_ID, is in date, and is live in App Store
      Connect. Writes the .p12 and exports DIST_CERT_ID (the App Store Connect
      resource id, for `sigh --cert_id`) and DIST_CERT_SHA1 to $GITHUB_ENV.

  ios_signing.py verify-profile <profile.plist> <bundle id>
      Checks that a decoded provisioning profile is for that bundle id and
      contains the certificate in DIST_CERT_SHA1.

On failure it exits 1 and names the GitHub secret to refresh.
"""
import base64
import binascii
import datetime
import hashlib
import json
import os
import plistlib
import sys
import time
import urllib.error
import urllib.request

ASC = "https://api.appstoreconnect.apple.com"
ASC_SECRETS = ("APP_STORE_CONNECT_KEY_ID", "APP_STORE_CONNECT_ISSUER_ID",
               "APP_STORE_CONNECT_PRIVATE_KEY")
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


def list_distribution_certs(token, attempts=4, pause=5):
    """The team's live distribution certificates. Apple leaves revoked ones out."""
    url = f"{ASC}/v1/certificates?filter[certificateType]=IOS_DISTRIBUTION,DISTRIBUTION&limit=200"
    req = urllib.request.Request(url, headers={"Authorization": f"Bearer {token}"})
    for attempt in range(1, attempts + 1):
        try:
            with urllib.request.urlopen(req, timeout=30) as r:
                return json.load(r)["data"]
        except urllib.error.HTTPError as e:
            apple = apple_errors(e)
            problem = f"HTTP {e.code}" + (f", Apple says: {apple}" if apple else "")
            if "REQUIRED_AGREEMENTS_MISSING_OR_EXPIRED" in apple:
                raise SigningError("Apple wants an agreement accepted first. No secret is at fault: the "
                                   "team's Account Holder must accept it at developer.apple.com/account or "
                                   f"in App Store Connect under Business, then re-run the job ({problem}).")
            if e.code in (401, 403):
                raise SigningError("App Store Connect refused the API key: it is revoked, wrong, or lacks "
                                   f"access to certificates ({problem}).", *ASC_SECRETS)
        except (urllib.error.URLError, TimeoutError) as e:
            problem = str(e)
        if attempt < attempts:
            time.sleep(pause)
    raise SigningError(f"App Store Connect did not answer ({problem}). No secret is at fault: "
                       "re-run the job later.")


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
    cert_id = find_live_cert(der, list_distribution_certs(asc_token()))
    with open(os.open(out_path, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600), "wb") as f:
        f.write(data)
    with open(os.environ["GITHUB_ENV"], "a") as f:
        f.write(f"DIST_CERT_ID={cert_id}\nDIST_CERT_SHA1={hashlib.sha1(der).hexdigest().upper()}\n")
    print(f"distribution certificate {cert_id} is live, expires {not_after(cert):%Y-%m-%d}")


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
        elif len(argv) == 4 and argv[1] == "verify-profile":
            verify_profile(argv[2], argv[3])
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
