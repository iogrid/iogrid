/**
 * Sending GRID cannot be taken back, so nobody does it by a press too many: a double click, two fast taps, a key that
 * is held. And on a phone nothing that can be pressed stops under what stands at the lower edge.
 * In a real browser, because only there do buttons have a place. All services are made up here.
 */
import { type Browser, type BrowserContextOptions, chromium, expect, type Locator, type Page, test } from "@playwright/test";

import { answersHome } from "../home";
import { signIn } from "../session";
import { startWebsite } from "./stage";

const WORKSPACE = "18c9fd5d-0000-4000-8000-000000000001";
const SENDS = "/api/v1/customer/billing/sends";
const grid = (n: number) => `${n}000000000`;
const none = { amount: "0", builds: 0 };
const days = (n: number) => new Date(Date.now() - n * 864e5).toISOString();
const ANSWERS: Record<string, object> = {
  "/api/customer/workspaces/init": { workspace_id: WORKSPACE, workspaces: [{ id: WORKSPACE, name: "Sam", own: true }] },
  "/api/v1/customer/billing/balance": { available: grid(178), reserved: "0", frozen: false, price_per_minute: "500000000", low: false, lines: [] },
  "/api/v1/customer/credit": { balance: grid(178), available: grid(178), reserved: "0", used: "0", frozen: false, minutes: { phone: 356 } },
  [SENDS]: { offered: true, least: grid(1), most: grid(178), waits: "0", today: grid(500) },
  "/api/v1/provide/earnings": { network: "devnet", share: 85, earned: none, held: none, waiting: none, payable: none, in_payout: none, paid: none, credited: none, in_balance: "0" },
  "/api/v1/provide/earnings/wallet": {
    network: "devnet",
    connects_ping: true,
    wallet: { id: "w1", address: "7cVfgArCheMR6Cs4t6vz5rfnqd56vZq4ndaBrY5xhcpb", set_at: days(9), usable_at: days(8), usable: true, ping: true },
  },
  "/api/v1/provide/earnings/builds": { builds: [], more: false },
  "/api/v1/customer/billing/topups": {
    sells: true, broken: false, test: true, label: "ioGrid balance 18C9-FD5D", unit: grid(1), unit_price: 8, currency: "USD", unit_minutes: 2, min_units: 10, max_units: 1000,
    topups: [{ id: "t-1", units: 100, amount: grid(100), price: 800, currency: "USD", state: "added", added: grid(100), taken_back: "0", created_at: days(1) }],
  },
};

let web: Awaited<ReturnType<typeof startWebsite>>;
let browser: Browser;
test.beforeAll(async () => {
  web = await startWebsite("http://127.0.0.1:9");
  process.env.PLAYWRIGHT_BASE_URL = web.site; // for whom the cookie of the sign-in is
  browser = await chromium.launch({ channel: "chromium" });
});
test.afterAll(async () => {
  await browser?.close();
  await web?.stop();
});

const buttons = (page: Page) => ({
  look: page.getByRole("button", { name: "Look at it once more" }),
  send: page.getByRole("button", { name: "Send 25 GRID" }),
  back: page.getByRole("button", { name: "Change it" }),
  asks: page.getByRole("heading", { name: "Is this right?", level: 1 }),
});

/** A page of somebody who has signed in, and what has been sent from it. */
async function opened(options: BrowserContextOptions, path: string, answers = ANSWERS) {
  const context = await browser.newContext(options);
  await signIn(context, { id: "11111111-1111-4111-8111-111111111111", email: "person@example.com" });
  const sent: string[] = [];
  let last: object | undefined;
  await context.route(`${web.site}/api/**`, (route) => {
    const request = route.request();
    const { pathname } = new URL(request.url());
    if (request.method() === "POST" && pathname === SENDS) {
      const { id, amount } = request.postDataJSON() as { id: string; amount: string };
      sent.push(id);
      last = { id, amount, ends_in: "hcpb", state: "on_its_way", at: new Date().toISOString() };
      return route.fulfill({ json: last });
    }
    const answer = answers[pathname];
    return answer ? route.fulfill({ json: pathname === SENDS ? { ...answer, last } : answer }) : route.fulfill({ status: 503, json: {} });
  });
  await answersHome(context, web.site);
  const page = await context.newPage();
  await page.goto(`${web.site}${path}`);
  return { context, page, sent };
}
/** The page Send with 25 GRID written into it. */
async function about25(options: BrowserContextOptions) {
  const { context, page, sent } = await opened(options, "/balance/send");
  await page.getByLabel(/How many GRID/).fill("25");
  await expect(buttons(page).look).toBeEnabled();
  return { context, page, sent };
}
const box = async (one: Locator) => (await one.boundingBox())!;
const middle = ({ x, y, width, height }: Awaited<ReturnType<typeof box>>) => [x + width / 2, y + height / 2] as const;

for (const [how, options] of [
  ["a double click", { viewport: { width: 1280, height: 800 } }],
  ["two fast taps", { viewport: { width: 390, height: 664 }, hasTouch: true, isMobile: true }],
] as const) {
  test(`${how} at the look before it sends nothing, and there is no "Send" at that place`, async () => {
    const { context, page, sent } = await about25(options);
    const { look, send, back, asks } = buttons(page);
    const before = await box(look);
    const press = (x: number, y: number) => ("hasTouch" in options ? page.touchscreen.tap(x, y) : page.mouse.click(x, y));
    // Anywhere on the button, also at its edges.
    for (const [x, y] of [middle(before), [before.x + 24, before.y + 4], [before.x + before.width - 24, before.y + before.height - 4]] as const) {
      if ("hasTouch" in options) {
        await press(x, y);
        await press(x, y);
      } else await page.mouse.dblclick(x, y);
      await expect(asks).toBeVisible();
      const after = await box(send);
      const apart = after.x >= before.x + before.width || before.x >= after.x + after.width || after.y >= before.y + before.height || before.y >= after.y + after.height;
      expect(apart, `${JSON.stringify(before)} and ${JSON.stringify(after)}`).toBe(true);
      // Also a late second press, when the buttons work again, only leads back.
      await expect(send).toBeEnabled();
      expect(sent).toEqual([]);
      await press(x, y);
      if (await back.isVisible()) await back.click();
      await expect(look).toBeEnabled();
      expect(sent).toEqual([]);
    }

    // And the last step itself is one transfer, however often it is pressed.
    await look.click();
    const [x, y] = middle(await box(send));
    await expect(send).toBeEnabled();
    await press(x, y);
    await press(x, y);
    await expect(page.getByRole("heading", { name: "Sent.", level: 1 })).toBeVisible();
    expect(sent).toHaveLength(1);
    await context.close();
  });
}

test("a key that is pressed twice or held sends nothing", async () => {
  const { context, page, sent } = await about25({ viewport: { width: 1280, height: 800 } });
  const { look, send, back, asks } = buttons(page);
  for (const from of [page.getByLabel(/How many GRID/), look]) {
    await from.focus();
    await page.keyboard.down("Enter");
    await page.keyboard.down("Enter"); // the key repeats
    await page.keyboard.up("Enter");
    await page.keyboard.press("Enter");
    await expect(asks).toBeFocused();
    await expect(send).toBeEnabled();
    await page.keyboard.press("Enter");
    expect(sent).toEqual([]);
    await back.click();
    await expect(look).toBeEnabled();
  }
  await context.close();
});

/** What can be pressed in the page and has something in front of it. `at` names those to look at. */
const covered = (page: Page, at: "focus" | "end") =>
  page.evaluate((at) => {
    const all = at === "focus" ? [document.activeElement!] : [...document.querySelectorAll("main :is(a[href], button, input, summary)")];
    return all
      .filter((one) => one.closest("main") && !one.closest(".bar, .decide") && (one as HTMLElement).checkVisibility())
      .flatMap((one) => {
        const { left, top, width, bottom } = one.getBoundingClientRect();
        if (bottom < 3) return []; // above what one sees
        const front = document.elementFromPoint(left + width / 2, Math.max(top + 1, bottom - 3));
        // The strip in which a list runs out belongs to `main` itself.
        const free = front && !front.matches("main") && (one.contains(front) || front.contains(one));
        const where = `${Math.round(top)} to ${Math.round(bottom)} of ${innerHeight}`;
        return free ? [] : [`${one.textContent || one.id}, ${where}, under ${front ? `${front.tagName} ${front.className}` : "the edge"}`];
      });
  }, at);

for (const viewport of [{ width: 390, height: 664 }, { width: 320, height: 568 }]) {
  test(`nothing that can be pressed stops under what stands at the lower edge, ${viewport.width} wide`, async () => {
    const lines = Array.from({ length: 24 }, (_, i) => ({ id: 40 - i, at: days(i / 8), kind: "close", amount: `-${grid(2)}`, minutes: 4, phone: true }));
    const balance = { ...ANSWERS["/api/v1/customer/billing/balance"], lines };
    const answers = { ...ANSWERS, "/api/v1/customer/billing/balance": balance };
    for (const [path, ready] of [["/balance", "Show older ones"], ["/balance/buy", "250 GRID"], ["/balance/send", "The most, 1,000 GRID"], ["/balance/send", "wrong"]] as const) {
      const more = path === "/balance/send" ? { ...answers, [SENDS]: { ...answers[SENDS], most: grid(1000), today: grid(1000) } } : answers;
      const { context, page } = await opened({ viewport, hasTouch: true, isMobile: true }, path, more);
      if (ready === "wrong") {
        await page.getByLabel(/How many GRID/).fill("999999");
        await buttons(page).look.click();
        const alert = page.getByRole("alert").filter({ hasText: "GRID" });
        await expect(alert).toHaveText("The most is 1,000 GRID today.");
        await expect(alert).toBeInViewport({ ratio: 1 });
        await expect(page.getByLabel(/How many GRID/)).toBeFocused();
      } else await expect(page.getByRole("button", { name: ready }).or(page.getByRole("link", { name: ready })).first()).toBeAttached();
      await page.evaluate(() => scrollTo({ top: 0, behavior: "instant" }));
      const last = page.locator("main :is(a[href], button, input, summary):visible").last();
      for (let i = 0; i < 60 && !(await last.evaluate((one) => one === document.activeElement)); i++) {
        await page.keyboard.press("Tab");
        await expect.poll(() => covered(page, "focus"), { message: `${path}, ${ready}` }).toEqual([]);
      }
      await expect(last).toBeFocused();
      await page.evaluate(() => scrollTo({ top: document.documentElement.scrollHeight, behavior: "instant" }));
      expect(await covered(page, "end"), `${path}, ${ready}, at its end`).toEqual([]);
      await context.close();
    }
  });
}
