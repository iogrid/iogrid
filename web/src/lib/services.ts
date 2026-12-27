import { PRODUCTS, SOON, type SoonKey } from "@/content/products";
import { VPN_PAGE } from "@/lib/vpn";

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
  /** What a computer does for it, and which one can. */
  gives: [does: string, which: string];
  /** It runs, for whoever is invited. Without it there is neither a price nor a day, only the word "Coming". */
  runs: boolean;
  /** Its page for whoever is signed in. */
  page: string;
  /** Its name in "Tell me when": for what does not run. */
  soon?: SoonKey;
}

const soon = (key: SoonKey) => ({ runs: false, soon: key, page: `/soon/${key}` });
const sold = (key: "phones" | "iosBuild" | "containers"): boolean => PRODUCTS[key].state === "by invitation";

export const SERVICES: readonly Service[] = [
  { key: "phones", name: "Phones", use: "An iPhone or Android in my browser", gives: ["Runs a phone", "on a Mac"], runs: sold("phones"), page: "/phones" },
  { key: "builds", name: "App builds", use: "My code becomes a finished app", gives: ["Builds an app", "on a Mac"], runs: sold("iosBuild"), page: "/builds" },
  { key: "computers", name: "Computers", use: "A website, a bot, my AI assistant", gives: ["Runs a website", "on any computer"], ...(sold("containers") ? { runs: true, page: "/programs" } : soon("box")) },
  { key: "models", name: "AI models", use: "Answers, pictures, speech", gives: ["Runs an AI model", "on a graphics chip"], ...soon("gpu") },
  { key: "vpn", name: "VPN", use: "Internet through another home", gives: ["Shares its internet", "only if I say yes"], ...soon("vpn") },
];

/** The line of the VPN for whoever is signed in, once the way through one's own home is open. Others get nothing of it. */
export const throughMyHome = (s: Service): Service =>
  s.key === "vpn"
    ? { ...s, runs: true, soon: undefined, page: VPN_PAGE, use: "My iPhone, through my own home", gives: ["Lets my iPhone out", "only if I say yes"] }
    : s;

/** The same words said to a stranger: "my browser" is his. */
export const toYou = (text: string) => text.replace(/\bmy\b/g, "your").replace(/\bMy\b/g, "Your").replace(/\bI say\b/, "you say");

/** The word that stands at what does not run yet. */
export const COMING = "Coming";

/** Whether somebody can ask for a mail on the day it opens. */
export const canAsk = (s: Service): s is Service & { soon: SoonKey } => !s.runs && !!s.soon && s.soon in SOON;
