/**
 * Somebody who comes for the first time and has nothing but an app on his device: he signs in, makes a
 * phone with that app, gets tokens, uses it, closes it, puts another app on it, finds it as he left it on
 * another machine, and his balance goes down until nothing is left. With the real services and a real browser. The Mac is this test (tests/demo/stage.ts), and an administrator's
 * grant stands for the purchase.
 *
 * It needs what services.ts needs, and scripts/with-s3.sh around it.
 */
import { execFileSync } from "node:child_process";
import { randomBytes, randomUUID } from "node:crypto";
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import path from "node:path";

import { chromium, expect, test, type Browser, type Page } from "@playwright/test";

import { startPhones, type Stage } from "../demo/stage";
import { type Installation, openLink, startInstallation } from "./services";

const EMAIL = `phone.owner.${Date.now().toString(36)}@example.org`;
const LINK = /http:\/\/localhost:\d+\/api\/auth\/callback\/nodemailer\?[^\s"<>]+/;

/** The bar at the top of each part of the recording (tests/demo/record.mjs). */
const COLOURS = { home: [31, 41, 55], start: [66, 87, 245], tapped: [18, 128, 92] };

let grid: Installation;
let phones: Stage;
let browser: Browser;
let tmp: string;
test.beforeAll(async () => {
  test.setTimeout(400_000);
  tmp = mkdtempSync(path.join(tmpdir(), "phones-"));
  // The whole browser: the small one that Playwright takes by itself has no decoder for the picture.
  browser = await chromium.launch({ channel: "chromium" });
  grid = await startInstallation([]);
});
// eslint-disable-next-line no-empty-pattern
test.afterEach(({}, info) => {
  if (info.status !== info.expectedStatus) console.log(grid?.log(), phones?.log());
});
test.afterAll(async () => {
  await browser?.close();
  await phones?.stop();
  await grid?.stop();
  rmSync(tmp, { recursive: true, force: true });
});

const keep = (page: Page, name: string) =>
  process.env.DEMO_PICTURES ? page.screenshot({ path: path.join(process.env.DEMO_PICTURES, `real-${name}.png`) }) : undefined;

/** An app as a developer hands it to a real iPhone. */
function forRealIPhone(): string {
  const app = path.join(tmp, "Payload/Shop.app");
  mkdirSync(app, { recursive: true });
  writeFileSync(path.join(app, "Info.plist"), "<plist><array><string>iPhoneOS</string></array></plist>");
  writeFileSync(path.join(app, "Shop"), "a program");
  execFileSync("python3", ["-m", "zipfile", "-c", "Shop.ipa", "Payload"], { cwd: tmp });
  return path.join(tmp, "Shop.ipa");
}

test("a new customer uses his own app on a phone until his tokens are used up", async () => {
  test.setTimeout(600_000);
  const context = await browser.newContext({ viewport: { width: 1440, height: 900 } });
  const wrong: string[] = [];
  context.on("weberror", (e) => wrong.push(e.error().message));
  const page = await context.newPage();
  const phonesPage = `${grid.webUrl}/customer/phones`;

  // He is asked who he is, and comes back to where he was going.
  await page.goto(phonesPage);
  await page.getByLabel("Your mail address").fill(EMAIL);
  await page.getByRole("button", { name: "Send me the link" }).click();
  await page.waitForURL(/\/in\?.*type=email/);
  const link = await grid.link(EMAIL, LINK);
  await openLink(page, link);
  await expect(page).toHaveURL(phonesPage);
  const workspace = await page.evaluate(async () => {
    const r = await fetch("/api/customer/workspaces/init", { method: "POST" });
    return ((await r.json()) as { workspace_id: string }).workspace_id;
  });
  await expect(page.getByRole("alert").filter({ hasText: "Your phones cannot be shown right now." }), "there is no service for them yet").toBeVisible();

  // Only now is it known for whom the Mac of this test works. His workspace may not have iPhones.
  phones = await startPhones(
    {
      site: grid.webUrl,
      ledger: {
        BILLING_SVC_URL: grid.billing.url,
        PROVIDERS_SVC_URL: grid.providers.url,
        IOGRID_SERVICE_TOKEN: grid.token,
        BUILD_GATEWAY_STATIC_WORKSPACE: workspace,
      },
    },
    {
      BUILD_GATEWAY_PHONES_IPHONE_WORKSPACES: randomUUID(),
      BUILD_GATEWAY_PHONES_KEY: randomBytes(32).toString("hex"),
      BUILD_GATEWAY_PHONES_WHOLE: "android",
      BUILD_GATEWAY_DEMO_DIRECT: "off",
    },
  );
  await Promise.all([grid.web.stop(), grid.gateway.stop()]);
  await Promise.all([grid.web.start({ IOGRID_BUILD_URL: phones.outside }), grid.gateway.start({ BUILD_GATEWAY_URL: phones.builds.url })]);

  await page.goto(phonesPage);
  await expect(page.getByText("For now your phones are Android phones.")).toBeVisible();
  const file = page.getByLabel("File with the app");
  const make = page.getByRole("button", { name: "Make the phone" });
  const says = page.locator("form").getByRole("alert");
  await file.setInputFiles(forRealIPhone());
  await make.click();
  await expect(says).toHaveText("This package is for real iPhones. A phone in the browser needs the simulator version.");
  await file.setInputFiles({ name: "Shop.app.zip", mimeType: "application/zip", buffer: phones.apps.ios });
  await make.click();
  await expect(says).toHaveText("iPhones are not open for your workspace yet. Android phones are.");
  await file.setInputFiles({ name: "Shop.apk", mimeType: "application/octet-stream", buffer: Buffer.from("this is no app at all") });
  await make.click();
  await expect(says).toHaveText(/We found no app in this file|This file is damaged/);
  await keep(page, "1-refused");

  await file.setInputFiles({ name: "Shop.apk", mimeType: "application/octet-stream", buffer: phones.apps.android });
  await make.click();
  const card = page.getByRole("article", { name: "My Android phone" });
  await expect(card).toBeVisible();
  expect(phones.asked.filter((a) => a.startsWith("PUT ")).at(-1)).toMatch(/^PUT \/v1\/phones\/apps\/[0-9a-f-]+$/);
  await expect(card.getByRole("link", { name: "Buy tokens to open it" })).toHaveAttribute("href", `/customer/billing?workspace=${workspace}`);
  await keep(page, "2-no-tokens");

  // Enough for three minutes, and for a day of what is saved in it. The page sees it by itself.
  const grant = await fetch(`${grid.billing.url}/v1/credit/grants`, {
    method: "POST",
    headers: { Authorization: `Bearer ${grid.token}` },
    body: JSON.stringify({ id: randomUUID(), workspace_id: workspace, amount: "1600000000", by: "a test", reason: "instead of a purchase" }),
  });
  expect(grant.ok, await grant.text()).toBe(true);
  const open = card.getByRole("button", { name: "Open", exact: true });
  await expect(open).toBeVisible({ timeout: 40_000 });
  // 1.6 GRID are three whole minutes at 0.5 GRID, with or without the 0.1 GRID for what is saved.
  await expect(card).toContainText(
    "0.5 GRID a minute for the first 20 minutes of a day, then 0.01 GRID a minute, counted from the moment your phone is there. You have 1.6 GRID for phones, enough for 3 minutes.",
  );
  await keep(page, "3-tokens");

  const [phone] = await Promise.all([page.waitForEvent("popup"), open.click()]);
  await expect(phone.getByRole("progressbar", { name: "Start of the phone" })).toBeVisible();
  await keep(phone, "4-waits");
  const mac = await phones.mac();
  const screenOf = (of: Page) => of.getByRole("application", { name: "Screen of My Android phone" });
  const screen = screenOf(phone);
  await expect(screen).toBeVisible({ timeout: 60_000 });
  /** Which part of the recording is on the glass. The first picture of a part is a little off, so the same digits do not come twice. */
  const shows = async (of: Page, part: keyof typeof COLOURS, why: string) => {
    const bar = () =>
      screenOf(of).evaluate((c: HTMLCanvasElement) => [...c.getContext("2d", { willReadFrequently: true })!.getImageData(8, 8, 1, 1).data].slice(0, 3));
    await expect.poll(async () => (await bar()).every((v, i) => Math.abs(v - COLOURS[part][i]!) < 12), `${why}: "${part}"`).toBe(true);
  };
  await expect(phone.getByRole("status").first()).toHaveText("My Android phone is running.");
  await shows(phone, "home", "the home screen comes first");
  await screen.click();
  await shows(phone, "start", "his app opens from there");
  await screen.click();
  await shows(phone, "tapped", "he does something in it");
  await keep(phone, "5-open");

  // It is saved while he uses it, and once more when he pauses it. The balance has gone down.
  await expect(card.getByRole("status")).toHaveText(/^Running/);
  await expect(card).toContainText("What you do in it is saved every five minutes, and when you pause it. Saved last at ", { timeout: 40_000 });
  // A minute, and what is saved in it for today as soon as that is charged.
  await expect(card).toContainText(/You have (1\.1|1) GRID/, { timeout: 40_000 });
  await keep(page, "6-goes-down");
  // And the statement says why: what was given, less the line of the phone that runs.
  const billing = await page.context().newPage();
  await billing.goto(`${new URL(page.url()).origin}/customer/billing?workspace=${workspace}`);
  await expect(billing.getByTestId("available")).toHaveText(/^(1\.1|1) GRID$/);
  await expect(billing.getByTestId("runs")).toContainText(/Phone in the browser, runs since .*1 minute so far/);
  await expect(billing.getByTestId("runs")).toContainText("−0.5 GRID");
  await expect(billing.getByTestId("line").filter({ hasText: "+1.6 GRID" })).toBeVisible();
  await keep(billing, "6-statement");
  await billing.close();
  await card.getByRole("button", { name: "Pause", exact: true }).click();
  await expect(card).toContainText("It opens as you left it.", { timeout: 40_000 });
  expect(await mac.ended, "it has saved, and the Mac is free again").toBe(0);
  expect(mac.said()).toContain("a new phone");
  await expect(card).toContainText(/You have (1\.1|1|0\.6|0\.5) GRID/, { timeout: 40_000 });
  await keep(page, "6-saved");

  // One more app. A newer version of the first one takes its place, and what is saved in it stays.
  const apps = card.getByRole("list", { name: "Apps of My Android phone" }).getByRole("listitem");
  const adds = async (name: string, buffer: Buffer) => {
    await card.getByRole("button", { name: "Add an app" }).click();
    await file.setInputFiles({ name, mimeType: "application/octet-stream", buffer });
    await card.getByRole("button", { name: "Add it" }).click();
  };
  await adds("Cinema.apk", phones.apps.another);
  await expect(card).toContainText("“Cinema” is added. It is there the next time you open the phone.");
  await adds("Shop-2.apk", phones.apps.android);
  await expect(card).toContainText("“Shop” is added.");
  await expect(apps).toHaveText([/^Shop/, /^Cinema/]);
  await card.getByRole("button", { name: "Add an app" }).click();
  await file.setInputFiles({ name: "Shop.app.zip", mimeType: "application/zip", buffer: phones.apps.ios });
  await card.getByRole("button", { name: "Add it" }).click();
  await expect(card.getByRole("alert")).toHaveText("iPhones are not open for your workspace yet. Android phones are.");
  await card.getByRole("button", { name: "Cancel" }).click();
  await keep(page, "6-two-apps");

  // Another machine, and nobody has touched anything: he sees what he left.
  const [again] = await Promise.all([page.waitForEvent("popup"), open.click()]);
  const next = await phones.mac();
  await expect(screenOf(again)).toBeVisible({ timeout: 60_000 });
  await expect(again.getByRole("status").first()).toHaveText("My Android phone is running.");
  await shows(again, "home", "the home screen comes first");
  await screenOf(again).click(); // where his apps are
  await shows(again, "tapped", "the app is as he left it");
  expect(next.said()).toMatch(/goes on after [1-9][0-9]* events/);
  await keep(again, "6-as-he-left-it");

  // Nothing left: the phone is paused, and the way goes on to buying.
  await expect(card.getByRole("status")).toHaveText("Paused. Your tokens are used up.", { timeout: 200_000 });
  if (!again.isClosed()) {
    await expect(again.getByRole("heading", { name: "Your tokens are used up." })).toBeVisible();
    await expect(again.getByText(/^Saved at .*\. It opens as you left it\.$/)).toBeVisible({ timeout: 20_000 });
    await keep(again, "7-used-up");
  }
  await expect(card, "also what he did last").toContainText("It opens as you left it.");
  await expect(card.getByRole("link", { name: "Buy tokens to open it" })).toBeVisible();
  await keep(page, "8-used-up");
  expect(await next.ended, "the Mac is free again").toBe(0);

  // What is saved in it was charged for this day, once, however often the phone was saved. (Around midnight by UTC: for two days.)
  const paid = await page.context().newPage();
  const stored = paid.getByTestId("line").filter({ hasText: /What is saved in (a phone, kept for a day, 1 GB|your phones, kept for 2 days)/ });
  await expect(async () => {
    await paid.goto(`${new URL(page.url()).origin}/customer/billing?workspace=${workspace}`);
    await expect(stored).toContainText(/−0\.[12] GRID/, { timeout: 5_000 });
  }).toPass({ timeout: 90_000 });
  await keep(paid, "9-saved-data");
  await paid.close();

  // The app stays with him, for the next phone too.
  await page.getByRole("button", { name: "New phone" }).click();
  await page.getByLabel("An app that is here already").check();
  await expect(page.getByLabel("App", { exact: true })).toContainText("Shop.apk, from your device on");
  await page.getByLabel(/^Name/).fill("The second");
  await page.getByRole("button", { name: "Make the phone" }).click();
  await expect(page.getByRole("article", { name: "The second" })).toBeVisible();

  expect(wrong).toEqual([]);
  await context.close();
});
