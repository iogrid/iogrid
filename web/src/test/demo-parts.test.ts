/** .github/workflows/demo-journey.yml names the journeys of each of its parts by hand. One that no part names would never run. */
import { readdirSync, readFileSync } from "node:fs";
import { resolve } from "node:path";

import { expect, it } from "vitest";

it("each journey of a demo stands in one part of the workflow, and each part finds what it names", () => {
  const files = readdirSync(resolve("tests/demo")).filter((name) => name.endsWith(".journey.ts"));
  const workflow = readFileSync(resolve("../.github/workflows/demo-journey.yml"), "utf8");
  const named = [...workflow.matchAll(/run: "test:demo ([^"]+)"/g)].flatMap(([, names]) => names!.split(" "));
  // As Playwright does it: a name is a pattern for the whole path of a file.
  const found = named.map((name) => files.filter((file) => new RegExp(name).test(resolve("tests/demo", file))));
  expect(found.map((of) => of.length)).toEqual(named.map(() => 1));
  expect(found.flat().sort()).toEqual(files.sort());
});
