import fs from "node:fs";
import path from "node:path";
import { expect, it } from "vitest";

import { ANDROID_TAKES, iphoneTakes, NO_VALUE_TODAY, OWNER_YES } from "@/content/owner-yes";
import {
  CONNECTION_OF_A_MAC,
  SINCE,
  MAC_NEEDS,
  MAC_NEEDS_WORDS,
  OWNER_MINUTE,
  OWNER_PHONE,
  OWNER_SHARE,
  READY_FOR_NETWORK,
} from "@/content/products";
import { tooLittle } from "@/lib/space";

const read = (file: string) => fs.readFileSync(path.resolve(__dirname, "../../..", file), "utf8");

// The page before the command and the question in the Terminal are read one after the other.
it("the installer names the same needs and the same share as the website", () => {
  const { macos, memory, memoryInUse, withXcode, withoutXcode } = MAC_NEEDS;
  const installer = read("web/public/install/mac");
  for (const words of [
    `"$memory" -lt ${memory} `,
    `"$major" -lt ${macos} `,
    `it takes ${memoryInUse} GB of memory`,
    `takes ${withXcode.taken} GB of the disk for good, ${withXcode.free} GB have to be free`,
    `up to ${withoutXcode.taken} GB of the disk for good, ${withoutXcode.free} GB have to be free`,
    `You get ${OWNER_SHARE.replace("%", " %")} of what a customer pays`,
    READY_FOR_NETWORK,
  ]) {
    expect(installer).toContain(words);
  }
});

// The page counts down while its owner makes room.
it("reads what a Mac says about its disk", () => {
  const words = "too little space: {free} GB free, {needed} GB needed";
  expect(read("daemon/crates/workload-ios/src/mac.rs")).toContain(`format!("${words}")`);
  const says = words.replace("{free}", "49").replace("{needed}", "123");
  expect(tooLittle(`the image: ${says}`)).toEqual({ free: 49, needed: 123 });
  expect(tooLittle("preparing: fetching the image")).toBeNull();
  expect(tooLittle(undefined)).toBeNull();
});

// Apple's installer says it before it asks for the password.
it("the package for a Mac names the same needs", () => {
  const { macos, memory } = MAC_NEEDS;
  const script = read("installer/macos/distribution.xml");
  // The package is built with the next version of the program. That one may ask for less memory
  // than the website, which speaks of the version that is out, and never for more.
  expect(Number(/memory < (\d+)\)/.exec(script)?.[1])).toBeLessThanOrEqual(memory);
  expect(script).toContain(`major < ${macos})`);
  expect(script).toContain(READY_FOR_NETWORK);
  const welcome = read("installer/macos/Resources/Welcome.html");
  // It brings the version from which on that is so.
  expect(welcome).toContain(CONNECTION_OF_A_MAC.replace(` ${SINCE}`, ""));
  for (const words of MAC_NEEDS_WORDS.split(". Free space: ")) {
    expect(welcome).toContain(words);
  }
});

// Whoever connects his Mac in the browser says yes to the same thing (/connect).
it("the page asks for the yes in the words of the question in the Terminal", () => {
  const text = read("web/public/install/mac").replace(/\s+/g, " ");
  for (const words of [...OWNER_YES, NO_VALUE_TODAY, iphoneTakes(true), iphoneTakes(false)]) {
    expect(text).toContain(words);
  }
});

it("the program has the same limits", () => {
  const source = (file: string) => read(`daemon/crates/workload-ios/src/${file}.rs`);
  const number = (file: string, name: string) =>
    Number(new RegExp(`const ${name}: \\w+ = (\\d+);`).exec(source(file))?.[1]);
  const { memory, macos, processors, android, withXcode } = MAC_NEEDS;
  expect(source("lib")).toContain(`const MEMORY_FOR_ONE: u64 = ${memory};`);
  expect(source("lib")).toContain(`host.macos_major < ${macos} =>`);
  expect(number("tart", "FEWEST_CPUS") + number("lib", "CPUS_FOR_THE_OWNER")).toBe(processors);

  // The space, as Images::room_for counts it: what a job needs on the way and 15 GB of the
  // owner, or what stays and the room for a build.
  const forABuild = Number(
    /fn default_ios_min_free_gb\(\) -> u64 \{\s+(\d+)/.exec(read("daemon/crates/core/src/lib.rs"))?.[1],
  );
  const free = (file: string) =>
    Math.max(number(file, "MOST_GB") + number("lib", "RESERVE_GB"), number(file, "GB") + forABuild);
  expect([free("android"), number("android", "GB")]).toEqual([android.free, android.taken]);
  expect([free("make"), number("make", "GB")]).toEqual([withXcode.free, withXcode.taken]);
  expect(ANDROID_TAKES).toContain("Rosetta");
});

it("a minute of the owner is his share of what the customer pays", () => {
  expect(OWNER_MINUTE).toBe("0.425 GRID");
  expect(OWNER_PHONE).toContain("then 0.0085 GRID a minute");
});
