import fs from "node:fs";
import path from "node:path";
import { expect, it } from "vitest";

import { shareYes } from "@/content/owner-yes";

const source = fs.readFileSync(path.resolve(__dirname, "../../../daemon/crates/core/src/sharing.rs"), "utf8");

// The page on a Mac and the question in a command line: an owner says yes to one thing.
it("asks for the yes to sharing the internet in the words of the program", () => {
  const words = source.replace(/\\\n\s+/g, "").replaceAll("{mbits}", "20").replaceAll("{month_gb}", "100");
  const lines = shareYes(20, 100);
  expect(lines).toHaveLength(Number(/pub fn means\(limits: Limits\) -> \[String; (\d+)\]/.exec(source)?.[1]));
  for (const line of lines) expect(words).toContain(`"${line}"`);
});

it("begins with the limits of the program", () => {
  expect(source).toMatch(/mbits: 20,\s+month_gb: 100,/);
});
