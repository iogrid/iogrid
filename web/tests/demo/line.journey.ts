/**
 * Nothing on the way to a phone ends it: not the line of its machine, not a new version of the relay, not a
 * build-gateway that is away. A visitor sees what he had, and goes on with it. Real is what is real in stage.ts.
 */
import path from "node:path";
import { setTimeout as sleep } from "node:timers/promises";

import { expect, test, type Browser, type BrowserContextOptions, type Page } from "@playwright/test";

import { startStage, type Stage } from "./stage";

/** The colour of the bar at the top of each part of the recording (record.mjs). */
const COLOURS = { start: [66, 87, 245], tapped: [18, 128, 92], typed: [138, 75, 0] };

let stage: Stage;
test.beforeAll(async () => {
  test.setTimeout(300_000);
  stage = await startStage({ BUILD_GATEWAY_DEMO_DIRECT: "off" });
});
test.afterAll(() => stage?.stop());
// eslint-disable-next-line no-empty-pattern
test.afterEach(({}, info) => {
  if (info.status !== info.expectedStatus) console.log(stage?.log());
});

const glass = (page: Page) => page.getByRole("application", { name: "Screen of Shop" });
const look = (page: Page) =>
  glass(page).evaluate((c: HTMLCanvasElement) => {
    const g = c.getContext("2d")!;
    const all = g.getImageData(0, 0, c.width, c.height).data;
    let sum = 0;
    for (let i = 0; i < all.length; i += 4) sum = (sum * 31 + all[i]!) | 0;
    return { bar: [...g.getImageData(8, 8, 1, 1).data].slice(0, 3), sum };
  });
const shows = (page: Page, part: keyof typeof COLOURS, when: string) =>
  expect
    .poll(async () => (await look(page)).bar.every((v, i) => Math.abs(v - COLOURS[part][i]!) < 12), { message: `"${part}" ${when}`, timeout: 20_000 })
    .toBe(true);
const isLive = async (page: Page, when: string) => {
  const { sum } = await look(page);
  await expect.poll(async () => (await look(page)).sum !== sum, `the picture moves ${when}`).toBe(true);
};
const keep = (page: Page, name: string) =>
  process.env.DEMO_PICTURES ? page.screenshot({ path: path.join(process.env.DEMO_PICTURES, `${name}.png`) }) : undefined;

async function phone(browser: Browser, start = "Start", options: BrowserContextOptions = {}) {
  const context = await browser.newContext(options);
  const page = await context.newPage();
  await page.goto(await stage.link());
  await page.getByRole("button", { name: start }).click();
  const mac = await stage.mac();
  await expect(glass(page)).toBeVisible({ timeout: 30_000 });
  await shows(page, "start", "at the start");
  return { context, page, mac };
}

test("a phone goes on where it was, whatever breaks on the way to it", async ({ browser }) => {
  test.setTimeout(240_000);
  const { context, page, mac } = await phone(browser);
  await glass(page).click();
  await shows(page, "tapped", "after a touch"); // what is in the phone: a new one begins with "start"

  // The line of the machine, for five seconds.
  const restoring = page.locator("p:not([role])", { hasText: /^We are restoring the connection to the phone\./ });
  stage.lines.machine(false);
  await expect(restoring).toBeVisible();
  await keep(page, "line-away");
  await glass(page).click({ force: true }); // lost, and he was told so
  await sleep(5_000);
  stage.lines.machine(true);
  await expect(restoring).toBeHidden({ timeout: 30_000 });
  await shows(page, "tapped", "after a break");
  await isLive(page, "after a break");
  await glass(page).press("h");
  await shows(page, "typed", "after a key after the break");
  await keep(page, "line-back");

  // A new version of the relay.
  await stage.demos.stop("SIGTERM");
  await stage.demos.start();
  await shows(page, "typed", "with a new relay");
  await isLive(page, "with a new relay");
  await glass(page).click();
  await shows(page, "tapped", "after a touch with the new relay");

  // One that falls over: the next one gets the phone when the lease of 30 s is over.
  await stage.demos.stop();
  await stage.demos.start();
  await expect(async () => isLive(page, "after a crash of the relay")).toPass({ timeout: 45_000 });
  await shows(page, "tapped", "after a crash of the relay");

  // Longer than the lease.
  await stage.builds.stop();
  await sleep(40_000);
  await isLive(page, "without build-gateway");
  await glass(page).press("h");
  await shows(page, "typed", "after a key without build-gateway");
  await stage.builds.start();
  await sleep(12_000);
  await isLive(page, "with build-gateway again");
  await shows(page, "typed", "with build-gateway again");

  await page.getByRole("button", { name: "End the demo" }).click();
  await page.getByRole("button", { name: "End it" }).click();
  await expect(page.getByRole("heading", { name: "You have ended the demo." })).toBeVisible();
  expect(await mac.ended, "the script on the Mac ends by itself").toBe(0);
  expect(mac.said(), "no key in the log").not.toContain(mac.key);
  await context.close();
});

test("a Mac whose connection is away for long: the page says so, and he may end the phone", async ({ browser }) => {
  test.setTimeout(300_000);
  const { context, page, mac } = await phone(browser, "Open", { viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true });
  await glass(page).tap();
  await shows(page, "tapped", "after a touch");
  stage.lines.machine(false);
  const away = page.locator("p:not([role])", { hasText: /^The Mac that has this phone has lost its connection\./ });
  await expect(away).toBeVisible({ timeout: 150_000 });
  await keep(page, "line-away-long");

  // Whoever loads the page again reads the same, and the phone is his when the connection is there.
  await page.reload();
  await expect(page.getByText(/^The Mac that has this phone has lost its connection\./).last()).toBeVisible();
  await expect(page.getByRole("heading", { name: "Shop", exact: true })).toBeVisible();
  await expect(page.getByRole("progressbar")).toHaveCount(0);
  await keep(page, "line-away-reload");
  stage.lines.machine(true);
  await shows(page, "tapped", "after more than two minutes");
  await isLive(page, "after more than two minutes");

  stage.lines.machine(false);
  await expect(away).toBeVisible({ timeout: 150_000 });
  await away.getByRole("button", { name: "End it" }).tap();
  await page.getByRole("dialog").getByRole("button", { name: "End it" }).tap();
  await expect(page.getByRole("heading", { name: "You have ended the demo." })).toBeVisible();
  stage.lines.machine(true); // the machine hears it only now
  expect(await mac.ended, "the script on the Mac ends by itself").toBe(0);
  await context.close();
});
