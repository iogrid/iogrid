/**
 * The whole way of a visitor who does not have the phone (ADR 0006): he opens a link, presses
 * Start, sees the picture move, taps and sees the change. Everything is real but the Mac and
 * what it shows (stage.ts).
 */
import path from "node:path";
import { setTimeout as sleep } from "node:timers/promises";

import AxeBuilder from "@axe-core/playwright";
import { chromium, devices, expect, test, type Browser, type BrowserContextOptions, type Page } from "@playwright/test";

import { freePort } from "../../../scripts/free-port.mjs";
import { startStage, type Stage } from "./stage";

/** No phone ends by itself. The maker of these links wants it after the shortest time without a touch. */
const FORGOTTEN = { idle_seconds: 60 };

/** The colour of the bar at the top of each part of the recording (record.mjs). */
const COLOURS = { start: "66,87,245", tapped: "18,128,92", typed: "138,75,0", wide: "109,40,217" };

let stage: Stage;
test.beforeAll(async () => {
  test.setTimeout(300_000);
  // The way through the relay. Both ways: both-ways.journey.ts.
  stage = await startStage({ BUILD_GATEWAY_DEMO_DIRECT: "off" });
});
test.afterAll(() => stage?.stop());
// eslint-disable-next-line no-empty-pattern
test.afterEach(({}, info) => {
  if (info.status !== info.expectedStatus) console.log(stage?.log());
});

const screen = (page: Page) => page.getByRole("application", { name: "Screen of Shop" });

/** What the canvas shows: its size, the colour of the bar, and a number for all of it. */
const shows = (page: Page) =>
  screen(page).evaluate((c: HTMLCanvasElement) => {
    const g = c.getContext("2d")!;
    const all = g.getImageData(0, 0, c.width, c.height).data;
    let sum = 0;
    for (let i = 0; i < all.length; i += 4) sum = (sum * 31 + all[i]!) | 0;
    return { size: `${c.width}x${c.height}`, bar: [...g.getImageData(8, 8, 1, 1).data].slice(0, 3), sum };
  });

const hasColour = (page: Page, part: keyof typeof COLOURS) =>
  expect
    .poll(async () => {
      const want = COLOURS[part].split(",").map(Number);
      const { bar } = await shows(page);
      return bar.every((v, i) => Math.abs(v - want[i]!) < 12) || String(bar); // a picture on its way loses a little
    }, `the picture of "${part}"`)
    .toBe(true);

/** A phone has nothing but the app on its screen: all else lies behind one button. */
const dot = (page: Page) => page.getByRole("button", { name: /^(.* left\. )?Menu$/ });
const menu = async (page: Page) => {
  if (await dot(page).isVisible()) await dot(page).click();
};
const press = async (page: Page, name: string) => {
  await menu(page);
  await page.getByRole("button", { name, exact: true }).click();
};
const starts = (page: Page) => page.getByRole("button", { name: /^(Start|Open)$/ });
const ends = async (page: Page) => {
  await press(page, "End the demo");
  await page.getByRole("button", { name: "End it" }).click();
};

/** The notice over the old picture. A screen reader has the same words in a place of its own. */
const opens = (page: Page) => page.locator("p:not([role])", { hasText: /^The app is opening\.$/ });

const isLive = async (page: Page) => {
  const { sum } = await shows(page);
  await expect.poll(async () => (await shows(page)).sum !== sum, "the picture moves").toBe(true);
};

async function accessible(page: Page, what: string) {
  const { violations } = await new AxeBuilder({ page })
    .setLegacyMode() // it opens no second tab, which would hide this one. There are no frames here
    .withTags(["wcag2a", "wcag2aa", "wcag21a", "wcag21aa", "wcag22aa", "best-practice"])
    .analyze();
  expect(violations.map((v) => `${v.id}: ${v.nodes.map((n) => n.target).join(", ")}`), what).toEqual([]);
}

/** A picture of the page for a person to look at. */
const keep = (page: Page, name: string) =>
  process.env.DEMO_PICTURES ? page.screenshot({ path: path.join(process.env.DEMO_PICTURES, `${name}.png`) }) : undefined;

/** Everything that the page must never do is looked at during the whole visit. */
async function visitor(browser: Browser, options: BrowserContextOptions = {}) {
  const context = await browser.newContext(options);
  const page = await context.newPage();
  return { context, page, wrong: await watch(page) };
}

async function watch(page: Page) {
  const wrong: string[] = [];
  page.on("pageerror", (e) => wrong.push(`error: ${e.message}`));
  page.on("console", (m) => {
    // The first is about this test, which looks into the canvas. The second is what Chromium
    // says when it stops a tab: it ends its connections too. The third: a phone is awake again,
    // and the page does not wait for a connection that was not open yet (connection.ts).
    const all = ["willReadFrequently", "Page entered Back-Forward Cache", "WebSocket is closed before the connection is established"];
    if (all.some((known) => m.text().includes(known))) return;
    if (["error", "warning"].includes(m.type())) wrong.push(`${m.type()}: ${m.text()}`);
  });
  page.on("request", (r) => {
    const { origin, hash, href } = new URL(r.url());
    if (![stage.site, stage.outside].includes(origin) || (hash && !r.isNavigationRequest())) wrong.push(`asked ${href}`);
  });
  // Which locks on the screen the page has, for as long as this document lives.
  await page.addInitScript(() => {
    const all: WakeLockSentinel[] = [];
    const ask = navigator.wakeLock.request.bind(navigator.wakeLock);
    navigator.wakeLock.request = async (what) => {
      all.push(await ask(what));
      return all.at(-1)!;
    };
    Object.assign(window, { held: () => all.filter((l) => !l.released).length });
  });
  return wrong;
}

/**
 * A phone whose tabs are hidden, and stopped, like those of a person. In a browser that
 * Playwright has started for itself every page is seen all the time.
 */
async function phoneThatLocks() {
  const port = await freePort();
  const started = await chromium.launch({ channel: "chromium", args: [`--remote-debugging-port=${port}`] });
  const browser = await chromium.connectOverCDP(`http://127.0.0.1:${port}`, { noDefaults: true });
  const context = browser.contexts()[0]!;
  const { viewport, deviceScaleFactor, userAgent } = devices["Pixel 7"];
  const tab = async () => {
    const page = await context.newPage();
    const cdp = await context.newCDPSession(page);
    // Held upright: without a word of it the screen lies on its side, as that of the machine does.
    const screenOrientation = { type: "portraitPrimary", angle: 0 } as const;
    await cdp.send("Emulation.setDeviceMetricsOverride", { ...viewport, deviceScaleFactor, mobile: true, screenOrientation });
    await cdp.send("Emulation.setTouchEmulationEnabled", { enabled: true, maxTouchPoints: 1 });
    await cdp.send("Emulation.setUserAgentOverride", { userAgent });
    return { page, cdp, wrong: await watch(page) };
  };
  const behind = await context.newPage();
  return { tab, behind, off: () => browser.close().then(() => started.close()) };
}

const keepsTheScreenOn = (page: Page) => page.evaluate(() => (window as unknown as { held(): number }).held() === 1);

for (const [name, options] of Object.entries<BrowserContextOptions>({
  computer: { viewport: { width: 1280, height: 800 } },
  phone: devices["Pixel 7"],
})) {
  test(`a visitor on a ${name}`, async ({ browser }) => {
    const { context, page, wrong } = await visitor(browser, options);
    const link = await stage.link("ios", FORGOTTEN);
    const reference = link.split("#")[1]!;
    const before = stage.asked.length;
    await page.goto(link);
    const start = starts(page);
    await expect(start).toBeEnabled();
    await expect(start, "seen without scrolling").toBeInViewport();
    expect(page.url()).toBe(`${stage.site}/demo`);
    expect(stage.asked.slice(before), "before Start nothing is asked").toEqual([]);
    await accessible(page, "the start");
    await keep(page, `${name}-1-start`);

    await start.click();
    await expect(page.getByRole("status").first()).toHaveText(/next in line|free Mac/);
    await expect(page.getByRole("progressbar", { name: "Start of the demo" })).toBeVisible();
    await expect(page.locator("[aria-current=step]")).toHaveText(/In line|Fresh machine/);
    await expect.poll(() => keepsTheScreenOn(page)).toBe(true);
    await expect(page.getByText(options.isMobile ? "Stay on this page: it keeps your screen on." : /^Leave this page open\./)).toBeVisible();
    await accessible(page, "while it waits");
    await keep(page, `${name}-2-waiting`);

    const mac = await stage.mac();
    await expect(screen(page)).toBeVisible({ timeout: 30_000 });
    await expect(page).toHaveTitle(/^Shop is ready/);
    await hasColour(page, "start");
    await isLive(page);
    if (!options.isMobile) {
      const icons = await page.getByRole("group", { name: "iPhone" }).locator("svg").evaluateAll((all) => all.map((e) => e.getBoundingClientRect().width));
      expect(icons, "each button has room for its icon").toEqual([16, 16, 16, 16, 16]);
    }
    // The keyboard is where it is needed.
    await expect(screen(page)).toBeFocused();
    await expect(page.getByRole("button", { name: "Back" }), "an iPhone has none").toHaveCount(0);
    await accessible(page, "while it runs");
    await keep(page, `${name}-3-running`);

    // A tap changes the picture.
    const box = (await screen(page).boundingBox())!;
    const tap = (x: number, y: number) => {
      const at = [box.x + x * box.width, box.y + y * box.height] as const;
      return options.hasTouch ? page.touchscreen.tap(...at) : page.mouse.click(...at);
    };
    await tap(0.5, 0.45);
    await hasColour(page, "tapped");
    await isLive(page);
    await keep(page, `${name}-4-after-the-tap`);

    // Typing. On a phone he asks for his own keyboard: the app's is in the picture.
    const waitsForText = page.getByText("The app is waiting for text.");
    await tap(0.5, 0.8);
    if (options.isMobile) {
      await press(page, "Use your own keyboard");
      await expect(waitsForText).toBeVisible();
      await page.getByLabel("Type into the app").pressSequentially("hi");
      await hasColour(page, "typed");
      await page.getByRole("button", { name: "Close the text field" }).tap();
    } else {
      await expect(waitsForText).toBeVisible();
      await screen(page).press("h");
      await hasColour(page, "typed");
    }

    // Two fingers with one mouse: they are seen, on both sides of the middle.
    if (!options.hasTouch) {
      await page.keyboard.down("Alt");
      await page.mouse.move(box.x + 0.3 * box.width, box.y + 0.3 * box.height);
      await page.mouse.down();
      const marks = screen(page).locator("xpath=following-sibling::span");
      await expect(marks).toHaveCount(2);
      const middles = await marks.evaluateAll((all) => all.map((e) => e.getBoundingClientRect()).map((r) => [r.x + r.width / 2, r.y + r.height / 2]));
      for (const [i, part] of [0.3, 0.7].entries()) {
        expect(Math.abs(middles[i]![0]! - box.x - part * box.width)).toBeLessThan(3);
        expect(Math.abs(middles[i]![1]! - box.y - part * box.height)).toBeLessThan(3);
      }
      await keep(page, `${name}-10-two-fingers`);
      await page.mouse.up();
      await page.keyboard.up("Alt");
      await expect(marks).toHaveCount(0);
    }

    // The app starts again. Until it is there the old picture stays where it is, and a finger on it does nothing.
    const place = () =>
      screen(page).evaluate((c) => {
        const { x, y, width, height } = c.getBoundingClientRect();
        return [x + window.scrollX, y + window.scrollY, width, height, document.documentElement.scrollHeight];
      });
    const stood = await place();
    await press(page, "Start the app again");
    await expect(opens(page)).toBeInViewport({ ratio: 1 });
    await expect(page.getByRole("status").first()).toHaveText("The app is opening.");
    await (options.hasTouch ? screen(page).tap() : screen(page).click());
    await hasColour(page, options.hasTouch ? "typed" : "tapped"); // the two fingers were the last
    expect(await place()).toEqual(stood);
    const [on, under] = [(await opens(page).boundingBox())!, (await screen(page).boundingBox())!];
    expect(Math.abs(on.x + on.width / 2 - under.x - under.width / 2), "in the middle of the picture").toBeLessThan(2);
    expect(on.y + on.height, "on the picture").toBeGreaterThan(under.y + 10);
    await keep(page, `${name}-16-opens`);
    await page.emulateMedia({ colorScheme: "dark" });
    await sleep(300); // the colours change slowly
    await keep(page, `${name}-17-opens-in-the-dark`);
    await page.emulateMedia({ colorScheme: "light" });
    await sleep(300);
    await accessible(page, "while the app opens");
    await expect(opens(page)).toHaveCount(0);
    await expect(page.getByRole("status").first()).toHaveText("Shop is running.");
    await hasColour(page, "start");
    await isLive(page);
    await hasColour(page, "start"); // the tap did not come after all
    await expect(waitsForText).toBeHidden();
    await press(page, "Turn");
    await hasColour(page, "wide");
    expect((await shows(page)).size).toBe("874x402");
    if (!options.isMobile) {
      const frame = await screen(page).evaluate((c) => c.parentElement!.offsetHeight - c.offsetHeight);
      expect(frame, "the frame turns with the picture").toBeLessThan(30);
    }
    await keep(page, `${name}-5-turned`);
    await press(page, "Turn");
    await hasColour(page, "start");

    // The page is loaded again: the same demo goes on.
    await page.reload();
    await hasColour(page, "start");
    await isLive(page);

    // Nobody touches it, and a button is enough to stay.
    const stay = page.getByRole("button", { name: "I am still here" });
    await expect(stay).toBeVisible({ timeout: 40_000 });
    await accessible(page, "the warning");
    await keep(page, `${name}-6-warning`);
    await stay.click();
    await expect(stay).toBeHidden();

    // Somebody else with the same link waits for his turn.
    const other = await visitor(browser);
    await other.page.goto(link);
    await other.page.getByRole("button", { name: "Start" }).click();
    await expect(other.page.getByRole("heading", { name: "Someone is using this link right now." })).toBeVisible();
    await other.context.close();

    await press(page, "End the demo");
    await accessible(page, "the question before the end");
    await page.getByRole("button", { name: "End it" }).click();
    await expect(page.getByRole("heading", { name: "You have ended the demo." })).toBeFocused();
    await expect.poll(() => keepsTheScreenOn(page), "the lock ends with the demo").toBe(false);
    await accessible(page, "the end");
    await keep(page, `${name}-7-end`);
    expect(await mac.ended, "the script on the Mac ends by itself").toBe(0);

    expect(wrong, "what the page must not do").toEqual([]);
    const logs = stage.log() + mac.said() + stage.asked.join("\n");
    const viewerKey = await page.evaluate(() => sessionStorage.getItem("iogrid-demo"));
    expect(viewerKey).toBe(JSON.stringify({ reference }));
    for (const secret of [reference, mac.key]) expect(logs).not.toContain(secret);
    await context.close();
  });
}

// Its browser refuses to keep the screen on, so it locks itself: the page is hidden and stops, as Chromium does it
// with a tab in the background. What Safari does nobody has tried here: there is none on our machines.
test("a phone that locks itself finds its place and its demo again", async () => {
  test.setTimeout(300_000);
  const phone = await phoneThatLocks();
  const { page, cdp, wrong } = await phone.tab();
  await page.addInitScript(() => {
    navigator.wakeLock.request = () => Promise.reject(new DOMException("it saves power", "NotAllowedError"));
    const seen: string[] = [];
    document.addEventListener("visibilitychange", () => seen.push(document.visibilityState));
    Object.assign(window, { seen });
  });
  const locked = async (seconds: number, line: () => void) => {
    await phone.behind.bringToFront();
    await cdp.send("Page.setWebLifecycleState", { state: "frozen" });
    line();
    await sleep(seconds * 1000);
    await cdp.send("Page.setWebLifecycleState", { state: "active" });
    await page.bringToFront();
  };
  const link = await stage.link("ios", FORGOTTEN);
  await page.goto(link);
  await starts(page).click();
  await expect(page.getByText("Stay on this page, and touch it now and then to keep your screen on.")).toBeVisible();
  await accessible(page, "without a lock on the screen");
  await keep(page, "phone-14-no-lock");
  const says = page.getByRole("status").first();
  await expect(says).toHaveText(/free Mac/);

  // While he waits. A page that was closed has 30 s, a phone has longer.
  await locked(40, stage.lines.cut);
  await expect(says).toHaveText(/free Mac/);
  expect(await page.evaluate(() => (window as unknown as { seen: string[] }).seen)).toEqual(["hidden", "visible"]);

  // While the machine starts. Nobody tells the page that its connection is dead.
  const mac = await stage.mac();
  await locked(25, stage.lines.die);
  await expect(screen(page)).toBeVisible({ timeout: 5_000 });
  await hasColour(page, "start");

  // While it runs. It would end 60 s after the first picture, but he is back, and that is enough.
  await locked(35, stage.lines.die);
  await isLive(page);
  await sleep(28_000);
  await isLive(page);

  // The warning is where he looks, and the picture stays where it is.
  await press(page, "Use your own keyboard");
  const field = page.getByLabel("Type into the app");
  await expect(field).toBeFocused();
  await sleep(500); // the picture makes room for the field
  const where = () => screen(page).evaluate((c) => c.getBoundingClientRect().top);
  const before = await where();
  const stay = page.getByRole("button", { name: "I am still here" });
  await expect(stay).toBeInViewport({ ratio: 1, timeout: 40_000 });
  await expect(field, "what he types is not hidden").toBeInViewport({ ratio: 1 });
  expect(await where()).toBe(before);
  await accessible(page, "the warning on top");
  await keep(page, "phone-15-warning-on-top");
  await stay.click();
  await expect(stay).toBeHidden();

  // The phone needed its memory: the tab is gone with all that it knew. He opens the link again.
  await page.close();
  const { page: again, wrong: later } = await phone.tab();
  await again.goto(link);
  await hasColour(again, "start");
  await isLive(again);

  // This time the browser keeps the screen on. It gives that up when he looks at something else.
  await expect.poll(() => keepsTheScreenOn(again)).toBe(true);
  await phone.behind.bringToFront();
  await expect.poll(() => keepsTheScreenOn(again)).toBe(false);
  await again.bringToFront();
  await expect.poll(() => keepsTheScreenOn(again)).toBe(true);
  await ends(again);
  await expect(again.getByRole("heading", { name: "You have ended the demo." })).toBeVisible();
  expect(await again.evaluate(() => localStorage.getItem("iogrid-demo")), "the key is forgotten").toBeNull();
  expect(await mac.ended).toBe(0);
  expect([...wrong, ...later]).toEqual([]);
  await phone.off();
});

for (const [name, options] of Object.entries<BrowserContextOptions>({
  computer: { viewport: { width: 1280, height: 800 } },
  phone: { ...devices["Pixel 7"], colorScheme: "dark" },
})) {
  test(`an app for Android has the button of its phone, on a ${name}`, async ({ browser }) => {
    const { context, page, wrong } = await visitor(browser, options);
    await page.goto(await stage.link("android"));
    await expect(starts(page), "seen without scrolling").toBeInViewport();
    const lacks = page.getByText("This Android phone has no Google services:");
    if (options.isMobile) {
      await page.getByRole("button", { name: "How this works" }).tap();
      await expect(page.getByText("A simulated Android phone has no Google services:"), "he can know it before he tries").toBeVisible();
      await page.keyboard.press("Escape");
    }
    await starts(page).click();
    if (!options.isMobile) await expect(lacks, "he knows it before he tries").toBeVisible();
    await accessible(page, "while an Android phone is waited for");
    await keep(page, `${name}-20-android-waiting`);

    const mac = await stage.mac();
    await expect(screen(page)).toBeVisible({ timeout: 30_000 });
    await hasColour(page, "start");
    await isLive(page);
    if (options.isMobile) {
      await keep(page, `${name}-21-android-app`);
      await dot(page).tap();
    } else {
      const buttons = page.getByRole("group", { name: "Android phone" }).getByRole("button");
      await expect(buttons).toHaveText(["Back", "Turn", "Two fingers", "Tap with keys", "Start the app again", "End the demo"]);
      const sizes = await buttons.evaluateAll((all) => all.map((e) => e.getBoundingClientRect()).map((r) => r.width >= 44 && r.height >= 44));
      expect(sizes, "large enough for a finger").toEqual(Array(6).fill(true));
    }
    await expect(lacks).toBeVisible();
    expect(await page.getByRole("main").innerText()).not.toMatch(/iPhone/);
    await accessible(page, "while an Android phone runs");
    await keep(page, `${name}-21-android-running`);

    // Into the app and back.
    const back = page.getByRole("button", { name: "Back", exact: true });
    if (options.isMobile) {
      await page.keyboard.press("Escape");
      await screen(page).tap();
      await hasColour(page, "tapped");
      await page.goBack(); // what his phone does when he goes back
      await hasColour(page, "start");
      await screen(page).tap();
      await hasColour(page, "tapped");
      await press(page, "Back");
      await hasColour(page, "start");
    } else {
      // First with the mouse, then with the keys alone.
      await screen(page).click();
      await hasColour(page, "tapped");
      await back.click();
      await hasColour(page, "start");
      await screen(page).click();
      await hasColour(page, "tapped");
      await screen(page).focus();
      await page.keyboard.press("Tab");
      await expect(back, "the first one after the screen").toBeFocused();
      await page.keyboard.press("Enter");
      await hasColour(page, "start");
      await expect(back, "so that he can press it again").toBeFocused();
    }

    await ends(page);
    await expect(page.getByRole("heading", { name: "You have ended the demo." })).toBeVisible();
    expect(await mac.ended).toBe(0);
    expect(wrong).toEqual([]);
    await context.close();
  });
}

test("a browser without WebCodecs gets JPEG", async ({ browser }) => {
  const { context, page, wrong } = await visitor(browser);
  await page.addInitScript(() => Reflect.deleteProperty(window, "VideoDecoder"));
  await page.goto(await stage.link());
  await page.getByRole("button", { name: "Start" }).click();
  const mac = await stage.mac();
  await hasColour(page, "start");
  await isLive(page);
  await screen(page).click();
  await hasColour(page, "tapped");
  // The machine is gone, and he is told so.
  mac.signal("SIGKILL");
  await expect(page.getByRole("heading", { name: "The machine stopped responding." })).toBeVisible();
  await expect(page.getByRole("button", { name: "Start again" })).toBeVisible();
  expect(wrong).toEqual([]);
  await context.close();
});

// There is no workloads-svc on this stage, so this test says what it says about the builds.
// The number itself, from the real one, is in coordinator/tests/builds.
test("a visitor who has builds before him reads how many", async ({ browser }) => {
  const { context, page, wrong } = await visitor(browser, { ...devices["Pixel 7"], reducedMotion: "reduce" });
  let tell = (_now: object) => {};
  await page.routeWebSocket(/\/v1\/demos\/[^/]+\/view$/, (socket) => {
    socket.connectToServer().onMessage((m) => {
      const said = typeof m === "string" ? (JSON.parse(m) as Record<string, unknown>) : {};
      if (said.t !== "demo" || said.state !== "waiting") return socket.send(m);
      tell = (now) => socket.send(JSON.stringify({ ...said, ...now }));
      tell({ machine: true, builds_before: 3 });
    });
  });
  await page.goto(await stage.link());
  await starts(page).click();
  const says = page.getByRole("status").first();
  await expect(says).toHaveText("3 builds are ahead of you.");
  await expect(page).toHaveTitle(/^Waiting for a Mac/);
  const bar = page.getByRole("progressbar");
  await expect(bar, "nothing is done for him yet").not.toHaveAttribute("aria-valuenow");
  await expect(page.getByText(/^You have been waiting for 0:0\d\.$/)).toBeVisible();
  await accessible(page, "with builds before him");
  await keep(page, "phone-13-builds-before");
  tell({ machine: true, builds_before: 1 });
  await expect(says).toHaveText("1 build is ahead of you.");
  tell({ machine: true, builds_before: 0 });
  await expect(says).toHaveText("It is your turn. We are waiting for a free Mac.");
  tell({ state: "starting", place: undefined });
  await expect(says).toHaveText("A Mac is preparing a fresh machine for you.");
  await expect(bar).toHaveAttribute("aria-valuenow", /^\d$/);
  expect(await bar.locator("div").evaluate((e) => getComputedStyle(e).transitionProperty), "he wants no movement").toBe("none");
  const mac = await stage.mac();
  await expect(screen(page)).toBeVisible({ timeout: 30_000 });
  await ends(page);
  await expect(page.getByRole("heading", { name: "You have ended the demo." })).toBeVisible();
  await mac.ended;
  expect(wrong).toEqual([]);
  await context.close();
});

test("only with the keyboard, and without movement", async ({ browser }) => {
  const { context, page, wrong } = await visitor(browser, { reducedMotion: "reduce", colorScheme: "dark" });
  await page.goto(await stage.link());
  const press = async (name: string, key = "Enter") => {
    const goal = page.getByRole("button", { name, exact: true });
    await expect(goal).toBeEnabled();
    for (let i = 0; i < 20 && !(await goal.evaluate((e) => e === document.activeElement)); i++) await page.keyboard.press("Tab");
    await expect(goal).toBeFocused();
    const ring = await goal.evaluate((e) => getComputedStyle(e).boxShadow !== "none" || getComputedStyle(e).outlineStyle !== "none");
    expect(ring, `${name} shows that it has the focus`).toBe(true);
    await page.keyboard.press(key);
  };
  await press("Start");
  await expect(page.getByRole("heading", { level: 1 })).toBeFocused();
  const mac = await stage.mac();
  await expect(screen(page)).toBeFocused();
  await accessible(page, "in the dark");
  await keep(page, "computer-8-dark");
  await page.keyboard.type("x");
  await hasColour(page, "typed");
  await press("Start the app again", "Space"); // Tab leaves the screen
  await expect(opens(page)).toBeInViewport({ ratio: 1 });
  await accessible(page, "while the app opens, in the dark");
  await hasColour(page, "start");

  // A tap and a swipe, without a mouse: the picture changes only when a finger went up.
  await press("Tap with keys");
  await expect(screen(page)).toBeFocused();
  await expect(page.getByRole("status").filter({ hasText: "You are tapping with keys." })).toBeVisible();
  await expect(screen(page)).toHaveAccessibleDescription(/arrow keys move the point\. Enter taps/);
  const point = screen(page).locator("xpath=following-sibling::span");
  const where = () =>
    point.evaluate((e) => {
      const [p, c] = [e.getBoundingClientRect(), e.parentElement!.querySelector("canvas")!.getBoundingClientRect()];
      return [(p.x + p.width / 2 - c.x) / c.width, (p.y + p.height / 2 - c.y) / c.height].map((v) => Math.round(v * 100) / 100);
    });
  expect(await where()).toEqual([0.5, 0.5]);
  for (let i = 0; i < 20; i++) await page.keyboard.press("ArrowDown");
  expect(await where()).toEqual([0.5, 0.73]);
  await accessible(page, "with the point of the keys");
  await keep(page, "computer-11-keys");
  await page.keyboard.press("Enter");
  await hasColour(page, "tapped");
  await expect(page.getByText("The app is waiting for text."), "the tap was where the point is").toBeVisible();
  await press("Start the app again", "Space");
  await hasColour(page, "start");
  for (let i = 0; i < 20 && !(await screen(page).evaluate((e) => e === document.activeElement)); i++) await page.keyboard.press("Shift+Tab");
  await expect(screen(page)).toBeFocused();
  await page.keyboard.press("Shift+ArrowUp");
  await hasColour(page, "tapped");
  await page.keyboard.type("y");
  await hasColour(page, "typed");
  await press("End the demo");
  await page.keyboard.press("Escape");
  await expect(page.getByRole("button", { name: "End the demo" })).toBeFocused();
  await page.keyboard.press("Enter");
  await expect(page.getByRole("button", { name: "End it" })).toBeFocused();
  await page.keyboard.press("Enter");
  await expect(page.getByRole("heading", { name: "You have ended the demo." })).toBeFocused();
  await mac.ended;
  expect(wrong).toEqual([]);
  await context.close();
});

test("with the few colours of the browser a button is still one", async ({ browser }) => {
  const { context, page } = await visitor(browser, { forcedColors: "active" });
  await page.goto(await stage.link());
  const start = page.getByRole("button", { name: "Start" });
  await expect(start).toBeEnabled();
  expect(await start.evaluate((e) => getComputedStyle(e).borderTopWidth)).toBe("1px");
  await keep(page, "computer-12-forced-colours");
  await context.close();
});

test("a link that cannot work", async ({ browser }) => {
  const { context, page, wrong } = await visitor(browser);
  await page.goto(`${stage.site}/demo`);
  await expect(page.getByRole("heading", { name: "This link is incomplete." })).toBeVisible();
  await page.goto(`${stage.site}/demo#${"x".repeat(43)}`);
  await page.getByRole("button", { name: "Start" }).click();
  await expect(page.getByRole("heading", { name: "This link does not work." })).toBeVisible();
  await accessible(page, "a link that does not work");
  await keep(page, "computer-9-unknown-link");
  // The answer of 404 is written into the console by the browser itself.
  expect(wrong.filter((w) => !w.includes("404"))).toEqual([]);
  // The other pages have nothing of this one, and nothing leads to it yet.
  const home = await page.goto(`${stage.site}/`);
  expect(home!.headers()["content-security-policy"]).toBeUndefined();
  expect(await page.content()).not.toContain("/demo");
  await context.close();
});
