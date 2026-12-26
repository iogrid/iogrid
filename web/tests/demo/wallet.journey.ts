/**
 * The sum at the top of each page, in a real browser: it fits on every phone, also a long one, and to look at it
 * moves nobody to the other side of the console. All services are made up here; the real ones are in tests/journey.
 */
import { type Browser, chromium, expect, test } from "@playwright/test";

import { signIn } from "../session";
import { startWebsite } from "./stage";

const WORKSPACE = "18c9fd5d-0000-4000-8000-000000000001";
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

/** Somebody who has bought `has.grid`. */
async function whoHas(has: { grid: number }) {
  const context = await browser.newContext({ viewport: { width: 390, height: 844 } });
  await signIn(context, { id: "11111111-1111-4111-8111-111111111111", email: "ada@example.org" });
  const answers: Record<string, () => object> = {
    "/api/customer/workspaces/init": () => ({ workspace_id: WORKSPACE, workspaces: [{ id: WORKSPACE, name: "Ada", own: true }] }),
    "/api/v1/customer/billing/balance": () => ({ available: grid(has.grid), reserved: "0", frozen: false, price_per_minute: grid(0.5), low: false, lines: [] }),
    "/api/v1/provide/earnings": () => ({
      network: "devnet", share: 85, earned: none, held: none, waiting: none, payable: none, in_payout: none, paid: none, stopped: false, payouts: [],
    }),
    "/api/v1/provide/dashboard": () => ({ has_provider: true, providers: [], macs: {}, running: [] }),
  };
  await context.route(`${web.site}/api/**`, (route) => {
    const answer = answers[new URL(route.request().url()).pathname];
    return answer ? route.fulfill({ json: answer() }) : route.fulfill({ status: 503, json: {} });
  });
  return { context, page: await context.newPage() };
}

test("the sum fits at the top of every phone, also a long one", async () => {
  const has = { grid: 0 };
  const { context, page } = await whoHas(has);
  const top = page.getByTestId("wallet-link");
  for (const [amount, says] of [[999.999, "999.999"], [1_234.567, "1,234"], [12_345.678, "12,345"]] as const) {
    has.grid = amount;
    for (const path of ["/customer", "/provider/earnings"]) {
      await page.goto(`${web.site}${path}`);
      await expect(top).toHaveText(`Wallet ${says} GRID`);
      for (const width of [320, 360, 375, 390]) {
        await page.setViewportSize({ width, height: 844 });
        const at = `${says} GRID on ${path} at ${width} px`;
        expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth), at).toBeLessThanOrEqual(0);
        await expect(top, at).toBeInViewport({ ratio: 1 });
        await expect(page.getByRole("banner").getByRole("button").last(), at).toBeInViewport({ ratio: 1 });
        // The name of the side is whole, or not there at all.
        const cut = await page.getByTestId("persona-switcher-trigger").locator("span").evaluate((s) => s.clientWidth > 1 && s.scrollWidth > s.clientWidth);
        expect(cut, at).toBe(false);
      }
    }
  }
  await context.close();
});

test("whoever looks at his balance stays on his side", async () => {
  const { context, page } = await whoHas({ grid: 5 });
  const side = async () => (await context.cookies()).find((c) => c.name === "iogrid-side")?.value;
  await page.goto(`${web.site}/provider/earnings`);
  await expect.poll(side).toBe("provider");
  await page.getByTestId("wallet-link").click();
  await expect(page.getByRole("heading", { name: "Wallet", level: 1 })).toBeVisible();
  await expect(page.getByTestId("available")).toHaveText("5 GRID");
  expect(await side()).toBe("provider");
  await page.goto(`${web.site}/start`);
  await expect(page).toHaveURL(`${web.site}/provider`);
  // From the wallet on to a page that is only for customers.
  await page.goto(`${web.site}/customer/billing`);
  await page.getByRole("link", { name: "My phones" }).first().click();
  await expect(page).toHaveURL(`${web.site}/customer/phones`);
  await expect.poll(side).toBe("customer");
  await context.close();
});
