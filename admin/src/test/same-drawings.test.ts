import { readFileSync } from "node:fs";
import { expect, it } from "vitest";

/** The website and this app draw the same devices with the same signs: a change in one of them is made in both. */
it.each(["os.tsx", "device.tsx"])("%s is the same file as in the website", (file) => {
  const of = (app: string) => readFileSync(`../${app}/src/design/${file}`, "utf8");
  expect(of("admin")).toBe(of("web"));
});
