#!/usr/bin/env python3
"""The builds of our iPhone app at Apple, and which group of testers has them.

  testflight-build.py                    only looks
  testflight-build.py <build> <group>    looks, then gives that build to that group. A group
                                         outside of the team may only have what Apple has
                                         reviewed, so for such a group it also asks for the review

.github/workflows/testflight-build.yml calls it. Everybody can read that log, so it prints builds
and our own groups, and no person. It sends two kinds of orders and no other one. It takes nothing
away, and it does not touch testers: Apple keeps one entry for each of them for all apps of the
team.
"""
import json
import pathlib
import re
import sys
import urllib.error
import urllib.request

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parents[1] / "mobile/ios/scripts"))
import ios_signing
from ios_signing import SigningError, asc_get

BUNDLE_ID = "io.iogrid.app"
GROUPS = ("Internal Testers", "vpn-internal", "vpn-beta")
# Apple's words for a build that has been sent to the review and not refused.
SENT = ("WAITING_FOR_BETA_REVIEW", "IN_BETA_REVIEW", "BETA_APPROVED", "READY_FOR_BETA_TESTING",
        "IN_BETA_TESTING")


def order(resource, data):
    """Sends one order, once."""
    request = urllib.request.Request(
        f"{ios_signing.ASC}/v1/{resource}", method="POST", data=json.dumps({"data": data}).encode(),
        headers={"Authorization": f"Bearer {ios_signing.asc_token()}", "Content-Type": "application/json"})
    try:
        with urllib.request.urlopen(request, timeout=30):
            pass
    except urllib.error.HTTPError as e:
        raise SigningError(f"Apple refuses {resource}: HTTP {e.code}, {ios_signing.apple_errors(e)}")
    except (urllib.error.URLError, TimeoutError) as e:
        raise SigningError(f"no answer to {resource} ({e}). Look before you start it again.")


def our_app():
    found = asc_get("apps", {"filter[bundleId]": BUNDLE_ID, "limit": 200})["data"]
    ours = [app["id"] for app in found if app["attributes"]["bundleId"] == BUNDLE_ID]
    if not ours:
        raise SigningError(f"App Store Connect has no app {BUNDLE_ID}")
    return ours[0]


def groups_of(app):
    return {g["attributes"]["name"]: g for g in asc_get(f"apps/{app}/betaGroups", {"limit": 200})["data"]}


def builds(app, **more):
    """The newest builds, each with Apple's words for its state inside and outside of the team."""
    answer = asc_get("builds", {"filter[app]": app, "sort": "-uploadedDate", "limit": 10,
                                "include": "buildBetaDetail", **more})
    details = {i["id"]: i["attributes"] for i in answer.get("included", []) if i["type"] == "buildBetaDetails"}
    for build in answer["data"]:
        about = build["attributes"]
        detail = details[build["relationships"]["buildBetaDetail"]["data"]["id"]]
        yield {"id": build["id"], "number": about["version"], "uploaded": about["uploadedDate"][:10],
               "state": "EXPIRED" if about["expired"] else about["processingState"],
               "inside": detail["internalBuildState"], "outside": detail["externalBuildState"]}


def builds_of(group):
    return asc_get(f"betaGroups/{group['id']}/builds", {"limit": 200})["data"]


def look(app, groups):
    for b in builds(app):
        print(f"build {b['number']} of {b['uploaded']}: {b['state']}, inside the team {b['inside']}, "
              f"outside {b['outside']}")
    for name in GROUPS:
        if name not in groups:
            print(f"group {name}: not there")
            continue
        numbers = sorted((int(b["attributes"]["version"]) for b in builds_of(groups[name])), reverse=True)
        print(f"group {name}: {', '.join(map(str, numbers[:5])) or 'no build'}")


def give(app, groups, number, name):
    if name not in groups:
        raise SigningError(f"there is no group {name}")
    found = [b for b in builds(app, **{"filter[version]": number}) if b["number"] == number]
    if len(found) != 1:
        raise SigningError(f"Apple has {len(found)} builds with the number {number}")
    build = found[0]
    if build["state"] != "VALID":
        raise SigningError(f"build {number} cannot be given to anybody: {build['state']}")
    if build["id"] in [b["id"] for b in builds_of(groups[name])]:
        print(f"{name} has build {number} already")
    else:
        order(f"betaGroups/{groups[name]['id']}/relationships/builds", [{"type": "builds", "id": build["id"]}])
        print(f"build {number} is given to {name}. Apple's lists may show it some minutes later")
    if groups[name]["attributes"]["isInternalGroup"]:
        return
    if build["outside"] in SENT:
        print(f"no new review: {build['outside']}")
        return
    order("betaAppReviewSubmissions", {"type": "betaAppReviewSubmissions", "relationships": {
        "build": {"data": {"type": "builds", "id": build["id"]}}}})
    print(f"build {number} is sent to Apple's beta review. The group can have it when Apple agrees")


def main(argv):
    number, name = (argv[1:] + ["", ""])[:2]
    if len(argv) > 3 or number and not (re.fullmatch("[0-9]+", number) and name in GROUPS):
        print(__doc__, file=sys.stderr)
        return 2
    try:
        app = our_app()
        groups = groups_of(app)
        look(app, groups)
        if number:
            give(app, groups, number, name)
        else:
            print("no build was named, so nothing was given to anybody")
    except SigningError as e:
        print(f"::error title=TestFlight::{e}")
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
