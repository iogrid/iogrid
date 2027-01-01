/**
 * Somebody without an iPhone buys a month of the VPN on the website and uses it on a Mac, with the real services and a
 * real browser. He presses twice, closes the window, loses an answer and has two windows open: it stays one month, and he
 * has its code. Ping is a stand-in, and the Mac is this test: the call that its program makes, through the public rules of
 * api.iogrid.org. The steps build on each other.
 */
import { createHash } from "node:crypto";
import path from "node:path";

import AxeBuilder from "@axe-core/playwright";
import { type BrowserContext, expect, type Page, test } from "@playwright/test";
import postgres from "postgres";

import { MAC_USES_MONTH } from "../../src/content/products";
import { followsTheDevice } from "../look";
import { published } from "./edge";
import { type Installation, openLink, startInstallation } from "./services";

test.describe.configure({ mode: "serial" });

const EMAIL = `month.${Date.now().toString(36)}@example.org`;
const LINK = /http:\/\/localhost:\d+\/api\/auth\/callback\/nodemailer\?[^\s"<>]+/;
const MONTHS = "**/api/v1/customer/billing/vpn-months";
const DAY = 86_400_000;

let grid: Installation;
let context: BrowserContext;
let page: Page;
/** Everything that the browser has sent, wherever it went. */
const sent: string[] = [];
/** What a page was not allowed to do. */
const refused: string[] = [];
let code = "";

test.beforeAll(async ({ browser }) => {
  test.setTimeout(300_000);
  grid = await startInstallation([]);
  for (const service of [grid.billing, grid.vpn]) {
    await service.stop();
    await service.start({ IOGRID_VPN_MONTH_SOLD: "true" });
  }
  await grid.web.stop();
  await grid.web.start({ IOGRID_MAC_VPN_DOWNLOAD_URL: "https://releases.iogrid.org/latest/iogrid-vpn.pkg" });
  context = await browser.newContext({ permissions: ["clipboard-read", "clipboard-write"] });
  await listens(context);
  page = await context.newPage();
});
// eslint-disable-next-line no-empty-pattern
test.afterEach(({}, info) => {
  if (info.status !== info.expectedStatus) console.log(grid?.log());
});
test.afterAll(async () => {
  await context?.close();
  await grid?.stop();
});

async function listens(one: BrowserContext) {
  await followsTheDevice(one);
  one.on("request", (r) => sent.push(`${r.url()} ${JSON.stringify(r.headers())} ${r.postData() ?? ""}`));
  one.on("console", (said) => void (/Content Security Policy/i.test(said.text()) && refused.push(said.text())));
}

async function signIn(here: Page, mail = EMAIL) {
  const before = grid.mail.mails.length;
  await here.getByLabel("Your mail address").fill(mail);
  await here.getByRole("button", { name: "Send me the link" }).click();
  await here.waitForURL(/\/in\?.*type=email/);
  await openLink(here, await grid.link(mail, LINK, before));
  await expect(here).toHaveURL(`${grid.webUrl}/balance/vpn`);
}

const print = (what: string, of: string) => createHash("sha256").update(`ioGrid VPN month, ${what}\n${of}`).digest("hex");
/** What the program on a Mac makes of the code that somebody pastes. */
const secret = () => print("code", code.replaceAll("-", ""));

/** A Mac shows its month, with its own key and without a sign-in. */
async function onAMac(key: string) {
  const at = "/v1/vpn/months";
  expect(published("POST", at)).toBe(grid.vpn.name);
  const answer = await fetch(grid.vpn.url + at, {
    method: "POST",
    headers: { "Content-Type": "application/json", "X-Iogrid-From-Outside": "1" },
    body: JSON.stringify({ api_key: key, secret: secret(), kind: "mac" }),
  });
  return { status: answer.status, answer: (await answer.json()) as { months: number; paid_until: string; devices: { kind: string }[] } };
}
const MAC = "4111222233334444";

/** What the ledger has written down: how many months, and what is left in GRID. */
async function books() {
  const sql = postgres(grid.db("billing"), { max: 1 });
  try {
    const [row] = await sql`
      SELECT (SELECT count(*) FROM vpn_month)::int AS months, (SELECT count(*) FROM credit_entry WHERE kind = 'vpn')::int AS lines,
             (SELECT sum(available) / 1e9 FROM credit_account)::int AS grid`;
    return row;
  } finally {
    await sql.end();
  }
}

/** Light and dark, on a computer and on a phone: nothing is wider than the page, and everybody can use it. */
async function looksRight(name: string, here = page) {
  const before = here.viewportSize()!;
  for (const [width, height] of [[1280, 900], [390, 844]] as const)
    for (const colorScheme of ["light", "dark"] as const) {
      await here.setViewportSize({ width, height });
      await here.emulateMedia({ colorScheme, reducedMotion: "reduce" });
      const what = `${name}, ${width}, ${colorScheme}`;
      expect(await here.evaluate(() => document.documentElement.scrollWidth - window.innerWidth), `${what}: wider than the page`).toBeLessThanOrEqual(0);
      const { violations } = await new AxeBuilder({ page: here }).withTags(["wcag2a", "wcag2aa", "wcag21a", "wcag21aa", "wcag22aa"]).analyze();
      expect(violations.map((v) => `${v.id}: ${v.nodes.map((n) => n.target).join(", ")}`), what).toEqual([]);
      if (process.env.DEMO_PICTURES) await here.screenshot({ path: path.join(process.env.DEMO_PICTURES, `${name}-${width}-${colorScheme}.png`), fullPage: true });
    }
  await here.setViewportSize(before);
  await here.emulateMedia({ colorScheme: null, reducedMotion: null });
}

const h1 = (name: string, here = page) => expect(here.getByRole("heading", { level: 1, name })).toBeVisible();
const button = (name: string | RegExp, here = page) => here.getByRole("button", { name });
const PAY = "Pay 60 GRID";

test("from the page of the VPN he signs in, and buys the GRID that he needs", async () => {
  await page.goto(`${grid.webUrl}/vpn`);
  await expect(page.getByText("A Mac cannot use it yet.")).toHaveCount(MAC_USES_MONTH ? 0 : 1);
  await page.getByRole("link", { name: "Buy a month" }).click();
  await expect(page.getByText("Then you get your month of the VPN.")).toBeVisible();
  await signIn(page);
  await expect(page.getByText("A month costs 60 GRID, and you have 0 to use.")).toBeVisible();
  await expect(page.getByTestId("today")).toContainText("Where it works today");
  await looksRight("1-not-enough");

  await page.getByRole("link", { name: "Buy GRID" }).click();
  await expect(page.getByLabel(/How many GRID/)).toHaveValue("60");
  await page.getByLabel(/How many GRID/).fill("250");
  await page.keyboard.press("Enter");
  await page.waitForURL(`${grid.ping.url}/pay/*`);
  await fetch(page.url(), { method: "POST", body: new URLSearchParams({ how: "played" }), redirect: "manual" });
  await expect(async () => {
    await page.goto(`${grid.webUrl}/balance`);
    await expect(page.getByTestId("available")).toHaveText("250", { timeout: 2_000 });
  }).toPass({ timeout: 60_000 });
  const policy = () => page.evaluate(async () => (await fetch(location.href)).headers.get("content-security-policy"));
  expect(await policy()).toBeNull();
  await page.getByRole("link", { name: "A month of the VPN" }).click();
  await expect(button("Get my code")).toBeVisible();
  // The page with the code is a page of its own for the browser, and so is the one after it: each has its own policy.
  const loaded = () => page.evaluate(() => performance.getEntriesByType("navigation")[0]!.name);
  expect(await loaded()).toMatch(/\/balance\/vpn/);
  expect(await policy()).toContain("connect-src 'self';");
  // Nor does the browser keep it for the way back, where the next person would see it.
  expect(await page.evaluate(async () => (await fetch(location.href)).headers.get("cache-control"))).toContain("no-store");
  await expect(page.evaluate(() => fetch("https://example.org/").catch(() => "refused"))).resolves.toBe("refused");
  expect(refused.splice(0).join()).toContain("example.org");
  await page.getByRole("link", { name: "Balance", exact: true }).first().click();
  await expect(page.getByTestId("available")).toHaveText("250");
  expect(await loaded()).not.toMatch(/\/balance\/vpn/);
  await page.getByRole("link", { name: "A month of the VPN" }).click();
  await expect(page.getByText("Then you have 190 GRID.")).toBeVisible();
  await looksRight("2-offer");
});

test("he has the code before he pays, and a closed window leaves it there", async () => {
  await button("Get my code").dblclick();
  await h1("Keep this code.");
  code = (await page.getByTestId("month-code").innerText()).replace(/\s/g, "");
  expect(code).toMatch(/^([0-9A-HJKMNP-TV-Z]{4}-){4}[0-9A-HJKMNP-TV-Z]{4}$/);
  await expect(button(/^Pay/)).toHaveCount(0);
  await looksRight("3-keep-the-code");

  await page.goto("about:blank");
  await page.goto(`${grid.webUrl}/balance/vpn`);
  await expect(page.getByTestId("month-code")).toHaveText(code);
  await expect(button(/^Pay/)).toHaveCount(0);
  const file = page.waitForEvent("download");
  await button("Save as a file").click();
  expect((await file).suggestedFilename()).toBe("iogrid-vpn-code.txt");
  await expect(button("The file is there")).toBeVisible();
  await expect(button(/^Pay/)).toHaveCount(0);
  await button("Copy the code").dblclick();
  expect(await page.evaluate(() => navigator.clipboard.readText())).toBe(code);
  await expect(button(PAY)).toBeEnabled();
  await looksRight("4-pay");
  expect(await books()).toEqual({ months: 0, lines: 0, grid: 250 });
});

test("a lost answer and two presses are one month, and the page finds it by itself", async () => {
  let lost = 0;
  await page.route(MONTHS, async (route) => {
    await route.fetch(); // our service has paid it
    lost++;
    await page.route(`${MONTHS}/paid`, (asked) => asked.abort());
    await route.abort();
  });
  await button(PAY).dblclick();
  const doubt = page.getByRole("heading", { name: "We do not know yet whether this code is paid." });
  await expect(doubt).toBeVisible();
  expect(lost).toBe(1);
  expect(await books()).toEqual({ months: 1, lines: 1, grid: 190 });
  // He sees the code, and can neither pay again, nor take another one, nor take this one out. So it is after a reload too.
  const nothingToPress = async () => {
    await expect(page.getByTestId("month-code")).toHaveText(code);
    for (const name of [/^Pay/, "Get my code", "Take the code out"]) await expect(button(name)).toHaveCount(0);
    await expect(page.getByText(/not paid yet/)).toHaveCount(0);
  };
  await nothingToPress();
  await looksRight("5-no-answer");
  await page.reload();
  await expect(doubt).toBeVisible();
  await nothingToPress();

  await page.unroute(`${MONTHS}/paid`);
  await page.unroute(MONTHS);
  await h1("Your month is paid.");
  expect(await books()).toEqual({ months: 1, lines: 1, grid: 190 });

  await page.reload();
  await h1("Your month is paid.");
  await expect(page.getByTestId("month-code")).toHaveText(code);
  await expect(page.getByRole("link", { name: "Ask for the app for the iPhone" })).toBeVisible();
  await expect(page.getByRole("link", { name: "Get the app for the Mac" })).toHaveCount(MAC_USES_MONTH ? 1 : 0);
  await expect(page.getByRole("link", { name: "Get the command for Linux" })).toBeVisible();
  await looksRight("6-paid");
});

test("the code opens the month on a Mac", async () => {
  const first = await onAMac(MAC);
  expect(first.status).toBe(200);
  expect(first.answer).toMatchObject({ months: 1, devices: [{ kind: "mac" }] });
  const days = (Date.parse(first.answer.paid_until) - Date.now()) / DAY;
  expect(days).toBeGreaterThan(28);
  expect(days).toBeLessThan(31);
  expect((await onAMac(MAC)).answer).toEqual(first.answer);
});

test("one month more, asked in two windows at the same moment, is one, and the Mac has it", async () => {
  const before = (await onAMac(MAC)).answer;
  const other = await context.newPage();
  await other.goto(`${grid.webUrl}/balance/vpn`);
  for (const here of [page, other]) {
    await button("Add a month", here).dblclick();
    await expect(button(PAY, here)).toBeEnabled();
  }
  await looksRight("7-one-more");
  expect(await books()).toMatchObject({ months: 1 });
  // The window that is later finds its question closed, or hears that the month is paid. Either can be the later one.
  await Promise.all([page, other].map((here) => button(PAY, here).dblclick({ timeout: 3_000 }).catch(() => {})));
  for (const here of [page, other]) {
    await expect(here.getByTestId("months")).toHaveText("2 months are paid with this code, one after the other.");
    await expect(here.getByRole("dialog")).toHaveCount(0);
  }
  expect(await books()).toEqual({ months: 2, lines: 2, grid: 130 });
  await other.close();
  await looksRight("8-two-months");

  const now = (await onAMac(MAC)).answer;
  expect(now.months).toBe(2);
  expect(Date.parse(now.paid_until) - Date.parse(before.paid_until)).toBe(30 * DAY);
});

test("in another browser he enters the code, and can take it out again", async ({ browser }) => {
  const there = await browser.newContext();
  await listens(there);
  const here = await there.newPage();
  await here.goto(`${grid.webUrl}/balance/vpn`);
  await signIn(here);
  await button("I have a code already", here).click();
  await h1("Which code do you have?", here);
  const field = here.getByLabel("The code of your month");
  await field.fill("0123-4567-89AB-CDEF-GHJK");
  await here.keyboard.press("Enter");
  await expect(here.getByText("No month is paid with this code. Look at each letter again.")).toBeVisible();
  await looksRight("9-enter", here);
  await field.fill(code.toLowerCase().replaceAll("-", " "));
  await here.keyboard.press("Enter");
  await h1("Your month is paid.", here);
  await expect(here.getByTestId("months")).toHaveText(/^2 months/);

  await button("Take the code out", here).click();
  await expect(here.getByRole("dialog")).toContainText(code);
  await looksRight("10-take-out", here);
  await button("Take it out", here).click();
  await h1("A month of the VPN", here);
  await here.reload();
  await expect(button("Get my code", here)).toBeVisible();
  expect(await books()).toEqual({ months: 2, lines: 2, grid: 130 });
  await there.close();
});

test("somebody else who signs in at this browser does not see the code, and he finds it again", async () => {
  await context.clearCookies();
  await page.goto(`${grid.webUrl}/balance/vpn`);
  await signIn(page, `other.${EMAIL}`);
  await expect(page.getByText("A month costs 60 GRID, and you have 0 to use.")).toBeVisible();
  await expect(page.getByTestId("month-code")).toHaveCount(0);

  await context.clearCookies();
  await page.goto(`${grid.webUrl}/balance/vpn`);
  await signIn(page);
  await h1("Your month is paid.");
  await expect(page.getByTestId("month-code")).toHaveText(code);
});

test("the page has needed nothing that its policy refuses", () => expect(refused).toEqual([]));

test("neither the code nor what the Mac shows has ever left the browser", async () => {
  const all = sent.join("\n");
  expect(all).toContain("/api/v1/customer/billing/vpn-months/paid");
  for (const secretly of [code, code.replaceAll("-", ""), secret(), print("next", secret()), print("open", secret())]) expect(all.toUpperCase()).not.toContain(secretly.toUpperCase());
});
