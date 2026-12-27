import { PRODUCTS, SOON, type SoonKey } from "@/content/products";
import type { HomeMac } from "@/lib/home/answer";
import { count } from "@/lib/home/macs";

/**
 * The five services: one list, one order, one name for each. Home and the public page draw it as lines from what
 * somebody gives, through ioGrid, to what somebody gets. Whether one runs is taken from what we sell
 * (content/products.ts), so a line cannot say more than the price list does.
 */
export type ServiceKey = "phones" | "builds" | "computers" | "models" | "vpn";

export interface Service {
  key: ServiceKey;
  name: string;
  /** What it is for, in the words of whoever uses it. */
  use: string;
  /** What a computer gives for it, and one short line about that. */
  gives: [what: string, more: string];
  /** It runs, for whoever is invited. Without it there is neither a price nor a day, only the word "Coming". */
  runs: boolean;
  /** Its page for whoever is signed in. */
  page: string;
  /** Its name in "Tell me when": for what does not run. */
  soon?: SoonKey;
}

const soon = (key: SoonKey) => ({ runs: false, soon: key, page: `/soon/${key}` });
const sold = (key: "phones" | "iosBuild") => PRODUCTS[key].state === "by invitation";

export const SERVICES: readonly Service[] = [
  { key: "phones", name: "Phones", use: "An iPhone or Android in my browser", gives: ["My Mac", "runs a phone"], runs: sold("phones"), page: "/phones" },
  { key: "builds", name: "App builds", use: "My code becomes a finished app", gives: ["My Mac", "builds an app"], runs: sold("iosBuild"), page: "/builds" },
  { key: "computers", name: "Computers", use: "A website, a bot, my AI assistant", gives: ["Any computer", "lends a part of itself"], ...soon("box") },
  { key: "models", name: "AI models", use: "Answers, pictures, speech", gives: ["My graphics card", "runs an AI model"], ...soon("gpu") },
  { key: "vpn", name: "VPN", use: "The internet through my home", gives: ["My internet line", "only if I say yes"], ...soon("vpn") },
];

/** The word that stands at what does not run yet. */
export const COMING = "Coming";

/** Whether somebody can ask for a mail on the day it opens. */
export const canAsk = (s: Service): s is Service & { soon: SoonKey } => !s.runs && !!s.soon && s.soon in SOON;

/** What of somebody else runs on my computers for one service now: "One runs on Mac mini". Undefined: nothing. */
export function runsNow(key: ServiceKey, macs: HomeMac[] | null): string | undefined {
  if (key !== "phones" && key !== "builds") return undefined;
  const on = (macs ?? []).flatMap((m) => m.now.filter((r) => !r.own && !!r.phone === (key === "phones")).map(() => m.name));
  if (on.length === 0) return undefined;
  const where = new Set(on).size === 1 ? `on ${on[0]}` : "on my Macs";
  return `${count(on.length)} ${on.length === 1 ? "runs" : "run"} ${where}`;
}
