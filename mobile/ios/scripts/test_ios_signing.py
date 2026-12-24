"""Tests for ios_signing.py. Needs cryptography + pyjwt, no Mac, no network.

    cd mobile/ios/scripts && python3 -m unittest test_ios_signing
"""
import base64
import contextlib
import datetime
import hashlib
import http.client
import io
import json
import os
import pathlib
import plistlib
import re
import tempfile
import unittest
import urllib.error
import urllib.parse
from unittest import mock

from cryptography import x509
from cryptography.hazmat.primitives import hashes, serialization
from cryptography.hazmat.primitives.asymmetric import ec, rsa
from cryptography.hazmat.primitives.serialization import pkcs12
from cryptography.x509.oid import NameOID

import ios_signing

TEAM = "TEAM123456"
PASSWORD = "p12-password"
SCRIPTS = pathlib.Path(__file__).resolve().parent
WORKFLOW = SCRIPTS.parents[2] / ".github/workflows/mobile-ios-ci.yml"


def make_cert(name="Apple Distribution: Example (TEAM123456)", team=TEAM, days=200):
    key = rsa.generate_private_key(public_exponent=65537, key_size=2048)
    now = datetime.datetime.now(datetime.timezone.utc)
    subject = x509.Name([x509.NameAttribute(NameOID.COMMON_NAME, name),
                         x509.NameAttribute(NameOID.ORGANIZATIONAL_UNIT_NAME, team)])
    cert = (x509.CertificateBuilder().subject_name(subject).issuer_name(subject)
            .public_key(key.public_key()).serial_number(x509.random_serial_number())
            .not_valid_before(now - datetime.timedelta(days=400))
            .not_valid_after(now + datetime.timedelta(days=days))
            .sign(key, hashes.SHA256()))
    return key, cert


def p12_b64(key, cert, password=PASSWORD):
    data = pkcs12.serialize_key_and_certificates(
        b"dist", key, cert, None, serialization.BestAvailableEncryption(password.encode()))
    return base64.b64encode(data).decode()


def refusal(status, code, detail):
    """An App Store Connect error response."""
    body = {"errors": [{"status": str(status), "code": code, "title": "t", "detail": detail}]}
    return urllib.error.HTTPError("u", status, "Refused", None, io.BytesIO(json.dumps(body).encode()))


def der(cert):
    return cert.public_bytes(serialization.Encoding.DER)


def asc_record(cert, cert_id="LIVECERT01"):
    return {"id": cert_id, "attributes": {
        "certificateContent": base64.b64encode(der(cert)).decode(),
        "expirationDate": "2027-06-18T06:09:10.000+0000"}}


def api_key():
    """The secrets of an App Store Connect key that nobody has."""
    p8 = ec.generate_private_key(ec.SECP256R1()).private_bytes(
        serialization.Encoding.PEM, serialization.PrivateFormat.PKCS8, serialization.NoEncryption())
    return {"APP_STORE_CONNECT_KEY_ID": "KEYID", "APP_STORE_CONNECT_ISSUER_ID": "issuer",
            "APP_STORE_CONNECT_PRIVATE_KEY": base64.b64encode(p8).decode()}


class VerifyCert(unittest.TestCase):
    def setUp(self):
        self.key, self.cert = make_cert()
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.out = os.path.join(self.tmp.name, "dist.p12")
        self.github_env = os.path.join(self.tmp.name, "github_env")
        self.env = {
            **api_key(),
            "IOS_DIST_CERT_P12": p12_b64(self.key, self.cert),
            "IOS_DIST_P12_PASSWORD": PASSWORD,
            "APPLE_TEAM_ID": TEAM,
            "GITHUB_ENV": self.github_env,
        }
        self.live = [asc_record(self.cert)]
        self.requests = []

    def run_main(self, responses=None):
        """Runs verify-cert; returns (exit code, stdout)."""
        queue = list(responses) if responses else None

        def urlopen(req, timeout=None):
            self.requests.append(req)
            if queue:
                r = queue.pop(0)
                if isinstance(r, Exception):
                    raise r
            return io.BytesIO(json.dumps({"data": self.live}).encode())

        out = io.StringIO()
        with mock.patch.dict(os.environ, self.env, clear=True), \
                mock.patch("urllib.request.urlopen", urlopen), \
                mock.patch("time.sleep"), contextlib.redirect_stdout(out):
            rc = ios_signing.main(["ios_signing.py", "verify-cert", self.out])
        return rc, out.getvalue()

    def assert_refresh(self, secrets, text=""):
        rc, out = self.run_main()
        self.assertEqual(rc, 1, out)
        self.assertIn(f"::error title=Refresh secret {secrets}::", out)
        self.assertIn(text, out)
        self.assertFalse(os.path.exists(self.out))
        self.assertNotIn(PASSWORD, out)

    def test_live_cert_is_exported(self):
        self.live.insert(0, asc_record(make_cert()[1], "SIBLING001"))
        rc, out = self.run_main()
        self.assertEqual(rc, 0, out)
        sha1 = hashlib.sha1(der(self.cert)).hexdigest().upper()
        with open(self.github_env) as f:
            self.assertEqual(f.read(), f"DIST_CERT_ID=LIVECERT01\nDIST_CERT_SHA1={sha1}\n")
        self.assertEqual(os.stat(self.out).st_mode & 0o777, 0o600)
        with open(self.out, "rb") as f:
            self.assertEqual(f.read(), base64.b64decode(self.env["IOS_DIST_CERT_P12"]))

    def test_only_reads_from_app_store_connect(self):
        self.run_main()
        self.live = []
        self.run_main()
        self.assertEqual({r.get_method() for r in self.requests}, {"GET"})

    def test_wrapped_base64_and_trailing_newline_in_password(self):
        b64 = self.env["IOS_DIST_CERT_P12"]
        self.env["IOS_DIST_CERT_P12"] = "\n".join(b64[i:i + 76] for i in range(0, len(b64), 76)) + "\n"
        self.env["IOS_DIST_P12_PASSWORD"] += "\n"
        self.assertEqual(self.run_main()[0], 0)

    def test_missing_secrets_are_named(self):
        self.env["IOS_DIST_CERT_P12"] = ""
        self.assert_refresh("IOS_DIST_CERT_P12", "not set")
        self.env["IOS_DIST_P12_PASSWORD"] = ""
        self.assert_refresh("IOS_DIST_CERT_P12 + IOS_DIST_P12_PASSWORD", "not set")

    def test_not_base64(self):
        self.env["IOS_DIST_CERT_P12"] = "-----BEGIN CERTIFICATE-----"
        self.assert_refresh("IOS_DIST_CERT_P12", "not base64")

    def test_not_a_p12(self):
        self.env["IOS_DIST_CERT_P12"] = base64.b64encode(b"hello").decode()
        self.assert_refresh("IOS_DIST_CERT_P12", "not a .p12")

    def test_wrong_password(self):
        self.env["IOS_DIST_P12_PASSWORD"] = "other"
        self.assert_refresh("IOS_DIST_P12_PASSWORD + IOS_DIST_CERT_P12", "does not open")

    def test_p12_without_private_key(self):
        data = pkcs12.serialize_key_and_certificates(
            None, None, None, [self.cert], serialization.BestAvailableEncryption(PASSWORD.encode()))
        self.env["IOS_DIST_CERT_P12"] = base64.b64encode(data).decode()
        self.assert_refresh("IOS_DIST_CERT_P12 + IOS_DIST_P12_PASSWORD", "private key")

    def test_wrong_kind_of_cert(self):
        self.env["IOS_DIST_CERT_P12"] = p12_b64(*make_cert(name="Apple Development: Example"))
        self.assert_refresh("IOS_DIST_CERT_P12 + IOS_DIST_P12_PASSWORD", "Apple Development")

    def test_other_team(self):
        self.env["IOS_DIST_CERT_P12"] = p12_b64(*make_cert(team="OTHERTEAM0"))
        self.assert_refresh("IOS_DIST_CERT_P12 + IOS_DIST_P12_PASSWORD", "different team")

    def test_expired(self):
        self.env["IOS_DIST_CERT_P12"] = p12_b64(*make_cert(days=-1))
        self.assert_refresh("IOS_DIST_CERT_P12 + IOS_DIST_P12_PASSWORD", "expired")

    def test_warns_before_expiry(self):
        self.key, self.cert = make_cert(days=10)
        self.env["IOS_DIST_CERT_P12"] = p12_b64(self.key, self.cert)
        self.live = [asc_record(self.cert)]
        rc, out = self.run_main()
        self.assertEqual(rc, 0, out)
        self.assertIn("::warning::the distribution certificate expires", out)

    def test_revoked_cert_names_the_live_ones(self):
        self.live = [asc_record(make_cert()[1], "SIBLING001")]
        self.assert_refresh("IOS_DIST_CERT_P12 + IOS_DIST_P12_PASSWORD",
                            "Live ones: SIBLING001 (expires 2027-06-18)")

    def test_refused_api_key(self):
        for err, says in (
                (refusal(401, "NOT_AUTHORIZED", "Provide a properly\nsigned bearer token"),
                 "(HTTP 401, Apple says: NOT_AUTHORIZED: Provide a properly signed bearer token)"),
                (urllib.error.HTTPError("u", 403, "Forbidden", None, None), "(HTTP 403)"),
                (urllib.error.HTTPError("u", 403, "Forbidden", None, io.BytesIO(b"<html>")), "(HTTP 403)")):
            rc, out = self.run_main([err])
            self.assertEqual(rc, 1)
            self.assertIn("::error title=Refresh secret APP_STORE_CONNECT_KEY_ID + "
                          "APP_STORE_CONNECT_ISSUER_ID + APP_STORE_CONNECT_PRIVATE_KEY::", out)
            self.assertIn(says, out)

    def test_missing_agreement_blames_no_secret(self):
        rc, out = self.run_main([refusal(403, "FORBIDDEN.REQUIRED_AGREEMENTS_MISSING_OR_EXPIRED",
                                         "This request requires an in-effect agreement.")])
        self.assertEqual(rc, 1)
        self.assertEqual(len(self.requests), 1)
        self.assertIn("::error title=iOS signing::Apple wants an agreement accepted first", out)
        self.assertIn("REQUIRED_AGREEMENTS_MISSING_OR_EXPIRED: This request requires", out)
        self.assertNotIn("Refresh", out)

    def test_broken_api_key(self):
        self.env["APP_STORE_CONNECT_PRIVATE_KEY"] = base64.b64encode(b"nope").decode()
        self.assert_refresh("APP_STORE_CONNECT_PRIVATE_KEY")

    def test_apple_outage_is_retried_and_blames_no_secret(self):
        err = urllib.error.HTTPError("u", 503, "Unavailable", None, None)
        self.assertEqual(self.run_main([err, urllib.error.URLError("reset"),
                                        http.client.IncompleteRead(b"")])[0], 0)
        rc, out = self.run_main([err] * 4)
        self.assertEqual(rc, 1)
        self.assertIn("::error title=iOS signing::", out)
        self.assertNotIn("Refresh", out)


class VerifyProfile(unittest.TestCase):
    def check(self, bundle_id, cert):
        signing = make_cert()[1] if cert is None else cert
        with tempfile.NamedTemporaryFile(suffix=".plist") as f:
            plistlib.dump({"Name": "iogrid App Store", "DeveloperCertificates": [der(self.cert)],
                           "Entitlements": {"application-identifier": f"{TEAM}.io.iogrid.app"}}, f)
            f.flush()
            env = {"DIST_CERT_SHA1": hashlib.sha1(der(signing)).hexdigest().upper()}
            with mock.patch.dict(os.environ, env), contextlib.redirect_stdout(io.StringIO()):
                return ios_signing.main(["ios_signing.py", "verify-profile", f.name, bundle_id])

    def test_profile(self):
        self.cert = make_cert()[1]
        self.assertEqual(self.check("io.iogrid.app", self.cert), 0)
        self.assertEqual(self.check("io.iogrid.app.PacketTunnelProvider", self.cert), 1)
        self.assertEqual(self.check("io.iogrid.app", None), 1)


class Apple:
    """A stand-in of App Store Connect with the profiles of all apps of the team."""

    def __init__(self):
        self.profiles, self.apps, self.requests = [], [], []

    def add(self, name, app, content=b"", expires="2099-01-01T00:00:00.000+0000", **other):
        self.apps.append({"type": "bundleIds", "id": f"APP{len(self.apps)}", "attributes": {"identifier": app}})
        self.profiles.append({
            "type": "profiles", "id": f"PROFILE{len(self.profiles)}",
            "attributes": {"name": name, "profileType": "IOS_APP_STORE", "profileState": "ACTIVE",
                           "profileContent": base64.b64encode(content).decode(),
                           "expirationDate": expires, **other},
            "relationships": {"bundleId": {"data": {"type": "bundleIds", "id": self.apps[-1]["id"]}}}})

    def urlopen(self, request, timeout=None):
        """Like Apple's: the filter also finds longer names. Takes no request that changes anything."""
        url = urllib.parse.urlsplit(request.full_url)
        query = dict(urllib.parse.parse_qsl(url.query))
        self.requests.append(request)
        if (request.get_method(), url.path, query["include"]) != ("GET", "/v1/profiles", "bundleId"):
            raise AssertionError(f"{request.get_method()} {request.full_url}")
        found = [p for p in self.profiles if query["filter[name]"] in p["attributes"]["name"]]
        return io.BytesIO(json.dumps({"data": found, "included": self.apps}).encode())


class FetchProfile(unittest.TestCase):
    APP = "io.iogrid.app"
    NAME = "iogrid App Store"

    def setUp(self):
        self.apple = Apple()
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.file = pathlib.Path(tmp.name, "app.mobileprovision")

    def fetch(self, bundle_id=APP):
        out = io.StringIO()
        with mock.patch.dict(os.environ, api_key(), clear=True), \
                mock.patch("urllib.request.urlopen", self.apple.urlopen), \
                mock.patch("time.sleep"), contextlib.redirect_stdout(out):
            rc = ios_signing.main(["ios_signing.py", "fetch-profile", bundle_id, str(self.file)])
        return rc, out.getvalue()

    def add_siblings(self):
        self.apple.add(f"Sibling {self.NAME}", "com.sibling.app", b"sibling, longer name")
        self.apple.add(f"{self.NAME} 2", "com.sibling.app", b"sibling, name begins with ours")
        self.apple.add(self.NAME, "com.sibling.app", b"sibling, our name")
        self.apple.add(self.NAME, f"{self.APP}.other", b"sibling, identifier begins with ours")
        self.apple.add(self.NAME, f"com.sibling.{self.APP}", b"sibling, identifier ends with ours")

    def test_takes_ours_out_of_those_of_the_team(self):
        self.add_siblings()
        self.apple.add(self.NAME, self.APP, b"ours")
        self.apple.add("iogrid PacketTunnelProvider App Store", f"{self.APP}.PacketTunnelProvider", b"extension")
        self.add_siblings()
        self.assertEqual(self.fetch()[0], 0)
        self.assertEqual(self.file.read_bytes(), b"ours")
        self.assertEqual(self.fetch(f"{self.APP}.PacketTunnelProvider")[0], 0)
        self.assertEqual(self.file.read_bytes(), b"extension")

    def test_takes_the_usable_one_of_two(self):
        self.apple.add(self.NAME, self.APP, b"old", profileState="INVALID")
        self.apple.add(self.NAME, self.APP, b"ours")
        self.assertEqual(self.fetch()[0], 0)
        self.assertEqual(self.file.read_bytes(), b"ours")

    def test_stops_with_a_sentence_and_changes_nothing(self):
        def only_longer_names():
            self.apple.add(f"Sibling {self.NAME}", "com.sibling.app")

        def nothing():
            pass

        for add, says in (
                (nothing, "there is no profile 'iogrid App Store' at Apple"),
                (only_longer_names, "there is no profile 'iogrid App Store' at Apple"),
                (self.add_siblings, "belongs to another app of the team"),
                (lambda: self.apple.add(self.NAME, self.APP, profileState="INVALID"), "INVALID"),
                (lambda: self.apple.add(self.NAME, self.APP, profileType="IOS_APP_ADHOC"), "IOS_APP_ADHOC"),
                (lambda: self.apple.add(self.NAME, self.APP, expires="2020-01-31T00:00:00.000+0000"),
                 "expires 2020-01-31")):
            with self.subTest(says):
                self.apple = Apple()
                add()
                rc, out = self.fetch()
                self.assertEqual(rc, 1)
                self.assertIn("::error title=iOS signing::", out)
                self.assertIn(says, out)
                self.assertIn("beside those that are there and under a new name", out)
                self.assertNotIn("sibling", out)  # the log is public
                self.assertFalse(self.file.exists())
                self.assertEqual(len(self.apple.requests), 1)

    def test_asks_nothing_for_an_app_that_is_not_ours(self):
        self.add_siblings()
        rc, out = self.fetch("com.sibling.app")
        self.assertEqual((rc, self.apple.requests), (1, []))
        self.assertIn("not an app of this repository", out)

    def test_xcode_is_told_the_same_names(self):
        ruby = (SCRIPTS / "add-network-extension-target.rb").read_text()
        told = re.findall(r"PROVISIONING_PROFILE_SPECIFIER'\]?\s*=>?\s*'([^']+)'", ruby)
        self.assertEqual(sorted(told), sorted(ios_signing.PROFILES.values()))


class CheckGroups(unittest.TestCase):
    def check(self, *groups):
        """Each group: the app it belongs to, its name, whether it gets every build."""
        apps = {}
        for i, (app, _, _) in enumerate(groups):
            apps.setdefault(app, []).append({"type": "betaGroups", "id": f"G{i}"})
        answer = {
            "data": [{"attributes": {"bundleId": app}, "relationships": {"betaGroups": {"data": of}}}
                     for app, of in apps.items()],
            "included": [{"type": "betaGroups", "id": f"G{i}",
                          "attributes": {"name": name, "hasAccessToAllBuilds": every}}
                         for i, (_, name, every) in enumerate(groups)]}
        requests = []

        def urlopen(request, timeout=None):
            requests.append(request.get_method())
            return io.BytesIO(json.dumps(answer).encode())

        out = io.StringIO()
        with mock.patch.dict(os.environ, api_key(), clear=True), \
                mock.patch("urllib.request.urlopen", urlopen), contextlib.redirect_stdout(out):
            rc = ios_signing.main(["ios_signing.py", "check-groups", "io.iogrid.app"])
        self.assertEqual(requests, ["GET"])
        return rc, out.getvalue()

    def test_stops_when_an_upload_would_reach_a_phone(self):
        ours, other = "io.iogrid.app", "io.iogrid.app.sibling"
        self.assertEqual(self.check((ours, "team", False), (other, "their group", True))[0], 0)
        rc, out = self.check((ours, "vpn-beta", None), (ours, "team", True), (other, "their group", True))
        self.assertEqual(rc, 1)
        self.assertIn("in place of the one they have installed: team.", out)
        rc, out = self.check((other, "their group", False))
        self.assertEqual(rc, 1)
        self.assertIn("has no app io.iogrid.app:", out)


class MatchEntitlements(unittest.TestCase):
    SIGN_IN = "com.apple.developer.applesignin"
    LINKS = "com.apple.developer.associated-domains"
    VPN = "com.apple.developer.networking.networkextension"

    def left(self, *granted):
        with tempfile.TemporaryDirectory() as tmp:
            profile, app = pathlib.Path(tmp, "p.plist"), pathlib.Path(tmp, "a.entitlements")
            profile.write_bytes(plistlib.dumps({"Entitlements": {right: ["*"] for right in granted}}))
            app.write_bytes(plistlib.dumps({right: ["x"] for right in (self.SIGN_IN, self.LINKS, self.VPN)}))
            with contextlib.redirect_stdout(io.StringIO()) as out:
                rc = ios_signing.main(["ios_signing.py", "match-entitlements", str(profile), str(app)])
            self.assertEqual(rc, 0)
            return set(plistlib.loads(app.read_bytes())), out.getvalue().count("::warning::")

    def test_leaves_out_only_what_the_app_can_do_without(self):
        self.assertEqual(self.left(self.SIGN_IN, self.LINKS, self.VPN), ({self.SIGN_IN, self.LINKS, self.VPN}, 0))
        self.assertEqual(self.left(self.SIGN_IN, self.VPN), ({self.SIGN_IN, self.VPN}, 1))
        # Without the VPN there is no app: the archive has to fail.
        self.assertEqual(self.left(), ({self.VPN}, 2))


class OnlyTheUpload(unittest.TestCase):
    """At Apple the workflow changes nothing but to upload its own build, and that by hand."""

    def test_workflow_changes_nothing_else_at_apple(self):
        code = "\n".join(line for line in WORKFLOW.read_text().splitlines()
                         if not line.lstrip().startswith("#"))
        self.assertEqual(re.findall(r"fastlane|\bsigh\b|api\.appstoreconnect|allowProvisioningUpdates|"
                                    r"\b(?:DELETE|POST|PATCH|PUT)\b", code), [])
        self.assertEqual(re.findall(r"\baltool +(-\S+)", code), ["--upload-app"])
        self.assertEqual(set(re.findall(r"scripts/([\w.-]+)", code)),
                         {"ios_signing.py", "requirements.txt", "add-network-extension-target.rb", "test-swift.sh"})
        script = (SCRIPTS / "ios_signing.py").read_text()
        self.assertEqual(re.findall(r"method=|data=|\b(?:DELETE|POST|PATCH|PUT)\b", script), [])

    def test_every_package_comes_by_its_hash_and_is_found(self):
        steps = [step for step in WORKFLOW.read_text().split("\n      - ")
                 if re.search("pip install|verify-cert|check-groups|unittest", step)]
        self.assertEqual([step.count("pip install") for step in steps], [1, 0, 1])
        for step in steps:
            self.assertRegex(step, r'\n +export PYTHONPATH="\$RUNNER_TEMP/py".*\n +python3 (-m unittest|scripts/ios_sig)')
        for line in re.findall(".*pip install.*", "\n".join(steps)):
            self.assertRegex(line, r'--target "\$RUNNER_TEMP/py" --quiet --require-hashes --only-binary :all: '
                                   r"-r (scripts/)?requirements\.txt$")

    def test_build_on_our_own_mac(self):
        """It runs the Swift tests, and leaves the signature of the simulator app to Xcode."""
        code = "\n".join(line for line in (SCRIPTS / "build-for-simulator.sh").read_text().splitlines()
                         if not line.lstrip().startswith("#"))
        self.assertIn("\nbash scripts/test-swift.sh\n", code)
        self.assertNotIn("CODE_SIGN", code)

    def test_no_merge_uploads_the_app(self):
        workflow = WORKFLOW.read_text()
        triggers = workflow.split("\non:\n")[1].split("\nconcurrency:")[0]
        self.assertEqual(re.findall(r"^  (\w+):", triggers, re.M), ["workflow_dispatch", "pull_request"])
        upload = workflow.split("\n  build:\n")[1].split("\n  pr-build-validation:\n")[0]
        self.assertIn("\n    if: github.event_name != 'pull_request'\n", upload)
        self.assertIn("altool --upload-app", upload)


if __name__ == "__main__":
    unittest.main()
