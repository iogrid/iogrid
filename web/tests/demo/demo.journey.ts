/**
 * The whole way of a visitor who has no iPhone (ADR 0006): he opens a link, presses Start,
 * sees the picture move, taps and sees the change. Everything is real but the Mac and what
 * it shows (stage.ts).
 */
import path from "node:path";

import AxeBuilder from "@axe-core/playwright";
import { devices, expect, test, type BrowserContextOptions, type Page } from "@playwright/test";

import { startStage, type Stage } from "./stage";

/** The colour of the bar at the top of each part of the recording (record.mjs). */
const COLOURS = { start: "66,87,245", tapped: "18,128,92", typed: "138,75,0", home: "31,41,55", wide: "109,40,217" };

let stage: Stage;
test.beforeAll(async () => {
  test.setTimeout(300_000);
  // The end of the time comes with its warning soon enough to be seen here.
  stage = await startStage({ BUILD_GATEWAY_DEMO_IDLE_SECONDS: "40" });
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

const isLive = async (page: Page) => {
  const { sum } = await shows(page);
  await expect.poll(async () => (await shows(page)).sum !== sum, "the picture moves").toBe(true);
};

async function accessible(page: Page, what: string) {
  const { violations } = await new AxeBuilder({ page })
    .withTags(["wcag2a", "wcag2aa", "wcag21a", "wcag21aa", "wcag22aa", "best-practice"])
    .analyze();
  expect(violations.map((v) => `${v.id}: ${v.nodes.map((n) => n.target).join(", ")}`), what).toEqual([]);
}

/** A picture of the page for a person to look at. */
const keep = (page: Page, name: string) =>
  process.env.DEMO_PICTURES ? page.screenshot({ path: path.join(process.env.DEMO_PICTURES, `${name}.png`) }) : undefined;

/** Everything that the page must never do is looked at during the whole visit. */
async function visitor(browser: import("@playwright/test").Browser, options: BrowserContextOptions = {}) {
  const context = await browser.newContext(options);
  const page = await context.newPage();
  const wrong: string[] = [];
  page.on("pageerror", (e) => wrong.push(`error: ${e.message}`));
  page.on("console", (m) => {
    // The one with willReadFrequently is about this test, which looks into the canvas.
    if (["error", "warning"].includes(m.type()) && !m.text().includes("willReadFrequently")) wrong.push(`${m.type()}: ${m.text()}`);
  });
  page.on("request", (r) => {
    const { origin, hash, href } = new URL(r.url());
    if (![stage.site, stage.outside].includes(origin) || (hash && !r.isNavigationRequest())) wrong.push(`asked ${href}`);
  });
  return { context, page, wrong };
}

for (const [name, options] of Object.entries<BrowserContextOptions>({
  computer: { viewport: { width: 1280, height: 800 } },
  phone: devices["Pixel 7"],
})) {
  test(`a visitor on a ${name}`, async ({ browser }) => {
    const { context, page, wrong } = await visitor(browser, options);
    const link = await stage.link();
    const reference = link.split("#")[1]!;
    const before = stage.asked.length;
    await page.goto(link);
    const start = page.getByRole("button", { name: "Start" });
    await expect(start).toBeEnabled();
    await expect(start, "seen without scrolling").toBeInViewport();
    expect(page.url()).toBe(`${stage.site}/demo`);
    expect(stage.asked.slice(before), "before Start nothing is asked").toEqual([]);
    await accessible(page, "the start");
    await keep(page, `${name}-1-start`);

    await start.click();
    await expect(page.getByRole("status").first()).toHaveText(/next one in the line|free Mac/);
    await expect(page.getByText(/You have waited 0:0[2-9]/)).toBeVisible();
    await expect(page.getByText("We have not measured yet").or(page.getByText(/last (start|\d+ starts) took/)).first()).toBeVisible();
    await accessible(page, "while it waits");
    await keep(page, `${name}-2-waiting`);

    const mac = await stage.mac();
    await expect(screen(page)).toBeVisible({ timeout: 30_000 });
    await expect(page).toHaveTitle(/^Shop is ready/);
    await hasColour(page, "start");
    await isLive(page);
    const icons = await page.getByRole("group", { name: "iPhone" }).locator("svg").evaluateAll((all) => all.map((e) => e.getBoundingClientRect().width));
    expect(icons, "each button has room for its icon").toEqual([16, 16, 16, 16, 16, 16]);
    // The keyboard is where it is needed.
    await expect(screen(page)).toBeFocused();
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

    // Typing. A phone has only the field.
    await tap(0.5, 0.8);
    await expect(page.getByText("The app waits for a text.")).toBeVisible();
    if (options.hasTouch) await page.getByLabel("Type into the app").pressSequentially("hi");
    else await screen(page).press("h");
    await hasColour(page, "typed");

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

    await page.getByRole("button", { name: "Home" }).click();
    await hasColour(page, "home");
    await expect(page.getByText("The app waits for a text.")).toBeHidden();
    await page.getByRole("button", { name: "Turn" }).click();
    await hasColour(page, "wide");
    expect((await shows(page)).size).toBe("874x402");
    const frame = await screen(page).evaluate((c) => c.parentElement!.offsetHeight - c.offsetHeight);
    expect(frame, "the frame turns with the picture").toBeLessThan(30);
    await keep(page, `${name}-5-turned`);
    await page.getByRole("button", { name: "Turn" }).click();
    await hasColour(page, "start");

    // The page is loaded again: the same demo goes on.
    await page.reload();
    await hasColour(page, "start");
    await isLive(page);

    // Nobody touches it, and a button is enough to stay.
    const stay = page.getByRole("button", { name: "I am still here" });
    await expect(stay).toBeVisible({ timeout: 30_000 });
    await accessible(page, "the warning");
    await keep(page, `${name}-6-warning`);
    await stay.click();
    await expect(stay).toBeHidden();

    // Somebody else with the same link waits for his turn.
    const other = await visitor(browser);
    await other.page.goto(link);
    await other.page.getByRole("button", { name: "Start" }).click();
    await expect(other.page.getByRole("heading", { name: "Somebody is using this link now." })).toBeVisible();
    await other.context.close();

    await page.getByRole("button", { name: "End", exact: true }).click();
    await accessible(page, "the question before the end");
    await page.getByRole("button", { name: "End it" }).click();
    await expect(page.getByRole("heading", { name: "You have ended the demo." })).toBeFocused();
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
  mac.kill();
  await expect(page.getByRole("heading", { name: "The machine is gone." })).toBeVisible();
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
  await page.getByRole("button", { name: "Start" }).click();
  const says = page.getByRole("status").first();
  await expect(says).toHaveText("3 builds are before you.");
  await expect(page).toHaveTitle(/^Waiting for a Mac/);
  const dot = page.locator(".animate-pulse");
  await expect(dot, "nothing is done for him yet").toHaveCount(0);
  await accessible(page, "with builds before him");
  await keep(page, "phone-13-builds-before");
  tell({ machine: true, builds_before: 1 });
  await expect(says).toHaveText("1 build is before you.");
  tell({ machine: true, builds_before: 0 });
  await expect(says).toHaveText("It is your turn. We wait for a free Mac.");
  tell({ state: "starting", place: undefined });
  await expect(says).toHaveText("A Mac prepares a fresh machine for you.");
  expect(await dot.evaluate((e) => getComputedStyle(e).animationName), "he wants no movement").toBe("none");
  const mac = await stage.mac();
  await expect(screen(page)).toBeVisible({ timeout: 30_000 });
  await page.getByRole("button", { name: "End", exact: true }).click();
  await page.getByRole("button", { name: "End it" }).click();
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
  await press("Home", "Space"); // Tab leaves the screen
  await hasColour(page, "home");

  // A tap and a swipe, without a mouse: the picture changes only when a finger went up.
  await press("Tap with keys");
  await expect(screen(page)).toBeFocused();
  await expect(page.getByRole("status").filter({ hasText: "You tap with keys." })).toBeVisible();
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
  await expect(page.getByText("The app waits for a text."), "the tap was where the point is").toBeVisible();
  await press("Home", "Space");
  await hasColour(page, "home");
  await page.keyboard.press("Shift+Tab");
  await expect(screen(page)).toBeFocused();
  await page.keyboard.press("Shift+ArrowUp");
  await hasColour(page, "tapped");
  await page.keyboard.type("y");
  await hasColour(page, "typed");
  await press("End");
  await page.keyboard.press("Escape");
  await expect(page.getByRole("button", { name: "End", exact: true })).toBeFocused();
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
  await expect(page.getByRole("heading", { name: "This link is not complete." })).toBeVisible();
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
