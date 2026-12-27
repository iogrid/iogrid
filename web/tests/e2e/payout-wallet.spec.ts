/**
 * An owner without a wallet gets one and is paid to it, in the website as it is built: the
 * real list of wallets and the real adapter. The wallet, its website and our own services are
 * stand-ins; nothing leaves the browser.
 */
import { expect, test, type Page } from "@playwright/test";
import { asOwner, withPhantom } from "../owner";

const EARNINGS = "/balance/earned";
/** 32 bytes of 7, as the stand-in has them. */
const HIS = "US517G5965aydkZ46HS38QLi7UQiSojurfbQfKCELFx";
const BEFORE = "9WzDXwBbmkg8ZTbNMqUxvQRAyrZzDsGYdLVL9zYtAWWM";

const list = (page: Page) => page.getByRole("dialog");
const soon = () => new Date(Date.now() + 10 * 60_000).toISOString();

test("who has no wallet reads what it is, gets one and finds it in the list", async ({ page, context }) => {
  await asOwner(page, context);
  await context.route("https://phantom.com/**", (route) =>
    route.fulfill({ contentType: "text/html", body: "<title>Phantom</title>" }),
  );
  await page.goto(EARNINGS);
  await expect(page.getByText("A wallet is a free app that holds your GRID.")).toBeVisible();

  // The list has only what opens.
  await page.getByRole("button", { name: "Connect a wallet" }).click();
  await expect(list(page).getByRole("button", { name: /Solflare/ })).toBeVisible();
  await expect(list(page).getByRole("button", { name: /Phantom|Trust/ })).toHaveCount(0);
  await page.keyboard.press("Escape");

  const opened = context.waitForEvent("page");
  await page.getByRole("link", { name: "Get Phantom" }).click();
  await expect(await opened).toHaveURL("https://phantom.com/download");
  await expect(page).toHaveURL(EARNINGS);

  // The extension is installed; a page that is open already does not see it.
  await withPhantom(page);
  await Promise.all([
    page.waitForEvent("load"),
    page.evaluate(() => document.dispatchEvent(new Event("visibilitychange"))),
  ]);
  await expect(page.getByRole("heading", { name: "My wallet" })).toBeVisible();
  await expect(page.getByText("A wallet is a free app")).toHaveCount(0);
  await page.getByRole("button", { name: "Connect a wallet" }).click();
  await expect(list(page).getByRole("button", { name: /Phantom/ })).toBeVisible();
});

test("he refuses, then signs, sees from when on he is paid, and disconnects it", async ({ page, context }) => {
  await withPhantom(page);
  await asOwner(page, context);
  // What the ledger knows. This stands before the answers of asOwner.
  let wallet: object | null = null;
  const sent: unknown[] = [];
  await page.route("**/api/v1/provide/earnings/wallet**", (route) => {
    const step = new URL(route.request().url()).pathname.split("/wallet")[1];
    if (route.request().method() === "POST") {
      sent.push(route.request().postDataJSON());
      if (step === "/ask") return route.fulfill({ json: { number: "n-1", text: "Pay me here", good_until: soon() } });
      wallet = step === "/disconnect" ? null : { id: "7", address: HIS, set_at: soon(), usable_at: soon(), usable: false };
    }
    return route.fulfill({ json: { network: "devnet", wallet } });
  });
  await page.goto(EARNINGS);
  await page.getByRole("button", { name: "Connect a wallet" }).click();
  await list(page).getByRole("button", { name: /Phantom/ }).click();

  await page.evaluate(() => Object.assign(window, { refuses: true }));
  await page.getByRole("button", { name: "Use the one that ends in ELFx" }).click();
  const card = page.locator("#wallet");
  await expect(card.getByRole("alert")).toHaveText("You did not confirm it in your wallet. Nothing was changed.");
  await expect(card).toContainText("You have none here yet.");

  await page.evaluate(() => Object.assign(window, { refuses: false }));
  await page.getByRole("button", { name: /^Use the one that ends in ELFx/ }).click();
  await expect(card).toContainText(/It ends in ELFx\. What your computers earn goes to it from Today, \d{1,2}:\d{2}.* on\. Nothing is sent before\./);
  await expect(page.getByText(/Your new wallet is used from Today, \d{1,2}:\d{2}.* on, and nothing is sent before\./)).toBeVisible();
  await expect(card.getByRole("alert")).toHaveCount(0);
  expect(sent[2]).toMatchObject({ wallet: HIS, number: "n-1" });

  await card.getByRole("button", { name: /^Disconnect/ }).click();
  await list(page).getByRole("button", { name: "Disconnect" }).click();
  await expect(card).toContainText("You have none here yet.");
  expect(sent[3]).toEqual({ id: "7" });
});

test("the wallet from before comes back by going back to it alone", async ({ page, context }) => {
  await withPhantom(page);
  await asOwner(page, context, undefined, {
    "earnings/wallet": {
      network: "devnet",
      wallet: { id: "8", address: BEFORE, set_at: soon(), usable_at: soon(), usable: false, before: HIS },
    },
  });
  await page.goto(EARNINGS);
  await page.getByRole("button", { name: "Connect another wallet" }).click();
  await list(page).getByRole("button", { name: /Phantom/ }).click();
  await page.waitForFunction(() => (window as unknown as { phantom: { solana: { isConnected: boolean } } }).phantom.solana.isConnected);
  await expect(page.getByRole("button", { name: "Undo, back to the one that ends in ELFx" })).toBeVisible();
  await expect(page.getByRole("button", { name: /^Use / })).toHaveCount(0);
});

test("on a phone it leads into the wallet's own browser", async ({ browser, baseURL }) => {
  const context = await browser.newContext({
    baseURL,
    viewport: { width: 390, height: 844 },
    userAgent: "Mozilla/5.0 (iPhone; CPU iPhone OS 26_1 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/26.1 Mobile/15E148 Safari/604.1",
  });
  const page = await context.newPage();
  await asOwner(page, context);
  await page.goto(EARNINGS);
  const link = page.getByRole("link", { name: "Open this page in Phantom" });
  await expect(link).toHaveAttribute(
    "href",
    `https://phantom.com/ul/browse/${encodeURIComponent(baseURL + EARNINGS)}?ref=${encodeURIComponent(baseURL!)}`,
  );
  await context.close();
});
