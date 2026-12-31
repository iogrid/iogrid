#!/usr/bin/env python3
"""Tests of testflight-build.py against a stand-in for Apple. No key and no network."""
import contextlib
import http.client
import importlib.util
import io
import json
import pathlib
import re
import unittest
import urllib.error
import urllib.parse
from unittest import mock

SCRIPTS = pathlib.Path(__file__).resolve().parent
WORKFLOWS = SCRIPTS.parent / ".github/workflows"
spec = importlib.util.spec_from_file_location("testflight_build", SCRIPTS / "testflight-build.py")
tool = importlib.util.module_from_spec(spec)
spec.loader.exec_module(tool)


def group(name, inside):
    return {"type": "betaGroups", "id": f"G-{name}", "attributes": {"name": name, "isInternalGroup": inside}}


class Apple:
    """Answers the questions of the script, and keeps every order that it gets."""

    def __init__(self, builds, refuses=None, lost=None, more=()):
        self.builds, self.refuses, self.lost, self.orders = builds, refuses, lost, []
        self.groups = [group("vpn-internal", True), group("vpn-beta", False), group("friends of Jane Doe", False),
                       *more]

    def answer(self, path, query):
        if path == "apps":  # Apple's filter also finds longer names
            return {"data": [{"id": "A2", "attributes": {"bundleId": tool.BUNDLE_ID + ".other"}},
                             {"id": "A1", "attributes": {"bundleId": tool.BUNDLE_ID}}]}
        if path == "apps/A1/betaGroups":
            return {"data": self.groups}
        if re.fullmatch("betaGroups/G-vpn-(internal|beta)/builds", path):
            return {"data": [{"id": f"B{v}", "attributes": {"version": v}} for v in ("61", "190", "1.0.1", "173")]}
        assert (path, query["filter[app]"]) == ("builds", "A1"), path
        found = [b for b in self.builds if query.get("filter[version]", b["number"]) in b["number"]]
        return {"data": [{"type": "builds", "id": f"B{b['number']}", "attributes": {
                    "version": b["number"], "processingState": b["state"], "expired": b["expired"],
                    "uploadedDate": "2026-12-24T01:02:03-08:00"},
                    "relationships": {"buildBetaDetail": {"data": b["outside"] and {"id": f"D{b['number']}"}}}}
                    for b in found],
                "included": [{"type": "buildBetaDetails", "id": f"D{b['number']}", "attributes": {
                    "internalBuildState": "IN_BETA_TESTING", "externalBuildState": b["outside"]}}
                    for b in found if b["outside"]]}

    def open(self, request, timeout):
        url = urllib.parse.urlsplit(request.full_url)
        assert (url.scheme, url.netloc) == ("https", "api.appstoreconnect.apple.com"), url
        path = url.path.removeprefix("/v1/")
        if request.get_method() == "GET":
            return io.BytesIO(json.dumps(self.answer(path, dict(urllib.parse.parse_qsl(url.query)))).encode())
        self.orders.append((request.get_method(), path, json.loads(request.data)["data"]))
        if self.lost == path:  # Apple took it and closed the line
            raise http.client.RemoteDisconnected("closed without an answer")
        if self.refuses == path:
            body = {"errors": [{"code": "MISSING_REQUIRED_DATA", "detail": "no contact"}]}
            raise urllib.error.HTTPError(request.full_url, 422, "", None, io.BytesIO(json.dumps(body).encode()))
        return io.BytesIO(b"")


def build(number, state="VALID", expired=False, outside="READY_FOR_BETA_SUBMISSION"):
    return {"number": number, "state": state, "expired": expired, "outside": outside}


GIVEN = "betaGroups/G-{}/relationships/builds"


class TestFlightBuild(unittest.TestCase):
    def call(self, *args, builds=(build("213"),), **apple):
        apple, out = Apple(list(builds), **apple), io.StringIO()
        with mock.patch("urllib.request.urlopen", apple.open), \
                mock.patch.object(tool.ios_signing, "asc_token", lambda: "token"), \
                contextlib.redirect_stdout(out), contextlib.redirect_stderr(out):
            code = tool.main(["testflight-build.py", *args])
        return code, out.getvalue(), apple.orders

    def test_without_a_number_it_only_looks(self):
        for args in ((), ("", "nobody"), ("", "vpn-beta")):  # the last two are what the workflow sends
            code, out, orders = self.call(*args)
            self.assertEqual((code, orders), (0, []))
            self.assertIn("build 213 of 2026-12-24: VALID, inside the team IN_BETA_TESTING, "
                          "outside READY_FOR_BETA_SUBMISSION\n", out)
            self.assertIn("group Internal Testers: not there\ngroup vpn-internal: 190, 173, 61, 1.0.1\n", out)
            self.assertIn("nothing was given to anybody", out)
            self.assertNotIn("Jane", out)

    def test_a_build_without_a_detail_does_not_stop_it(self):
        code, out, orders = self.call("213", "vpn-internal", builds=[build("212", outside=None), build("213")])
        self.assertEqual((code, len(orders)), (0, 1))
        self.assertIn("build 212 of 2026-12-24: VALID, inside the team unknown, outside unknown\n", out)

    def test_a_group_of_the_team_gets_it_without_a_review(self):
        code, _, orders = self.call("213", "vpn-internal")
        self.assertEqual((code, orders), (0, [
            ("POST", GIVEN.format("vpn-internal"), [{"type": "builds", "id": "B213"}])]))

    def test_a_group_outside_needs_the_review(self):
        code, _, orders = self.call("213", "vpn-beta")
        self.assertEqual((code, orders), (0, [
            ("POST", GIVEN.format("vpn-beta"), [{"type": "builds", "id": "B213"}]),
            ("POST", "betaAppReviewSubmissions", {"type": "betaAppReviewSubmissions", "relationships": {
                "build": {"data": {"type": "builds", "id": "B213"}}}})]))

    def test_nothing_is_sent_to_the_review_twice(self):
        for state in ("WAITING_FOR_BETA_REVIEW", "IN_BETA_REVIEW", "BETA_APPROVED", "READY_FOR_BETA_TESTING",
                      "IN_BETA_TESTING"):
            code, out, orders = self.call("213", "vpn-beta", builds=[build("213", outside=state)])
            self.assertEqual((code, [path for _, path, _ in orders]), (0, [GIVEN.format("vpn-beta")]))
            self.assertIn(f"no new review: {state}", out)

    def test_a_second_start_after_a_refused_review_sends_only_the_review(self):
        code, out, orders = self.call("190", "vpn-beta", builds=[build("190", outside="BETA_REJECTED")])
        self.assertEqual((code, [path for _, path, _ in orders]), (0, ["betaAppReviewSubmissions"]))
        self.assertIn("vpn-beta has build 190 already", out)

    def test_it_stops_before_the_first_order(self):
        for sentence, builds, args in (
                ("cannot be given to anybody: PROCESSING", [build("213", state="PROCESSING")], ("213", "vpn-beta")),
                ("cannot be given to anybody: EXPIRED", [build("213", expired=True)], ("213", "vpn-beta")),
                ("0 builds with the number 21", [build("213")], ("21", "vpn-beta")),
                ("2 builds with the number 213", [build("213")] * 2, ("213", "vpn-beta")),
                ("0 groups with the name Internal Testers", [build("213")], ("213", "Internal Testers"))):
            code, out, orders = self.call(*args, builds=builds)
            self.assertEqual((code, orders), (1, []), sentence)
            self.assertIn(sentence, out)

    def test_two_groups_of_one_name_are_not_guessed(self):
        code, out, orders = self.call("213", "vpn-internal", more=[group("vpn-internal", False)])
        self.assertEqual((code, orders), (1, []))
        self.assertIn("Apple has 2 groups with the name vpn-internal", out)
        self.assertEqual(out.count("group vpn-internal: "), 2)

    def test_a_wrong_call_does_not_ask_apple(self):
        for args in (("213",), ("213", "nobody"), ("213", "friends of Jane Doe"), ("latest", "vpn-beta"),
                     ("213", "vpn-beta", "x")):
            code, out, orders = self.call(*args)
            self.assertEqual((code, orders), (2, []), args)
            self.assertIn("::error title=TestFlight::Apple was not asked.", out)
            self.assertNotIn("build 213 of", out)

    def test_a_lost_answer_is_one_clear_line(self):
        for path, orders_before in ((GIVEN.format("vpn-beta"), 1), ("betaAppReviewSubmissions", 2)):
            code, out, orders = self.call("213", "vpn-beta", lost=path)
            self.assertEqual((code, len(orders)), (1, orders_before))
            self.assertTrue(out.endswith(f"::error title=TestFlight::no answer to {path} (closed without an answer). "
                                         "Look before you start it again.\n"), out)

    def test_a_refusal_ends_it_in_the_words_of_apple(self):
        code, out, orders = self.call("213", "vpn-beta", refuses=GIVEN.format("vpn-beta"))
        self.assertEqual((code, len(orders)), (1, 1))  # not given, so not sent to the review
        self.assertNotIn("is given", out)
        code, out, _ = self.call("213", "vpn-beta", refuses="betaAppReviewSubmissions")
        self.assertEqual(code, 1)
        self.assertIn("HTTP 422, MISSING_REQUIRED_DATA: no contact", out)


class TheWorkflow(unittest.TestCase):
    def setUp(self):
        self.text = (WORKFLOWS / "testflight-build.yml").read_text()
        self.triggers, rest = self.text.split("\non:\n")[1].split("\npermissions:\n")
        self.rights, jobs = rest.split("\njobs:\n")
        self.tests, self.build = jobs.split("\n  build:\n")

    def test_nobody_is_chosen_for_the_person_who_starts_it(self):
        self.assertIn(f"options: [nobody, {', '.join(tool.GROUPS)}]", self.triggers)
        self.assertIn("\n        default: nobody\n", self.triggers)

    def test_a_change_of_the_script_runs_these_tests(self):
        self.assertEqual(re.findall(r"^  (\w+):", self.triggers, re.M), ["workflow_dispatch", "pull_request"])
        for path in ("scripts/testflight-build.py", "scripts/test-testflight-build.py",
                     "mobile/ios/scripts/ios_signing.py", "mobile/ios/scripts/test_ios_signing.py",
                     "mobile/ios/scripts/requirements.txt", ".github/workflows/mobile-ios-ci.yml",
                     ".github/workflows/testflight-build.yml"):
            self.assertIn(f"\n      - {path}\n", self.triggers)
            self.assertTrue((SCRIPTS.parent / path).is_file(), path)
        self.assertIn("python3 scripts/test-testflight-build.py\n", self.tests)
        self.assertIn("cd mobile/ios/scripts && python3 -m unittest test_ios_signing\n", self.tests)
        self.assertNotIn("\n    if:", self.tests)

    def test_only_on_main_and_by_hand_it_gets_the_key(self):
        self.assertIn("\n    if: github.event_name == 'workflow_dispatch' && github.ref == 'refs/heads/main'\n",
                      self.build)
        self.assertIn("\n    needs: test\n", "\n" + self.build)
        self.assertEqual(self.rights.strip(), "contents: read")
        self.assertEqual(self.text.count("permissions:"), 1)  # no job gives itself more
        *before, last = self.build.split("\n      - ")
        self.assertNotIn("secrets", self.triggers + self.tests + "".join(before))
        self.assertEqual(len(re.findall(r"\$\{\{ secrets\.APP_STORE_CONNECT_\w+ \}\}", last)), 3)

    def test_no_input_reaches_a_command_line(self):
        for line in self.text.splitlines():
            if "${{" in line:
                self.assertRegex(line, r"^ {10}[A-Z_]+: \$\{\{ (inputs|secrets)\.\w+ \}\}$")

    def test_every_package_comes_by_its_hash(self):
        installs = re.findall(r".*pip install.*", self.text)
        self.assertEqual(len(installs), 2)
        for line in installs:
            self.assertRegex(line, "--require-hashes --only-binary :all: -r mobile/ios/scripts/requirements.txt$")


if __name__ == "__main__":
    unittest.main()
