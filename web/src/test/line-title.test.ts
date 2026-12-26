import { readFileSync } from "node:fs";

import { expect, it } from "vitest";

import { lineName, lineTitle } from "@/app/customer/billing/history";
import type { BalanceLine } from "@/lib/types";

const line = (kind: string, more: Partial<BalanceLine> = {}) =>
  ({ id: 1, at: "2026-12-26T12:00:00Z", kind, amount: "1", ...more }) as BalanceLine;

const TITLES: Record<string, string> = {
  grant: "Present",
  topup: "Payment",
  takeback: "Payment",
  refund: "Build",
  close: "Build",
  storage: "Phones",
  send: "Sent",
  send_back: "Came back",
  earned: "Mac",
};

it("has a word for every kind of line that the books know, and calls no other one a build", () => {
  const source = readFileSync("src/app/customer/billing/history.tsx", "utf8");
  const known = [...source.slice(source.indexOf("function lineName"), source.indexOf("const TITLES")).matchAll(/case "(\w+)":/g)].map((m) => m[1]!);
  expect(known.sort()).toEqual(Object.keys(TITLES).sort());
  for (const kind of known) {
    expect(lineTitle(line(kind)), kind).toBe(TITLES[kind]);
    expect(lineName(line(kind)), kind).not.toBe("Changed");
  }
  for (const kind of ["close", "refund"]) expect(lineTitle(line(kind, { phone: true })), kind).toBe("Phone");
  expect(lineTitle(line("something new"))).toBe("Changed");
  expect(lineTitle(line("something new", { phone: true }))).toBe("Changed");
});
