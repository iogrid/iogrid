import fs from "node:fs";
import path from "node:path";
import type * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it, vi } from "vitest";
import robots from "@/app/robots";
import { PRODUCTS, type Product } from "@/content/products";

/**
 * Nobody may be sold work that cannot be ordered. What can be ordered stands in
 * content/products.ts. This file renders every public page, found from the
 * folders, together with its menu, footer and metadata, llms.txt and the root
 * layout, and holds them against it. For work that is not available:
 *
 *  - no price in any notation, except the planned price, called planned;
 *  - no link to a place where one orders or signs up, and no button;
 *  - its name never without its state, in the same sentence, in the heading
 *    above it or as a badge in the same card.
 *
 * And the proxy has one price everywhere.
 *
 * Nor may a provider be promised what does not exist yet: a cap on the traffic,
 * blocking a customer, a category or a destination, being paid in any form or at
 * any time, or more for locking tokens up. Whoever names one of these says in the
 * same place that it is planned. And a page that speaks of earning says that
 * paying out is not open yet.
 */

vi.mock("next/font/local", () => ({ default: () => ({ variable: "" }) }));
vi.mock("next/headers", () => ({ headers: async () => new Headers() }));
vi.stubGlobal("matchMedia", () => ({ matches: false }));
vi.mock("@/lib/auth", () => ({ auth: async () => null }));
vi.mock("@/lib/solana/provider", () => ({
  SolanaWalletProvider: ({ children }: { children: React.ReactNode }) => children,
}));

// ---------------------------------------------------------------- the words

type Key = keyof typeof PRODUCTS;
const KEYS = Object.keys(PRODUCTS) as Key[];
const product = (k: Key): Product => PRODUCTS[k];
const notOnSale = (k: Key) => product(k).state !== "available";

/** How the site speaks of each kind of work. */
const WORDS: Record<Key, RegExp> = {
  proxy: /\bprox(?:y|ies)\b|\bbandwidth\b|\bSOCKS5/i,
  iosBuild:
    /\biOS\b[\s/-]*(?:(?:macOS|apps?)\s+)?(?:builds?|built|CI)\b|\bbuil[dt]\w*\s+(?:\S+\s+){0,3}(?:iOS|iPhone|iPad)\b|\bxcode|\bmac(?:OS)?[\s-]+(?:CI|builds?|minutes?|hours?|time|runners?)\b|\bbuild CI\b/i,
  containers: /\bdocker\b|\bcontainers?\b|\bkubernetes\b|\bOCI\b|\bv?CPUs?\b|\bgVisor\b|\bcompute\b/i,
  gpu: /\bGPUs?\b|\bgraphics cards?\b|\binference\b|\bfine-tuning\b|\bLLMs?\b|\bNVIDIA\b|\bCUDA\b/i,
};

/** The same words where they are no offer. */
const NO_OFFER =
  /distributed compute (?:mesh|(?:and|\+) bandwidth mesh)|shared compute fleet|container-escape|container registry|App Group container|Container images cosign|container image refs you run|CPU\/GPU model|\(CPU, GPU,\s+OS\)/gi;

const STATE =
  /\b(?:planned|we plan|in preparation|not available|cannot be ordered|missing|not (?:\S+ ){0,5}yet)\b/i;
const ONLY_STATE = /^(?:planned|in preparation|not (?:available )?yet)\.?$/i;

const MONEY =
  /[$€£]\s?\d|\d\s?[$€£]|\d\s?(?:USDC?|EUR|GBP|OMR|dollars?|euros?|\$?GRID)\b|\b(?:USDC?|EUR|GBP|OMR)\s?\d|\bcents?\b|¢/i;
const WORK_RATE =
  /(?:\d[.,]\d+\s*(?:[A-Z]+\s*)?|\d\s*)(?:\/|\bper\b|\ban?\b|\beach\b)\s*(?:v?CPU|GPU|core|xcode|container|build|job|hour|hr|h|second|sec|s|minute|min)\b/i;
const CHEAPER = /\bcheaper\b|\bhalf[\s-](?:the[\s-])?price\b/i;
const isPrice = (s: string) =>
  MONEY.test(s) || WORK_RATE.test(s) || CHEAPER.test(s);

const PER_GB = /[$€£]?\d[\d.,–-]*\s*(?:USD\s*)?(?:\/|per)\s*(?:GB|gigabyte)\b/i;
/** Prices per GB that are not ours: competitors, and what a provider earns. */
const OTHER_PRICE = /Bright Data|Honeygain|Pawns|of bandwidth shared/;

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
  // being paid
  /\b(?:get|getting|be(?<!can be)|being|is|are|was|were|you[’']re|well)[\s-]paid\b/i,
  /\bpays? (?:you|providers?)\b|\bpay(?:s|ing)?[\s-]?outs?\b|\b(?:is|are|remains?) payable\b/i,
  /(?:\bgoes?\b|\bflows?\b|\bsent\b|%)[^.]*\bto providers\b|\bworth \$|\$\d\S* (?:a|per|\/) month in \$GRID/i,
  // more for locking tokens up
  /\block(?:ed)?[\s-]?ups?\b|\bvest(?:s|ed|ing)?\b|\bmultipliers?\b|\bstak(?:es?|ed|ing|ers?)\b/i,
];
const NOT_YET = /\b(?:cannot|not)\b.*\byet\b/i;

/** Earning is recorded today. Whoever speaks of it says so. */
const EARNING = /\bearnings\b|\bearn(?:s|ed|ing)?\b(?! (?:the trust|trust|a per-destination ban))/i;
const NOT_PAID_OUT = /\bpaying out (?:\S+ ){0,3}not open yet\b/i;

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

/** Whether the state stands in the heading or as a badge around an element. */
function stateIsAround(el: Element): boolean {
  if (el.matches("thead th")) {
    // A comparison: the state stands in our own row.
    const column = [...el.parentElement!.children].indexOf(el);
    return [...el.closest("table")!.querySelectorAll("tbody tr")].some(
      (row) =>
        /^iogrid$/i.test(row.children[0].textContent!.trim()) &&
        ONLY_STATE.test(row.children[column].textContent!.trim()),
    );
  }
  return blocks(el.closest("tr") ?? cardOf(el)).some(
    (b) =>
      (b.el.matches(HEADING) && STATE.test(b.text)) ||
      sentences(b.text).some((s) => ONLY_STATE.test(s)),
  );
}

// ----------------------------------------------------------------- the rules

interface Finding {
  text: string;
  why: string;
}

function findings(body: Element, route = ""): Finding[] {
  const out: Finding[] = [];
  const ownPage = KEYS.filter((k) => product(k).page === route);

  for (const { el, text } of blocks(body)) {
    for (const sentence of sentences(text)) {
      const report = (why: string) => out.push({ text: sentence, why });

      const named = clauses(sentence)
        .filter((c) => !STATE.test(c))
        .flatMap(mentions)
        .filter(notOnSale);
      if (named.length && !stateIsAround(el)) {
        report(`names ${named.join(" and ")} without the state`);
      }

      // What a price is for: said in the sentence, else around it.
      const about =
        [sentence, text, textOf(el.closest("tr,li") ?? el), textOf(cardOf(el))]
          .map(mentions)
          .find((m) => m.length) ?? ownPage;
      if (
        isPrice(sentence) &&
        (about.some(notOnSale) || WORK_RATE.test(sentence)) &&
        !isPlannedPrice(sentence, about)
      ) {
        report(`has a price for ${about.join(" and ") || "work by the hour"}`);
      }
      if (
        PER_GB.test(sentence.replace(PRODUCTS.proxy.price, "")) &&
        !OTHER_PRICE.test(sentence)
      ) {
        report(`the price of the proxy is ${PRODUCTS.proxy.price}`);
      }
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
    if (href === null) {
      out.push({ text, why: `a <${el.localName}> for ${about.join(" and ")}` });
    } else if (!isHarmless(href, route)) {
      out.push({ text, why: `leads from ${about.join(" and ")} to ${href}` });
    }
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
          NOT_YET_FOR_PROVIDERS.some((r) => r.test(s)) && !STATE.test(s) && !NOT_YET.test(s),
      )
      .filter(
        () =>
          !sectionsOf(el).some((h) => STATE.test(h)) &&
          !blocks(cardOf(el)).some((b) => /^(?:planned|not available yet)\b/i.test(b.text)),
      )
      .map((s) => ({ text: s, why: "promises a provider what does not exist yet" })),
  );
}

/** A page that speaks of earning without saying that nothing is paid out. */
function silentEarnings(bodies: Element[]): Finding[] {
  const page = bodies.map(textOf).join(" ");
  const said = EARNING.exec(page);
  return said && !NOT_PAID_OUT.test(page)
    ? [{ text: said[0], why: "does not say that paying out is not open yet" }]
    : [];
}

function isPlannedPrice(sentence: string, about: Key[]): boolean {
  const [p, ...others] = about.map(product);
  return (
    p?.state === "in preparation" &&
    others.length === 0 &&
    /\bplanned\b/i.test(sentence) &&
    sentence.includes(p.plannedPrice) &&
    !isPrice(sentence.replace(p.plannedPrice, ""))
  );
}

// --------------------------------------------------------- where links may go

const under = (route: string, areas: string[]) =>
  areas.some((a) => route === a || route.startsWith(`${a}/`));

/** Adding a machine is no order; everything else behind the sign-in is one. */
const PROVIDER_AREAS = ["/provider", "/onboard"];
const ORDER_AREAS = [
  "/vpn/upgrade",
  ...([robots().rules].flat()[0].disallow as string[]).filter(
    (area) => !PROVIDER_AREAS.includes(area),
  ),
];

/** Links next to work that is not on sale lead to public pages or to GitHub. */
function isHarmless(href: string, route: string): boolean {
  const url = new URL(href, `https://iogrid.org${route}`);
  if (url.hostname === "github.com") return true;
  if (url.origin !== "https://iogrid.org") return false;
  const target = url.pathname.replace(/(.)\/$/, "$1");
  return (
    under(target, PROVIDER_AREAS) ||
    (PUBLIC.some((p) => p.route === target) && !under(target, ORDER_AREAS))
  );
}

// ------------------------------------------------- what is there, from the folders

const SRC = path.resolve(__dirname, "..");
const APP = path.join(SRC, "app");

/** An area behind the sign-in is a folder whose layout is the app shell. */
function isBehindSignIn(dir: string): boolean {
  for (let d = dir; d !== APP; d = path.dirname(d)) {
    const layout = path.join(d, "layout.tsx");
    if (fs.existsSync(layout) && /\bAppShell\b/.test(fs.readFileSync(layout, "utf8"))) {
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

const PAGES = files(APP, /(?:^|\/)page\.[jt]sx?$/).map(({ name, file }) => ({
  file,
  route: `/${name}`.replace(/\/\([^)]*\)/g, "").replace(/\/page\.\w+$/, "") || "/",
}));
const PUBLIC = PAGES.filter(({ file }) => !isBehindSignIn(path.dirname(file)));
/** What a provider sees after signing in, before the numbers arrive. */
const SIGNED_IN = PAGES.filter(
  (p) => !PUBLIC.includes(p) && /^\/(?:provider|account)\b/.test(p.route),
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
  const mod = await import(file);
  const params = Object.fromEntries(
    [...route.matchAll(/\[(\w+)\]/g)].map((m) => [m[1], "x"]),
  );
  const props = { params: Promise.resolve(params), searchParams: Promise.resolve({}) };
  const Page = mod.default;
  let html = "";
  try {
    html = renderToStaticMarkup(
      Page.constructor.name === "AsyncFunction" ? await Page(props) : <Page {...props} />,
    );
  } catch (e) {
    const digest = String((e as { digest?: string }).digest);
    // It says that there is no such page: then we read that.
    if (digest === "NEXT_HTTP_ERROR_FALLBACK;404") return render(path.join(path.dirname(file), "not-found.tsx"), route);
    // It sends a visitor who is not signed in elsewhere: nothing to read.
    if (!digest.startsWith("NEXT_REDIRECT")) throw e;
  }
  return [parse(html), ...strings(mod.metadata ?? (await mod.generateMetadata?.(props)))];
}

function expectHonest(where: string, bodies: Element[]) {
  // The privacy policy names all that we may store, also for what is planned.
  const promises =
    where === "/privacy" ? [] : [...bodies.flatMap(emptyPromises), ...silentEarnings(bodies)];
  expect([...bodies.flatMap((b) => findings(b, where)), ...promises], where).toEqual([]);
}

// ----------------------------------------------------------------- the tests

describe("work that cannot be ordered is not sold", () => {
  it.each(PUBLIC)("on $route", async ({ file, route }) => {
    expectHonest(route, await render(file, route));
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

  it("nor promised to a provider in the README", () => {
    const readme = fs.readFileSync(path.resolve(SRC, "../../README.md"), "utf8");
    const lines = markdown(readme);
    expect([...lines.flatMap(emptyPromises), ...silentEarnings(lines)]).toEqual([]);
  });

  it.each(SIGNED_IN)("nor promised to a provider on $route", async ({ file, route }) => {
    expect((await render(file, route)).flatMap(emptyPromises), route).toEqual([]);
  }, 60_000);

  it("finds the pages", () => {
    expect(SIGNED_IN.map((p) => p.route)).toEqual(
      expect.arrayContaining(["/provider", "/provider/earnings", "/account/wallets"]),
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
    "<a href='/customer'>iOS builds (in preparation)</a>",
    "<p>iOS builds are in preparation at $0.04 per minute.</p>",
    "<p>The planned price of iOS builds is $0.03 per minute.</p>",
    "<p>Half the price of any other Mac CI (planned).</p>",
    "<p>The proxy costs $0.30 per GB.</p>",
  ])("find %s", (html) => {
    expect(found(html)).not.toEqual([]);
  });

  it("find an order link anywhere on the page of work that is not on sale", () => {
    const html = "<main><p><a href='/customer'>Get an API key</a> for the proxy</p></main>";
    expect(found(html, "/compute")).not.toEqual([]);
    expect(found(html, "/proxy")).toEqual([]);
  });

  it.each([
    "<h3>Residential proxy</h3><p>$0.40 per GB</p><a href='/customer'>Get an API key</a>",
    "<h3>iOS builds</h3><p>In preparation</p><p>The planned price is $0.04 per minute.</p>",
    "<h3>What we plan</h3><p>A container runs on an idle PC.</p>",
    "<h3>Containers</h3><p>Planned</p><a href='/compute'>Containers: our plan</a>",
    "<p>Bright Data asks for $5–20/GB.</p>",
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
    "<p>Paying out is not open yet.</p>",
    "<section><h2>What we plan</h2><div><h3>Step 2</h3><p>98% goes to providers.</p></div></section>",
    "<p>Customers who pay in $GRID get a 20% discount.</p>",
    "<p>The Plus plan can be paid in $GRID.</p>",
    "<p>We route your workloads to providers.</p>",
  ])("leave the honest %s alone", (html) => {
    expect(emptyPromises(parse(html))).toEqual([]);
  });

  it("find a page that speaks of earning only", () => {
    const earn = "<p>It shares bandwidth and earns $GRID.</p>";
    expect(silentEarnings([parse(earn)])).not.toEqual([]);
    expect(silentEarnings([parse(`${earn}<p>Paying out is not open yet.</p>`)])).toEqual([]);
    expect(silentEarnings([parse("<p>How we earn the trust.</p>")])).toEqual([]);
  });
});
