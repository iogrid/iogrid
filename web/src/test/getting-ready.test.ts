/**
 * The words for what a Mac does while it gets ready, against what the program can say: read from its code, so that a
 * line that changes there does not become "It is setting itself up" here without a word.
 */
import fs from "node:fs";
import path from "node:path";
import { describe, expect, it } from "vitest";

import { addsAndroid, SETS_UP, stepOf } from "@/lib/getting-ready";
import { CHANGES, UPDATES } from "@/lib/machine";

const CRATES = path.resolve(__dirname, "../../../daemon/crates");
const read = (file: string) => fs.readFileSync(path.join(CRATES, file), "utf8");
const [images, make, android, tart] = ["images", "make", "android", "tart"].map((name) => read(`workload-ios/src/${name}.rs`)) as [string, string, string, string];

const all = (code: string, line: RegExp) => [...code.matchAll(line)].map((m) => m[1]!);
/** The second text of each step( ... ) and the two that have a name. */
const steps = (code: string) => all(code, /\bstep\(\s*(?:"[a-z-]+"|PHONE_STEP),\s*"([^"]+)"/g);
const LINES = [
  ...all(images, /format!\("((?:making|fetching|looking into|starting the iPhone in) the image for Xcode )\{\}"/g).map((l) => `${l}26.6`),
  ...all(images, /=> "(making the image for Android)"/g),
  ...all(images, /"(the image waits until [^"]+)"/g),
  ...all(images + tart, /"(it (?:is getting|is making|begins to get) [^"]+)"/g),
  ...all(make + android, /report\.now\("([^"]+)"\)/g),
  ...[...steps(make), ...steps(android), ...all(make, /const (?:LIBRARIES|PHONE)_WHAT: &str = "([^"]+)"/g)].map((what) => `the image: ${what}`),
  ...all(android, /let what = "(the base with Debian)"/g).map((what) => `fetching ${what}`),
];

describe("what a Mac does while it gets ready", () => {
  it("has a word for each step that somebody can picture, and one for all others", () => {
    const words = Object.fromEntries(LINES.map((line) => [line, stepOf(line).text]));
    expect(words).toEqual({
      "making the image for Xcode 26.6": "It sets up the iPhone",
      "fetching the image for Xcode 26.6": "It loads macOS and Xcode",
      "looking into the image for Xcode 26.6": "It looks whether all is there",
      "starting the iPhone in the image for Xcode 26.6": "It starts an iPhone for the first time",
      "making the image for Android": "It sets up Android",
      "the image waits until no build and no phone runs here": "It goes on when nothing runs on it any more",
      "it is getting an image": SETS_UP,
      "it is making an image": SETS_UP,
      "it begins to get one": SETS_UP,
      "the image: looking whether CocoaPods works in it": "It looks whether all is there",
      "the image: starting its virtual machine": SETS_UP,
      "the image: checking the signature of Xcode": "It sets up Xcode",
      "the image: trying it in a copy": "It tries it once",
      "the Android image: starting its virtual machine": SETS_UP,
      "the Android image: trying it in a copy": "It tries it once",
      "the image: waiting for the larger disk": SETS_UP,
      "the image: removing what no build of an iPhone app needs": SETS_UP,
      "the image: copying Xcode": "It sets up Xcode",
      "the image: the first start of Xcode": "It sets up Xcode",
      "the image: the iOS platform from Apple": "It loads iOS from Apple",
      "the image: CocoaPods": SETS_UP,
      "the image: tidying up": SETS_UP,
      "the image: preparing the libraries of iOS": "It starts an iPhone for the first time",
      "the image: the first start of the simulator": "It starts an iPhone for the first time",
      "the image: the packages of Debian": "It loads what Android needs",
      "the image: the larger disk": SETS_UP,
      "the image: Java 17, Node 22 and what else has a sum": "It loads what Android needs",
      "the image: the places for a build": SETS_UP,
      "the image: Android from its open sources": "It loads Android",
      "the image: the first start of the phone": "It starts an Android phone for the first time",
      "fetching the base with Debian": "It loads what Android needs",
    });
  });

  // Each line of a tool with a percent sign in it comes here too (Images::step in make.rs).
  it.each([
    "the image: Preparing to unpack .../124-default-jre_2%3a1.21-76_arm64.deb ...",
    "the image: Unpacking libx11-6 (2%3a1.8.12-1) ...",
    "the image:  45  210M   45 95.2M    0     0  10.1M      0  0:00:20  0:00:09 45%",
    "the image: 100% [Working]",
    "",
  ])("shows no line of a tool, and no share that is none: %s", (line) => {
    expect(stepOf(line)).toEqual({ text: SETS_UP });
  });

  it.each([
    ["fetching the image for Xcode 26.6 (34%)", 34],
    ["fetching the base with Debian (7%)", 7],
    ["the image: Downloading iOS 26.6 Simulator (23G80): 61.4% (5.2 GB of 8.5 GB)", 61],
    ["fetching the image for Xcode 26.6", undefined],
    ["fetching the image for Xcode 26.6 (340%)", undefined],
  ])("knows how far %s is", (line, percent) => {
    expect(stepOf(line).percent).toBe(percent);
    expect(stepOf(line).text).not.toBe(SETS_UP);
  });

  it("knows that Android comes beside the iPhone", () => {
    expect(["making the image for Android", "fetching the base with Debian (12%)"].map(addsAndroid)).toEqual([true, true]);
    expect(["this Mac has only these images", "too little space: 49 GB free, 123 GB needed", "", undefined].map(addsAndroid)).toEqual([false, false, false, false]);
  });

  it("knows the two that wait for the last customer", () => {
    const renewal = read("core/src/renewal.rs");
    expect(read("workload-ios/src/build_poller.rs")).toContain('NotReady::Preparing(why) => format!("preparing: {why}")');
    for (const words of [UPDATES, CHANGES]) expect(renewal).toContain(`"${words.replace("preparing: ", "")}"`);
  });
});
