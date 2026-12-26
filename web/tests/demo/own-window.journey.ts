/**
 * The window that the phone has of its own on a computer: its shape and size on two screens,
 * and what happens when the window or the page that opened it is closed or loaded again. The
 * built page in Chromium, with a stand-in for the relay and the device (pretend-phone.ts).
 *
 * What only a person's own computer shows: how narrow its browser lets a window be, a browser
 * that is on the whole screen, and which window its system puts in front.
 */
import { mkdir, writeFile } from "node:fs/promises";
import path from "node:path";

import AxeBuilder from "@axe-core/playwright";
import { chromium, devices, expect, test, type Browser, type BrowserContext, type BrowserContextOptions, type Locator, type Page } from "@playwright/test";

import { dot, openPhone, press, starts } from "./pages";
import { PretendPhone } from "./pretend-phone";
import { startWebsite } from "./stage";

const OUTSIDE = "https://build.example";
const REFERENCE = "r".repeat(43);
const VIEWER_KEY = "k".repeat(43);
const LAPTOP = { width: 1440, height: 900 };
const DESKTOP = { width: 1920, height: 1080 };

let web: Awaited<ReturnType<typeof startWebsite>>;
test.beforeAll(async () => {
  test.setTimeout(120_000);
  web = await startWebsite(OUTSIDE);
});
test.afterAll(() => web?.stop());

const glass = (page: Page) => page.getByRole("application", { name: "Screen of Corner shop" });
const isThere = (page: Page) => page.getByRole("heading", { name: "The phone is open in its own window." });
const wasClosed = (page: Page) => page.getByRole("heading", { name: "The window with the phone was closed." });

/** A picture of the page for a person to look at. */
const keep = (page: Page, name: string) =>
  process.env.DEMO_PICTURES ? page.screenshot({ path: path.join(process.env.DEMO_PICTURES, `${name}.png`) }) : undefined;

async function accessible(page: Page, what: string) {
  await page.mouse.move(1, 1); // on every page of the website a main button under the pointer is too pale
  const { violations } = await new AxeBuilder({ page })
    .setLegacyMode() // it opens no second tab, which would hide this one. There are no frames here
    .withTags(["wcag2a", "wcag2aa", "wcag21a", "wcag21aa", "wcag22aa", "best-practice"])
    .analyze();
  expect(violations.map((v) => `${v.id}: ${v.nodes.map((n) => n.target).join(", ")}`), what).toEqual([]);
}

/** A computer with a screen of this size, whose windows have the size they ask for. */
const on = ({ width, height }: { width: number; height: number }) => ({
  channel: "chromium",
  args: [`--screen-info={${width}x${height}}`, `--window-size=${width},${height}`],
});
const computer = (screen: { width: number; height: number }) => chromium.launch(on(screen));

/** Opens the link, and answers all that the page and the window ask outside. */
async function visitor(browser: Browser, platform: "ios" | "android" = "ios", options: BrowserContextOptions = { viewport: null }, his?: BrowserContext) {
  const phone = await PretendPhone.start(browser, platform);
  const context = his ?? (await browser.newContext(options));
  const wrong: string[] = [];
  const started: string[] = [];
  context.on("weberror", (e) => wrong.push(`error: ${e.error().message}`));
  context.on("console", (m) => {
    if (["error", "warning"].includes(m.type())) wrong.push(`${m.type()}: ${m.text()} ${m.location().url}`);
  });
  context.on("request", (r) => {
    if (!r.isNavigationRequest() && r.url().includes(REFERENCE)) wrong.push(`asked ${r.url()}`);
  });
  await context.route(`${OUTSIDE}/**`, (route) => {
    const headers = { "access-control-allow-origin": web.site, "access-control-allow-headers": "content-type, authorization" };
    if (route.request().method() === "POST" && !route.request().url().endsWith("/state")) started.push(route.request().url());
    return route.fulfill({ status: 201, headers, json: { id: "d1", viewer_key: VIEWER_KEY, ...phone.now } });
  });
  await context.routeWebSocket(/\/v1\/demos\/d1\/view$/, (socket) => phone.meet(socket));
  const visit = async () => {
    const page = await context.newPage();
    await page.goto(`${web.site}/demo#${REFERENCE}`);
    return page;
  };
  const end = async () => {
    await context.close();
    await phone.stop();
    expect(started, "demos that were started").toEqual([`${OUTSIDE}/v1/demos`]);
    expect(wrong, "what the page and the window must not do").toEqual([]);
  };
  return { context, phone, page: await visit(), visit, end };
}

const sizes = (own: Page) =>
  own.evaluate(() => ({
    outer: { width: window.outerWidth, height: window.outerHeight },
    inner: { width: window.innerWidth, height: window.innerHeight },
    screen: { width: window.screen.availWidth, height: window.screen.availHeight },
    scrolls: document.documentElement.scrollHeight > window.innerHeight || document.documentElement.scrollWidth > window.innerWidth,
  }));

/** The picture of the phone lies on the whole window: at most so many points of it are black. */
async function fills(own: Page, beside = 2) {
  await expect
    .poll(async () => {
      const [{ inner, scrolls }, picture] = [await sizes(own), await glass(own).boundingBox()];
      if (!picture) return "no picture";
      const free = [inner.width - picture.width, inner.height - picture.height].map(Math.round);
      return (!scrolls && Math.min(...free) >= 0 && Math.min(...free) <= 2 && Math.max(...free) <= beside) || `free ${free}, scrolls ${scrolls}`;
    }, "the phone fills its window")
    .toBe(true);
}

for (const [screen, name] of [[LAPTOP, "laptop"], [DESKTOP, "desktop"]] as const) {
  for (const platform of ["ios", "android"] as const) {
    test(`${platform}, ${name}: the window has the shape of the phone and the height of the screen`, async () => {
      const browser = await computer(screen);
      const { context, page, end } = await visitor(browser, platform);
      const own = await openPhone(page);
      await fills(own);

      const { outer, screen: room } = await sizes(own);
      expect(room, "the screen").toEqual(screen);
      expect(room.height - outer.height, "what of the height is not used").toBeLessThanOrEqual(2);
      await expect(own.getByRole("button")).toHaveCount(1); // nothing but the phone, and its one menu
      await keep(own, `window-${name}-${platform}`);
      await expect(isThere(page)).toBeVisible();
      await keep(page, `window-${name}-${platform}-page`);
      expect(context.pages()).toHaveLength(2);

      await dot(own).click();
      await expect(own.getByRole("dialog")).toBeVisible();
      await keep(own, `window-${name}-${platform}-menu`);
      await own.keyboard.press("Escape");
      await expect(dot(own)).toBeFocused();

      if (screen === LAPTOP) {
        const before = await glass(own).boundingBox();
        await press(own, "Turn");
        await expect.poll(async () => (await sizes(own)).inner.width > (await sizes(own)).inner.height, "the window is turned").toBe(true);
        await fills(own);
        const after = await glass(own).boundingBox();
        expect(Math.abs(after!.width - before!.height), "the phone is as long as it was").toBeLessThanOrEqual(2);
        await keep(own, `window-${name}-${platform}-turned`);
        await press(own, "Turn");
        await expect.poll(async () => (await sizes(own)).inner.width < (await sizes(own)).inner.height, "the window is upright").toBe(true);
        await fills(own);
      }
      await end();
      await browser.close();
    });
  }
}

test("a window that he makes smaller or wider shows the whole phone", async () => {
  const browser = await computer(LAPTOP);
  const { page, end } = await visitor(browser);
  const own = await openPhone(page);
  await fills(own);
  for (const [width, height] of [[420, 520], [900, 600], [500, 860]] as const) {
    await own.evaluate(([w, h]) => window.resizeTo(w, h), [width, height] as const);
    await expect.poll(async () => (await sizes(own)).outer.width).toBe(width);
    await fills(own, width);
  }
  await end();
  await browser.close();
});

test("the secret of the link is in no address, name, title or history, and the window has no way back", async () => {
  const browser = await computer(LAPTOP);
  const { page, end } = await visitor(browser);
  const own = await openPhone(page);
  await fills(own);
  for (const [where, one] of [["window", own], ["page", page]] as const) {
    const all = await one.evaluate(() => [location.href, document.title, window.name, JSON.stringify(history.state), document.referrer].join("\n"));
    expect(all, where).not.toContain(REFERENCE);
    expect(all, where).not.toContain(VIEWER_KEY);
    expect(await one.title()).toMatch(/^Corner shop is ready/);
  }
  expect(await own.evaluate(() => window.opener)).toBeNull();
  await accessible(page, "the page behind the window");
  await end();
  await browser.close();
});

test("a closed window ends nothing: the page opens the same phone again", async () => {
  const browser = await computer(LAPTOP);
  const { context, page, phone, end } = await visitor(browser);
  const own = await openPhone(page);
  await fills(own);
  await expect(isThere(page)).toBeVisible();
  await own.close();
  await expect(wasClosed(page)).toBeVisible();
  await expect(page.getByText("The phone goes on without it. You can open it again, or end the demo.")).toBeVisible();
  await accessible(page, "after the window was closed");
  await keep(page, "window-closed-page");
  expect(phone.said.filter((m) => m.t === "end")).toEqual([]);

  const again = await openPhone(page, page.getByRole("button", { name: "Open it again" }));
  await fills(again);
  await expect(isThere(page)).toBeVisible();
  expect(context.pages()).toHaveLength(2);
  await end();
  await browser.close();
});

test("the window and the page are each loaded again, and find one another", async () => {
  const browser = await computer(LAPTOP);
  const { context, page, end } = await visitor(browser);
  const own = await openPhone(page);
  await fills(own);

  await own.reload();
  await fills(own);
  await expect(isThere(page)).toBeVisible();

  const front = page.getByRole("button", { name: "Bring it to the front" });
  await front.click();
  await expect(front).toBeVisible();
  expect(context.pages(), "no other window").toHaveLength(2);

  await page.reload();
  await expect(isThere(page)).toBeVisible();
  await front.click();
  await expect(front, "also after the page was loaded again").toBeVisible();
  expect(context.pages(), "no other window").toHaveLength(2);
  await fills(own);
  await end();
  await browser.close();
});

test("with the same link he finds his phone from a new tab, also when all was closed", async () => {
  const browser = await computer(LAPTOP);
  const { context, page, visit, end } = await visitor(browser);
  const own = await openPhone(page);
  await fills(own);
  await page.close();
  await fills(own); // the phone does not need the page that opened it

  const second = await visit();
  await expect(isThere(second)).toBeVisible();
  await expect(second.getByText("This page cannot bring it to the front.")).toBeVisible();
  const moved = await openPhone(second, second.getByRole("button", { name: "Open it in a new window" }));
  await fills(moved);
  await expect.poll(() => context.pages().length, "the first window is closed").toBe(2);
  expect(own.isClosed()).toBe(true);

  await moved.close();
  await second.close();
  const third = await visit();
  await expect(wasClosed(third)).toBeVisible();
  const last = await openPhone(third, third.getByRole("button", { name: "Open it again" }));
  await fills(last);
  await end();
  await browser.close();
});

test("two pages were open before the start: both find the one phone", async () => {
  const browser = await computer(LAPTOP);
  const { page, visit, end } = await visitor(browser);
  const second = await visit();
  const own = await openPhone(page);
  await fills(own);
  await expect(isThere(page)).toBeVisible();

  const moved = await openPhone(second);
  await fills(moved);
  await expect(isThere(second)).toBeVisible();
  await expect.poll(() => own.isClosed(), "the first window is closed").toBe(true);
  await expect(page.getByRole("button", { name: "Open it in a new window" })).toBeVisible();
  await expect(isThere(page), "the first page has found it again").toBeVisible();
  await end(); // one start
  await browser.close();
});

test("he waits, closes the window, and a Mac becomes free: the page says that the phone goes on", async () => {
  const browser = await computer(LAPTOP);
  const { page, phone, end } = await visitor(browser);
  const own = await openPhone(page);
  await fills(own);
  phone.now = { ...phone.now, state: "waiting", away_seconds: 300, place: 1 };
  await own.close();
  await expect(wasClosed(page)).toBeVisible();
  await expect(page.getByText("If you do not, the demo ends soon, unless a machine becomes free before that.")).toBeVisible();
  await keep(page, "window-closed-in-the-line");
  phone.now = { ...phone.now, state: "starting", away_seconds: undefined, place: undefined };
  await expect(page.getByText("The phone goes on without it. You can open it again, or end the demo.")).toBeVisible({ timeout: 8000 });
  await end();
  await browser.close();
});

test("the menu hides nothing that has the focus, also on a small screen with all at twice its size", async () => {
  const folder = test.info().outputPath("browser");
  await mkdir(path.join(folder, "Default"), { recursive: true });
  // 1.2 to the power of this is 2. A browser gives a page no other way to be enlarged.
  await writeFile(path.join(folder, "Default/Preferences"), JSON.stringify({ partition: { default_zoom_level: { x: Math.log(2) / Math.log(1.2) } } }));
  const his = await chromium.launchPersistentContext(folder, { ...on({ width: 1024, height: 600 }), viewport: null });
  const browser = await computer(LAPTOP);
  const { page, end } = await visitor(browser, "ios", undefined, his);
  const own = await openPhone(page);
  await expect(glass(own)).toBeVisible();
  expect(await own.evaluate(() => devicePixelRatio)).toBe(2);
  await dot(own).click();
  const menu = own.getByRole("dialog");
  await expect(menu).toBeVisible();
  await menu.locator("summary").click();
  await keep(own, "window-menu-twice");

  const seen: string[] = [];
  for (let i = 0; i < 12; i++) {
    await own.keyboard.press("Tab");
    const at = await own.evaluate(() => {
      const it = document.activeElement!;
      const { x, y, width, height } = it.getBoundingClientRect();
      const top = document.elementFromPoint(x + width / 2, y + height / 2);
      const name = (it.getAttribute("aria-label") ?? it.textContent ?? "").trim();
      return it.closest("dialog") && it.tagName !== "DIALOG" ? { name, free: it.contains(top) } : undefined;
    });
    if (!at) continue; // the browser's own part of the way round
    expect(at.free, `${at.name} is not covered`).toBe(true);
    seen.push(at.name);
  }
  expect(seen).toEqual(expect.arrayContaining(["Turn", "Start the app again", "Two fingers", "End the demo"]));
  await end();
  await browser.close();
});

test("in a low window with room for it, the end of the demo stays in view", async () => {
  const browser = await computer(LAPTOP);
  const { page, end } = await visitor(browser);
  const own = await openPhone(page);
  await fills(own);
  await own.evaluate(() => window.resizeTo(420, 520));
  await expect.poll(async () => (await sizes(own)).outer.height).toBe(520);
  await dot(own).click();
  const menu = own.getByRole("dialog");
  await menu.locator("summary").click();
  await expect.poll(() => menu.evaluate((d) => d.scrollHeight > d.clientHeight), "there is more than fits").toBe(true);
  await menu.evaluate((d) => d.scrollTo(0, 0));
  await expect(menu.getByRole("button", { name: "End the demo" })).toBeInViewport({ ratio: 1 });
  await end();
  await browser.close();
});

test("only with the keyboard: what he types after a choice in the menu is for the app", async () => {
  const browser = await computer(LAPTOP);
  const { page, phone, end } = await visitor(browser, "android");
  const own = await openPhone(page);
  await fills(own);
  await expect(glass(own), "from the first picture on").toBeFocused();
  const goTo = async (goal: Locator) => {
    for (let i = 0; i < 20 && !(await goal.evaluate((e) => e === document.activeElement)); i++) await own.keyboard.press("Tab");
    await expect(goal).toBeFocused();
    await own.keyboard.press("Enter");
  };
  const choose = async (name: string) => {
    await goTo(dot(own));
    await goTo(own.getByRole("dialog").getByRole("button", { name, exact: true }));
  };
  /** What he does there, in the order in which it arrives. */
  const said = () =>
    phone.said.flatMap((m) => {
      if (m.t === "text") return m.text;
      if (m.t === "key") return m.key;
      if (m.t === "button") return m.name;
      return ["touch", "rotate", "restart", "end"].includes(m.t) ? m.t : [];
    });
  const hears = (text: string) => expect(own.getByRole("status").filter({ hasText: text }), "for a reader of the screen").toHaveCount(1);
  await hears("Corner shop is running.");
  const before = said().length;

  // The app asks for his code while it is still opening.
  await choose("Start the app again");
  await expect(own.getByRole("dialog")).toHaveCount(0);
  await expect(glass(own)).toBeFocused();
  await expect(glass(own), "a reader of the screen says what it is, and how to use it").toHaveAccessibleDescription(/Press Tab to leave the screen\. Keys you press go to the app/);
  await hears("The app is opening.");
  phone.tell({ t: "state", state: "launching" });
  await own.keyboard.type("12");
  phone.tell({ t: "state", state: "running" });
  await hears("Corner shop is running.");
  await own.keyboard.type("34");
  await own.keyboard.press("Enter");
  await expect.poll(() => said().slice(before)).toEqual(["restart", "1", "2", "3", "4", "enter"]);
  await expect(own.getByRole("dialog"), "Enter has opened no menu").toHaveCount(0);

  for (const [name, message] of [["Back", "back"], ["Turn", "rotate"]] as const) {
    const until = said().length;
    await choose(name);
    await expect(glass(own), name).toBeFocused();
    await own.keyboard.press("Enter");
    await expect.poll(() => said().slice(until)).toEqual([message, "enter"]);
  }
  await fills(own);

  // He looks, and chooses nothing: he stays where he was.
  await goTo(dot(own));
  await own.keyboard.press("Escape");
  await expect(dot(own)).toBeFocused();
  // He thinks again before the end.
  const until = said().length;
  await choose("End the demo");
  await goTo(own.getByRole("dialog").getByRole("button", { name: "Keep going" }));
  await expect(glass(own)).toBeFocused();
  await own.keyboard.type("5");
  await expect.poll(() => said().slice(until)).toEqual(["5"]);
  await end();
  await browser.close();
});

test("the credit is used up: the window says it before, closed once more in the last minute, and at the end with the page", async () => {
  const browser = await computer(LAPTOP);
  const { phone, page, end } = await visitor(browser, "android");
  const own = await openPhone(page);
  await fills(own);
  const line = own.getByText(/^This phone ends/);
  phone.tell({ t: "warning", reason: "no_credit", seconds: 63 });
  await expect(line).toHaveText("This phone ends in about 1 minute: the credit behind this link is used up.");
  await keep(own, "window-ends-soon");
  await accessible(own, "the phone ends soon");
  await own.getByRole("button", { name: "Close this message" }).click();
  await expect(line).toBeHidden();
  await expect(glass(own), "his next key is for the app").toBeFocused();
  await own.keyboard.press("a");
  await expect.poll(() => phone.said.at(-1)).toMatchObject({ t: "text", text: "a" });
  await expect(line, "the last minute").toHaveText("This phone ends in less than a minute: the credit behind this link is used up.", { timeout: 10_000 });
  await expect(glass(own)).toBeFocused();

  phone.tell({ ...phone.now, t: "demo", state: "ended", reason: "no_credit" });
  for (const [where, name] of [[own, "window"], [page, "page"]] as const) {
    await expect(where.getByRole("heading", { name: "This phone is not paid for any more." })).toBeVisible();
    await expect(where.getByText(/Please tell the person who gave you the link\.$/)).toBeVisible();
    await expect(where.getByRole("button", { name: "Start again" }), "it would end at once").toHaveCount(0);
    await keep(where, `window-no-credit-${name}`);
    await accessible(where, `without credit, the ${name}`);
  }
  await end();
  await browser.close();
});

test("he ends the demo from the page, with the window open and with it closed", async () => {
  for (const closed of [false, true]) {
    const browser = await computer(LAPTOP);
    const { page, phone, end } = await visitor(browser);
    const own = await openPhone(page);
    await fills(own);
    await expect(isThere(page)).toBeVisible();
    if (closed) {
      await own.close();
      await expect(wasClosed(page)).toBeVisible();
    }
    await page.getByRole("button", { name: "End the demo" }).click();
    await page.getByRole("button", { name: "End it" }).click();
    await expect.poll(() => phone.said.filter((m) => m.t === "end").length, "the service is told").toBe(1);
    phone.tell({ ...phone.now, t: "demo", state: "ended", reason: "ended_by_visitor" });
    await expect(page.getByRole("heading", { name: "You have ended the demo." })).toBeFocused();
    await expect.poll(() => own.isClosed(), "the window is gone").toBe(true);
    await expect(page.getByRole("button", { name: "Start again" })).toBeVisible();
    await end();
    await browser.close();
  }
});

/** What a browser does that opens no window for a page. */
const REFUSALS = {
  "opens no window": () => {
    window.open = () => null;
  },
  "gives a tab instead": () => {
    const open = window.open.bind(window);
    window.open = (...all) => open(all[0], all[1]); // without its size it is a tab
  },
};
for (const [what, refuse] of Object.entries(REFUSALS)) {
  for (const [screen, name] of [[LAPTOP, "laptop"], [DESKTOP, "desktop"]] as const) {
    test(`${name}, a browser that ${what}: the phone is in the page, at full height`, async () => {
      const browser = await computer(screen);
      const { context, page, end } = await visitor(browser);
      await page.evaluate(refuse);
      await starts(page).click();
      await expect(glass(page)).toBeVisible();
      await fills(page, screen.width);
      const [{ inner }, picture] = [await sizes(page), await glass(page).boundingBox()];
      expect(inner.height - picture!.height, "what of the height is not used").toBeLessThanOrEqual(2);
      await expect(page.getByRole("button")).toHaveCount(1);
      await expect.poll(() => context.pages().length).toBe(1);
      const beside = await dot(page).boundingBox();
      expect(beside!.x - picture!.x - picture!.width, "the button is next to the phone").toBeLessThan(41);
      if (what === "opens no window") await keep(page, `window-refused-${name}`);
      await end();
      await browser.close();
    });
  }
}

test("a phone opens no window: the app is in the same page", async ({ browser }) => {
  const upright = { ...devices["iPhone 14"], screen: undefined, viewport: { width: 390, height: 844 } };
  const { context, page, end } = await visitor(browser, "ios", upright);
  await starts(page).tap();
  await expect(glass(page)).toBeVisible();
  await fills(page, 844);
  expect(context.pages()).toHaveLength(1);
  await end();
});
