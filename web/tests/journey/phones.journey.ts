/**
 * Somebody who comes for the first time and has nothing but an app on his device: he signs in, makes a
 * phone with that app, gets GRID, uses it, closes it, puts another app on it, finds it as he left it on
 * another Mac, and his balance goes down until nothing is left. Then he pays, and the phone opens by itself.
 * With the real services and a real browser. The Mac is this test (tests/demo/stage.ts), an administrator's grant stands
 * for the first purchase, and tests/journey/services.ts for the page of Ping.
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

test("a new customer uses his own app on a phone until his GRID are used up, and pays for more", async () => {
  test.setTimeout(600_000);
  const context = await browser.newContext({ viewport: { width: 1440, height: 900 } });
  context.setDefaultTimeout(60_000);
  const wrong: string[] = [];
  context.on("weberror", (e) => wrong.push(e.error().message));
  const page = await context.newPage();
  const phonesPage = `${grid.webUrl}/phones`;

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
  await expect(page.getByRole("alert").filter({ hasText: "They cannot be shown right now. They are not lost." }), "there is no service for them yet").toBeVisible();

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

  // Whoever has no phone comes to the page that makes one.
  await page.goto(phonesPage);
  await expect(page).toHaveURL(`${phonesPage}/new?workspace=${workspace}`);
  await expect(page.getByText("iPhones are not open for your account yet.")).toBeVisible();
  await expect(page.getByRole("button", { name: "Buy for 2 dollars and open it" })).toBeVisible();
  const file = page.getByLabel("File with the app");
  const says = page.locator("form").getByRole("alert");
  await file.setInputFiles(forRealIPhone());
  await expect(says).toContainText("Ask your tool to build it “for ioGrid”");
  await file.setInputFiles({ name: "Shop.app.zip", mimeType: "application/zip", buffer: phones.apps.ios });
  await expect(says).toContainText("“Shop.app.zip” is no app for an Android.");
  await keep(page, "1-refused");

  // Enough for three minutes, and for a day of what is saved on it. The page sees it by itself.
  const grant = await fetch(`${grid.billing.url}/v1/credit/grants`, {
    method: "POST",
    headers: { Authorization: `Bearer ${grid.token}` },
    body: JSON.stringify({ id: randomUUID(), workspace_id: workspace, amount: "1600000000", by: "a test", reason: "instead of a purchase" }),
  });
  expect(grant.ok, await grant.text()).toBe(true);
  const opens = page.getByRole("button", { name: "Open it", exact: true });
  await expect(opens).toBeVisible({ timeout: 40_000 });
  await expect(page.getByText("You have 1.6 GRID")).toBeVisible();
  await expect(page.getByText(/^0\.5 GRID \(4 cents\) a minute for the first 20 minutes of a day, then 0\.01\./)).toBeVisible();
  await file.setInputFiles({ name: "Shop.apk", mimeType: "application/octet-stream", buffer: Buffer.from("this is no app at all") });
  await opens.click();
  await expect(says).toContainText(/There is no app for this phone in “Shop\.apk”|“Shop\.apk” does not go on it/);

  // It goes on its way, and the phone opens with it. This browser gives no window of its own, so it opens in the tab.
  await file.setInputFiles({ name: "Shop.apk", mimeType: "application/octet-stream", buffer: phones.apps.android });
  await keep(page, "2-his-app");
  await page.evaluate(() => void (window.open = () => null));
  await opens.click();
  await expect(page).toHaveURL(new RegExp(`/phone/[0-9a-f]{32}\\?workspace=${workspace}$`));
  expect(phones.asked.filter((a) => a.startsWith("PUT ")).at(-1)).toMatch(/^PUT \/v1\/phones\/apps\/[0-9a-f-]+$/);
  const phone = page;
  await expect(phone.getByRole("progressbar", { name: "How far it is" })).toBeAttached();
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
  const used = phone.getByTestId("used");
  await expect(used).toContainText("0.5 GRID so far", { timeout: 40_000 });

  // It is saved while he uses it, and once more when he pauses it. The balance has gone down.
  const list = await context.newPage();
  await list.goto(phonesPage);
  const card = list.getByRole("article", { name: "My Android phone" });
  await expect(card).toContainText("Open, 1 minute so far");
  const about = await context.newPage();
  await about.goto(phonesPage);
  await about.getByRole("link", { name: "About it My Android phone" }).click();
  await expect(about.getByText(/^It is saved every five minutes, and when you pause it\. Last at /)).toBeVisible({ timeout: 40_000 });
  // A minute, and what is saved on it for today as soon as that is charged.
  await expect(about.getByText(/You have (1\.1|1) GRID/)).toBeVisible({ timeout: 40_000 });
  await keep(about, "6-goes-down");
  // And the statement says why: what was given, less the line of the phone that runs.
  const billing = await page.context().newPage();
  await billing.goto(`${new URL(page.url()).origin}/balance?workspace=${workspace}`);
  const statement = (its: Page) => its.getByTestId("history").locator("li.led:not(.hd)");
  await expect(billing.getByTestId("available")).toHaveText(/^(1\.1|1)$/);
  await expect(statement(billing).first()).toContainText("Open for one minute so far.");
  await expect(statement(billing).first()).toContainText("−0.5");
  await expect(statement(billing).filter({ hasText: "+1.6" })).toBeVisible();
  await keep(billing, "6-statement");
  await billing.close();
  await phone.getByRole("button", { name: "Pause", exact: true }).click();
  await expect(phone.getByRole("heading", { name: "My Android phone is paused." })).toBeVisible();
  await expect(phone.getByText(/^Saved at .*\. Its apps and their files stay, open apps are closed\.$/)).toBeVisible({ timeout: 40_000 });
  expect(await mac.ended, "it has saved, and the Mac is free again").toBe(0);
  expect(mac.said()).toContain("a new phone");
  await expect(about.getByText(/^Paused at .*\. Its apps and their files stay, open apps are closed\.$/)).toBeVisible({ timeout: 40_000 });
  await expect(about.getByText(/You have (1\.1|1|0\.6|0\.5) GRID/)).toBeVisible({ timeout: 40_000 });
  await keep(about, "6-saved");

  // One more app. A newer version of the first one takes its place, and what is saved in it stays.
  const apps = about.getByRole("list", { name: "Apps on it" }).getByRole("listitem");
  const another = about.getByLabel("File with the app");
  const adds = async (name: string, buffer: Buffer) => {
    await about.getByRole("button", { name: "Bring an app" }).click();
    await another.setInputFiles({ name, mimeType: "application/octet-stream", buffer });
  };
  await adds("Cinema.apk", phones.apps.another);
  await expect(about.getByText("“Cinema” is there the next time you open the phone.")).toBeVisible();
  await adds("Shop-2.apk", phones.apps.android);
  await expect(about.getByText("“Shop” is there the next time you open the phone.")).toBeVisible();
  await expect(apps.locator("b")).toHaveText(["Shop", "Cinema"]);
  await adds("Shop.app.zip", phones.apps.ios);
  await expect(about.getByRole("alert").filter({ hasText: "no app for an Android" })).toBeVisible();
  await about.getByRole("button", { name: "Not now" }).click();
  await keep(about, "6-two-apps");
  await about.close();

  // Another Mac, and nobody has touched anything: he sees what he left.
  const [again] = await Promise.all([list.waitForEvent("popup"), card.getByRole("button", { name: "Open My Android phone" }).click()]);
  const next = await phones.mac();
  await expect(screenOf(again)).toBeVisible({ timeout: 60_000 });
  await expect(again.getByRole("status").first()).toHaveText("My Android phone is running.");
  await shows(again, "home", "the home screen comes first");
  await screenOf(again).click(); // where his apps are
  await shows(again, "tapped", "the app is as he left it");
  expect(next.said()).toMatch(/goes on after [1-9][0-9]* events/);
  await keep(again, "6-as-he-left-it");

  // Nothing left: the phone is paused, all is saved, and one press pays and goes on.
  await expect(again.getByRole("heading", { name: "Your GRID are used up." })).toBeVisible({ timeout: 200_000 });
  await expect(again.getByText(/^Saved at .*\. Its apps and their files stay, open apps are closed\.$/)).toBeVisible({ timeout: 20_000 });
  await expect(card).toContainText("Paused, your GRID are used up", { timeout: 20_000 });
  await expect(card.getByRole("link", { name: "Buy to open My Android phone" })).toBeVisible();
  expect(await next.ended, "the Mac is free again").toBe(0);
  await keep(again, "7-used-up");
  await keep(list, "8-used-up");
  await again.getByRole("button", { name: "Buy 25 GRID, and it goes on" }).click();
  await again.waitForURL(`${grid.ping.url}/pay/*`);
  await again.getByRole("button", { name: "Pay", exact: true }).click();
  await again.waitForURL(/\/phone\/[0-9a-f]{32}\?/);
  const third = await phones.mac();
  await expect(screenOf(again)).toBeVisible({ timeout: 60_000 });
  await keep(again, "7-paid-and-open");
  await expect(card).toContainText(/^.*Open, /, { timeout: 20_000 });
  await card.getByRole("button", { name: "Pause My Android phone" }).click();
  await expect(card).toContainText(/Paused \d/, { timeout: 40_000 });
  expect(await third.ended, "the Mac is free again").toBe(0);

  // What is saved in it was charged for this day, once, however often the phone was saved. (Around midnight by UTC: for two days.)
  const paid = await page.context().newPage();
  const stored = statement(paid).filter({ hasText: /Kept for (a day, 1 GB|2 days)\./ });
  await expect(async () => {
    await paid.goto(`${new URL(page.url()).origin}/balance?workspace=${workspace}`);
    await expect(stored).toContainText(/−0\.[12]/, { timeout: 5_000 });
  }).toPass({ timeout: 90_000 });
  await keep(paid, "9-saved-data");
  await paid.close();

  // The app stays with him, for the next phone too.
  await list.getByRole("link", { name: "New phone" }).click();
  await list.getByRole("button", { name: "Take one that is here already" }).click();
  await list.getByRole("list", { name: "Apps that are here" }).getByRole("button", { name: "Take it Shop.apk" }).click();
  await list.getByText("Its name, and how long it stays").click();
  await list.getByLabel("Its name").fill("The second");
  await expect(list.getByRole("button", { name: "Open it", exact: true })).toBeEnabled();
  await list.evaluate(() => void (window.open = () => null));
  await list.getByRole("button", { name: "Open it", exact: true }).click();
  await expect(list.getByRole("heading", { level: 1 })).toContainText("The second");
  const fourth = await phones.mac();
  await expect(list.getByRole("application", { name: "Screen of The second" })).toBeVisible({ timeout: 60_000 });
  await list.getByRole("button", { name: "Pause", exact: true }).click();
  await expect(list.getByRole("heading", { name: "The second is paused." })).toBeVisible();
  expect(await fourth.ended, "the Mac is free again").toBe(0);

  // And a phone without any app: one press more than the way to it, and nothing to bring.
  await list.goto(phonesPage);
  await list.getByRole("link", { name: "New phone" }).click();
  await list.getByText("Its name, and how long it stays").click();
  await list.getByLabel("Its name").fill("Empty");
  await list.evaluate(() => void (window.open = () => null));
  await list.getByRole("button", { name: "Open it", exact: true }).click();
  const empty = list.getByRole("application", { name: "Screen of Empty" });
  /** Its own colours, by the same recording. */
  const has = async (part: keyof typeof COLOURS, why: string) => {
    const bar = () => empty.evaluate((c: HTMLCanvasElement) => [...c.getContext("2d", { willReadFrequently: true })!.getImageData(8, 8, 1, 1).data].slice(0, 3));
    await expect.poll(async () => (await bar()).every((v, i) => Math.abs(v - COLOURS[part][i]!) < 12), `${why}: "${part}"`).toBe(true);
  };
  const ends = async (mac: { ended: Promise<number | null> }) => {
    await list.getByRole("button", { name: "Pause", exact: true }).click();
    await expect(list.getByRole("heading", { name: "Empty is paused." })).toBeVisible();
    await expect(list.getByText(/^Saved at .*\. Its apps and their files stay, open apps are closed\.$/)).toBeVisible({ timeout: 40_000 });
    expect(await mac.ended, "the Mac is free again").toBe(0);
  };
  const fifth = await phones.mac();
  await expect(empty).toBeVisible({ timeout: 60_000 });
  await has("home", "it has a home screen");
  await empty.click();
  await list.waitForTimeout(1_000);
  await has("home", "there is no app under his finger");
  await keep(list, "10-without-an-app");
  await ends(fifth);

  // His first app comes, is there at the next opening, and goes again.
  const alone = await context.newPage();
  await alone.goto(phonesPage);
  await alone.getByRole("link", { name: "About it Empty" }).click();
  await expect(alone.getByText("Its browser, its settings and what else comes with an Android. No app that you brought.")).toBeVisible();
  await alone.getByRole("button", { name: "Bring an app" }).click();
  await alone.getByRole("button", { name: "Take one that is here already" }).click();
  await alone.getByRole("list", { name: "Apps that are here" }).getByRole("button", { name: "Take it Shop.apk" }).click();
  const its = alone.getByRole("list", { name: "Apps on it" }).getByRole("listitem");
  await expect(its.locator("b")).toHaveText(["Shop"]);
  await list.getByRole("button", { name: "Open it again" }).click();
  const sixth = await phones.mac();
  await expect(empty).toBeVisible({ timeout: 60_000 });
  await has("home", "the home screen comes first");
  await empty.click();
  await has("start", "his first app opens from there");
  await ends(sixth);
  await its.getByRole("button", { name: "Take it off Shop" }).click();
  await alone.waitForTimeout(500);
  await alone.getByRole("dialog").getByRole("button", { name: "Take it off" }).click();
  await expect(alone.getByText(/No app that you brought\.$/)).toBeVisible();
  await keep(alone, "11-his-last-app-is-off");
  await list.getByRole("button", { name: "Open it again" }).click();
  const seventh = await phones.mac();
  await expect(empty).toBeVisible({ timeout: 60_000 });
  await has("home", "the phone is there without it");
  await ends(seventh);
  await alone.close();

  expect(wrong).toEqual([]);
  await context.close();
});
