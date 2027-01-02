import { readFileSync } from "node:fs";

import { expect, it } from "vitest";

import { title } from "@/components/balance/lines";
import type { BalanceLine } from "@/lib/types";

const line = (kind: string, more: Partial<BalanceLine> = {}) =>
  ({ id: 1, at: "2026-12-26T12:00:00Z", kind, amount: "1", ...more }) as BalanceLine;

const TITLES: Record<string, string> = {
  grant: "A present",
  topup: "Bought",
  takeback: "Money back",
  refund: "An app",
  close: "An app",
  storage: "A phone",
  vpn: "The VPN",
  vpn_gb: "The VPN",
  send: "Sent to a wallet",
  send_back: "Came back",
  earned: "Your Mac",
};

it("has words for every kind of line that the books know, and calls no other one an app", () => {
  const source = readFileSync("src/components/balance/lines.ts", "utf8");
  const words = source.slice(source.indexOf("export function title"), source.indexOf("export interface Line "));
  const known = [...words.matchAll(/case "(\w+)":/g)].map((m) => m[1]!);
  expect(known.sort()).toEqual(Object.keys(TITLES).sort());
  for (const kind of known) expect(title(line(kind))[0], kind).toBe(TITLES[kind]);
  for (const kind of ["close", "refund"]) expect(title(line(kind, { phone: true }))[0], kind).toBe("A phone");
  expect(title(line("something new"))).toEqual(["Changed"]);
  expect(title(line("something new", { phone: true }))).toEqual(["Changed"]);
});
