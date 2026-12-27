/**
 * The one balance, in a real browser: the same on every page, whole on every phone, also a long one, and no page
 * asks on which side somebody is. All services are made up here; the real ones are in tests/journey.
 */
import AxeBuilder from "@axe-core/playwright";
import { type Browser, chromium, expect, type Page, test } from "@playwright/test";

import { answersHome } from "../home";
import { signIn } from "../session";
import { startWebsite } from "./stage";

const WORKSPACE = "18c9fd5d-0000-4000-8000-000000000001";
const TEAM = "18c9fd5d-0000-4000-8000-000000000002";
const ORDER = "0f0f0f0f-0000-4000-8000-000000000001";
const grid = (n: number) => String(BigInt(Math.round(n * 1000)) * 1_000_000n);
const none = { amount: "0", builds: 0 };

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

/** Somebody who has bought `has.grid`, and has earned `has.earned` with a Mac. `has.order`: what the team of his has bought just now. */
async function whoHas(has: { grid: number; earned?: number; signedOut?: boolean; order?: number; noPhone?: boolean }, width = 390) {
  const context = await browser.newContext({ viewport: { width, height: 664 } });
  await signIn(context, { id: "11111111-1111-4111-8111-111111111111", email: "person@example.com" });
  const at = new Date().toISOString();
  const answers: Record<string, (workspace: string | null) => object> = {
    "/api/customer/workspaces/init": () => ({
      workspace_id: WORKSPACE,
      workspaces: [{ id: WORKSPACE, name: "Sam", own: true }, ...(has.order ? [{ id: TEAM, name: "The team", own: false }] : [])],
    }),
    "/api/v1/customer/billing/balance": (workspace) => {
      const bought = has.order && workspace === TEAM ? [{ id: 1, at, kind: "topup", amount: grid(has.order), topup: ORDER, test: true }] : [];
      return { available: grid(has.grid), reserved: "0", frozen: false, price_per_minute: grid(0.5), low: false, lines: bought };
    },
    ...(has.order && {
      "/api/v1/customer/billing/topups": (workspace: string | null) => ({
        sells: true, broken: false, test: true, label: "ioGrid balance", unit: grid(1), unit_price: 8, currency: "USD", unit_minutes: 2, min_units: 10, max_units: 1000,
        topups: workspace === TEAM
          ? [{ id: ORDER, units: has.order, amount: grid(has.order!), price: has.order! * 8, currency: "USD", state: "added", added: grid(has.order!), taken_back: "0", test: true, created_at: at }]
          : [],
      }),
    }),
    "/api/v1/provide/earnings": () => {
      const sum = { amount: grid(has.earned ?? 0), builds: has.earned ? 1 : 0 };
      return { network: "devnet", share: 85, earned: sum, held: none, waiting: none, payable: sum, in_payout: none, paid: none, stopped: false, payouts: [] };
    },
    "/api/v1/provide/dashboard": () => ({ has_provider: false, providers: [], macs: {}, running: [] }),
    "/api/v1/customer/phones": () => ({ phones: has.noPhone ? [] : [{ id: "a".repeat(32), name: "My iPhone", app: "Shop", platform: "ios", stays: true, state: "paused" }], platforms: ["ios"] }),
  };
  await context.route(`${web.site}/api/**`, (route) => {
    const { pathname, searchParams } = new URL(route.request().url());
    const answer = answers[pathname];
    return answer ? route.fulfill({ json: answer(searchParams.get("workspace_id")) }) : route.fulfill({ status: 503, json: {} });
  });
  await answersHome(context, web.site);
  return { context, page: await context.newPage() };
}

test("the balance fits into the bar of every phone, also a long one", async () => {
  const has = { grid: 0 };
  const { context, page } = await whoHas(has);
  const bar = page.getByTestId("bar-balance");
  for (const [amount, says] of [[999.999, "999.99"], [1_234.567, "1,234.56"], [12_345.678, "12,345"], [1_234_567, "1,234,567"]] as const) {
    has.grid = amount;
    for (const path of ["/phones", "/balance/earned"]) {
      await page.goto(`${web.site}${path}`);
      await expect(bar).toHaveText(says);
      for (const width of [320, 360, 375, 390]) {
        await page.setViewportSize({ width, height: 664 });
        const at = `${says} GRID on ${path} at ${width} px`;
        expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth), at).toBeLessThanOrEqual(0);
        await expect(bar, at).toBeInViewport({ ratio: 1 });
        const cut = await bar.evaluate((number) => {
          const [inner, outer] = [number.getBoundingClientRect(), number.closest("a")!.getBoundingClientRect()];
          return inner.left < outer.left || inner.right > outer.right;
        });
        expect(cut, at).toBe(false);
      }
    }
  }
  await context.close();
});

test("what was bought and what was earned is one number on every page", async () => {
  for (const width of [390, 1280]) {
    const { context, page } = await whoHas({ grid: 100, earned: 78 }, width);
    await page.goto(`${web.site}/`);
    await page.goto(`${web.site}/home`);
    await expect(page.getByTestId("balance")).toHaveText("178");
    await expect(page.getByTestId("balance")).toBeInViewport({ ratio: 1 });
    await expect(page.getByTestId("bar-balance"), "never twice in sight").toBeHidden();
    for (const path of ["/macs", "/macs/new", "/macs/reports", "/phones", "/balance", "/balance/earned", "/builds", "/builds/addresses", "/you"]) {
      await page.goto(`${web.site}${path}`);
      await expect(page.getByTestId("bar-balance"), path).toHaveText("178");
      await expect(page.getByRole("heading", { level: 1 }), path).toHaveCount(1);
    }
    await context.close();
  }
});

// The answer takes two or three seconds, and by then somebody is about to press.
test("\"Buy\" on the empty Home stays where it is when the balance arrives", async () => {
  for (const width of [390, 1280]) {
    for (const [amount, says] of [[0, "0"], [178, "178"], [12_345.678, "12,345"]] as const) {
      const { context, page } = await whoHas({ grid: amount, noPhone: true }, width);
      let answer = () => {};
      const asked = new Promise<void>((go) => (answer = go));
      await context.route(`${web.site}/api/home?*`, async (route) => {
        await asked;
        await route.fallback();
      });
      await page.goto(`${web.site}/home`);
      const buy = page.getByRole("link", { name: "Buy", exact: true });
      const balance = page.getByRole("region", { name: "Balance" });
      await expect(balance.getByRole("status")).toHaveText("One moment, we look it up");
      await page.evaluate(() => document.fonts.ready.then(() => undefined));
      const before = await buy.boundingBox();
      answer();
      await expect(page.getByTestId("balance")).toHaveText(says);
      await expect(page.getByRole("link", { name: "Let it earn" }).or(page.getByRole("link", { name: "Connect a Mac" })).first()).toBeVisible();
      expect(await buy.boundingBox(), `${says} GRID at ${width} px`).toEqual(before);
      await context.close();
    }
  }
});

/** What axe finds, also whether each thing is called what it says. */
async function wrong(page: Page) {
  const { violations } = await new AxeBuilder({ page })
    .options({ rules: { "label-content-name-mismatch": { enabled: true } } })
    .withTags(["wcag2a", "wcag2aa", "wcag21a", "wcag21aa", "wcag22aa"])
    .analyze();
  return violations.map((v) => [v.id, v.nodes.map((n) => [n.html.slice(0, 160), n.failureSummary])]);
}

// The address that billing-svc gives to Ping (internal/ping/client.go). Ping adds `payment`.
test("whoever comes back from Ping reads what became of his payment", async () => {
  const { context, page } = await whoHas({ grid: 125, order: 25 });
  const behind = `?workspace=${TEAM}&topup=${ORDER}&payment=pay_1`;
  await page.goto(`${web.site}/customer/billing${behind}`);
  await expect(page).toHaveURL(`${web.site}/balance${behind}`);
  await expect(page.getByRole("heading", { name: "Balance", level: 1 })).toBeVisible();
  await expect(page.getByTestId("returned").getByRole("heading", { name: "25 GRID are here." })).toBeVisible();
  await expect(page.getByTestId("returned")).toContainText("You have 125 GRID.");
  await expect(page.getByTestId("bar-balance")).toHaveText("125");
  expect(await wrong(page)).toEqual([]);
  await context.close();
});

test("a note of what did not work can be read and closed, and the frame is called what it says", async () => {
  for (const colorScheme of ["light", "dark"] as const) {
    const { context, page } = await whoHas({ grid: 5 });
    await page.emulateMedia({ colorScheme, reducedMotion: "reduce" });
    await page.goto(`${web.site}/builds`);
    const note = page.locator("[data-sonner-toast]").first(); // the keys do not answer here
    await expect(note).toHaveCSS("opacity", "1");
    expect(await wrong(page), `${colorScheme} /builds`).toEqual([]);
    const notes = await page.locator("[data-sonner-toast]").count();
    await note.getByRole("button", { name: "Close toast" }).click();
    await expect(page.locator("[data-sonner-toast]")).toHaveCount(notes - 1);
    // A page in the new look says it where the answer would stand.
    await page.goto(`${web.site}/you`);
    await expect(page.getByText("This list does not answer right now. We ask again by ourselves.")).toBeVisible();
    await expect(page.getByText("We cannot see right now where else you are signed in.")).toBeVisible();
    await expect(page.locator("[data-sonner-toast]")).toHaveCount(0);
    expect(await wrong(page), `${colorScheme} /you`).toEqual([]);
    await context.close();
  }
});

test("every address of the two sides leads on, with what stands behind it", async () => {
  const { context, page } = await whoHas({ grid: 5 });
  for (const [old, now] of [
    ["/start", "/home"],
    ["/welcome", "/home"],
    ["/customer", "/home"],
    ["/provider", "/home"],
    ["/provide", "/home"],
    ["/customer/phones?workspace=w", "/phones?workspace=w"],
    ["/customer/billing?topup=t#buy", "/balance?topup=t#buy"],
    ["/customer/usage?workspace=w", "/balance?workspace=w"],
    ["/balance/used", "/balance"],
    ["/customer/api-keys", "/builds"],
    ["/customer/workloads", "/today"],
    ["/customer/vpn", "/builds"],
    ["/provider/earnings#wallet", "/balance/earned#wallet"],
    ["/provide/earnings", "/balance/earned"],
    ["/provider/audit", "/macs/reports"],
    ["/provider/schedule", "/macs"],
    ["/onboard", "/macs/new/get"],
    ["/mac", "/macs/new/get"],
    ["/onboard/ABCD-1234", "/macs/new/get"],
    ["/account", "/you"],
    ["/account/wallets", "/balance/earned#wallet"],
    ["/balance/wallets", "/balance/earned#wallet"],
    ["/account/sessions", "/you#sessions"],
    ["/account/danger-zone", "/you"],
  ] as const) {
    await page.goto(`${web.site}${old}`);
    await expect(page, old).toHaveURL(`${web.site}${now}`);
  }
  // The key for the VPN's program is made where all keys are, and the rest of its line stands there.
  await page.goto(`${web.site}/customer/vpn`);
  await expect(page.getByText(`iogrid login --api-key=KEY --customer-id=${WORKSPACE}`)).toBeVisible();
  const lost = await page.goto(`${web.site}/no-such-page`);
  expect(lost?.status()).toBe(404);
  await expect(page.getByRole("heading", { level: 1 })).toHaveText("This page is not here.");
  await page.getByRole("link", { name: "To Home" }).click();
  await expect(page).toHaveURL(`${web.site}/home`);
  await context.close();
});

test("from Home to the Macs and the phones with the keys alone", async () => {
  const { context, page } = await whoHas({ grid: 100 });
  await page.goto(`${web.site}/home`);
  await expect(page.getByTestId("balance")).toHaveText("100");
  const seen: string[] = [];
  for (let i = 0; i < 9; i++) {
    await page.keyboard.press("Tab");
    seen.push(await page.evaluate(() => document.activeElement?.getAttribute("href") ?? ""));
  }
  expect(seen).toEqual(expect.arrayContaining(["#page", "/home", "/you", "/macs/new", "/balance", "/phones"]));
  await context.close();
});

test("whoever was signed out meanwhile reads that nothing is lost, and never a 0", async () => {
  const { context, page } = await whoHas({ grid: 100, earned: 78 });
  await page.goto(`${web.site}/phones?workspace=${WORKSPACE}`);
  await expect(page.getByTestId("bar-balance")).toHaveText("178");
  await context.unroute(`${web.site}/api/home?*`);
  await context.clearCookies();
  await context.unroute(`${web.site}/api/**`);
  await page.evaluate(() => document.dispatchEvent(new Event("visibilitychange")));
  await expect(page).toHaveURL(/error=SignedOut/);
  await expect(page.getByText("You were signed out. Your GRID are safe.")).toBeVisible();
  expect(new URL(page.url()).searchParams.get("to")).toBe(`/phones?workspace=${WORKSPACE}`);
  await context.close();
});
