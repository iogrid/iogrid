/**
 * Somebody shows his app to a friend: he makes the link himself, the friend opens it in another browser without an
 * account, and the minutes are paid from the balance of the first. He sees that somebody has it open, closes it there,
 * and ends the link. With the real services and real browsers. The Mac is this test (tests/demo/stage.ts).
 *
 * It needs what services.ts needs, and scripts/with-s3.sh around it.
 */
import { randomBytes, randomUUID } from "node:crypto";
import path from "node:path";

import AxeBuilder from "@axe-core/playwright";
import { chromium, devices, expect, test, type Browser, type BrowserContextOptions, type Page } from "@playwright/test";

import { openPhone, starts } from "../demo/pages";
import { startPhones, type Stage } from "../demo/stage";
import { type Installation, openLink, startInstallation } from "./services";
import { followsTheDevice } from "../look";

const now = Date.now().toString(36);
const LINK = /http:\/\/localhost:\d+\/api\/auth\/callback\/nodemailer\?[^\s"<>]+/;
const LINKS = "/api/v1/customer/links";

let grid: Installation;
let phones: Stage;
let browser: Browser;
test.beforeAll(async () => {
  test.setTimeout(400_000);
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
});

const keep = (page: Page, name: string) =>
  process.env.DEMO_PICTURES ? page.screenshot({ path: path.join(process.env.DEMO_PICTURES, `show-${name}.png`), fullPage: true }) : undefined;

/** Light and dark, on a computer and on a mobile: nothing is wider than the page, and everybody can use it. */
async function looksRight(page: Page, name: string) {
  const before = page.viewportSize()!;
  for (const [width, height] of [[1280, 900], [390, 844]] as const)
    for (const colorScheme of ["light", "dark"] as const) {
      await page.setViewportSize({ width, height });
      await page.emulateMedia({ colorScheme, reducedMotion: "reduce" });
      const what = `${name}, ${width}, ${colorScheme}`;
      expect(await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth), `${what}: wider than the page`).toBeLessThanOrEqual(0);
      const { violations } = await new AxeBuilder({ page }).setLegacyMode().withTags(["wcag2a", "wcag2aa", "wcag21a", "wcag21aa", "wcag22aa"]).analyze();
      expect(violations.map((v) => `${v.id}: ${v.nodes.map((n) => n.target).join(", ")}`), what).toEqual([]);
      await page.evaluate(() => window.scrollTo(0, 0));
      await keep(page, `${name}-${width}-${colorScheme}`);
    }
  await page.setViewportSize(before);
  await page.emulateMedia({ colorScheme: null, reducedMotion: null });
}

/** Somebody signs in with his mail address. He gets a balance of his own. */
async function somebody(name: string, options: BrowserContextOptions = {}) {
  const context = await browser.newContext({ viewport: { width: 1280, height: 900 }, ...options });
  await followsTheDevice(context);
  context.setDefaultTimeout(60_000);
  const page = await context.newPage();
  const email = `${name}.${now}@example.org`;
  await page.goto(`${grid.webUrl}/phones`);
  await page.getByLabel("Your mail address").fill(email);
  await page.getByRole("button", { name: "Send me the link" }).click();
  await page.waitForURL(/\/in\?.*type=email/);
  await openLink(page, await grid.link(email, LINK));
  await expect(page).toHaveURL(`${grid.webUrl}/phones`);
  const workspace = await page.evaluate(async () => {
    const r = await fetch("/api/customer/workspaces/init", { method: "POST" });
    return ((await r.json()) as { workspace_id: string }).workspace_id;
  });
  return { context, page, workspace };
}

test("somebody shows his app to a friend, pays for his minutes, and ends it", async () => {
  test.setTimeout(500_000);
  const { context, page, workspace } = await somebody("maker", { permissions: ["clipboard-read", "clipboard-write"] });
  const wrong: string[] = [];
  context.on("weberror", (e) => wrong.push(e.error().message));
  const asked: string[] = [];
  context.on("request", (r) => asked.push(r.url()));

  // Only now is it known for whom the Mac of this test works.
  phones = await startPhones(
    { site: grid.webUrl, ledger: { BILLING_SVC_URL: grid.billing.url, PROVIDERS_SVC_URL: grid.providers.url, IOGRID_SERVICE_TOKEN: grid.token, BUILD_GATEWAY_STATIC_WORKSPACE: workspace } },
    { BUILD_GATEWAY_PHONES_KEY: randomBytes(32).toString("hex"), BUILD_GATEWAY_DEMO_DIRECT: "off" },
  );
  await Promise.all([grid.web.stop(), grid.gateway.stop()]);
  await Promise.all([grid.web.start({ IOGRID_BUILD_URL: phones.outside }), grid.gateway.start({ BUILD_GATEWAY_URL: phones.builds.url })]);

  const grant = await fetch(`${grid.billing.url}/v1/credit/grants`, {
    method: "POST",
    headers: { Authorization: `Bearer ${grid.token}` },
    body: JSON.stringify({ id: randomUUID(), workspace_id: workspace, amount: "50000000000", by: "a test", reason: "instead of a purchase" }),
  });
  expect(grant.ok, await grant.text()).toBe(true);

  // A build of his is done. Somebody else has made a link to it with a key: he sees and ends that one, too.
  const older = await phones.link("android");
  await page.goto(`${grid.webUrl}/phones`);
  const list = page.getByRole("list", { name: "Shown to others" });
  await expect(list.getByRole("listitem")).toContainText(["Shop, not opened yet"]);
  await list.getByRole("button", { name: "End it the link to Shop" }).click();
  await page.getByRole("dialog", { name: "End the link to Shop?" }).getByRole("button", { name: "End the link" }).click();
  await expect(page.getByText("The link to Shop is ended.")).toBeVisible();

  // His builds say what became of them, and lead on. A key is made, shown once and ended.
  await page.goto(`${grid.webUrl}/builds`);
  const builds = page.getByRole("list", { name: "Builds" }).getByRole("listitem");
  await expect(builds).toHaveCount(1);
  await expect(builds).toContainText("app for Android");
  await expect(builds).toContainText(/Done\. Its file stays here.*from main/);
  await page.getByLabel("What is the new key for?").fill("a tool");
  await page.getByRole("button", { name: "Make a key" }).click();
  await expect(page.getByRole("group", { name: "The key “a tool”" })).toBeVisible();
  await looksRight(page, "0-builds");
  await page.getByRole("button", { name: "End it a tool" }).click();
  await looksRight(page, "0-end-a-key");
  await page.getByRole("dialog").getByRole("button", { name: "End the key" }).click();
  await expect(page.getByText("The key “a tool” is ended.")).toBeVisible();
  await expect(page.getByText("No key yet")).toBeVisible();

  // What he has before anybody opens his app: the build is paid.
  const has = async () => {
    await page.goto(`${grid.webUrl}/balance?workspace=${workspace}`);
    return Number(await page.getByTestId("available").innerText());
  };
  await expect.poll(has, { timeout: 60_000 }).toBeGreaterThan(40);
  const before = await has();
  await page.goto(`${grid.webUrl}/builds`);

  // It says what it costs before he makes a link. Then it goes in one press.
  await builds.getByRole("link", { name: /^Show it to others/ }).click();
  await expect(page.getByRole("heading", { level: 1, name: /^Show app-release-unsigned to others$/ })).toBeVisible();
  await expect(page.getByRole("radio", { name: /As long as they like/ })).toBeChecked();
  await expect(page.getByText("You pay 0.5 GRID for each minute that they have it open")).toBeVisible();
  await looksRight(page, "1-make");
  await expect(() => page.getByRole("radio", { name: /With a limit/ }).check({ force: true, timeout: 2_000 })).toPass();
  await expect(page.getByText("You pay at most 25 GRID")).toBeVisible();
  await looksRight(page, "2-limits");
  await page.getByRole("radio", { name: /As long as they like/ }).check({ force: true });
  // On a mobile, with a finger that presses twice: the address comes only once, and nothing under it leads away.
  await page.setViewportSize({ width: 390, height: 844 });
  const under = (await page.getByRole("button", { name: "Make the link" }).boundingBox())!;
  const at = [under.x + under.width / 2, under.y + under.height / 2] as const;
  await page.mouse.click(...at);
  await expect(page.getByRole("heading", { level: 1, name: "Send this link." })).toBeFocused();
  await page.mouse.click(...at);
  await page.waitForTimeout(1_200);
  await page.mouse.click(...at);
  await page.waitForTimeout(500);
  await expect(page.getByRole("heading", { level: 1, name: "Send this link." })).toBeVisible();
  await page.setViewportSize({ width: 1280, height: 900 });
  await looksRight(page, "3-made");
  await page.getByRole("button", { name: "Copy" }).click();
  await expect(page.getByRole("button", { name: "Copied" })).toBeVisible();
  const link = await page.evaluate(() => navigator.clipboard.readText());
  expect(link).toMatch(new RegExp(`^${grid.webUrl}/demo#[\\w.-]{20,}$`));
  const secret = new URL(link).hash.slice(1);
  expect(new URL(page.url()).hash).toBe("");
  expect(new URL(page.url()).pathname).toMatch(/^\/show\/[0-9a-f-]+$/);
  await page.getByRole("link", { name: "Done" }).click();
  await expect(list.getByRole("listitem")).toContainText(["Shop, not opened yet"]);
  await expect(list).toContainText("The link works until you end it.");

  // The friend has a mobile and no account. One press, and the app is there.
  const friend = await browser.newContext({ ...devices["Pixel 7"], defaultBrowserType: undefined } as BrowserContextOptions);
  const his = await friend.newPage();
  const visits = async () => {
    await his.goto("about:blank");
    await his.goto(link);
    const phone = await openPhone(his, starts(his));
    const mac = await phones.mac();
    await expect(phone.getByRole("application", { name: "Screen of Shop" })).toBeVisible({ timeout: 60_000 });
    return mac;
  };
  const mac = await visits();
  const row = list.getByRole("listitem");
  await expect(row).toContainText("Shop, opened once", { timeout: 40_000 });
  await expect(row).toContainText(/1 minute, 0\.5 GRID\. Somebody opened it at .* and has it open now\./, { timeout: 40_000 });
  await looksRight(page, "4-shown");

  // Nobody else sees, makes or ends his links. For whoever is not in his team there is nothing.
  const visit = await page.evaluate(async (at) => ((await (await fetch(at)).json()) as { links: { id: string; open: { id: string } }[] }).links[0]!, `${LINKS}?workspace_id=${workspace}`);
  const other = await somebody("other");
  const calls = [
    ["GET", `${LINKS}?workspace_id=${workspace}`],
    ["POST", LINKS, { workspace_id: workspace, build_id: visit.id, artifact: "x" }],
    ["DELETE", `${LINKS}/${visit.id}?workspace_id=${workspace}`],
    ["DELETE", `${LINKS}/${visit.id}/visits/${visit.open.id}?workspace_id=${workspace}`],
    // With his own balance, he does not reach the link of another one either.
    ["DELETE", `${LINKS}/${visit.id}?workspace_id=${other.workspace}`],
    ["DELETE", `${LINKS}/${visit.id}/visits/${visit.open.id}?workspace_id=${other.workspace}`],
  ] as const;
  const answers = (who: Page) =>
    who.evaluate(async (all) => {
      const got: number[] = [];
      for (const [method, at, body] of all) got.push((await fetch(at, { method, ...(body && { body: JSON.stringify(body), headers: { "Content-Type": "application/json" } }) })).status);
      return got;
    }, calls);
  expect(await answers(other.page), "somebody else").toEqual([404, 404, 404, 404, 404, 404]);
  await other.context.close();
  // The page of a shown app may ask only for its own phone, so somebody without an account asks from the first page.
  const nobody = await browser.newPage();
  await nobody.goto(grid.webUrl);
  expect(await answers(nobody), "somebody without an account").toEqual([401, 401, 401, 401, 401, 401]);
  await nobody.close();
  await expect(his.getByRole("application", { name: "Screen of Shop" }), "it is still open").toBeVisible();

  // He closes it there. The link still works, and what it cost stays.
  await row.getByRole("button", { name: "End it the link to Shop" }).click();
  await looksRight(page, "5-end");
  await page.getByRole("dialog", { name: "Somebody has Shop open." }).getByRole("button", { name: "Close it there" }).click();
  await expect(page.getByText("Shop is closed there. The link still works.")).toBeVisible();
  await expect(his.getByText("This demo has been ended.").filter({ visible: true }).first()).toBeVisible({ timeout: 40_000 });
  expect(await mac.ended, "the Mac is free again").toBe(0);
  await expect(row).toContainText(/Shop, opened once.* GRID\. The link works until you end it\./, { timeout: 40_000 });

  // Once more, and now the whole link ends: whoever has it open is out, and it opens nothing any more.
  const again = await visits();
  await expect(row).toContainText("Shop, opened 2 times", { timeout: 40_000 });
  await expect(row).toContainText("has it open now", { timeout: 40_000 });
  const shown = Number(/([\d.]+) GRID/.exec(await row.innerText())![1]);
  await row.getByRole("button", { name: "End it the link to Shop" }).click();
  await page.getByRole("dialog").getByRole("button", { name: "End the link" }).click();
  await expect(page.getByText("The link to Shop is ended.")).toBeVisible();
  expect(await again.ended, "the Mac is free again").toBe(0);
  await expect(list).toHaveCount(0, { timeout: 40_000 });
  await his.goto("about:blank");
  await his.goto(link);
  await starts(his).click();
  await expect(his.getByText("This link has expired.").filter({ visible: true }).first()).toBeVisible();

  // It is paid from his balance, and what was shown is what was charged.
  await expect.poll(async () => before - (await has()), { timeout: 60_000 }).toBeLessThanOrEqual(3);
  const paid = before - (await has());
  expect(paid, `${paid} GRID for two visits`).toBeGreaterThanOrEqual(Math.max(1, shown));

  // The link is a secret: nobody was asked with it, and no service has written it down.
  expect([...asked, ...phones.asked].filter((a) => a.includes(secret))).toEqual([]);
  expect((grid.log() + phones.log()).includes(secret), "in no line of a log").toBe(false);
  expect((grid.log() + phones.log()).includes(new URL(older).hash.slice(1))).toBe(false);
  expect(wrong).toEqual([]);
  await friend.close();
  await context.close();
});
