import fs from "node:fs";
import path from "node:path";
import { expect, it } from "vitest";

import { MAC_NEEDS, OWNER_MINUTE, OWNER_PHONE, OWNER_SHARE } from "@/content/products";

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
  ]) {
    expect(installer).toContain(words);
  }
});

it("the program has the same limits", () => {
  const program = read("daemon/crates/workload-ios/src/lib.rs");
  expect(program).toContain(`const MEMORY_FOR_ONE: u64 = ${MAC_NEEDS.memory};`);
  expect(program).toContain(`host.macos_major < ${MAC_NEEDS.macos} =>`);
});

it("a minute of the owner is his share of what the customer pays", () => {
  expect(OWNER_MINUTE).toBe("0.425 GRID");
  expect(OWNER_PHONE).toContain("then 0.0085 GRID a minute");
});
