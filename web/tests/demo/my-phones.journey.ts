/**
 * A customer and his phones, on a computer and on a mobile: a new one with an app from his device,
 * open, pay, pause, rename, delete, bring back. The built page in Chromium, with a stand-in for the
 * services (below) and for the relay and the device (pretend-phone.ts). The same way with the real
 * services is tests/journey/phones.journey.ts.
 */
import { mkdir } from "node:fs/promises";
import http from "node:http";
import type { AddressInfo } from "node:net";
import path from "node:path";
import { setTimeout as sleep } from "node:timers/promises";

import AxeBuilder from "@axe-core/playwright";
import { chromium, devices, expect, test, type Browser, type BrowserContext, type Locator, type Page } from "@playwright/test";

import { when, type AppOnPhone, type Phone, type PhoneCredit } from "../../src/lib/phones";
import type { Platform } from "../../src/lib/platform";
import { signIn } from "../session";
import { above, dot, places, press } from "./pages";
import { PretendPhone } from "./pretend-phone";
import { startWebsite } from "./stage";
import { followsTheDevice } from "../look";

const WORKSPACE = "18c9fd5d-0000-4000-8000-000000000001";
const LAPTOP = { width: 1440, height: 900 };
const grid = (n: number) => String(BigInt(Math.round(n * 10)) * 100_000_000n);
const id = (n: number) => n.toString(16).padStart(32, "0");
const ago = (minutes: number) => new Date(Date.now() - minutes * 60_000).toISOString();
const TOPUP = "77777777-7777-4777-8777-777777777777";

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
  // The colours of a page go over into one another when a phone opens or is paused.
  await page.evaluate(() => Promise.allSettled(document.getAnimations().filter((a) => a.effect?.getTiming().iterations !== Infinity).map((a) => a.finished)));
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
  await followsTheDevice(context);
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
  /** What is sold to him, and what he has bought. */
  let shop: { topups: object[] } | undefined;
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
    if (pathname === "/api/v1/customer/billing/topups") {
      if (!shop) return route.fulfill({ status: 403, json: { error: "owner_or_admin_only" } });
      const his = { id: TOPUP, units: 25, amount: grid(25), price: 200, currency: "USD", state: "checking", added: "0", taken_back: "0", created_at: ago(0) };
      if (request.method() === "GET") return route.fulfill({ json: { sells: true, broken: false, unit: grid(1), unit_price: 8, currency: "USD", unit_minutes: 2, min_units: 10, max_units: 1000, label: "", test: true, ...shop } });
      shop.topups = [his];
      // The page of Ping, which leads back at once.
      return route.fulfill({ status: 201, json: { ...his, pay_at: `${web.site}/balance?topup=${TOPUP}` } });
    }
    if (pathname === "/api/v1/account/notifications") return route.fulfill({ json: { prefs: null, mails: true } });
    if (!pathname.startsWith("/api/v1/customer/phones")) return pathname.startsWith("/api/") ? route.fulfill({ status: 503, json: { error: "not_here" } }) : route.fallback();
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
      const open = phones.filter((p) => p.state === "running").length;
      const together = open ? { phones: open, price_per_minute: grid(open / 2), minutes: Math.floor(Number(credit.balance) / Number(grid(open / 2))) } : null;
      if (method === "GET") return route.fulfill({ json: { phones: phones.map((p, i) => ({ apps: [onPhone(i, p.app)], ...p })), platforms: [kind], keeps_data: [kind], whole: [kind], without_app: [kind], credit, together } });
      const made: Phone = { id: id(phones.length + 1), name: (body.name as string) || "Corner shop", app: "Corner shop", platform: "android", stays: !body.temporary, keeps_data: !body.temporary, state: "paused" };
      if (body.platform) Object.assign(made, { name: (body.name as string) || NO_APP[body.platform as Platform], app: "", apps: [], platform: body.platform });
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
    if (step === "tell") return route.fulfill({ status: 204 });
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
  const list = async () => void (await page.goto(`${web.site}/phones`));
  await list();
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
    list,
    sells: () => void (shop = { topups: [] }),
    /** He has come back from the page of Ping without having paid. */
    unpaid: () => void Object.assign(shop!.topups[0]!, { state: "waiting", pay_at: `${web.site}/balance?topup=${TOPUP}` }),
    /** What he has bought has arrived. */
    paid() {
      Object.assign(shop!.topups[0]!, { state: "added", added: grid(25), pay_at: undefined });
      credit.balance = credit.available = grid(25);
    },
    async end() {
      await context.close();
      await device.stop();
      expect(wrong, "errors in the browser").toEqual([]);
    },
  };
}

/** What our service calls a phone that is made without an app and without a name. */
const NO_APP: Record<Platform, string> = { android: "My Android phone", ios: "My iPhone" };
const card = (page: Page, name = "Corner shop") => page.getByRole("article", { name });
const glass = (page: Page, name = "Corner shop") => page.getByRole("application", { name: `Screen of ${name}` });
const app = (megabytes: number, name = "Corner-shop.apk") => ({ name, mimeType: "application/octet-stream", buffer: Buffer.alloc(megabytes << 20, 7) });
const field = (page: Page) => page.getByLabel("File with the app");
const fits = async (page: Page) => expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth), "nothing is wider than the page").toBe(true);
const aPhone = { app: "Corner shop", platform: "android", stays: true, keeps_data: true, state: "paused" } as const;
/** Behind the button on its card. On a computer it gets a window of its own. */
async function goIn(page: Page, on: keyof typeof DEVICES, name = "Corner shop", button = "Open") {
  const press = card(page, name).getByRole("button", { name: `${button} ${name}` });
  if (on !== "computer") return await press.click(), page;
  const [its] = await Promise.all([page.waitForEvent("popup"), press.click()]);
  await its.waitForURL(/^https?:/);
  return its;
}

for (const on of ["computer", "mobile", "iphone"] as const) {
  test(`${on}: from nothing to a phone that is used, paused and opened again`, async () => {
    const browser = await chromium.launch({ channel: "chromium" });
    const his = await customer(browser, on);
    const { page } = his;
    await expect(page).toHaveURL(new RegExp(`/phones/new\\?workspace=${WORKSPACE}$`));
    await expect(page.getByRole("heading", { level: 1, name: "Which phone?" })).toBeVisible();
    await expect(page.getByText("iPhones are not open for your account yet.")).toBeVisible();
    await expect(page.getByRole("radio", { name: /iPhone/ })).toBeDisabled();
    const opens = page.getByRole("button", { name: "Open it", exact: true });
    await expect(opens, "in reach without scrolling").toBeInViewport({ ratio: 1 });
    await accessible(page, "the page without a phone");
    await keep(page, `${on}-1-new`);
    await fits(page);

    // What is wrong with a file is said at once, and what only our service sees, after it has looked.
    await field(page).setInputFiles(app(1, "Shop.ipa"));
    await expect(page.getByRole("alert").filter({ hasText: "real iPhone" })).toBeVisible();
    await accessible(page, "a file that does not go on it");
    await keep(page, `${on}-2-refused`);
    his.refuse(422, "app_wrong_processor");
    await field(page).setInputFiles(app(1, "Shop.apk"));
    await opens.click();
    await expect(page.getByRole("alert").filter({ hasText: "“Shop.apk” does not go on it." })).toContainText("arm64");

    store.slow(6 << 20);
    store.got.length = 0;
    await field(page).setInputFiles(app(24));
    // With a slow line the click is some seconds old when all is there. Then a browser gives no second window, and it opens here.
    await page.evaluate(() => void (window.open = () => null));
    await opens.click();
    const bar = page.getByRole("progressbar", { name: "Your app goes to ioGrid" });
    await expect.poll(async () => Number(await bar.getAttribute("aria-valuenow"))).toBeGreaterThan(30);
    expect(Number(await bar.getAttribute("aria-valuenow"))).toBeLessThan(100);
    await expect(bar, "where the button was").toBeInViewport({ ratio: 1 });
    await keep(page, `${on}-3-sending`);
    // From there straight into the phone, without a second "Open".
    await expect(glass(page)).toBeVisible({ timeout: 30_000 });
    expect(store.got).toEqual([{ url: `/v1/phones/apps/${id(900)}`, permit: "Bearer a.permit", bytes: 24 << 20 }]);
    expect(new URL(page.url()).pathname).toBe(`/phone/${his.phones[0]!.id}`);
    expect(his.openings()).toBe(1);
    await expect(page).toHaveTitle(/^Corner shop is ready/);
    await page.waitForTimeout(300);
    await accessible(page, "an open phone");
    await keep(page, `${on}-5-open`);
    const whole = (await glass(page).boundingBox())!;
    const room = await page.evaluate(() => ({ width: window.innerWidth, height: window.innerHeight }));
    if (on === "computer") {
      // Not a window of its own: then what it costs stands at its left, what he can do at its right, and it has the full height.
      expect(room.height - (await places(page)).body.height, "the full height, but for a narrow edge").toBeLessThanOrEqual(34);
      await expect(page.getByTestId("used")).toContainText("1.5 GRID so far");
      await expect(page.getByRole("button", { name: "Pause", exact: true })).toBeVisible();
    } else {
      expect(Math.min(room.width - whole.width, room.height - whole.height), "it fills the screen").toBeLessThanOrEqual(2);
    }

    // Loaded again, it goes on.
    await page.reload();
    await expect(glass(page)).toBeVisible();
    expect(his.openings()).toBe(1);

    if (on === "computer") {
      await page.goto(`${web.site}/phones`);
      const its = await goIn(page, on, undefined, "Go in");
      await expect(glass(its)).toBeVisible();
      await expect(dot(its)).toBeVisible();
      expect(his.openings(), "it is the same opening").toBe(1);
      const { page: inside, body } = await places(its);
      expect(Math.min(inside.width - body.width, inside.height - body.y - body.height), "it fills its window, but for a narrow edge").toBeLessThanOrEqual(34);
      await expect(above(its), "whose it is, what it costs, and the usual things").toHaveText(/^Corner shop1\.5 GRID so far.*Home/);
      await accessible(its, "the phone in its window");
      await keep(its, `${on}-5-window`);
      his.credit.balance = his.credit.available = grid(14.5);
      await expect(card(page)).toContainText("Open, 3 minutes so far", { timeout: 10_000 });
      await expect(page.getByRole("link", { name: "Buy GRID" })).toHaveAttribute("href", `/balance?workspace=${WORKSPACE}`);
      await accessible(page, "the page with an open phone");
      await keep(page, `${on}-6-runs`);
      const [closed] = await Promise.all([its.waitForEvent("close"), card(page).getByRole("button", { name: "Pause Corner shop" }).click()]);
      expect(closed).toBe(its);
      await expect(page.getByText("Corner shop is paused.")).toBeVisible();
    } else {
      await dot(page).click();
      await expect(page.getByRole("dialog")).toBeVisible();
      await expect(page.getByTestId("used")).toContainText("1.5 GRID so far");
      await expect(page.getByTestId("used")).toContainText("100 left");
      await expect(page.getByTitle("100 GRID left, enough for 3 hours"), "how long that is, for whoever asks").toBeVisible();
      await accessible(page, "the menu");
      await keep(page, `${on}-6-menu`);
      await page.keyboard.press("Escape");
      // Nothing is lost by it, so nobody is asked. The stand-in for the relay does not end anything by itself.
      await press(page, "Pause");
      await expect.poll(() => his.device.said.some((m) => m.t === "end")).toBe(true);
      his.pause(his.phones[0]!, "ended_by_visitor");
      await expect(page.getByRole("heading", { name: "Corner shop is paused." })).toBeVisible();
      await accessible(page, "the end");
      await keep(page, `${on}-8-paused`);
      await page.getByRole("link", { name: "My phones" }).click();
    }
    await expect(card(page)).toContainText(/Paused \d/);
    await expect(card(page).getByRole("button", { name: /^Pause/ })).toHaveCount(0);
    await accessible(page, "the page with a phone");
    await fits(page);
    await keep(page, `${on}-4-phone`);

    const again = await goIn(page, on);
    await expect(glass(again)).toBeVisible();
    expect(his.openings()).toBe(2);
    await his.end();
    await browser.close();
  });
}

for (const on of ["computer", "mobile"] as const) {
  test(`${on}: the network is gone while the phone is open`, async () => {
    const CUT = "No connection. Your phone stays open and goes on costing.";
    const browser = await chromium.launch({ channel: "chromium" });
    const his = await customer(browser, on);
    his.phones.push({ ...aPhone, id: id(1), name: "Corner shop" });
    await his.list();
    const its = await goIn(his.page, on);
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
    await expect(seen("Your phone is not paused yet")).toBeVisible();
    await keep(its, `${on}-14-pause-not-heard`);
    his.device.quiet = false;
    await expect.poll(() => his.device.said.some((m) => m.t === "end"), { timeout: 20_000 }).toBe(true);
    const gone = on === "computer" ? its.waitForEvent("close") : undefined;
    his.pause(his.phones[0]!, "ended_by_visitor");
    if (on === "mobile") await expect(its.getByRole("heading", { name: "Corner shop is paused." })).toBeVisible();
    await gone;
    await his.end();
    await browser.close();
  });
}

for (const on of ["computer", "mobile"] as const) {
  test(`${on}: two open phones share the GRID, one can buy beside a phone, and one for one time goes for good`, async () => {
    const browser = await chromium.launch({ channel: "chromium" });
    const his = await customer(browser, on, 6.5);
    const { page, phones } = his;
    phones.push({ ...aPhone, id: id(1), name: "Corner shop", stays: false, keeps_data: false });
    phones.push({ ...aPhone, id: id(2), name: "Second" });
    await his.list();
    const its = await goIn(page, on);
    await expect(glass(its)).toBeVisible();
    Object.assign(phones[1]!, { state: "running", opening: { ...phones[0]!.opening, number: 2 } });

    his.device.tell({ t: "warning", reason: "no_credit", seconds: 300 });
    const warning = its.locator(".lowl").filter({ hasText: "minutes left.", visible: true });
    await expect(warning).toContainText("5 minutes left. Then it is gone.");
    await accessible(its, "nearly without GRID");
    await keep(its, `${on}-15-warning`);
    // The balance opens beside the phone, and that stays.
    const [balance] = await Promise.all([his.context.waitForEvent("page"), warning.getByRole("link", { name: "Buy GRID" }).click()]);
    await expect(balance).toHaveURL(new RegExp(`/balance\\?workspace=${WORKSPACE}$`));
    await balance.close();
    await expect(glass(its)).toBeVisible();

    await dot(its).click();
    await expect(its.getByTestId("used")).toContainText("6.5 left");
    await expect(its.getByTitle("6.5 GRID left, enough for 6 minutes, for both phones that are open")).toBeVisible();
    await accessible(its, "the menu with two phones");
    await keep(its, `${on}-16-menu-of-two`);
    await its.keyboard.press("Escape");

    const list = on === "computer" ? page : await his.context.newPage();
    await list.goto(`${web.site}/phones`);
    await expect(list.getByRole("heading", { level: 1, name: "Both phones are open." })).toBeVisible();
    await expect(list.getByText(/^Two phones are open/)).toContainText("together 1 GRID a minute now. You have 6.5 GRID for phones, enough for 6 minutes.");
    await expect(list.getByText(/enough for/)).toHaveCount(1);
    await accessible(list, "two open phones");
    await keep(list, `${on}-17-two-phones`);

    await card(list).getByRole("button", { name: "Pause Corner shop" }).click();
    await expect(list.getByRole("dialog", { name: "Pause Corner shop?" })).toContainText("It was made for one time, so it goes for good. Its app is still here.");
    await expect(list.getByRole("button", { name: "Keep it open" }), "the safe answer has the focus").toBeFocused();
    await accessible(list, "the question before a phone goes");
    await keep(list, `${on}-18-pause-temporary`);
    await list.getByRole("button", { name: "Pause it" }).click();
    await expect(list.getByText("“Corner shop” was made for one time and is gone. Its app is still here.")).toBeVisible();
    await expect(card(list)).toHaveCount(0);
    await keep(list, `${on}-19-temporary-gone`);
    await expect(its.getByRole("heading", { name: "This phone was made for one time and is gone." })).toBeVisible();
    await accessible(its, "the end of a phone for one time");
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
    phones.push({ ...aPhone, id: id(1), name: "For Ada", platform: kind, apps: [onPhone(1, "Corner shop"), onPhone(2, "Notes")] });
    await his.list();
    const rows = (list: Page) => list.getByRole("list", { name: "Apps on it" }).getByRole("listitem");
    // From the page with all phones to the one about it, which asks for the app at once.
    await page.getByRole("link", { name: "Bring an app" }).click();
    await expect(page).toHaveURL(new RegExp(`/phones/${id(1)}\\?workspace=${WORKSPACE}&bring=1$`));
    await expect(rows(page)).toHaveCount(2);

    // One more, from his device: it goes on it as soon as he has chosen it.
    await accessible(page, "one more app");
    await keep(page, `${on}-21-add`);
    await field(page).setInputFiles(app(1, kind === "ios" ? "Cinema.zip" : "Cinema.apk"));
    await expect(rows(page)).toHaveCount(3);
    await expect(page.getByText("“Cinema” is there the next time you open the phone.")).toBeVisible();
    await expect(page.getByRole("button", { name: "Bring an app" })).toBeFocused();
    await fits(page);
    await accessible(page, "the page about a phone");
    await keep(page, `${on}-22-apps`);

    // His home screen, one of the apps, and home again.
    const open = page.getByRole("button", { name: "Open For Ada" });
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
    const signs = (on === "computer" ? above(its) : its.getByRole("dialog")).getByRole("listitem").filter({ visible: true });
    await expect(signs.first()).toContainText("Home");
    expect((await signs.allInnerTexts()).some((t) => t.startsWith("Back"))).toBe(kind === "android");
    await expect(its.getByRole("button", { name: "Restart app" })).toHaveCount(0);
    await accessible(its, "the menu of a whole phone");
    await keep(its, `${on}-25-menu`);
    if (on === "computer") await its.keyboard.press("Escape");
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
      for (const has of [picture, dot(its)]) {
        await has.press("ControlOrMeta+v");
        await expect.poll(typed).toBe(long);
        his.device.said.length = 0;
      }
    }
    await press(its, "Paste");
    await expect.poll(typed).toBe(long);
    await his.context.clearPermissions();
    await press(its, "Open link");
    await its.getByRole("dialog").getByRole("textbox").fill("example.org");
    await accessible(its, "the field for a link or a page");
    await keep(its, `${on}-28-link`);
    await its.getByRole("button", { name: "Open the link" }).click();
    await expect.poll(() => his.device.said.at(-1)).toEqual(expect.objectContaining({ t: "link", link: "https://example.org/" }));
    await expect(its.getByText(/^The link is open\./)).toBeInViewport({ ratio: 1 });

    // While it is open, on the page about it. The phone's own menu leads there, and stays.
    if (on !== "computer") await dot(its).click();
    const [list] = await Promise.all([his.context.waitForEvent("page"), its.getByRole("link", { name: "Add app", exact: true }).click()]);
    if (on !== "computer") await its.keyboard.press("Escape");
    await expect(list.getByText(/^Your phone is open: the app is there the next time you open it\./)).toBeVisible();
    await field(list).setInputFiles(app(1, kind === "ios" ? "Books.zip" : "Books.apk"));
    await expect(rows(list).nth(3)).toContainText("On it the next time you open the phone.");
    Object.assign(phones[0]!.apps![1]!, { not_installed: true });
    await expect(rows(list).nth(1)).toContainText("It did not go on the phone the last time.", { timeout: 10_000 });
    await rows(list).nth(0).getByRole("button", { name: "Take it off Corner shop" }).click();
    await expect(list.getByRole("dialog", { name: "Take Corner shop off?" })).toContainText("with all that it saved");
    await accessible(list, "the question before an app goes");
    await keep(list, `${on}-26-remove`);
    await list.getByRole("dialog").getByRole("button", { name: "Take it off" }).click();
    await expect(rows(list)).toHaveCount(3);
    await accessible(list, "what is there the next time, and what did not go on it");
    await keep(list, `${on}-27-open`);
    expect(his.said.filter((s) => s.includes("apps"))).toEqual(["POST apps", "POST For Ada/apps", "POST apps", "POST For Ada/apps", "DELETE For Ada/apps"]);
    await his.end();
    await browser.close();
  });
}

for (const [on, kind] of [["computer", "ios"], ["mobile", "android"], ["iphone", "ios"]] as const) {
  test(`${on}: a phone without an app takes one press, and his first app comes and goes`, async () => {
    const browser = await chromium.launch({ channel: "chromium" });
    const his = await customer(browser, on, 100, kind);
    const { page, phones } = his;
    const name = NO_APP[kind];
    await expect(page).toHaveURL(/\/phones\/new\?/);
    await expect(page.getByText(/^Or later\./)).toBeVisible();
    await expect(page.getByRole("button", { name: "Put my app on it" })).toBeVisible();
    await accessible(page, "a new phone, with an app as an offer");
    await keep(page, `${on}-31-offer`);
    // A file that is no app holds nobody up.
    await field(page).setInputFiles(app(1, "Shop.ipa"));
    await expect(page.getByRole("alert").filter({ hasText: "real iPhone" })).toBeVisible();
    await fits(page);
    await keep(page, `${on}-32-wrong-file`);
    await page.getByRole("button", { name: "Without an app" }).click();
    await expect(page.getByRole("alert").filter({ hasText: "real iPhone" })).toHaveCount(0);

    await page.evaluate(() => void (window.open = () => null));
    await page.getByRole("button", { name: "Open it", exact: true }).click();
    await expect(glass(page, name)).toBeVisible({ timeout: 30_000 });
    await expect(page).toHaveTitle(new RegExp(`^${name} is ready`));
    expect(his.said).toEqual(["POST ", `POST ${name}/open`]);
    await page.waitForTimeout(500);
    await accessible(page, "an open phone without an app");
    await keep(page, `${on}-33-its-home-screen`);
    his.pause(phones[0]!, "paused");
    await expect(page.getByRole("heading", { name: `${name} is paused.` })).toBeVisible();
    await keep(page, `${on}-34-paused`);

    await his.list();
    await expect(card(page, name)).toBeVisible();
    await expect(page.getByText("No app that you brought is on a phone.")).toBeVisible();
    await accessible(page, "the page with a phone without an app");
    await fits(page);
    await keep(page, `${on}-35-list`);
    await page.getByRole("link", { name: "Bring an app" }).click();
    await expect(page.getByText(/^Its browser, its settings and what else comes with an .*\. No app that you brought\.$/)).toBeVisible();
    await accessible(page, "about a phone without an app");
    await field(page).setInputFiles(app(1, kind === "ios" ? "Cinema.zip" : "Cinema.apk"));
    const rows = page.getByRole("list", { name: "Apps on it" }).getByRole("listitem");
    await expect(rows).toHaveCount(1);
    await expect(page.getByText("“Cinema” is there the next time you open the phone.")).toBeVisible();
    // And off again: the phone stays.
    await page.waitForTimeout(500);
    await rows.getByRole("button", { name: "Take it off Cinema" }).click();
    await page.waitForTimeout(500);
    await page.getByRole("dialog").getByRole("button", { name: "Take it off" }).click();
    await expect(page.getByText(/No app that you brought\.$/)).toBeVisible();
    await expect(page.getByRole("button", { name: `Open ${name}` })).toBeVisible();
    await fits(page);
    await keep(page, `${on}-36-about`);
    expect(his.said.slice(2)).toEqual(["POST apps", `POST ${name}/apps`, `DELETE ${name}/apps`]);
    await his.end();
    await browser.close();
  });
}

test("the address of a phone alone opens nothing, and nobody sees it who is not signed in", async () => {
  const browser = await chromium.launch({ channel: "chromium" });
  const his = await customer(browser, "mobile");
  his.phones.push({ ...aPhone, id: id(1), name: "Corner shop" });
  const address = `${web.site}/phone/${id(1)}?workspace=${WORKSPACE}`;
  await his.page.goto(address);
  await expect(his.page.getByRole("heading", { name: "Corner shop is ready to open." })).toBeVisible();
  await expect(his.page.getByRole("button", { name: "Open it" })).toBeVisible();
  await accessible(his.page, "the door");
  await keep(his.page, "mobile-9-by-its-address");
  expect(his.openings()).toBe(0);
  await his.context.clearCookies();
  await his.page.goto(address);
  await expect(his.page).toHaveURL(new RegExp(`/in\\?to=${encodeURIComponent(`/phone/${id(1)}?workspace=${WORKSPACE}`)}$`));
  await his.end();
  await browser.close();
});

test("the colour rises while it opens, a line says who is before him, and the first press on the glass is not lost", async () => {
  const browser = await chromium.launch({ channel: "chromium" });
  for (const on of ["computer", "mobile"] as const) {
    const his = await customer(browser, on);
    his.phones.push({ ...aPhone, id: id(1), name: "Corner shop", last: { at: ago(60), reason: "paused" } });
    await his.list();
    const step = (state: "starting" | "waiting", more: object = {}) => ({ t: "demo", app: "Corner shop", platform: "android", waited_seconds: 3, start_up_to_seconds: 240, state, ...more }) as const;
    his.device.now = step("waiting", { place: 3 });
    his.device.steps = [
      [3_000, step("starting")],
      [3_500, { t: "state", state: "booting" }],
      [7_500, { t: "state", state: "installing" }],
      [9_000, { t: "state", state: "launching" }],
    ];
    const its = await goIn(his.page, on);
    await expect(its.getByRole("heading", { name: "Two are before you." })).toBeVisible();
    await expect(its.getByText(/It costs nothing until it is open\./).first()).toBeVisible();
    await accessible(its, "in line");
    await keep(its, `${on}-29-in-line`);
    await expect(its.getByRole("heading", { name: "until Corner shop opens" })).toBeVisible();
    const bar = its.getByRole("progressbar", { name: "How far it is" });
    const value = async () => Number(await bar.getAttribute("aria-valuenow"));
    await expect.poll(value).toBeGreaterThan(5);
    const first = await value();
    const colour = () => its.locator(".rise").evaluate((el) => parseFloat(getComputedStyle(el).getPropertyValue("--rise")));
    const before = await colour();
    await expect.poll(value).toBeGreaterThan(first);
    expect(await colour()).toBeGreaterThan(before);
    await expect(its.locator(".rl:not(.up) .steps li").nth(1)).toHaveText("The phone starts, now");
    await accessible(its, "while it opens");
    await fits(its);
    await keep(its, `${on}-30-opens`);
    const picture = glass(its);
    await expect(picture).toBeVisible({ timeout: 20_000 });
    // At once, where he looks already.
    const at = (await picture.boundingBox())!;
    await its.mouse.click(at.x + at.width / 2, at.y + at.height / 2);
    await expect.poll(() => his.device.said.filter((m) => m.t === "touch").length).toBe(2);
    await his.end();
  }
  await browser.close();
});

test("no connected Mac can open it: he reads that at once and which could, nothing is counted, and it opens when one comes", async () => {
  const browser = await chromium.launch({ channel: "chromium" });
  for (const on of ["computer", "mobile"] as const) {
    const his = await customer(browser, on, 100, "ios");
    his.phones.push({ ...aPhone, platform: "ios", id: id(1), name: "Corner shop", last: { at: ago(60), reason: "paused" } });
    await his.list();
    const step = (state: "starting" | "waiting", more: object = {}) => ({ t: "demo", app: "Corner shop", platform: "ios", waited_seconds: 1, start_up_to_seconds: 240, state, ...more }) as const;
    his.device.now = step("waiting", { place: 1, machine: true, builds_before: 0, none_can: true, could_run: "a trusted Mac with macOS 26 or newer" });
    his.device.steps = [
      [12_000, step("starting")],
      [12_500, { t: "state", state: "booting" }],
      [13_500, { t: "state", state: "launching" }],
    ];
    const its = await goIn(his.page, on);
    await expect(its.getByRole("heading", { name: "No connected Mac can open it right now." })).toBeVisible({ timeout: 5_000 });
    await expect(its.getByText(/^A trusted Mac with macOS 26 or newer can, and none is here now\. Corner shop opens by itself if one comes within 24 hours\. You can close this page\. It costs nothing until it is open\.$/)).toBeVisible();
    await expect(its.getByText(/You have been waiting|before you|minutes? left/)).toHaveCount(0);
    await accessible(its, "no Mac can");
    await fits(its);
    await keep(its, `${on}-31-no-mac-can`);
    await its.getByRole("button", { name: "Write me a mail when it opens" }).click();
    await expect(its.getByText("We write you one mail when it opens.")).toBeVisible();
    expect(his.said).toContain("POST Corner shop/tell");
    await expect(glass(its), "the Mac is there").toBeVisible({ timeout: 30_000 });
    expect(his.openings(), "it is still the order of his one press").toBe(1);
    await his.end();
  }
  await browser.close();
});

test("without GRID one press pays, and then the phone opens by itself; rename, delete and bring back", async () => {
  const browser = await chromium.launch({ channel: "chromium" });
  for (const on of ["computer", "mobile"] as const) {
    const his = await customer(browser, on, 0);
    const { page } = his;
    his.phones.push({ ...aPhone, id: id(1), name: "Corner shop", last: { at: ago(60), reason: "no_credit" } });
    his.phones.push({ ...aPhone, id: id(2), name: "Second" });
    await his.list();
    const about = `/phones/${id(1)}?workspace=${WORKSPACE}`;
    await expect(card(page).getByRole("link", { name: "Buy to open Corner shop" })).toHaveAttribute("href", about);
    await expect(card(page)).toContainText("Paused, your GRID are used up");
    await accessible(page, "without GRID");
    await keep(page, `${on}-10-no-grid`);

    // He pays on another page, comes back, and it opens.
    his.sells();
    await page.goto(`${web.site}${about}`);
    const buy = page.getByRole("button", { name: "Buy for 2 dollars and open it" });
    await accessible(page, "a phone without GRID");
    await keep(page, `${on}-31-buy-and-open`);
    await buy.click();
    await expect(page).toHaveURL(`${web.site}/balance?topup=${TOPUP}`);
    await page.waitForURL(new RegExp(`/phone/${id(1)}`));
    await expect(page.getByRole("heading", { name: "Corner shop opens when your GRID are here." })).toBeVisible();
    expect(his.openings()).toBe(0);
    await accessible(page, "his payment is on its way");
    await keep(page, `${on}-32-paid`);
    if (on === "mobile") {
      // He has only looked at it, and pays the second time. From there he comes back into the phone as well.
      his.unpaid();
      await page.getByRole("link", { name: "Go on paying" }).click({ timeout: 25_000 });
      await expect(page).toHaveURL(`${web.site}/balance?topup=${TOPUP}`);
      await page.waitForURL(new RegExp(`/phone/${id(1)}`));
      expect(his.openings()).toBe(0);
    }
    his.paid();
    await expect(glass(page)).toBeVisible({ timeout: 15_000 });
    expect(his.openings()).toBe(1);
    his.pause(his.phones[0]!, "ended_by_visitor");
    await expect(page.getByRole("heading", { name: "Corner shop is paused." })).toBeVisible();

    await page.goto(`${web.site}${about}`);
    await page.getByRole("button", { name: "Change its name" }).click();
    await page.getByLabel("Its name").fill("For Ada");
    await page.keyboard.press("Enter");
    await expect(page.getByRole("heading", { level: 1, name: "For Ada" })).toBeVisible();
    await page.getByRole("button", { name: "Delete For Ada" }).click();
    await accessible(page, "the question");
    await keep(page, `${on}-11-delete`);
    await page.getByRole("button", { name: "Delete it" }).click();
    await expect(page).toHaveURL(new RegExp(`/phones\\?workspace=${WORKSPACE}$`));
    await expect(card(page, "For Ada")).toHaveCount(0);
    await expect(page.getByRole("heading", { name: "Deleted" })).toBeVisible();
    await keep(page, `${on}-12-deleted`);
    await page.getByRole("button", { name: "Bring it back For Ada" }).click();
    await expect(card(page, "For Ada")).toBeVisible();
    expect(his.said).toEqual(["POST Corner shop/open", "PATCH Corner shop", "DELETE For Ada", "POST For Ada/bring-back"]);
    await his.end();
  }
  await browser.close();
});

/** So fast that nobody has read anything between the two. */
const QUICK = 160;
for (const [on, width, height] of [["computer", 1280, 800], ["mobile", 390, 844], ["mobile", 360, 740], ["mobile", 320, 568]] as const) {
  test(`${width} wide: a second quick press answers no question and opens nothing, wherever it lands`, async () => {
    const browser = await chromium.launch({ channel: "chromium" });
    const his = await customer(browser, on);
    const { page, phones, said } = his;
    await page.setViewportSize({ width, height });
    const tap = async (what: Locator) => {
      const b = (await what.boundingBox())!;
      const [x, y] = [b.x + b.width / 2, b.y + b.height / 2];
      return on === "computer" ? page.mouse.click(x, y) : page.touchscreen.tap(x, y);
    };
    /** The second press on what stands there then. Nobody can say where that is with other words, or larger letters. */
    const twice = async (first: Locator, then: Locator) => {
      await (on === "computer" ? first.click() : first.tap()); // as soon as it stands still
      await sleep(QUICK);
      await tap(then);
      await sleep(400);
    };
    const button = (name: string) => page.getByRole("button", { name, exact: true }).filter({ visible: true });
    const asks = page.getByRole("dialog");
    const opening = { number: 1, state: "running", app: "Corner shop", waited_seconds: 1, picture_at: ago(2) } as const;

    // For one time: with a pause it is gone for good.
    phones.push({ ...aPhone, id: id(1), name: "Corner shop", stays: false, keeps_data: false, state: "running", opening });
    await his.list();
    await twice(button("Pause Corner shop"), asks.getByRole("button", { name: "Pause it" }));
    expect(said).toEqual([]);
    await expect(asks, "he can still read it").toContainText("It was made for one time, so it goes for good.");
    await asks.getByRole("button", { name: "Pause it" }).click();
    await expect(page.getByText("“Corner shop” was made for one time and is gone.")).toBeVisible();
    expect(said.splice(0)).toEqual(["POST Corner shop/pause"]);

    // An app with all that it saved, and then the whole phone.
    const apps = [onPhone(1, "Corner shop"), onPhone(2, "Notes")];
    phones.push({ ...aPhone, id: id(2), name: "For Ada", apps, last: { at: ago(60), reason: "paused" } });
    await page.goto(`${web.site}/phones/${id(2)}?workspace=${WORKSPACE}`);
    await twice(button("Take it off Notes"), asks.getByRole("button", { name: "Take it off" }));
    expect(said).toEqual([]);
    await asks.getByRole("button", { name: "Keep it" }).click();
    await twice(button("Delete For Ada"), asks.getByRole("button", { name: "Delete it" }));
    expect(said).toEqual([]);
    await asks.getByRole("button", { name: "Keep it" }).click();
    await expect(asks).toHaveCount(0);

    // Two are before him: his place, and then what he does not want to pay for.
    const step = (state: "starting" | "waiting", more: object = {}) => ({ t: "demo", app: "Corner shop", platform: "android", waited_seconds: 3, start_up_to_seconds: 240, state, ...more }) as const;
    his.device.now = step("waiting", { place: 3 });
    his.device.steps = [[60_000, step("starting")]];
    const door = `${web.site}/phone/${id(2)}?workspace=${WORKSPACE}`;
    const ended = () => his.device.said.filter((m) => m.t === "end").length;
    await page.goto(door);
    await twice(button("Open it"), button("Stop waiting"));
    expect(ended()).toBe(0);
    const over = expect.poll(ended).toBe(1).then(() => his.pause(phones[0]!, "ended_by_visitor"));
    await expect(page.locator("main [aria-disabled=true]")).toHaveCount(0);
    await twice(button("Stop waiting"), button("Open it again"));
    await over;
    expect(his.openings()).toBe(1);
    await expect(button("Open it again")).toBeVisible();

    // What its Mac has not saved yet.
    Object.assign(phones[0]!, { state: "saving", data: { version: 7, saved_at: ago(3) }, last: { at: ago(0), reason: "device_lost" }, saves_until: ago(-10) });
    await page.goto(door);
    await expect(button("Open it")).toBeVisible();
    his.chosen.length = 0;
    his.refuse(409, "saving");
    await twice(button("Open it"), page.getByRole("button", { name: /^Do not wait/ }));
    expect(his.chosen).toEqual([null]);
    await his.end();
    await browser.close();
  });
}

test("on a computer the picture is as large as its tab lets it be, also when he turns the phone", async () => {
  const browser = await chromium.launch({ channel: "chromium" });
  for (const [width, height] of [[1280, 720], [1440, 900], [1920, 1080]] as const) {
    const his = await customer(browser, "computer");
    const { page } = his;
    his.phones.push({ ...aPhone, id: id(1), name: "Corner shop" });
    await page.setViewportSize({ width, height });
    await page.goto(`${web.site}/phone/${id(1)}?workspace=${WORKSPACE}`);
    await page.getByRole("button", { name: "Open it", exact: true }).click();
    await expect(glass(page)).toBeVisible({ timeout: 20_000 });
    const free = async () => {
      const { body: b, picture, bar } = await places(page);
      const turned = picture.width > picture.height;
      expect(turned, "its body is turned with it").toBe(b.width > b.height);
      return [turned ? "turned" : "upright", Math.min(width - b.width, height - bar.height - b.height) <= 34 ? "as large as it can be" : `${b.width} x ${b.height}`];
    };
    await expect.poll(free, `${width} x ${height}`).toEqual(["upright", "as large as it can be"]);
    await press(page, "Turn");
    await expect.poll(free, `${width} x ${height}, turned`).toEqual(["turned", "as large as it can be"]);
    await fits(page);
    await press(page, "Turn");
    await expect.poll(free, `${width} x ${height}, turned back`).toEqual(["upright", "as large as it can be"]);
    await his.end();
  }
  await browser.close();
});

test("one step back before there is a picture asks him, and his place in the line stays", async () => {
  const browser = await chromium.launch({ channel: "chromium" });
  const his = await customer(browser, "mobile");
  const { page } = his;
  his.phones.push({ ...aPhone, id: id(1), name: "Corner shop" });
  const step = (state: "starting" | "waiting", more: object = {}) => ({ t: "demo", app: "Corner shop", platform: "android", waited_seconds: 3, start_up_to_seconds: 240, state, ...more }) as const;
  his.device.now = step("waiting", { place: 3 });
  his.device.steps = [[60_000, step("starting")]];
  await page.goto(`${web.site}/phone/${id(1)}?workspace=${WORKSPACE}`);
  await page.getByRole("button", { name: "Open it", exact: true }).click();
  await expect(page.getByRole("heading", { name: "Two are before you." })).toBeVisible();
  await page.touchscreen.tap(200, 300); // a browser counts a step back only after a touch
  await page.goBack({ waitUntil: "commit" }).catch(() => undefined);
  const asks = page.getByRole("dialog", { name: "Stop waiting?" });
  await expect(asks).toContainText("You lose your place in the line.");
  expect(his.device.said.filter((m) => m.t === "end")).toEqual([]);
  await accessible(page, "the question in the line");
  await keep(page, "mobile-35-stop-waiting");
  await asks.getByRole("button", { name: "Keep waiting" }).click();
  await expect(page.getByRole("heading", { name: "Two are before you." })).toBeVisible();
  expect(new URL(page.url()).pathname).toBe(`/phone/${id(1)}`);
  await his.end();
  await browser.close();
});

test("what he did on a phone is there again; if not, he reads since when, and decides", async () => {
  const browser = await chromium.launch({ channel: "chromium" });
  for (const on of ["computer", "mobile"] as const) {
    const his = await customer(browser, on);
    const { page } = his;
    const [last, before] = [{ version: 7, saved_at: ago(3) }, { version: 6, saved_at: ago(8) }];
    const phone: Phone = { ...aPhone, id: id(1), name: "Corner shop", data: last, before, last: { at: ago(3), reason: "paused" } };
    his.phones.push(phone);
    await page.goto(`${web.site}/phones/${id(1)}?workspace=${WORKSPACE}`);
    await expect(page.getByText(`Saved ${when(last.saved_at)}. Its apps and their files stay, open apps are closed.`)).toBeVisible();
    await accessible(page, "what it keeps");
    await keep(page, `${on}-13-saved`);

    // A Mac has gone without a word. He does not have to wait until that is sure.
    await his.list();
    Object.assign(phone, { state: "saving", last: { at: ago(0), reason: "device_lost" }, saves_until: ago(-10) });
    his.refuse(409, "saving");
    const its = await goIn(page, on);
    const now = its.getByRole("button", { name: `Do not wait, open it as ${when(last.saved_at)}` });
    await expect(now).toBeVisible();
    await expect(its.getByRole("progressbar")).toBeVisible();
    await expect(its.getByText(/^Perhaps it comes back and saves what you did last\. We wait for it until /)).toBeVisible();
    await accessible(its, "while it is saved");
    await keep(its, `${on}-14-saving`);
    await fits(its);
    await now.click();
    await expect(glass(its)).toBeVisible();
    expect(his.chosen).toEqual([null, { now: true }]);

    // It ends, and he reads that all is saved. On a computer the window closes with the pause, so it is another end.
    Object.assign(phone, { saves_until: undefined });
    his.pause(phone, "moving");
    Object.assign(phone, { state: "saving" });
    await expect(its.getByRole("heading", { name: "The Mac under it went away." })).toBeVisible();
    await expect(its.getByText("What you did on it is being saved.")).toBeVisible();
    Object.assign(phone, { state: "paused", data: { version: 8, saved_at: ago(0) }, before: last });
    await expect(its.getByText(/^Saved at .*\. Its apps and their files stay, open apps are closed\.$/)).toBeVisible();
    await accessible(its, "the end of a phone that is saved");
    await keep(its, `${on}-15-moves`);

    // The next Mac cannot start it with that.
    Object.assign(phone, { trouble: "unreadable" });
    his.refuse(409, "data_unreadable");
    await its.getByRole("button", { name: "Try again" }).click();
    await expect(its.getByRole("heading", { name: "Corner shop does not start with what was saved last." })).toBeVisible();
    await accessible(its, "the question which one");
    await keep(its, `${on}-16-which`);
    await its.getByRole("button", { name: `Open it as it was ${when(last.saved_at)}` }).click();
    await expect(glass(its)).toBeVisible();
    expect(his.chosen.at(-1)).toEqual({ version: 7 });
    await his.end();
  }
  await browser.close();
});

test("the page about a phone says what is lost, and why", async () => {
  const browser = await chromium.launch({ channel: "chromium" });
  const his = await customer(browser, "mobile");
  const data = { version: 7, saved_at: ago(4) };
  his.phones.push({ ...aPhone, data, id: id(1), name: "Corner shop", trouble: "cut_off", last: { at: ago(1), reason: "device_lost" } });
  his.phones.push({ ...aPhone, data, id: id(2), name: "Full", trouble: "too_large" });
  await his.page.goto(`${web.site}/phones/${id(1)}?workspace=${WORKSPACE}`);
  await expect(his.page.getByText(`It opens as it was ${when(data.saved_at)}. Anything you did after that is lost: the Mac stopped before it could save it.`)).toBeVisible();
  await accessible(his.page, "what is lost");
  await keep(his.page, "mobile-17-lost");
  await his.page.goto(`${web.site}/phones/${id(2)}?workspace=${WORKSPACE}`);
  await expect(his.page.getByText(/there is more on it than we can save, and its app counts too\. Delete large files on it, such as downloads\./)).toBeVisible();
  await his.end();
  await browser.close();
});
