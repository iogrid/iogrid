/** Every address that has ever been sent to somebody goes on working, and leads to a page that is there. */
import fs from "node:fs";
import path from "node:path";
import { getPathMatch } from "next/dist/shared/lib/router/utils/path-match";
import { expect, it } from "vitest";

import config from "../../next.config";

const APP = path.join(process.cwd(), "src/app");
/** The addresses of all pages, as patterns: "/soon/[what]" is one for "/soon/vpn". */
const pages = fs
  .readdirSync(APP, { recursive: true, encoding: "utf8" })
  .filter((file) => path.basename(file) === "page.tsx")
  .map((file) => `/${path.dirname(file)}`.replace(/\/\([^)]+\)/g, "").replace(/^\/\.$/, "/") || "/")
  .map((address) => new RegExp(`^${address.replace(/\[[^\]]+\]/g, "[^/]+")}$`));

const old = await config.redirects!();
const leadsTo = (address: string) => old.find(({ source }) => getPathMatch(source, { removeUnnamedParams: true, strict: true })(address))?.destination;

it("leads each of them to a page that is there", () => {
  expect(pages.length).toBeGreaterThan(20);
  for (const { source, destination } of old) {
    const to = destination.split(/[?#]/)[0]!;
    expect(pages.some((page) => page.test(to)), `${source} leads to ${destination}`).toBe(true);
  }
});

it.each([
  ["/status", "/help"],
  ["/status/feed", "/help"],
  ["/legal", "/terms"],
  ["/legal/tos", "/terms"],
  ["/legal/mobile-terms", "/legal/mobile-eula"],
])("%s leads to %s", (address, to) => expect(leadsTo(address)).toBe(to));

it("takes nobody away from a page that is there", () => {
  for (const address of ["/", "/legal/mobile-eula", "/legal/mobile-privacy", "/terms", "/help", "/home"]) expect(leadsTo(address), address).toBeUndefined();
});

it("is named nowhere on the page about privacy, and neither is a payment provider that we do not use", () => {
  const words = fs.readFileSync(path.join(APP, "privacy/page.tsx"), "utf8");
  const named = [...words.matchAll(/(?:iogrid\.org|\s)(\/[a-z][a-z/-]*)/g)].map(([, address]) => address!);
  expect(named).toContain("/you/leave");
  for (const address of named) {
    expect(leadsTo(address), address).toBeUndefined();
    expect(pages.some((page) => page.test(address)), address).toBe(true);
  }
  expect(words).not.toMatch(/Stripe|MoonPay/);
});
