import fs from "node:fs";
import path from "node:path";
import type * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it, vi } from "vitest";
import { WalletProvider } from "@/lib/wallet";
import robots from "@/app/robots";
import {
  ASK_FOR_INVITATION,
  GRID_PRICE,
  GRID_DOLLARS,
  KEEPING_PRICE,
  VPN,
  LINK_PRICE,
  MAX_DAY,
  MY_PHONES,
  OWNER_MINUTE,
  OWNER_PHONE,
  PHONE_EXAMPLES,
  PRODUCTS,
  SOON_KEYS,
  ownerDay,
  phoneDay,
  type Product,
} from "@/content/products";
import { COMING } from "@/lib/services";

/**
 * Nobody may be sold work that he cannot use. What can be used stands in
 * content/products.ts. This file renders every public page, found from the
 * folders, together with its menu, footer and metadata, llms.txt and the root
 * layout, and holds them against it. For work that not everybody can order:
 *
 *  - no price in any notation, except its own where we hand it out by invitation;
 *  - no link to a place where one orders or signs up, and no button; only "My phones"
 *    may be named to somebody who has an invitation;
 *  - its name never without its state, in the same sentence, in the heading
 *    above it or as a badge in the same card. "By invitation" may be said once for a whole page:
 *    these pages are short, and their first screen says it.
 *
 * Work that is off, "not open yet" or "planned", has in addition no key, no
 * discount and no command to copy, only "Tell me when". Nothing at all is sold by the gigabyte.
 *
 * Nor may a page claim a protection that nobody has built or measured: whoever
 * wants to write one of these words shows the file that does it (docs/SECURITY.md).
 *
 * Nor may a provider be promised what does not exist yet: a cap on the traffic,
 * blocking a customer, a category or a destination, cash, a day on which we pay,
 * or more for locking tokens up. Whoever names one of these says in the same place
 * that it is planned. Being paid in $GRID is there, on a test network: the sentence
 * says so, and a page that speaks of earning or of a price in GRID says that it
 * has no value.
 *
 * And no page says of what is there that it is still to come.
 *
 * The documentation (docs-site) and the README files of the SDKs are held to the same, by the page and not by the
 * sentence: they are instructions, and name on purpose what the server refuses.
 */

vi.mock("next/font/local", () => ({ default: () => ({ variable: "" }) }));
vi.mock("next/headers", () => ({ cookies: async () => ({ getAll: () => [] }), headers: async () => new Headers() }));
vi.mock("next/navigation", async (original) => ({ ...(await original<object>()), useRouter: () => ({}) }));
vi.stubGlobal("matchMedia", () => ({ matches: false }));
const who = vi.hoisted(() => ({ user: null as { id: string; email: string } | null }));
vi.mock("@/lib/auth", () => ({ auth: async () => (who.user ? { user: who.user } : null) }));
vi.mock("@/lib/solana/provider", () => ({
  SolanaWalletProvider: ({ children }: { children: React.ReactNode }) => children,
}));

// ---------------------------------------------------------------- the words

type Key = keyof typeof PRODUCTS;
const KEYS = Object.keys(PRODUCTS) as Key[];
const product = (k: Key): Product => PRODUCTS[k];
const notOnSale = (k: Key) => product(k).state !== "available";
/** Nobody can use it today: "not open yet" or "planned". */
const isOff = (k: Key) => !("price" in product(k));
const OFF = KEYS.filter(isOff);

/** How the site speaks of each kind of work. */
const WORDS: Record<Key, RegExp> = {
  phones:
    /\b(?:phones?|iPhones?)(?: that you use)? in (?:your|the|a|any) browser\b|\bapp on a phone\b/i,
  // Bandwidth is what owners share: it is an offer to customers only by the gigabyte (PER_GB).
  proxy: /\bprox(?:y|ies)\b|\bSOCKS5|\bHTTP CONNECT\b/i,
  iosBuild:
    /\biOS\b[\s/-]*(?:(?:macOS|apps?)\s+)?(?:builds?|built|CI)\b|\bbuil[dt]\w*\s+(?:\S+\s+){0,3}(?:iOS|iPhone|iPad)\b|\bxcode|\bmac(?:OS)?[\s-]+(?:CI|builds?|minutes?|hours?|time|runners?)\b|\bbuild CI\b/i,
  containers: /\bprograms? (?:runs?|stays?) on (?:somebody|(?:other )?people|them)\b|\bdocker\b|\bcontainers?\b|\bkubernetes\b|\bOCI\b|\bv?CPUs?\b|\bgVisor\b|\bcompute\b/i,
  gpu: /\bAI models?\b|\bspeech (?:in)?to text\b|\bGPUs?\b|\bgraphics (?:card|chip)s?\b|\binference\b|\bfine-tuning\b|\bLLMs?\b|\bNVIDIA\b|\bCUDA\b/i,
};

/** The same words where they are no offer. The last one: the VPN, in a container of the person who uses it. */
const NO_OFFER =
  /distributed compute (?:mesh|(?:and|\+) bandwidth mesh)|shared compute fleet|container-escape|container registry|App Group container|train AI models|Container images cosign|container image refs you run|CPU\/GPU model|\(CPU, GPU,\s+OS\)|in a container once a day/gi;

const STATE =
  /\b(?:planned|coming|we plan|not available|cannot be ordered|missing|not (?:\S+ ){0,5}yet)\b/i;
const ONLY_STATE = /(?:^|[,(]\s?)(?:planned|coming|not (?:available |open )?yet)\)?\.?$/i;
const INVITED = /\bby invitation\b|\binvited\b|\bfor an invitation\b/i;
const ONLY_INVITED = /(?:^|[,(]\s?)by invitation\)?\.?$/i;
const byInvitation = (k: Key) => product(k).state === "by invitation";

const MONEY =
  /[$€£]\s?\d|\d\s?[$€£]|\d\s?(?:USDC?|EUR|GBP|OMR|(?:US )?dollars?|euros?|\$?GRID)\b|\b(?:USDC?|EUR|GBP|OMR)\s?\d|\bcents?\b|¢/i;
const WORK_RATE =
  /(?:\d[.,]\d+\s*(?:[A-Z]+\s*)?|\d\s*)(?:\/|\bper\b|\ban?\b|\beach\b)\s*(?:v?CPU|GPU|core|xcode|container|build|job|hour|hr|h|second|sec|s|minute|min)\b/i;
const CHEAPER = /\bcheaper\b|\bhalf[\s-](?:the[\s-])?price\b/i;
const isPrice = (s: string) =>
  MONEY.test(s) || WORK_RATE.test(s) || CHEAPER.test(s);

const PER_GB =
  /\d[\d.,–-]*\s*(?:[$€£¢]|USD|EUR|dollars?|euros?|cents?|\$?GRID)?\s*(?:\/|\b(?:per|an?|each)\b)\s*(?:GB|TB|gigabyte|terabyte)\b/i;
/** Says of some work that one can have it now. */
const LIVE = /\b(?:is|are|went|goes)\s+(?:now\s+)?live\b|\b(?:live|open|available|ready|running)\s+(?:today|now)\b/i;
const NOT_LIVE = /\b(?:not|cannot|nobody|nothing|no|once|when|until)\b/i;
/** Prices per GB that are not ours: competitors, and what a provider earns. */
const OTHER_PRICE = /Bright Data|Honeygain|Pawns|of bandwidth shared/;

/** What only somebody who sells it says of work that is off. */
const SELLING =
  /\b(?:get|mint|make|create|need|with|one|your)\b[^.]*\b(?:API |proxy )?keys?\b|\bdiscounts?\b|\blist price\b|\bSLAs?\b|\bmetered\b|\binvoices?\b/i;

/** Protections and proofs that no file of this repository gives (read on 26 December 2026). */
const NOT_BUILT =
  /\bcosign|\bSBOM\b|\bTrivy\b|\bSLSA\b|\bmTLS\b|\bSPIFFE\b|\bKyverno\b|\bFalco\b|\bPhotoDNA\b|\bSOC ?2\b|\bISO ?27001\b|\bpen(?:etration)?[\s-]?test|\bred[\s-]team|\bbounty\b|\bPGP\b|\bcryptographic(?:ally)? (?:proof|audit|record|signed|verifi)|\bon-chain audit|\baudit (?:trail|record)s? (?:is|are) (?:on-chain|signed)/i;

const mentions = (text: string) => {
  const offer = text.replace(NO_OFFER, "");
  return KEYS.filter((k) => WORDS[k].test(offer));
};
const sentences = (text: string) => text.split(/(?<=[.!?])\s+/);
/** "We sell A, with B planned" says nothing about the state of A. */
const clauses = (sentence: string) =>
  sentence.split(/;\s+|,\s+(?=(?:with|while|but|and)\b)/);

/** What a provider cannot have or do yet. */
const NOT_YET_FOR_PROVIDERS = [
  /\bcharity\b|\bStripe Connect\b|\b(?:default|daily|current) cap\b/i,
  /\bopted into\b[^.]*\bcategor(?:y|ies)\b/i,
  /^(?!Customers can).*\b(?:block|refuse|revoke)\b[^.]*\b(?:categor(?:y|ies)|customers?(?!-)|destinations?)\b/i,
  // more for locking tokens up
  /\block(?:ed)?[\s-]?ups?\b|\bvest(?:s|ed|ing)?\b|\bmultipliers?\b|\bstak(?:es?|ed|ing|ers?)\b/i,
];
const NOT_YET = /\b(?:cannot|not)\b.*\byet\b/i;

const BEING_PAID = [
  /\b(?:get|getting|be(?<!can be)|being|is|are|was|were|you[’']re|well)[\s-]paid\b/i,
  /\bpays? (?:you|providers?)\b|\bpay(?:s|ing)?[\s-]?outs?\b|\b(?:is|are|remains?) payable\b/i,
  /(?:\bgoes?\b|\bflows?\b|\bsent\b|%)[^.]*\bto providers\b|\bworth \$|\$\d\S* (?:a|per|\/) month in \$GRID/i,
];
const ON_A_TEST_NETWORK = /\btest (?:network|money)\b/i;
/** Real money, or a day on which it comes. */
const MORE_THAN_THAT =
  /[$€£]\s?\d|\b(?:cash|bank|dollars?|euros?|USDC?|EUR|daily|weekly|monthly|every)\b/i;

/** Whoever speaks of earning, or names a number of GRID, says where, and what it is worth. */
const SO_MUCH_GRID = /\d \$?GRID\b/i;
const EARNING = /\bearnings\b|\bearn(?:s|ed|ing)?\b(?! (?:the trust|trust|a per-destination ban))/i;
const NO_VALUE = /\b(?:no|without) value\b|\bnot real money yet\b/i;

/** What was true until builds, buying $GRID and paying the owners were there. */
const OUTDATED = [
  /\bpaying out (?:\S+ ){0,3}not open yet\b/i,
  /\bnothing (?:pays|is paid) out\b/i,
  /\bGRID (?:\S+ ){0,3}cannot be bought\b/i,
];
const STILL_TO_COME = /\bin preparation\b|\bcannot be ordered\b/i;

// ------------------------------------------------------- a page as its reader

const HEADING = "h1,h2,h3,h4,h5,h6,dt";
const INLINE = /^(?:a|b|code|em|i|small|span|strong|sub|sup|button)$/i;

interface Block {
  el: Element;
  text: string;
}

/** The texts of a page: paragraphs, headings, cells, links that stand alone. */
function blocks(el: Element): Block[] {
  const out: Block[] = [];
  for (const name of ["alt", "title", "aria-label", "placeholder"]) {
    const text = el.getAttribute(name);
    if (text) out.push({ el, text });
  }
  const nodes = [...el.childNodes];
  const hasOwnText = nodes.some((n) => n.nodeType === 3 && n.nodeValue!.trim());
  let own = "";
  for (const node of nodes) {
    if (node.nodeType === 3) own += node.nodeValue;
    if (node.nodeType !== 1) continue;
    const child = node as Element;
    if (hasOwnText && INLINE.test(child.tagName)) own += child.textContent;
    else if (!/^(?:script|style)$/i.test(child.tagName)) out.push(...blocks(child));
  }
  const text = own.replace(/\s+/g, " ").trim();
  if (text) out.push({ el, text });
  return out;
}

const textOf = (el: Element) => blocks(el).map((b) => b.text).join(" . ");

/** The card around an element: as far up as there is only one heading. */
function cardOf(el: Element): Element {
  let card = el;
  while (
    card.parentElement &&
    !card.matches("main,nav,header,footer,body") &&
    card.parentElement.querySelectorAll(HEADING).length <= 1
  ) {
    card = card.parentElement;
  }
  return card;
}

/** Whether the state of some work stands in the heading or as a badge around an element. */
function stateIsAround(el: Element, k: Key): boolean {
  const [state, onlyState] = byInvitation(k) ? [INVITED, ONLY_INVITED] : [STATE, ONLY_STATE];
  if (el.matches("thead th")) {
    // A comparison: the state stands in our own row.
    const column = [...el.parentElement!.children].indexOf(el);
    return [...el.closest("table")!.querySelectorAll("tbody tr")].some(
      (row) =>
        /^iogrid$/i.test(row.children[0].textContent!.trim()) &&
        onlyState.test(row.children[column].textContent!.trim()),
    );
  }
  // The five services: "Coming" stands in the same line, as a word of its own.
  if (!byInvitation(k) && [...(el.closest("li")?.querySelectorAll("em") ?? [])].some((e) => textOf(e) === COMING)) return true;
  return blocks(el.closest("tr") ?? cardOf(el)).some(
    (b) =>
      (b.el.closest(HEADING) && state.test(b.text)) ||
      sentences(b.text).some((s) => onlyState.test(s)),
  );
}

// ----------------------------------------------------------------- the rules

interface Finding {
  text: string;
  why: string;
}

/** These speak of the phones from their first line to the last. */
const ABOUT_PHONES = ["/prices", "/help"];
/** Buttons that order nothing: they show something on the page, or leave an address for the day it opens. */
const ORDERS_NOTHING = /^(?:Watch one open|Less|More)\b|\bTell me when$/;

/** `invited`: the page says that it is by invitation. */
function findings(body: Element, route = "", invited = false): Finding[] {
  const out: Finding[] = [];
  const ownPage = KEYS.filter((k) => product(k).page === route || (k === "phones" && ABOUT_PHONES.includes(route)));

  for (const { el, text } of blocks(body)) {
    for (const sentence of sentences(text)) {
      const report = (why: string) => out.push({ text: sentence, why });

      const named = clauses(sentence)
        .flatMap((c) =>
          mentions(c).filter((k) => !(byInvitation(k) ? invited || INVITED.test(c) : STATE.test(c))),
        )
        .filter((k) => notOnSale(k) && !stateIsAround(el, k));
      if (named.length) {
        report(`names ${named.join(" and ")} without the state`);
      }
      const live = clauses(sentence)
        .filter((c) => LIVE.test(c) && !NOT_LIVE.test(c))
        .flatMap(mentions)
        .filter(isOff);
      if (live.length) report(`says that ${live.join(" and ")} is there, which nobody can use`);

      // What a price is for: said in the sentence, else around it.
      const about =
        [sentence, text, textOf(el.closest("tr,li") ?? el), textOf(cardOf(el))]
          .map(mentions)
          .find((m) => m.length) ?? ownPage;
      if (
        isPrice(sentence) &&
        (about.some(notOnSale) || WORK_RATE.test(sentence)) &&
        !isOurPrice(sentence, about)
      ) {
        report(`has a price for ${about.join(" and ") || "work by the hour"}`);
      }
      if (PER_GB.test(sentence) && !OTHER_PRICE.test(sentence)) {
        report("has a price per gigabyte, and nothing is sold by the gigabyte");
      }
      if (about.length === 0 && MONEY.test(sentence) && !hasOnlyOurNumbers(sentence) && !OTHER_PRICE.test(sentence)) {
        report("has a price for something that we do not sell");
      }
      if (about.length > 0 && about.every(isOff) && SELLING.test(sentence)) {
        report(`sells ${about.join(" and ")}, which nobody can use`);
      }
      if (NOT_BUILT.test(sentence)) report("claims what nobody has built or measured");
    }
  }

  for (const el of body.querySelectorAll("a[href],button,form,input[type=submit]")) {
    const text = textOf(el);
    const inMenu = el.closest("nav,header,footer");
    const about =
      ownPage.some(notOnSale) && !inMenu
        ? ownPage
        : ([text, inMenu ? "" : textOf(cardOf(el))].map(mentions).find((m) => m.length) ?? []);
    if (!about.some(notOnSale)) continue;
    const href = el.getAttribute("href");
    if (href === null && ORDERS_NOTHING.test(text)) continue;
    if (href === null) {
      out.push({ text, why: `a <${el.localName}> for ${about.join(" and ")}` });
    } else if (!isHarmless(href, route) && !isMyPhones(href, text, about)) {
      out.push({ text, why: `leads from ${about.join(" and ")} to ${href}` });
    }
  }
  for (const el of body.querySelectorAll("pre")) {
    const about = ownPage.length ? ownPage : mentions(textOf(cardOf(el)));
    if (about.some(isOff)) out.push({ text: textOf(el), why: `a command for ${about.join(" and ")}` });
  }
  return out;
}

/** The headings of the sections around an element. */
function sectionsOf(el: Element): string[] {
  const section = el.closest("section");
  if (!section) return [];
  const heading = section.querySelector("h1,h2")?.textContent ?? "";
  return [heading, ...(section.parentElement ? sectionsOf(section.parentElement) : [])];
}

/** Promises to providers without their state: in the sentence, in a heading above, or at the start of a text beside it. */
function emptyPromises(body: Element): Finding[] {
  return blocks(body).flatMap(({ el, text }) =>
    sentences(text)
      .filter(
        (s) =>
          (NOT_YET_FOR_PROVIDERS.some((r) => r.test(s)) ||
            (BEING_PAID.some((r) => r.test(s)) &&
              (!ON_A_TEST_NETWORK.test(s) || MORE_THAN_THAT.test(s)))) &&
          !STATE.test(s) &&
          !NOT_YET.test(s),
      )
      .filter(
        () =>
          !sectionsOf(el).some((h) => STATE.test(h)) &&
          !blocks(cardOf(el)).some((b) => /^(?:planned|not available yet)\b/i.test(b.text)),
      )
      .map((s) => ({ text: s, why: "promises a provider what does not exist yet" })),
  );
}

/** A page that speaks of earning or of a price in GRID without saying that GRID has no value today. */
function silentAboutGrid(bodies: Element[]): Finding[] {
  const page = bodies.map(textOf).join(" ");
  const said = EARNING.exec(page) ?? SO_MUCH_GRID.exec(page);
  return said && !(ON_A_TEST_NETWORK.test(page) && NO_VALUE.test(page))
    ? [{ text: said[0], why: "does not say that $GRID is on a test network, without value" }]
    : [];
}

/** Sentences that say of what is there that it is still to come. */
function outdated(body: Element): Finding[] {
  return blocks(body)
    .flatMap(({ text }) => sentences(text))
    .filter(
      (s) =>
        OUTDATED.some((r) => r.test(s)) ||
        (STILL_TO_COME.test(s) && mentions(s).some(byInvitation)),
    )
    .map((s) => ({ text: s, why: "says of what is there that it is still to come" }));
}

/** The price of work by invitation, what the owner gets of it, or what a customer pays for the $GRID. */
function isOurPrice(sentence: string, about: Key[]): boolean {
  if (about.length === 0 || !about.every(byInvitation)) return false;
  // Whole, or each of its parts on a line of its own.
  const prices = about.map(product).flatMap((p) => ("price" in p ? [p.price, ...p.price.split("; ")] : []));
  const owners = [OWNER_PHONE, `${OWNER_MINUTE} for each minute`, `${OWNER_MINUTE} a minute`];
  const rest = [...prices, KEEPING_PRICE, PHONE_EXAMPLES, ...owners, `costs you ${LINK_PRICE}`, `1 GRID costs ${GRID_PRICE}`].reduce(
    (left, ours) => left.replace(ours, ""),
    sentence,
  );
  return (rest !== sentence && !isPrice(rest)) || hasOnlyOurNumbers(sentence);
}

/** Every number of money that a page may name, whatever words stand around it: in GRID, in dollars, in cents. */
const OUR_NUMBERS = new Set([
  phoneDay(2) - phoneDay(1), // a minute, and below what it is after the first 20
  Number((phoneDay(30) - phoneDay(29)).toFixed(4)),
  4, // cents a minute
  0.1, // what a phone keeps, a day
  GRID_DOLLARS,
  VPN.gbPrice,
  VPN.start,
  ...[60, 24 * 60].flatMap((minutes) => [phoneDay(minutes), ownerDay(minutes)]),
  Math.round(phoneDay(60) * 30), // a month
  Math.round(phoneDay(60) * 30 * GRID_DOLLARS),
  0.425, // a minute of a build for the owner
  0.43, // the same, rounded
]);
const MONEY_NUMBER =
  /[$€£]\s?(\d[\d.,]*)|(\d[\d.,]*)\s*(?:[$€£]|(?:USDC?|EUR|GBP|OMR|(?:US )?dollars?|euros?|cents?|\$?GRID)\b)|(\d[\d.,]*)\s+(?:an?|per|(?:for )?each)\s+(?:started )?(?:minute|hour|day|month)\b/gi;
function hasOnlyOurNumbers(sentence: string): boolean {
  if (CHEAPER.test(sentence)) return false;
  const numbers = [...sentence.replace(/\b1 GRID (?:stands for|costs)\b/, "").matchAll(MONEY_NUMBER)].map((m) =>
    Number((m[1] ?? m[2] ?? m[3]).replace(/[.,]+$/, "")),
  );
  return numbers.length > 0 && numbers.every((n) => OUR_NUMBERS.has(n));
}

/** What a page of the documentation or a README may not say: a promise of the old plans, or work that is off without its state. */
const OLD_PLANS =
  /[$€£]\s?\d|\bStripe\b|\bSLAs?\b|\bSLOs?\b|\bsandbox\b|\bcredit cards?\b|\bfree credits?\b|\bdiscounts?\b|\b(?:sk|pk)_live_|\bdashboard\.iogrid\.org\b/i;
function unusable(text: string): Finding[] {
  const out = text
    .split("\n")
    .filter((line) => OLD_PLANS.test(line) || PER_GB.test(line) || NOT_BUILT.test(line))
    .map((line) => ({ text: line, why: "sells or claims what is not there" }));
  const off = mentions(text).filter(isOff);
  if (off.length && !/\bnot open yet\b|\brefused today\b/i.test(text)) {
    out.push({ text: off.join(" and "), why: "is not open yet, and the page does not say so" });
  }
  return out;
}

// --------------------------------------------------------- where links may go

const under = (route: string, areas: string[]) =>
  areas.some((a) => route === a || route.startsWith(`${a}/`));

/** Adding a machine is no order; everything else behind the sign-in is one. */
const PROVIDER_AREAS = ["/macs", "/provider", "/onboard"];
const ORDER_AREAS = [
  "/vpn/upgrade",
  "/customer",
  ...([robots().rules].flat()[0].disallow as string[]).filter(
    (area) => !PROVIDER_AREAS.includes(area),
  ),
];

/** Links next to work that is not on sale lead to public pages, to GitHub or to us. */
function isHarmless(href: string, route: string): boolean {
  const url = new URL(href, `https://iogrid.org${route}`);
  if (url.hostname === "github.com" || href === ASK_FOR_INVITATION || href === "mailto:security@iogrid.org") return true;
  if (url.origin !== "https://iogrid.org") return false;
  const target = url.pathname.replace(/(.)\/$/, "$1");
  return (
    under(target, PROVIDER_AREAS) ||
    (PUBLIC.some((p) => p.route === target) && !under(target, ORDER_AREAS))
  );
}

/** The way of somebody who has an invitation to his phones: the link says for whom it is. */
const isMyPhones = (href: string, text: string, about: Key[]) =>
  href.split("?")[0] === MY_PHONES && /\binvitation\b/i.test(text) && about.every((k) => !isOff(k));

// ------------------------------------------------- what is there, from the folders

const SRC = path.resolve(__dirname, "..");
const APP = path.join(SRC, "app");

/** An area behind the sign-in is a folder whose layout has the frame of whoever is signed in. */
function isBehindSignIn(dir: string): boolean {
  for (let d = dir; d !== APP; d = path.dirname(d)) {
    const layout = path.join(d, "layout.tsx");
    if (fs.existsSync(layout) && /<Frame\b/.test(fs.readFileSync(layout, "utf8"))) {
      return true;
    }
  }
  return false;
}

const files = (root: string, name: RegExp) =>
  (fs.readdirSync(root, { recursive: true }) as string[])
    .filter((f) => name.test(f))
    .sort()
    .map((f) => ({ name: f, file: path.join(root, f) }));

const PAGES = files(APP, /(?:^|\/)page\.[jt]sx?$/)
  .map(({ name, file }) => ({
    file,
    route: `/${name}`.replace(/\/\([^)]*\)/g, "").replace(/\/page\.\w+$/, "") || "/",
  }))
  // One file, and a page for each thing that is not open yet.
  .flatMap((page) => (page.route === "/soon/[what]" ? SOON_KEYS.map((k) => ({ ...page, route: `/soon/${k}` })) : [page]));
const PUBLIC = PAGES.filter(({ file }) => !isBehindSignIn(path.dirname(file)));
/** What a provider sees after signing in, before the numbers arrive. */
const SIGNED_IN = PAGES.filter(
  (p) => !PUBLIC.includes(p) && /^\/(?:macs|balance\/|you)\b/.test(p.route),
);

const parse = (html: string) =>
  new DOMParser().parseFromString(html, "text/html").body;

/** Every string in metadata or structured data, each as a page of its own. */
function strings(value: unknown): Element[] {
  if (typeof value === "string") {
    const body = parse("<p></p>");
    body.firstElementChild!.textContent = value;
    return [body];
  }
  return value && typeof value === "object" && !(value instanceof URL)
    ? Object.values(value).flatMap(strings)
    : [];
}

/** Markdown, one line at a time, with its links. */
const markdown = (text: string) =>
  text.split("\n").map((line) =>
    parse(`<p>${line.replace(/\[([^\]]*)\]\(([^)]*)\)/g, '<a href="$2">$1</a>')}</p>`),
  );

async function render(file: string, route: string): Promise<Element[]> {
  who.user = isBehindSignIn(path.dirname(file)) ? { id: "11111111-1111-4111-8111-111111111111", email: "person@example.com" } : null;
  const mod = await import(file);
  const params = Object.fromEntries(
    [...route.matchAll(/\[(\w+)\]/g)].map((m) => [m[1], "x"]),
  );
  if (route.startsWith("/soon/")) params.what = route.slice("/soon/".length);
  const props = { params: Promise.resolve(params), searchParams: Promise.resolve({}) };
  const Page = mod.default;
  let html = "";
  try {
    const page = Page.constructor.name === "AsyncFunction" ? await Page(props) : <Page {...props} />;
    html = renderToStaticMarkup(who.user ? <WalletProvider>{page}</WalletProvider> : page);
  } catch (e) {
    const digest = String((e as { digest?: string }).digest);
    // It says that there is no such page: then we read that, unless it is what Next.js says.
    if (digest === "NEXT_HTTP_ERROR_FALLBACK;404") {
      const ours = path.join(path.dirname(file), "not-found.tsx");
      return fs.existsSync(ours) ? render(ours, route) : [];
    }
    // It sends a visitor who is not signed in elsewhere: nothing to read.
    if (!digest.startsWith("NEXT_REDIRECT")) throw e;
  }
  return [parse(html), ...strings(mod.metadata ?? (await mod.generateMetadata?.(props)))];
}

function expectHonest(where: string, bodies: Element[]) {
  // The privacy policy names all that we may store, also for what is planned.
  const promises =
    where === "/privacy" ? [] : [...bodies.flatMap(emptyPromises), ...silentAboutGrid(bodies)];
  const invited = bodies.some((b) => INVITED.test(textOf(b)));
  expect(
    [...bodies.flatMap((b) => findings(b, where, invited)), ...promises, ...bodies.flatMap(outdated)],
    where,
  ).toEqual([]);
}

// ----------------------------------------------------------------- the tests

describe("work that cannot be ordered is not sold", () => {
  // Also with the sentences that wait for the next program, see programHasSwitches(), and with the VPN for every device.
  it.each(PUBLIC)("on $route", async ({ file, route }) => {
    for (const switches of ["", "true"]) {
      vi.stubEnv("IOGRID_PROGRAM_HAS_SWITCHES", switches);
      vi.stubEnv("IOGRID_PRIVATE_BETA", switches); // closed and open
      vi.stubEnv("IOGRID_MAC_VPN_DOWNLOAD_URL", switches && "https://releases.iogrid.org/latest/iogrid-vpn.pkg");
      vi.stubEnv("IOGRID_ANDROID_VPN_DOWNLOAD_URL", switches && "https://releases.iogrid.org/latest/iogrid-vpn.apk");
      vi.stubEnv("IOGRID_WINDOWS_VPN_DOWNLOAD_URL", switches && "https://releases.iogrid.org/latest/iogrid-vpn-windows-x64.msi");
      vi.stubEnv("IOGRID_LINUX_VPN_HAS_SIGN", switches);
      expectHonest(route, await render(file, route));
    }
    vi.unstubAllEnvs();
  }, 60_000);

  it("in the root layout: description, preview text, structured data", async () => {
    const { default: Layout, generateMetadata } = await import("@/app/layout");
    const html = renderToStaticMarkup(await Layout({ children: null }));
    const data = [...html.matchAll(/<script type="application\/ld\+json">(.*?)<\/script>/g)];
    expect(data).not.toHaveLength(0);
    expectHonest("layout", [
      ...strings(generateMetadata()),
      ...data.flatMap((m) => strings(JSON.parse(m[1]))),
    ]);
  }, 60_000);

  it.each(files(APP, /\.(?:txt|md)\/route\.ts$/))("in $name", async ({ name, file }) => {
    const text = await (await import(file)).GET().text();
    expectHonest(`/${path.dirname(name)}`, markdown(text));
  });

  it.each(files(path.resolve(SRC, "../public"), /\.(?:txt|md|html)$/))("in $name", ({ name, file }) => {
    expectHonest(`/${name}`, markdown(fs.readFileSync(file, "utf8")));
  });

  it.each([...PUBLIC, ...SIGNED_IN])("and $route never names the low price of a phone without that of a link", async ({ file, route }) => {
    const all = await render(file, route);
    for (const { textContent: text } of all) {
      if (/\b0\.0(?:1|085) GRID/.test(text ?? "")) expect(text).toMatch(/when others open it by a link, always 0\.(?:5|425) GRID a minute/i);
    }
    const page = all.map((body) => body.textContent).join(" ");
    if (/\b0\.01\b/.test(page)) expect(page).toMatch(/when (?:others open|you show)[^.]*?(?:always|each minute brings) 0\.(?:5|425|43)\b/i);
  }, 60_000);

  it("and the price page says which minutes one pays, what a day is, the most that it costs, and what a paused phone costs", async () => {
    const { file, route } = PUBLIC.find((page) => page.route === "/prices")!;
    const [body] = await render(file, route);
    for (const part of [
      "0.5 GRID for each of the first 20 minutes of its day, then 0.01.",
      "Its start costs nothing. You pay from the minute it is there until you press Pause.",
      "Its day lasts 24 hours, from the first minute that you pay.",
      `Never more than ${MAX_DAY} GRID a day.`,
      "What it keeps costs 0.1 GRID a day for each GB, open or paused.",
      "When your GRID are used up, it is kept at least 30 days for nothing.",
      "When you show your app to othersAlways 0.5 GRID for each minute they use.",
    ]) {
      expect(body.textContent).toContain(part);
    }
  }, 60_000);

  it("nor promised to a provider in the README, which has our prices and states", () => {
    const readme = fs.readFileSync(path.resolve(SRC, "../../README.md"), "utf8");
    const lines = markdown(readme);
    for (const k of KEYS) {
      const p = product(k);
      const row = readme.split("\n").find((l) => l.startsWith(`| **${p.name}** |`));
      expect(row, p.name).toMatch(
        "price" in p ? `| ${p.state}, ${p.price} |` : new RegExp(`${p.state} \\|$`),
      );
    }
    expect([
      ...lines.flatMap(emptyPromises),
      ...silentAboutGrid(lines),
      ...lines.flatMap(outdated),
    ]).toEqual([]);
  });

  it.each(["README.md", "docs/SECURITY.md"])("nor a protection claimed in %s that is not there", (name) => {
    const text = fs.readFileSync(path.resolve(SRC, "../..", name), "utf8");
    expect(text.split("\n").filter((line) => NOT_BUILT.test(line))).toEqual([]);
  });

  it.each(SOON_KEYS)("and the page of %s says that nobody can use it, and offers one mail on the day it opens", async (key) => {
    const { file, route } = PUBLIC.find((page) => page.route === `/soon/${key}`)!;
    const [body] = await render(file, route);
    const main = body.querySelector("main")!;
    expect(main.querySelector("h1")!.textContent).toMatch(/ not open yet\.$/);
    expect([...main.querySelectorAll("button")].map((b) => b.textContent)).toEqual(["Tell me when"]);
    // The VPN is there for some devices: only these links lead away.
    expect([...main.querySelectorAll("a,pre")].map((a) => a.getAttribute("href"))).toEqual(key === "vpn" ? ["/vpn?on=linux#linux"] : []);
    expect(main.textContent).not.toMatch(/\d/); // no price and no day
  }, 60_000);

  it("and each kind of work that is off has such a page", () => {
    expect(OFF.map((k) => product(k).page)).toEqual(["/soon/home", "/soon/box", "/soon/gpu"]);
  });

  it.each(SIGNED_IN)("nor promised to a provider on $route", async ({ file, route }) => {
    expect((await render(file, route)).flatMap(emptyPromises), route).toEqual([]);
  }, 60_000);

  const ROOT = path.resolve(SRC, "../..");
  const read = (name: string) => fs.readFileSync(path.join(ROOT, name), "utf8");
  const LANGUAGES = ["typescript", "python", "go", "java"];
  const DOCS = files(path.join(ROOT, "docs-site/src/content/docs"), /\.mdx?$/).map(
    ({ name }) => `docs-site/src/content/docs/${name}`,
  );
  const READMES = ["sdks/README.md", ...LANGUAGES.map((l) => `sdks/${l}/README.md`)];

  it.each([...DOCS, ...READMES])("nor in %s", (name) => {
    expect(unusable(read(name))).toEqual([]);
  });

  it.each(LANGUAGES.flatMap((l) => [`sdks/${l}/README.md`, `docs-site/src/content/docs/sdks/${l}.mdx`]))(
    "and the first example in %s is the call that works today",
    (name) => {
      const examples = [...read(name).matchAll(/^```(?:ts|python|go|java)\n([\s\S]*?)^```/gm)].map((m) => m[1]);
      expect(examples[0]).toMatch(/\brequest_?mobile_?session\b/i);
      expect(examples.join("\n")).not.toMatch(/create_?workload|\b(?:BANDWIDTH|DOCKER|GPU)\b/i);
    },
  );

  it("and the documentation has our prices", () => {
    const prices = read("docs-site/src/content/docs/billing/plans.mdx");
    expect(prices).toContain(PRODUCTS.iosBuild.price);
    expect(prices).toContain(PRODUCTS.phones.price.split("; ")[0]);
    expect(prices).toContain(`${GRID_DOLLARS} US dollars`);
  });

  it("finds the pages", () => {
    expect(DOCS.length).toBeGreaterThan(20);
    expect(SIGNED_IN.map((p) => p.route)).toEqual(
      expect.arrayContaining(["/macs", "/balance/earned", "/you"]),
    );
    expect(PUBLIC.map((p) => p.route)).toEqual(
      expect.arrayContaining(["/", ...KEYS.map((k) => product(k).page)]),
    );
  });
});

describe("the rules themselves", () => {
  const found = (html: string, route?: string) => findings(parse(html), route);

  it.each([
    "<p>Docker compute</p>",
    "<p>Buy iOS builds, with containers and GPU jobs planned.</p>",
    "<p>Containers run today; GPU jobs are planned.</p>",
    "<p>Containers cost $0.018.</p>",
    "<p>Containers (planned) at 0.018 USD.</p>",
    "<p>Containers (planned) at USD 0.018.</p>",
    "<p>Containers (planned): 2 cents.</p>",
    "<p>Our machines for 0.018 per vCPU-hour.</p>",
    "<p>Your job for 0.02 a minute.</p>",
    "<p>Your job for 0.02 credits per hour.</p>",
    "<p>Containers (planned) at 0,018 €.</p>",
    "<p>We build your iPhone app.</p>",
    "<h3>GPU jobs (planned)</h3><p>$0.20</p>",
    "<table><tr><td>Containers</td><td>Planned</td></tr><tr><td>GPU</td></tr></table>",
    "<h3>Containers (planned)</h3><a href='/customer/workloads'>Start</a>",
    "<h3>Containers (planned)</h3><a href='https://iogrid.org/account'>Start</a>",
    "<h3>Containers (planned)</h3><a href='https://buy.stripe.com/x'>Start</a>",
    "<h3>Containers (planned)</h3><button>Start</button>",
    "<a href='/customer'>iOS builds (by invitation)</a>",
    "<h3>iOS builds (by invitation)</h3><button>Start</button>",
    "<p>iOS builds cost 0.5 GRID per started minute.</p>",
    "<p>iOS builds (planned) cost 0.5 GRID per started minute.</p>",
    "<p>iOS builds, by invitation, cost 0.4 GRID per started minute.</p>",
    "<p>0.4 GRID for each minute of an iOS build, by invitation.</p>",
    "<p>iOS builds, by invitation, cost 0.5 GRID per started minute, or $0.04.</p>",
    "<table><tr><td>iOS builds</td><td>Planned</td></tr></table>",
    "<h3>Containers</h3><p>By invitation</p>",
    "<ul><li><div>Runs an AI model on a graphics card</div></li><li><div>AI models <em>Coming</em></div></li></ul>",
    "<ul><li><div>Runs an AI model on a graphics card, 2 dollars an hour</div><div>AI models <em>Coming</em></div></li></ul>",
    "<p>Half the price of any other Mac CI, by invitation.</p>",
    "<p>A phone in your browser, by invitation: 0.3 GRID a minute.</p>",
    "<p>A phone in your browser, by invitation: 0.5 GRID a minute, 9 dollars a month.</p>",
    "<p>Your app on a phone in your browser.</p>",
    "<h3>Phones in the browser (by invitation)</h3><a href='/customer/phones'>Start</a>",
    "<h3>Phones in the browser (by invitation)</h3><p>0.4 GRID per started minute</p>",
    // The proxy as it was sold until 26 December, while nobody could use it.
    "<h3>Residential proxy</h3><p>$0.40 per GB</p><a href='/customer'>Get an API key</a>",
    "<h3>Residential proxy</h3><p>SOCKS5 and HTTP CONNECT.</p>",
    "<h3>Residential proxy, by invitation</h3><p>SOCKS5 and HTTP CONNECT.</p>",
    "<p>Buying services? Start with the proxy.</p>",
    "<p>The proxy is not open yet and costs $0.40 per GB.</p>",
    "<p>Traffic by the byte: $0.40 per GB.</p>",
    "<p>Traffic for 30 cents per GB.</p>",
    "<p>30 cents per GB</p>",
    "<p>$300 per TB</p>",
    // The state of yesterday, and what is said to be there today.
    "<p>Containers and GPU jobs, planned since May, are live today.</p>",
    "<h3>AI models (not open yet)</h3><p>They are planned, and the AI models are open now.</p>",
    // A price for what we do not sell.
    "<p>Virtual machines, $9 a month</p>",
    "<p>AI models, $0.10 per million tokens</p>",
    "<p>TestFlight builds, $3 each</p>",
    "<p>$5 free credit</p>",
    "<h3>Residential proxy (not open yet)</h3><p>Get a key today.</p>",
    "<h3>Residential proxy (not open yet)</h3><p>10% discount from $500 a month.</p>",
    "<h3>Residential proxy (not open yet)</h3><a href='/phones'>I have an invitation</a>",
    "<h3>Residential proxy (not open yet)</h3><pre>curl -x proxy.example:443</pre>",
    // Protections that nobody has built.
    "<p>Every image is cosign-signed at push time.</p>",
    "<p>mTLS between every service.</p>",
    "<p>The audit log is cryptographically signed.</p>",
    "<p>Bounty: $500 to $25k.</p>",
  ])("find %s", (html) => {
    expect(found(html)).not.toEqual([]);
  });

  it.each([
    "Workloads from $0.40",
    "Pay by credit card or by Stripe Connect",
    "The proxy costs 2 GRID per GB, and is not open yet",
    "Create a sandbox key: sk_live_123",
    "Every container is cosign-signed. It is not open yet.",
    "# Docker compute\nSend your container.",
  ])("find %s in the documentation", (text) => {
    expect(unusable(text)).not.toEqual([]);
  });

  it.each([
    "A build costs 0.5 GRID per started minute. 2 GB a month are free.",
    "Workloads of the type `DOCKER` are refused today.",
    "Residential proxy: not open yet.",
  ])("leave %s in the documentation alone", (text) => {
    expect(unusable(text)).toEqual([]);
  });

  it("find an order link anywhere on the page of work that is not on sale", () => {
    const html = "<main><p><a href='/customer'>Start</a></p></main>";
    for (const k of KEYS) expect(found(html, product(k).page), k).not.toEqual([]);
    expect(found(html, "/terms")).toEqual([]);
  });

  it.each([
    "<h3>Residential proxy</h3><p>Not open yet</p><a href='/soon/home'>Residential proxy: our plan</a>",
    "<p>A residential proxy is built and not open yet.</p>",
    "<p>Owners share their bandwidth.</p>",
    `<h3>Phones in the browser (by invitation)</h3><p>${PRODUCTS.phones.price}.</p>`,
    `<p>By invitation, a phone in the browser costs ${PRODUCTS.phones.price}.</p>`,
    "<p>An iOS build, by invitation, costs 0.5 GRID per started minute.</p>",
    "<h3>Phones in the browser (by invitation)</h3><a href='/phones'>I have an invitation</a>",
    "<h3>iOS builds</h3><p>By invitation</p><p>0.5 GRID per started minute</p>",
    "<h3>iOS builds, by invitation</h3><p>1 GRID costs 0.08 US dollars.</p>",
    "<p>0.425 GRID for each minute of an iOS build, by invitation.</p>",
    "<h3>What we plan</h3><p>A container runs on an idle PC.</p>",
    "<h3>Containers</h3><p>Planned</p><a href='/soon/box'>Containers: our plan</a>",
    "<ul><li><div>Runs an AI model on a graphics card</div><div>AI models <em>Coming</em></div></li></ul>",
    "<p>Bright Data asks for $5–20/GB.</p>",
    "<p>Containers are planned, and nobody can order them today.</p>",
    "<p>Containers are not open yet and not live today.</p>",
    "<p>1 GRID stands for 0.08 US dollars.</p>",
    "<p>No more than 10 requests/second.</p>",
  ])("leave %s alone", (html) => {
    expect(found(html)).toEqual([]);
  });

  it.each([
    "<p>Default cap: 50 GB / month / device.</p>",
    "<p>Choose: USD via Stripe Connect or $GRID.</p>",
    "<p>You can block any destination / category / customer at any time.</p>",
    "<p>Providers can revoke consent for any category at any time.</p>",
    "<p>Your work goes only to providers who have opted into its category.</p>",
    "<dl><dt>Containers</dt><dd>They are planned. You block any customer.</dd></dl>",
    "<p>You are paid in $GRID.</p>",
    "<p>See what your hardware does. Get paid in $GRID.</p>",
    "<p>Providers are paid every Monday.</p>",
    "<p>On our test network you are paid every Monday.</p>",
    "<p>On our test network you are paid in cash.</p>",
    "<p>iogrid pays you for your bandwidth.</p>",
    "<p>Payouts are processed weekly.</p>",
    "<p>Your earnings remain payable.</p>",
    "<p>98% of the revenue goes to providers.</p>",
    "<p>30 GB: roughly $9 / month in $GRID.</p>",
    "<p>With an optional 2× lockup multiplier.</p>",
    "<p>Providers staking $GRID get more work.</p>",
    "<section><h2>How it works</h2><h3>Lock-up</h3><p>Tokens vest over 90 days.</p></section>",
  ])("find the promise in %s", (html) => {
    expect(emptyPromises(parse(html))).not.toEqual([]);
  });

  it.each([
    "<p>Cash and a donation to a charity are planned.</p>",
    "<p>You cannot block a category or a customer yet.</p>",
    "<div><h3>Charity</h3><p>Not available yet: a donation of your earnings.</p></div>",
    "<p>You are paid in $GRID on a test network, without value.</p>",
    "<section><h2>What we plan</h2><div><h3>Step 2</h3><p>98% goes to providers.</p></div></section>",
    "<p>Customers who pay in $GRID get a 20% discount.</p>",
    "<p>The Plus plan can be paid in $GRID.</p>",
    "<p>We route your workloads to providers.</p>",
  ])("leave the honest %s alone", (html) => {
    expect(emptyPromises(parse(html))).toEqual([]);
  });

  it.each([
    "<p>It shares bandwidth and earns $GRID.</p>",
    "<p>A build costs 0.5 GRID per started minute.</p>",
  ])("find %s without the test network and its value", (earn) => {
    expect(silentAboutGrid([parse(earn)])).not.toEqual([]);
    expect(silentAboutGrid([parse(`${earn}<p>It is on a test network.</p>`)])).not.toEqual([]);
    expect(
      silentAboutGrid([parse(`${earn}<p>It is on a test network and has no value.</p>`)]),
    ).toEqual([]);
  });

  it("leave a page alone that speaks of trust only", () => {
    expect(silentAboutGrid([parse("<p>How we earn the trust.</p>")])).toEqual([]);
  });

  it.each([
    "<p>Paying out is not open yet.</p>",
    "<p>Paying out $GRID is not open yet.</p>",
    "<p>Nothing pays out today.</p>",
    "<p>$GRID cannot be bought.</p>",
    "<p>iOS builds are in preparation.</p>",
    "<p>iPhone builds cannot be ordered yet: we build your iPhone app later.</p>",
  ])("find the outdated %s", (html) => {
    expect(outdated(parse(html))).not.toEqual([]);
  });

  it.each([
    "<p>Containers cannot be ordered yet.</p>",
    "<p>Shared bandwidth is recorded and not paid out yet.</p>",
  ])("leave %s, which still holds, alone", (html) => {
    expect(outdated(parse(html))).toEqual([]);
  });
});
