import { expect, it } from "vitest";

import { ownPath } from "@/lib/own-path";

it("keeps a page of this site", () => {
  expect(ownPath("/providers?state=paused#top")).toBe("/providers?state=paused#top");
  expect(ownPath(undefined)).toBe("/");
});

it("leads nowhere else", () => {
  for (const address of [
    "https://elsewhere.example/",
    "http://here.invalid.elsewhere.example/",
    "//elsewhere.example/",
    "/\\elsewhere.example/",
    "\\\\elsewhere.example/",
    "/\t/elsewhere.example/",
    "/.//elsewhere.example/",
    "/x/..//elsewhere.example/",
    "javascript:alert(1)",
    "data:text/html,x",
    "https://",
  ]) {
    expect(ownPath(address), address).toBe("/");
  }
});
