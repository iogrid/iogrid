/**
 * A customer and his phones, on a computer and on a mobile: a new one with an app from his device,
 * open, pause, rename, delete, bring back. The built page in Chromium, with a stand-in for the
 * services (below) and for the relay and the device (pretend-phone.ts). The same way with the real
 * services is tests/journey/phones.journey.ts.
 */
import { mkdir } from "node:fs/promises";
import http from "node:http";
import type { AddressInfo } from "node:net";
import path from "node:path";
import { setTimeout as sleep } from "node:timers/promises";

import AxeBuilder from "@axe-core/playwright";
import { chromium, devices, expect, test, type Browser, type BrowserContext, type Page } from "@playwright/test";

import { when, type AppOnPhone, type Phone, type PhoneCredit } from "../../src/lib/phones";
import type { Platform } from "../../src/lib/platform";
import { signIn } from "../session";
import { dot, lines, press } from "./pages";
import { PretendPhone } from "./pretend-phone";
import { startWebsite } from "./stage";

const WORKSPACE = "18c9fd5d-0000-4000-8000-000000000001";
const LAPTOP = { width: 1440, height: 900 };
const grid = (n: number) => String(BigInt(Math.round(n * 10)) * 100_000_000n);
const id = (n: number) => n.toString(16).padStart(32, "0");

let web: Awaited<ReturnType<typeof startWebsite>>;
let store: Awaited<ReturnType<typeof startStore>>;
test.beforeAll(async () => {
  test.setTimeout(120_000);
  store = await startStore();
  web = await startWebsite(store.url);
  process.env.PLAYWRIGHT_BASE_URL = web.site;
});
test.afterAll(async () => {
  await web?.stop();
  store?.stop();
});

/** Takes the file of a browser, not faster than `rate` bytes in a second. */
async function startStore() {
  const got: { url: string; permit?: string; bytes: number }[] = [];
  let rate = Infinity;
  const server = http.createServer(async (req, res) => {
    const headers = {
      "access-control-allow-origin": req.headers.origin ?? "",
      "access-control-allow-headers": "authorization, content-type",
      "access-control-allow-methods": "PUT",
      "content-type": "application/json",
    };
    if (req.method === "OPTIONS") return void res.writeHead(204, headers).end();
    let bytes = 0;
    for await (const chunk of req) {
      bytes += (chunk as Buffer).length;
      if (rate < Infinity) await sleep(((chunk as Buffer).length / rate) * 1000);
    }
    got.push({ url: req.url!, permit: req.headers.authorization, bytes });
    res.writeHead(201, headers).end(JSON.stringify({ build_id: id(900), artifact: "Corner-shop.apk", app: "Corner shop", platform: "android" }));
  });
  await new Promise<void>((listens) => server.listen(0, "127.0.0.1", listens));
  return {
    url: `http://127.0.0.1:${(server.address() as AddressInfo).port}`,
    got,
    slow: (bytesInASecond: number) => (rate = bytesInASecond),
    stop: () => (server.closeAllConnections(), server.close()),
  };
}

/** A picture of the page for a person to look at. */
const keep = async (page: Page, name: string) => {
  if (!process.env.DEMO_PICTURES) return;
  await mkdir(process.env.DEMO_PICTURES, { recursive: true });
  await page.screenshot({ path: path.join(process.env.DEMO_PICTURES, `${name}.png`) });
};

async function accessible(page: Page, what: string) {
  await page.mouse.move(1, 1); // a main button under the pointer is too pale, on every page of the website
  const { violations } = await new AxeBuilder({ page })
    .include("main") // the frame around it is that of the website
    .setLegacyMode()
    .withTags(["wcag2a", "wcag2aa", "wcag21a", "wcag21aa", "wcag22aa"])
    .analyze();
  expect(violations.map((v) => `${v.id}: ${v.nodes.map((n) => n.target).join(", ")}`), what).toEqual([]);
}

const DEVICES = {
  computer: { viewport: LAPTOP },
  mobile: devices["Pixel 7"],
  iphone: { ...devices["iPhone 13"], defaultBrowserType: undefined },
} as const;

const onPhone = (n: number, name: string, waits?: boolean): AppOnPhone => ({ id: id(700 + n), app: name, build_id: id(800 + n), artifact: `${name}.apk`, waits });

/** Somebody who is signed in, and the services as far as he sees them. */
async function customer(browser: Browser, on: keyof typeof DEVICES, tokens = 100, kind: Platform = "android") {
  const context: BrowserContext = await browser.newContext(DEVICES[on]);
  await signIn(context, { id: "11111111-1111-4111-8111-111111111111", email: "ada@example.org" });
  const device = await PretendPhone.start(browser, kind);
  const phones: Phone[] = [];
  const credit = { balance: grid(tokens), available: grid(tokens), reserved: "0", used: "0", frozen: false, prices_per_minute: { ios: grid(0.5), android: grid(0.5) } } satisfies PhoneCredit & Record<string, unknown>;
  const said: string[] = [];
  const chosen: unknown[] = [];
  const wrong: string[] = [];
  let openings = 0;
  let sent = "";
  let refuses: [number, string] | undefined;
  context.on("weberror", (e) => wrong.push(`error: ${e.error().message}`));
  context.on("console", (m) => {
    // The browser itself tells about each answer that is a no.
    if (m.type() === "error" && !m.text().startsWith("Failed to load resource")) wrong.push(`${m.text()} ${m.location().url}`);
  });

  const pause = (p: Phone, reason: string) => {
    if (p.state !== "running") return;
    Object.assign(p, { state: "paused", opening: undefined, last: { at: new Date().toISOString(), reason } });
    device.tell({ ...device.now, t: "demo", state: "ended", reason });
    device.now = { ...device.now, state: "starting", reason: undefined };
    if (!p.stays) phones.splice(phones.indexOf(p), 1); // the service keeps no temporary phone whose opening is over
  };
  await context.route(`${web.site}/api/**`, async (route) => {
    const request = route.request();
    const { pathname } = new URL(request.url());
    if (pathname === "/api/customer/workspaces/init") return route.fulfill({ json: { workspace_id: WORKSPACE, workspaces: [{ id: WORKSPACE, name: "Ada" }] } });
    if (!pathname.startsWith("/api/v1/customer/phones")) return route.fallback();
    const body = (request.postDataJSON() ?? {}) as Record<string, string | boolean>;
    const [, which, step, third] = pathname.replace("/api/v1/customer/phones", "").split("/");
    const about = phones.find((p) => p.id === which);
    const method = request.method();
    if (method !== "GET") said.push(`${method} ${[which === about?.id && about ? about.name : which, step].filter(Boolean).join("/")}`);
    if (step === "open") chosen.push(request.postDataJSON());
    if (refuses && method === "POST") {
      const [status, error] = refuses;
      refuses = undefined;
      return route.fulfill({ status, json: { error } });
    }
    if (which === "apps") {
      if (method === "GET") return route.fulfill({ json: { apps: [], most_bytes: 250 << 20 } });
      sent = (body.file_name as string).replace(/\.\w+$/, "").replaceAll("-", " ");
      return route.fulfill({ status: 201, json: { url: `${store.url}/v1/phones/apps/${id(900)}`, permit: "a.permit" } });
    }
    if (!which) {
      if (method === "GET") return route.fulfill({ json: { phones: phones.map((p, i) => ({ apps: [onPhone(i, p.app)], ...p })), platforms: [kind], keeps_data: [kind], whole: [kind], credit } });
      const made: Phone = { id: id(phones.length + 1), name: (body.name as string) || "Corner shop", app: "Corner shop", platform: "android", stays: !body.temporary, keeps_data: !body.temporary, state: "paused" };
      phones.push(made);
      return route.fulfill({ status: 201, json: made });
    }
    if (!about) return route.fulfill({ status: 404, json: { error: "not_found" } });
    if (method === "PATCH") about.name = body.name as string;
    if (method === "DELETE" && !step) {
      pause(about, "paused");
      Object.assign(about, { state: "deleted", gone_at: "2027-01-02T10:00:00Z" });
    }
    if (step === "apps") {
      about.apps ??= [onPhone(0, about.app)];
      if (method === "DELETE") about.apps = about.apps.filter((a) => a.id !== third);
      else about.apps = [...about.apps, { ...onPhone(about.apps.length + 1, sent, about.state === "running"), build_id: body.build_id as string, artifact: body.artifact as string }];
      return route.fulfill({ json: about });
    }
    if (step === "pause") pause(about, "paused");
    if (step === "bring-back") Object.assign(about, { state: "paused", gone_at: undefined });
    if (step === "open") {
      const fresh = about.state !== "running";
      if (fresh) {
        openings += 1;
        await device.whole((about.apps ?? [about]).map((a) => a.app));
        Object.assign(about, { state: "running", opening: { ...device.now, number: openings, state: "running", picture_at: new Date(Date.now() - 125_000).toISOString() } });
      }
      return route.fulfill({ status: fresh ? 201 : 200, json: { id: `d${openings}`, viewer_key: "k".repeat(43), ...device.now } });
    }
    return method === "DELETE" || step === "pause" ? route.fulfill({ status: 204 }) : route.fulfill({ json: about });
  });
  await context.routeWebSocket(/\/v1\/demos\/d\d+\/view$/, (socket) => {
    device.meet(socket);
  });
  const page = await context.newPage();
  await page.goto(`${web.site}/customer/phones`);
  return {
    context,
    page,
    device,
    phones,
    credit,
    said,
    chosen,
    openings: () => openings,
    refuse: (status: number, code: string) => (refuses = [status, code]),
    pause,
    async end() {
      await context.close();
      await device.stop();
      expect(wrong, "errors in the browser").toEqual([]);
    },
  };
}

const card = (page: Page, name = "Corner shop") => page.getByRole("article", { name });
const glass = (page: Page, name = "Corner shop") => page.getByRole("application", { name: `Screen of ${name}` });
const app = (megabytes: number, name = "Corner-shop.apk") => ({ name, mimeType: "application/octet-stream", buffer: Buffer.alloc(megabytes << 20, 7) });
const field = (page: Page) => page.getByLabel("File with the app");

for (const on of ["computer", "mobile", "iphone"] as const) {
  test(`${on}: from nothing to a phone that is used, paused and opened again`, async () => {
    const browser = await chromium.launch({ channel: "chromium" });
    const his = await customer(browser, on);
    const { page } = his;
    await expect(page.getByRole("heading", { name: "New phone" })).toBeVisible();
    await expect(page.getByText("For now your phones are Android phones.")).toBeVisible();
    await accessible(page, "the page without a phone");
    await keep(page, `${on}-1-new`);
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth), "nothing is wider than the page").toBe(true);

    his.refuse(422, "app_for_real_iphone");
    await field(page).setInputFiles(app(1, "Shop.ipa"));
    await page.getByRole("button", { name: "Make the phone" }).click();
    await expect(page.getByRole("alert").filter({ hasText: "real iPhones" })).toHaveText("This package is for real iPhones. A phone in the browser needs the simulator version.");
    await keep(page, `${on}-2-refused`);

    store.slow(6 << 20);
    store.got.length = 0;
    await field(page).setInputFiles(app(24));
    await page.getByRole("button", { name: "Make the phone" }).click();
    const bar = page.getByRole("progressbar");
    await expect.poll(async () => Number(await bar.getAttribute("aria-valuenow"))).toBeGreaterThan(30);
    expect(Number(await bar.getAttribute("aria-valuenow"))).toBeLessThan(100);
    await bar.scrollIntoViewIfNeeded();
    await keep(page, `${on}-3-sending`);
    await expect(card(page)).toBeVisible({ timeout: 30_000 });
    expect(store.got).toEqual([{ url: `/v1/phones/apps/${id(900)}`, permit: "Bearer a.permit", bytes: 24 << 20 }]);
    const open = card(page).getByRole("button", { name: "Open", exact: true });
    await expect(open).toBeFocused();
    await expect(card(page)).toContainText("What you do in it is saved.");
    await expect(card(page)).toContainText("0.5 GRID for each started minute, counted from the moment your phone is there. You have 100 GRID for phones, enough for 200 minutes.");
    await accessible(page, "the page with a phone");
    await keep(page, `${on}-4-phone`);

    // Straight from the click to the app, without a second "Open".
    const its = on === "computer" ? (await Promise.all([page.waitForEvent("popup"), open.click()]))[0] : (await open.click(), page);
    await expect(glass(its)).toBeVisible();
    await expect(dot(its)).toBeVisible();
    expect(new URL(its.url()).pathname).toBe(`/phone/${his.phones[0]!.id}`);
    expect(his.openings()).toBe(1);
    await keep(its, `${on}-5-open`);
    const whole = await glass(its).boundingBox();
    const room = await its.evaluate(() => ({ width: window.innerWidth, height: window.innerHeight }));
    expect(Math.min(room.width - whole!.width, room.height - whole!.height), "it fills the screen").toBeLessThanOrEqual(2);

    // Loaded again, it goes on.
    await its.reload();
    await expect(glass(its)).toBeVisible();
    expect(his.openings()).toBe(1);

    if (on === "computer") {
      his.credit.balance = his.credit.available = grid(14.5);
      await expect(card(page)).toContainText("Running for 2 minutes");
      await expect(card(page).getByRole("link", { name: "Buy tokens" })).toHaveAttribute("href", `/customer/billing?workspace=${WORKSPACE}`);
      await keep(page, `${on}-6-runs`);
      const [closed] = await Promise.all([its.waitForEvent("close"), card(page).getByRole("button", { name: "Pause" }).click()]);
      expect(closed).toBe(its);
    } else {
      await dot(its).click();
      await expect(its.getByRole("dialog")).toBeVisible();
      await expect(its.getByTestId("used")).toContainText("3 minutes so far: 1.5 GRID. You have 100 GRID for phones, enough for 200 minutes.");
      await keep(its, `${on}-6-menu`);
      await its.keyboard.press("Escape");
      await press(its, "Pause the phone");
      await keep(its, `${on}-7-question`);
      // The stand-in for the relay does not end anything by itself.
      const heard = expect.poll(() => his.device.said.some((m) => m.t === "end")).toBe(true);
      await its.getByRole("button", { name: "Pause it" }).click();
      await heard;
      his.pause(his.phones[0]!, "ended_by_visitor");
      await expect(its.getByRole("heading", { name: "Your phone is paused." })).toBeVisible();
      await accessible(its, "the end");
      await keep(its, `${on}-8-paused`);
      await its.getByRole("link", { name: "All my phones" }).click();
    }
    await expect(card(page).getByRole("status")).toHaveText("Paused");
    await expect(card(page).getByRole("button", { name: "Pause" })).toHaveCount(0);

    const again = on === "computer" ? (await Promise.all([page.waitForEvent("popup"), open.click()]))[0] : (await open.click(), page);
    await expect(glass(again)).toBeVisible();
    expect(his.openings()).toBe(2);
    await his.end();
    await browser.close();
  });
}

for (const on of ["computer", "mobile"] as const) {
  test(`${on}: the network is gone while the phone is open`, async () => {
    const CUT = "No connection. Your phone goes on and uses tokens.";
    const browser = await chromium.launch({ channel: "chromium" });
    const his = await customer(browser, on);
    his.phones.push({ id: id(1), name: "Corner shop", app: "Corner shop", platform: "android", stays: true, state: "paused" });
    await his.page.reload();
    const open = card(his.page).getByRole("button", { name: "Open", exact: true });
    const its = on === "computer" ? (await Promise.all([his.page.waitForEvent("popup"), open.click()]))[0] : (await open.click(), his.page);
    await expect(glass(its)).toBeVisible();
    await expect(its).toHaveTitle(/^Corner shop is ready/);
    const seen = (text: string) => its.locator("p:not([role=status])").filter({ hasText: text, visible: true });
    const says = seen(CUT);
    const touches = () => his.device.said.filter((m) => m.t === "touch").length;
    const tap = async () => {
      const at = (await glass(its).boundingBox())!;
      await its.mouse.click(at.x + at.width / 2, at.y + at.height / 2);
    };
    // The page finds it out by itself: here no browser tells it that the network is gone.
    await expect.poll(async () => (await tap(), touches())).toBeGreaterThan(0);
    await its.waitForTimeout(2_000);

    his.device.quiet = true;
    await expect(says).toBeVisible({ timeout: 7_000 });
    await expect(its).toHaveTitle(/^No connection/);
    await accessible(its, "without a network");
    await keep(its, `${on}-13-no-network`);
    const before = touches();
    await tap();

    his.device.quiet = false;
    await expect(says).toHaveCount(0, { timeout: 20_000 });
    await expect(its).toHaveTitle(/^Corner shop is ready/);
    expect(touches(), "what he tapped meanwhile does not arrive later").toBe(before);
    await tap();
    await expect.poll(touches).toBe(before + 2);

    his.device.quiet = true;
    await expect(says).toBeVisible({ timeout: 7_000 });
    await its.getByRole("button", { name: "Pause it" }).click();
    await its.getByRole("dialog").getByRole("button", { name: "Pause it" }).click();
    await expect(seen("Your phone is not paused yet")).toBeVisible();
    await keep(its, `${on}-14-pause-not-heard`);
    his.device.quiet = false;
    await expect.poll(() => his.device.said.some((m) => m.t === "end"), { timeout: 20_000 }).toBe(true);
    const gone = on === "computer" ? its.waitForEvent("close") : undefined;
    his.pause(his.phones[0]!, "ended_by_visitor");
    if (on === "mobile") await expect(its.getByRole("heading", { name: "Your phone is paused." })).toBeVisible();
    await gone;
    await his.end();
    await browser.close();
  });
}

for (const on of ["computer", "mobile"] as const) {
  test(`${on}: two open phones share the tokens, one can buy beside a phone, and a temporary one goes for good`, async () => {
    const browser = await chromium.launch({ channel: "chromium" });
    const his = await customer(browser, on, 6.5);
    const { page, phones } = his;
    const about = { app: "Corner shop", platform: "android" } as const;
    phones.push({ ...about, id: id(1), name: "Corner shop", stays: false, state: "paused" });
    phones.push({ ...about, id: id(2), name: "Second", stays: true, state: "paused" });
    await page.reload();
    const open = card(page).getByRole("button", { name: "Open", exact: true });
    const its = on === "computer" ? (await Promise.all([page.waitForEvent("popup"), open.click()]))[0] : (await open.click(), page);
    await expect(glass(its)).toBeVisible();
    Object.assign(phones[1]!, { state: "running", opening: { ...phones[0]!.opening, number: 2 } });

    his.device.tell({ t: "warning", reason: "no_credit", seconds: 300 });
    const warning = its.locator("p[role=status]").filter({ hasText: "This phone ends", visible: true });
    await expect(warning).toHaveText("This phone ends in about 5 minutes: your tokens are nearly used up. Buying keeps this phone open.");
    await accessible(its, "nearly without tokens");
    await keep(its, `${on}-15-warning`);
    // Billing opens beside the phone, and that stays.
    const [billing] = await Promise.all([his.context.waitForEvent("page"), its.getByRole("link", { name: "Buy tokens" }).filter({ visible: true }).click()]);
    await expect(billing).toHaveURL(new RegExp(`/customer/billing\\?workspace=${WORKSPACE}$`));
    await billing.close();
    await expect(glass(its)).toBeVisible();

    await dot(its).click();
    await expect(its.getByTestId("used")).toContainText("Two phones are open: together 1 GRID a minute. You have 6.5 GRID for phones, enough for 6 minutes.");
    await accessible(its, "the menu with two phones");
    await keep(its, `${on}-16-menu-of-two`);
    await its.keyboard.press("Escape");

    const list = on === "computer" ? page : await his.context.newPage();
    await list.goto(`${web.site}/customer/phones`);
    await expect(list.getByText(/^Two phones are open/)).toContainText("together 1 GRID a minute. You have 6.5 GRID for phones, enough for 6 minutes.");
    await expect(list.getByText(/enough for/)).toHaveCount(1);
    await accessible(list, "two open phones");
    await keep(list, `${on}-17-two-phones`);

    await card(list).getByRole("button", { name: "Pause" }).click();
    await expect(list.getByRole("dialog", { name: "Pause “Corner shop”?" })).toContainText("It is temporary, so it goes for good. Its app is still here.");
    await accessible(list, "the question before a temporary phone goes");
    await keep(list, `${on}-18-pause-temporary`);
    await list.getByRole("button", { name: "Pause it" }).click();
    await expect(list.getByText("“Corner shop” was temporary and is gone. Its app is still here.")).toBeVisible();
    await expect(card(list)).toHaveCount(0);
    await keep(list, `${on}-19-temporary-gone`);
    await expect(its.getByRole("heading", { name: "This phone was temporary and is gone." })).toBeVisible();
    await accessible(its, "the end of a temporary phone");
    await keep(its, `${on}-20-gone`);
    await his.end();
    await browser.close();
  });
}

for (const [on, kind] of [["computer", "ios"], ["mobile", "android"], ["iphone", "ios"]] as const) {
  test(`${on}: his phone begins at its home screen, and has as many apps as he puts on it`, async () => {
    const browser = await chromium.launch({ channel: "chromium" });
    const his = await customer(browser, on, 100, kind);
    const { page, phones } = his;
    phones.push({ id: id(1), name: "For Ada", app: "Corner shop", platform: kind, stays: true, keeps_data: true, state: "paused", apps: [onPhone(1, "Corner shop"), onPhone(2, "Notes")] });
    await page.reload();
    const hers = (list: Page) => card(list, "For Ada");
    const rows = (list: Page) => hers(list).getByRole("list", { name: "Apps of For Ada" }).getByRole("listitem");
    await expect(rows(page)).toHaveCount(2);
    await accessible(page, "the apps of a phone");

    // One more, from his device.
    await hers(page).getByRole("button", { name: "Add an app" }).click();
    await field(page).setInputFiles(app(1, kind === "ios" ? "Cinema.zip" : "Cinema.apk"));
    await accessible(page, "one more app");
    await keep(page, `${on}-21-add`);
    await hers(page).getByRole("button", { name: "Add it" }).click();
    await expect(rows(page)).toHaveCount(3);
    await expect(hers(page)).toContainText("“Cinema” is added. It is there the next time you open the phone.");
    await expect(hers(page).getByRole("button", { name: "Add an app" })).toBeFocused();
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth), "nothing is wider than the page").toBe(true);
    await accessible(page, "it is added");
    await keep(page, `${on}-22-apps`);

    // His home screen, one of the apps, and home again.
    const open = hers(page).getByRole("button", { name: "Open", exact: true });
    const its = on === "computer" ? (await Promise.all([page.waitForEvent("popup"), open.click()]))[0] : (await open.click(), page);
    const picture = glass(its, "For Ada");
    await expect(picture).toBeVisible();
    await expect(its).toHaveTitle(/^For Ada is ready/);
    await its.waitForTimeout(1_000);
    await keep(its, `${on}-23-home-screen`);
    const at = (await picture.boundingBox())!;
    await its.mouse.click(at.x + at.width * 0.62, at.y + 72 * (at.width / his.device.size.width) * 2 + 20);
    await its.waitForTimeout(700);
    await keep(its, `${on}-24-an-app`);
    await dot(its).click();
    await expect(lines(its).first()).toHaveText("Home");
    expect((await lines(its).allInnerTexts()).includes("Back")).toBe(kind === "android");
    await expect(its.getByRole("button", { name: "Start the app again" })).toHaveCount(0);
    await accessible(its, "the menu of a whole phone");
    await keep(its, `${on}-25-menu`);
    await its.getByRole("button", { name: "Home", exact: true }).click();
    await expect.poll(() => his.device.said.filter((m) => m.t === "button")).toEqual([expect.objectContaining({ name: "home" })]);
    await expect(picture).toBeFocused();

    // What he has copied on his own device: with the keys of a computer, and by the menu.
    const long = `https://example.org/${"long/".repeat(100)}?end`;
    const typed = () => his.device.said.flatMap((m) => (m.t === "text" ? [m.text] : [])).join("");
    await his.context.grantPermissions(["clipboard-read", "clipboard-write"], { origin: web.site });
    await its.evaluate((text) => navigator.clipboard.writeText(text), long);
    if (on === "computer") {
      // On the picture, and on the button that has the focus after the menu was open: there it used to be lost.
      for (const has of [picture, its.getByRole("button", { name: "Menu", exact: true })]) {
        await has.press("ControlOrMeta+v");
        await expect.poll(typed).toBe(long);
        his.device.said.length = 0;
      }
    }
    await press(its, "Paste text");
    await expect.poll(typed).toBe(long);
    await his.context.clearPermissions();
    await press(its, "Open a link");
    await its.getByRole("dialog").getByRole("textbox").fill("example.org");
    await accessible(its, "the field for a link or a page");
    await keep(its, `${on}-28-link`);
    await its.getByRole("button", { name: "Open the link" }).click();
    await expect.poll(() => his.device.said.at(-1)).toEqual(expect.objectContaining({ t: "link", link: "https://example.org/" }));
    await expect(its.getByText(/^The link is open\./)).toBeInViewport({ ratio: 1 });

    // While it is open, on the page with all phones.
    const list = on === "computer" ? page : await his.context.newPage();
    if (on !== "computer") await list.goto(`${web.site}/customer/phones`);
    await hers(list).getByRole("button", { name: "Add an app" }).click();
    await expect(hers(list)).toContainText("Your phone is open. The app is there the next time you open it.");
    await field(list).setInputFiles(app(1, kind === "ios" ? "Books.zip" : "Books.apk"));
    await hers(list).getByRole("button", { name: "Add it" }).click();
    await expect(rows(list).nth(3)).toContainText("There the next time you open the phone.");
    Object.assign(phones[0]!.apps![1]!, { not_installed: true });
    await expect(rows(list).nth(1)).toContainText("It could not be installed the last time.", { timeout: 10_000 });
    await rows(list).nth(0).getByRole("button", { name: "Remove Corner shop" }).click();
    await expect(list.getByRole("dialog", { name: "Remove “Corner shop”?" })).toContainText("with all that is saved in it");
    await accessible(list, "the question before an app goes");
    await keep(list, `${on}-26-remove`);
    await list.getByRole("button", { name: "Remove it" }).click();
    await expect(rows(list)).toHaveCount(3);
    await accessible(list, "what is there the next time, and what was not installed");
    await keep(list, `${on}-27-open`);
    expect(his.said.filter((s) => s.includes("apps"))).toEqual(["POST apps", "POST For Ada/apps", "POST apps", "POST For Ada/apps", "DELETE For Ada/apps"]);
    await his.end();
    await browser.close();
  });
}

test("the address of a phone alone opens nothing, and nobody sees it who is not signed in", async () => {
  const browser = await chromium.launch({ channel: "chromium" });
  const his = await customer(browser, "mobile");
  his.phones.push({ id: id(1), name: "Corner shop", app: "Corner shop", platform: "android", stays: true, state: "paused" });
  const address = `${web.site}/phone/${id(1)}?workspace=${WORKSPACE}`;
  await his.page.goto(address);
  await expect(his.page.getByRole("heading", { name: "Corner shop" })).toBeVisible();
  await expect(his.page.getByRole("button", { name: "Open" })).toBeVisible();
  await accessible(his.page, "the door");
  await keep(his.page, "mobile-9-by-its-address");
  expect(his.openings()).toBe(0);
  await his.context.clearCookies();
  await his.page.goto(address);
  await expect(his.page).toHaveURL(new RegExp(`/account\\?callbackUrl=${encodeURIComponent(`/phone/${id(1)}?workspace=${WORKSPACE}`)}$`));
  await his.end();
  await browser.close();
});

test("without tokens the button leads to buying; rename, delete and bring back", async () => {
  const browser = await chromium.launch({ channel: "chromium" });
  for (const on of ["computer", "mobile"] as const) {
    const his = await customer(browser, on, 0);
    const { page } = his;
    his.phones.push({ id: id(1), name: "Corner shop", app: "Corner shop", platform: "android", stays: true, state: "paused", last: { at: "2026-12-26T00:00:00Z", reason: "no_credit" } });
    his.phones.push({ id: id(2), name: "Second", app: "Corner shop", platform: "android", stays: true, state: "paused" });
    await page.reload();
    await expect(card(page).getByRole("link", { name: "Buy tokens to open it" })).toHaveAttribute("href", `/customer/billing?workspace=${WORKSPACE}`);
    await expect(card(page).getByRole("status")).toHaveText("Paused. Your tokens are used up.");
    await accessible(page, "without tokens");
    await keep(page, `${on}-10-no-tokens`);

    await card(page).getByRole("button", { name: "Rename" }).click();
    await page.getByLabel("Name of the phone").fill("For Ada");
    await page.keyboard.press("Enter");
    await expect(card(page, "For Ada")).toBeVisible();
    await card(page, "For Ada").getByRole("button", { name: "Delete" }).click();
    await accessible(page, "the question");
    await keep(page, `${on}-11-delete`);
    await page.getByRole("button", { name: "Delete it" }).click();
    await expect(card(page, "For Ada")).toHaveCount(0);
    await keep(page, `${on}-12-deleted`);
    await page.getByRole("button", { name: "Bring back For Ada" }).click();
    await expect(card(page, "For Ada")).toBeVisible();
    expect(his.said).toEqual(["PATCH Corner shop", "DELETE For Ada", "POST For Ada/bring-back"]);
    expect(his.openings()).toBe(0);
    await his.end();
  }
  await browser.close();
});

const ago = (minutes: number) => new Date(Date.now() - minutes * 60_000).toISOString();

test("what he did in a phone is there again; if not, he reads since when, and decides", async () => {
  const browser = await chromium.launch({ channel: "chromium" });
  for (const on of ["computer", "mobile"] as const) {
    const his = await customer(browser, on);
    const { page } = his;
    const [last, before] = [{ version: 7, saved_at: ago(3) }, { version: 6, saved_at: ago(8) }];
    const phone: Phone = { id: id(1), name: "Corner shop", app: "Corner shop", platform: "android", stays: true, keeps_data: true, state: "paused", data: last, before };
    his.phones.push(phone);
    await page.reload();
    await expect(card(page)).toContainText(`Saved ${when(last.saved_at)}. It opens as you left it.`);
    await keep(page, `${on}-13-saved`);

    // A Mac has gone without a word. He does not have to wait until that is sure.
    Object.assign(phone, { state: "saving", last: { at: ago(0), reason: "device_lost" }, saves_until: ago(-10) });
    his.refuse(409, "saving");
    const open = card(page).getByRole("button", { name: "Open", exact: true });
    const its = on === "computer" ? (await Promise.all([page.waitForEvent("popup"), open.click()]))[0] : (await open.click(), page);
    const now = its.getByRole("button", { name: `Open as it was ${when(last.saved_at)}` });
    await expect(now).toBeVisible();
    await expect(its.getByRole("progressbar")).toBeVisible();
    await expect(its.getByText("We lost contact with the machine that had your phone. If it comes back, it saves what you did last.")).toBeVisible();
    await accessible(its, "while it is saved");
    await keep(its, `${on}-14-saving`);
    expect(await its.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth), "nothing is wider than the page").toBe(true);
    await now.click();
    await expect(glass(its)).toBeVisible();
    expect(his.chosen).toEqual([null, { now: true }]);

    // It ends, and he reads that all is saved. On a computer the window closes with the pause, so it is another end.
    Object.assign(phone, { saves_until: undefined });
    his.pause(phone, "moving");
    Object.assign(phone, { state: "saving" });
    await expect(its.getByRole("heading", { name: "The machine of your phone gets an update." })).toBeVisible();
    await expect(its.getByText("What you did in it is being saved.")).toBeVisible();
    Object.assign(phone, { state: "paused", data: { version: 8, saved_at: ago(0) }, before: last });
    await expect(its.getByText(/^Saved at .*\. It opens as you left it\.$/)).toBeVisible();
    await accessible(its, "the end of a phone that is saved");
    await keep(its, `${on}-15-moves`);

    // The next Mac cannot start it with that.
    Object.assign(phone, { trouble: "unreadable" });
    his.refuse(409, "data_unreadable");
    await its.getByRole("button", { name: "Open again" }).click();
    await expect(its.getByRole("heading", { name: "Corner shop does not start with what was saved last." })).toBeVisible();
    await accessible(its, "the question which one");
    await keep(its, `${on}-16-which`);
    await its.getByRole("button", { name: `Open as it was ${when(last.saved_at)}` }).click();
    await expect(glass(its)).toBeVisible();
    expect(his.chosen.at(-1)).toEqual({ version: 7 });
    await his.end();
  }
  await browser.close();
});

test("the card says what is lost, and why", async () => {
  const browser = await chromium.launch({ channel: "chromium" });
  const his = await customer(browser, "mobile");
  const data = { version: 7, saved_at: ago(4) };
  const paused = { app: "Corner shop", platform: "android", stays: true, keeps_data: true, state: "paused", data } as const;
  his.phones.push({ ...paused, id: id(1), name: "Corner shop", trouble: "cut_off", last: { at: ago(1), reason: "device_lost" } });
  his.phones.push({ ...paused, id: id(2), name: "Full", trouble: "too_large" });
  await his.page.reload();
  await expect(card(his.page)).toContainText(`It opens as it was ${when(data.saved_at)}. Anything you did after that is lost: the machine stopped before it could save it.`);
  await expect(card(his.page, "Full")).toContainText("there is more in it than we can save, and its app counts too. Delete large files in it, such as downloads.");
  await accessible(his.page, "what is lost");
  await keep(his.page, "mobile-17-lost");
  await his.end();
  await browser.close();
});
