import fs from "node:fs";
import path from "node:path";
import { expect, it } from "vitest";

import { ANDROID_TAKES, iphoneTakes, NO_VALUE_TODAY, OWNER_YES, OWNER_YES_PHONES, STAY_AWAKE, STAYS_AWAKE } from "@/content/owner-yes";
import {
  CONNECTION_OF_A_MAC,
  MAC_NEEDS,
  MAC_NEEDS_WORDS,
  onlyPhones,
  OWNER_MINUTE,
  OWNER_PHONE,
  OWNER_SHARE,
  READY_FOR_NETWORK,
} from "@/content/products";
import { tooLittle } from "@/lib/space";

const read = (file: string) => fs.readFileSync(path.resolve(__dirname, "../../..", file), "utf8");

// The page before the command and the question in the Terminal are read one after the other.
it("the installer names the same needs and the same share as the website", () => {
  const { macos, memory, memoryInUse, phones, android, withXcode, withoutXcode } = MAC_NEEDS;
  const installer = read("web/public/install/mac");
  for (const words of [
    `"$memory" -lt ${memory} `,
    `"$memory" -lt ${phones.memory} `,
    `"$free" -lt ${android.free} `,
    `from version ${phones.since} of the program on`,
    onlyPhones(8).replace("has 8", "has $memory"),
    `"$major" -lt ${macos} `,
    `it takes ${memoryInUse} GB of memory`,
    `takes ${withXcode.taken} GB of the disk for good. ${withXcode.free} GB have to be free`,
    `up to ${withoutXcode.taken} GB of the disk for good. ${withoutXcode.free} GB have to be free`,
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
  const { macos, phones } = MAC_NEEDS;
  const script = read("installer/macos/distribution.xml");
  expect(script).toContain(`memory < ${phones.memory})`);
  expect(script).toContain(`major < ${macos})`);
  expect(script).toContain(READY_FOR_NETWORK);
  const welcome = read("installer/macos/Resources/Welcome.html");
  expect(welcome).toContain(CONNECTION_OF_A_MAC);
  expect(welcome).toContain(MAC_NEEDS_WORDS);
});

// Whoever connects his Mac in the browser says yes to the same thing (/connect).
it("the page asks for the yes in the words of the question in the Terminal", () => {
  const text = read("web/public/install/mac").replace(/\s+/g, " ");
  for (const words of [...OWNER_YES, ...OWNER_YES_PHONES, STAYS_AWAKE, NO_VALUE_TODAY, iphoneTakes(true), iphoneTakes(false), ANDROID_TAKES]) {
    expect(text).toContain(words);
  }
});

// The window of the application on a Mac shows what iogridd says, and a yes there is the same yes.
it("the program asks for the yes in the same words", () => {
  const text = read("daemon/crates/core/src/services/parts.rs").replace(/\\\n\s+/g, "");
  for (const words of [
    ...OWNER_YES,
    ...OWNER_YES_PHONES,
    STAYS_AWAKE,
    NO_VALUE_TODAY,
    iphoneTakes(true),
    iphoneTakes(false),
    ANDROID_TAKES,
    `You get ${OWNER_SHARE.replace("%", " %")} of what a customer pays for it, in GRID.`,
  ]) {
    expect(text).toContain(`"${words}"`);
  }
});

it("the switch has one name on the page and on the Mac", () => {
  expect(read("daemon/crates/ui-bridge/src/services/services.html")).toContain(`role="switch" /> ${STAY_AWAKE}</label>`);
});

it("the program has the same limits", () => {
  const source = (file: string) => read(`daemon/crates/workload-ios/src/${file}.rs`);
  const number = (file: string, name: string) =>
    Number(new RegExp(`const ${name}: \\w+ = (\\d+);`).exec(source(file))?.[1]);
  const { memory, macos, processors, phones, android, withXcode } = MAC_NEEDS;
  expect(source("lib")).toContain(`const MEMORY_FOR_ONE: u64 = ${memory};`);
  expect(number("lib", "MEMORY_FOR_A_PHONE")).toBe(phones.memory);
  expect(number("platform", "PHONE_MIB")).toBe(phones.memoryInUse * 1024);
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
