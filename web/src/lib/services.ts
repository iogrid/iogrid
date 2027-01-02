import { PRODUCTS, SOON, VPN, type Product, type SoonKey } from "@/content/products";
import type { SystemId } from "@/lib/pairing";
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
  /** The same as signs: which kinds of computer can do it. */
  on: readonly SystemId[];
  /** The computers of people can do it today, and earn with it. */
  shares: boolean;
  /** It runs, for whoever is invited. Without it there is neither a price nor a day, only the word "Coming". */
  runs: boolean;
  /** The same in words, to be said once for each. */
  today: string;
  /** What it costs, as the price list says it. Only of what runs. */
  price?: string;
  /** Its page for whoever is signed in. */
  page: string;
  /** Its name in "Tell me when": for what does not run. */
  soon?: SoonKey;
}

/** The word that stands at what does not run yet. */
export const COMING = "Coming";

const soon = (key: SoonKey) => ({ shares: false, runs: false, today: COMING, soon: key, page: `/soon/${key}` });
/** What we sell decides: with a price it runs, for everybody or by invitation. Without one it is still to come. */
const sold = (key: keyof typeof PRODUCTS, page: string, closed?: SoonKey) => {
  const product = PRODUCTS[key] as Product;
  if (closed && !("price" in product)) return soon(closed);
  return {
    shares: "price" in product,
    runs: "price" in product,
    today: product.state === "available" ? "Runs today" : "Runs today, by invitation",
    price: "price" in product ? product.price : undefined,
    page,
  };
};
const ANY: readonly SystemId[] = ["win", "linux", "mac"];

export const SERVICES: readonly Service[] = [
  { key: "phones", name: "Phones", use: "An iPhone or Android in my browser", gives: ["Runs a phone", "on a Mac"], on: ["mac"], ...sold("phones", "/phones") },
  { key: "builds", name: "App builds", use: "My code becomes a finished app", gives: ["Builds an app", "on a Mac"], on: ["mac"], ...sold("iosBuild", "/builds") },
  { key: "computers", name: "Computers", use: "A website, a bot, my AI assistant", gives: ["Runs a website", "on any computer"], on: ANY, ...sold("containers", "/programs", "box") },
  { key: "models", name: "AI models", use: "Answers, pictures, speech", gives: ["Runs an AI model", "on a graphics chip"], on: ANY, ...sold("gpu", PRODUCTS.gpu.page, "gpu") },
  // It runs on computers of our own (content/products.ts, VPN): what people share is still to come.
  // On Linux it needs no invitation, nor on the Mac once its package is there; the iPhone says at its own button that it does.
  { key: "vpn", name: "VPN", use: "Online from another country", gives: ["Shares its internet", "only if I say yes"], on: ANY, shares: false, runs: true, today: "Runs today", page: VPN.page },
];

/** The line of the VPN for whoever is signed in, once the way through one's own home is open. Others get nothing of it. */
export const throughMyHome = (s: Service): Service =>
  s.key === "vpn"
    ? { ...s, shares: true, page: VPN_PAGE, use: "My iPhone, through my own home", gives: ["Lets my iPhone out", "only if I say yes"] }
    : s;

/** The line of the phones for an account that iPhones are not open for yet: the next page would take it back. */
export const withoutIPhones = (s: Service): Service => (s.key === "phones" ? { ...s, use: "An Android in my browser, an iPhone later" } : s);

/** The same words said to a stranger: "my browser" is his. */
export const toYou = (text: string) => text.replace(/\bmy\b/g, "your").replace(/\bMy\b/g, "Your").replace(/\bI say\b/, "you say");

/** Whether somebody can ask for a mail on the day it opens. */
export const canAsk = (s: Service): s is Service & { soon: SoonKey } => !s.runs && !!s.soon && s.soon in SOON;
