/**
 * The app on the whole screen of a phone: the built page in Chromium, set to the sizes and
 * the names of phones, with a stand-in for the relay and the device (pretend-phone.ts).
 *
 * What only a real phone shows: the bars of its browser, its notch and its round corners, a
 * swipe from the edge of the glass, its own keyboard. There is no Safari on our machines.
 */
import path from "node:path";

import AxeBuilder from "@axe-core/playwright";
import { devices, expect, test, type Browser, type BrowserContextOptions, type CDPSession, type Page } from "@playwright/test";

import { press } from "./pages";
import { EDGES, PretendPhone } from "./pretend-phone";
import { startWebsite } from "./stage";
import { followsTheDevice } from "../look";

const OUTSIDE = "https://build.example";
const REFERENCE = "r".repeat(43);

let web: Awaited<ReturnType<typeof startWebsite>>;
test.beforeAll(async () => {
  test.setTimeout(120_000);
  web = await startWebsite(OUTSIDE);
});
test.afterAll(() => web?.stop());

const glass = (page: Page) => page.getByRole("application", { name: "Screen of Corner shop" });
const dot = (page: Page) => page.getByRole("button", { name: /Menu$/ });

/** A picture of the page for a person to look at. */
const keep = (page: Page, name: string) =>
  process.env.DEMO_PICTURES ? page.screenshot({ path: path.join(process.env.DEMO_PICTURES, `${name}.png`) }) : undefined;

async function accessible(page: Page, what: string) {
  const { violations } = await new AxeBuilder({ page })
    .setLegacyMode()
    .withTags(["wcag2a", "wcag2aa", "wcag21a", "wcag21aa", "wcag22aa", "best-practice"])
    .analyze();
  expect(violations.map((v) => `${v.id}: ${v.nodes.map((n) => n.target).join(", ")}`), what).toEqual([]);
}

/** Opens the link on a phone, and answers all that the page asks outside. */
async function visitor(browser: Browser, phone: PretendPhone, options: BrowserContextOptions) {
  const context = await browser.newContext(options);
  await followsTheDevice(context);
  const page = await context.newPage();
  // Safari on an iPhone has no full screen for a page. Chromium has, also under that name.
  if (options.userAgent!.includes("iPhone"))
    await page.addInitScript(() => {
      Reflect.deleteProperty(Element.prototype, "requestFullscreen");
      Reflect.deleteProperty(Document.prototype, "fullscreenEnabled");
    });
  const wrong: string[] = [];
  page.on("pageerror", (e) => wrong.push(`error: ${e.message}`));
  page.on("console", (m) => {
    if (["error", "warning"].includes(m.type())) wrong.push(`${m.type()}: ${m.text()}`);
  });
  await page.route(`${OUTSIDE}/**`, (r) =>
    r.fulfill({
      status: 201,
      headers: { "access-control-allow-origin": web.site, "access-control-allow-headers": "content-type, authorization" },
      json: { id: "d1", viewer_key: "k".repeat(43), ...phone.now },
    }),
  );
  await page.routeWebSocket(/\/v1\/demos\/d1\/view$/, (socket) => phone.meet(socket));
  await page.goto(`${web.site}/demo#${REFERENCE}`);
  await expect(page.getByRole("button", { name: "Open" })).toBeEnabled();
  const start = async () => {
    await page.getByRole("button", { name: "Open" }).tap();
    await expect(glass(page)).toBeVisible();
    await expect.poll(() => shows(page)).toBe(EDGES[phone.platform][0]);
  };
  const end = async () => {
    await context.close();
    await phone.stop();
    expect(wrong, "what the page must not do").toEqual([]);
  };
  return { page, cdp: await context.newCDPSession(page), start, end };
}

/** The colour of the picture at its upper edge, as it lies on the glass now. */
const shows = (page: Page) =>
  glass(page).evaluate((canvas: HTMLCanvasElement) => {
    if (!canvas.width) return "";
    const one = new OffscreenCanvas(1, 1).getContext("2d")!;
    one.drawImage(canvas, canvas.width / 2, 4, 1, 1, 0, 0, 1, 1);
    const [r, g, b] = one.getImageData(0, 0, 1, 1).data;
    const near = (all: number[]) => [r!, g!, b!].every((v, i) => Math.abs(v - all[i]!) < 6);
    return near([20, 60, 92]) ? "rgb(20, 60, 92)" : `rgb(${r}, ${g}, ${b})`;
  });

/** What a person sees: for a grid of points over the whole screen, whose element is on top. */
const seen = (page: Page) =>
  page.evaluate(() => {
    const all = new Set<string>();
    for (let x = 2; x < window.innerWidth; x += 12)
      for (let y = 2; y < window.innerHeight; y += 12) {
        const e = document.elementFromPoint(x, y);
        all.add(e?.closest("[data-full]") ? "the app" : (e?.tagName ?? "nothing"));
      }
    return {
      seen: [...all],
      scrolls: document.documentElement.scrollHeight > window.innerHeight || document.documentElement.scrollWidth > window.innerWidth,
      asOnTheScreen: window.visualViewport!.scale,
    };
  });
/** Whether the open dialog can be SEEN. What lies under it is inert, so the element at a point says nothing: the picture does. */
const onTop = async (page: Page) => {
  const dialog = page.getByRole("dialog");
  await expect(dialog).toBeVisible();
  const clip = await dialog.evaluate((e: HTMLElement) => {
    for (const one of [e, ...e.querySelectorAll<HTMLElement>("*")]) one.style.background = "rgb(255, 0, 255)";
    const { x, y, width, height } = e.getBoundingClientRect();
    return { x, y, width, height };
  });
  const png = (await page.screenshot({ clip })).toString("base64");
  return page.evaluate(async (all) => {
    const picture = await createImageBitmap(new Blob([Uint8Array.from(atob(all), (c) => c.charCodeAt(0))]));
    const paper = new OffscreenCanvas(picture.width, picture.height).getContext("2d")!;
    paper.drawImage(picture, 0, 0);
    const { data } = paper.getImageData(0, 0, picture.width, picture.height);
    let its = 0;
    for (let i = 0; i < data.length; i += 4) if (data[i]! > 200 && data[i + 1]! < 60 && data[i + 2]! > 200) its++;
    return its / (data.length / 4) > 0.5;
  }, png);
};
const wholeScreen = (page: Page) => page.evaluate(() => document.fullscreenElement !== null);
/** Where the tile and the name begin. */
const places = (page: Page) =>
  page.evaluate(() => {
    const name = document.querySelector("[data-full] h1")!;
    return [name.previousElementSibling!, name].map((e) => Math.round(e.getBoundingClientRect().top));
  });
const ONLY_THE_APP = { seen: ["the app"], scrolls: false, asOnTheScreen: 1 };

const finger = (cdp: CDPSession, type: "touchStart" | "touchMove" | "touchEnd", ...touchPoints: { x: number; y: number; id?: number }[]) =>
  cdp.send("Input.dispatchTouchEvent", { type, touchPoints });

const IPHONE = { ...devices["iPhone 14"], screen: undefined };
const PIXEL = { ...devices["Pixel 7"], screen: undefined };
const PHONES: [name: string, platform: "ios" | "android", options: BrowserContextOptions][] = [
  ["iphone-390x844", "ios", { ...IPHONE, viewport: { width: 390, height: 844 } }],
  ["iphone-430x932", "ios", { ...IPHONE, viewport: { width: 430, height: 932 } }],
  ["iphone-390x664-with-the-bars-of-safari", "ios", { ...IPHONE, viewport: { width: 390, height: 664 } }],
  ["android-360x800", "android", { ...PIXEL, viewport: { width: 360, height: 800 } }],
  ["android-430x932", "android", { ...PIXEL, viewport: { width: 430, height: 932 } }],
  ["android-shows-an-iphone-360x800", "ios", { ...PIXEL, viewport: { width: 360, height: 800 } }],
  ["iphone-shows-an-android-390x844", "android", { ...IPHONE, viewport: { width: 390, height: 844 } }],
];

for (const [name, platform, options] of PHONES) {
  test(`one tap, and there is nothing but the app: ${name}`, async ({ browser }) => {
    const phone = await PretendPhone.start(browser, platform);
    phone.steps = [
      [0, { t: "state", state: "booting" }],
      [1500, { t: "state", state: "installing" }],
    ];
    const { page, start, end } = await visitor(browser, phone, options);
    const { width, height } = options.viewport!;
    expect(await seen(page), "before the start").toEqual(ONLY_THE_APP);
    await expect(page.getByText(/that machine and the app can see your internet address/)).toBeInViewport({ ratio: 1 });
    await expect(page.getByRole("button", { name: "How this works" })).toBeInViewport({ ratio: 1 });
    await accessible(page, "before the start");
    await keep(page, `${name}-1-before`);
    const face = await places(page);
    await page.getByRole("button", { name: "How this works" }).tap();
    const how = page.getByRole("dialog", { name: "How this works" });
    await expect(how.getByRole("checkbox", { name: "Send everything through iogrid instead" })).toBeVisible();
    await page.waitForTimeout(400); // it slides in
    await keep(page, `${name}-1b-how-this-works`);
    await accessible(page, "how this works");
    await how.getByRole("button", { name: "Close" }).tap();
    await expect(how).toBeHidden();
    const started = start();
    await expect(page.getByRole("progressbar")).toBeVisible();
    expect(await places(page), "the one goes over into the other").toEqual(face);
    await expect(page.getByText(/Google/)).toHaveCount(0);
    await expect(page.locator("[aria-current=step]")).toHaveText(/Phone/);
    expect(await seen(page), "while he waits").toEqual(ONLY_THE_APP);
    await expect(page.getByRole("button", { name: "Stop waiting" })).toBeInViewport({ ratio: 1 });
    await keep(page, `${name}-2-waiting`);
    await accessible(page, "while he waits");
    await started;

    expect(await seen(page), "while it runs").toEqual(ONLY_THE_APP);
    const box = (await glass(page).boundingBox())!;
    const shape = phone.size.width / phone.size.height;
    expect(Math.abs(box.width - box.height * shape), "neither stretched").toBeLessThan(1);
    expect(box.x >= 0 && box.y >= 0 && box.x + box.width <= width && box.y + box.height <= height, "nor cut").toBe(true);
    expect(Math.min(width - box.width, height - box.height), "as large as it can be").toBeLessThan(1);
    // Beside the picture is its own edge, not a frame.
    const beside = await page.locator("[data-full] canvas[aria-hidden]").evaluate((canvas: HTMLCanvasElement) => {
      const one = new OffscreenCanvas(1, 1).getContext("2d", { willReadFrequently: true })!;
      return [0, canvas.height - 1].map((y) => {
        one.drawImage(canvas, canvas.width / 2, y, 1, 1, 0, 0, 1, 1);
        return [...one.getImageData(0, 0, 1, 1).data.slice(0, 3)];
      });
    });
    if (box.y > 1) {
      const edges = EDGES[platform].map((c) => c.match(/\d+/g)!.map(Number));
      const off = beside.flatMap((c, i) => c.map((v, k) => Math.abs(v - edges[i]![k]!)));
      expect(Math.max(...off), `the colours of the picture's edges: ${JSON.stringify(beside)}`).toBeLessThan(10);
    }
    // The one button lies beside the picture, where there is room beside it.
    const button = (await dot(page).boundingBox())!;
    if (height - box.height > 60) expect(button.y + button.height / 2, "below the picture").toBeGreaterThan(box.y + box.height);
    const isFull = await page.evaluate(() => document.fullscreenElement !== null);
    expect(isFull, "full, where the browser gives it").toBe(!options.userAgent!.includes("iPhone"));
    await keep(page, `${name}-3-app`);
    await accessible(page, "while it runs");

    await dot(page).tap();
    const menu = page.getByRole("dialog", { name: "Corner shop" });
    await expect(page.getByRole("timer"), "no clock").toHaveCount(0);
    await expect(menu.getByRole("button", { name: "End the demo" }), "found without a search").toBeInViewport({ ratio: 1 });
    await expect(menu.getByRole("button", { name: "Full screen" }), "it is there already, or never").toHaveCount(0);
    await page.waitForTimeout(400); // it slides in
    const signs = menu.getByRole("listitem").filter({ visible: true });
    await expect(signs, "each is a sign and one or two words").toHaveText([...(platform === "android" ? ["Back"] : []), "Turn", "Keyboard", "Paste", "Open link", "Restart app", "More"].map((w) => new RegExp(`^${w}`)));
    for (const sign of await signs.getByRole("button").all()) {
      const { width, height } = (await sign.boundingBox())!;
      expect(Math.min(width, height), "large enough for a finger").toBeGreaterThanOrEqual(44);
      await expect(sign).toBeInViewport({ ratio: 1 });
      expect((await sign.innerText()).trim().split(/\s+/).length).toBeLessThanOrEqual(2);
    }
    if (height >= 640) expect(await menu.evaluate((d) => d.scrollHeight - d.clientHeight), "nothing to scroll").toBe(0);
    await keep(page, `${name}-4-menu`);
    await accessible(page, "the menu");
    await menu.getByRole("button", { name: "More" }).tap();
    await expect(menu.getByRole("button", { name: "Move button" })).toBeVisible();
    await menu.getByText("Good to know", { exact: true }).tap();
    await expect(menu.getByRole("group").getByText("If you only close this page, the phone goes on: open the same link in this browser to come back.")).toBeVisible();
    await accessible(page, "all of the menu");
    await end();
  });
}

test("a finger is with the app at once, and the browser keeps none of its own gestures", async ({ browser }) => {
  const phone = await PretendPhone.start(browser, "ios");
  const { page, cdp, start, end } = await visitor(browser, phone, PHONES[0]![2]);
  await start();
  // Two parts: from the glass to the page (the browser's), from the page to the message on its way (ours).
  await page.evaluate(() => {
    const took: Record<string, number[]> = { "glass to page": [], down: [], move: [], up: [] };
    let since = 0;
    for (const type of ["pointerdown", "pointermove", "pointerup"])
      window.addEventListener(type, (e) => {
        since = performance.now();
        if (type === "pointerdown") took["glass to page"]!.push(since - e.timeStamp);
      }, true);
    const { send } = WebSocket.prototype;
    WebSocket.prototype.send = function (m) {
      const said = typeof m === "string" ? (JSON.parse(m) as { t: string; phase: string }) : undefined;
      if (said?.t === "touch") took[said.phase]!.push(performance.now() - since);
      send.call(this, m);
    };
    const menus: boolean[] = [];
    window.addEventListener("contextmenu", (e) => menus.push(e.defaultPrevented));
    Object.assign(window, { took, menus });
  });
  const box = (await glass(page).boundingBox())!;
  const at = (x: number, y: number, id = 0) => ({ x: box.x + x * box.width, y: box.y + y * box.height, id });
  const touches = () => phone.said.flatMap((m) => (m.t === "touch" ? [m] : []));

  const travelled: number[] = [];
  for (let i = 0; i < 20; i++) {
    const before = touches().length;
    const sent = performance.timeOrigin + performance.now();
    await finger(cdp, "touchStart", at(0.5, 0.6));
    await expect.poll(() => touches().length, { intervals: [2] }).toBeGreaterThan(before);
    travelled.push(touches()[before]!.at - sent);
    for (let y = 0.59; y > 0.4; y -= 0.02) await finger(cdp, "touchMove", at(0.5, y));
    await finger(cdp, "touchEnd");
  }
  const took = await page.evaluate(() => (window as unknown as { took: Record<string, number[]> }).took);
  const middle = (all: number[]) => all.toSorted((a, b) => a - b)[Math.floor(all.length / 2)]!;
  const highest = (all: number[]) => Math.max(...all);
  for (const [phase, all] of Object.entries({ ...took, "down, from the glass to the stand-in": travelled }))
    console.log(`touch to message, ${phase}: middle ${middle(all).toFixed(1)} ms, highest ${highest(all).toFixed(1)} ms, of ${all.length}`);
  expect(middle(took.down!), "a finger that goes down does not wait").toBeLessThan(5);
  expect(highest(took.move!), "a finger that moves waits for the next message at most").toBeLessThan(40);

  // Down and up again: no reload, no bounce, the page stays where it is. The app moves instead.
  await finger(cdp, "touchStart", at(0.5, 0.1));
  for (let y = 0.12; y < 0.9; y += 0.04) await finger(cdp, "touchMove", at(0.5, y));
  await finger(cdp, "touchEnd");
  // Twice in one place, and two fingers that go apart.
  await page.touchscreen.tap(at(0.5, 0.5).x, at(0.5, 0.5).y);
  await page.touchscreen.tap(at(0.5, 0.5).x, at(0.5, 0.5).y);
  const before = touches().length;
  await finger(cdp, "touchStart", at(0.45, 0.5, 0), at(0.55, 0.5, 1));
  for (let d = 0.06; d < 0.3; d += 0.03) await finger(cdp, "touchMove", at(0.5 - d, 0.5, 0), at(0.5 + d, 0.5, 1));
  await keep(page, "two-fingers");
  await finger(cdp, "touchEnd");
  await expect.poll(() => touches().slice(before).filter((m) => m.phase === "up").length).toBe(2);
  const two = touches().slice(before);
  expect(new Set(two.map((m) => m.id)), "two fingers are two in the app").toEqual(new Set([0, 1]));
  for (const id of [0, 1]) expect(two.filter((m) => m.id === id && m.phase === "move").length).toBeGreaterThan(1);
  // A long press is the app's.
  await finger(cdp, "touchStart", at(0.3, 0.4));
  await page.waitForTimeout(900);
  await finger(cdp, "touchEnd");
  expect(await page.evaluate(() => (window as unknown as { menus: boolean[] }).menus.every(Boolean)), "no menu of the browser").toBe(true);
  expect(await page.evaluate(() => String(getSelection())), "nothing is marked").toBe("");
  expect(await seen(page)).toEqual(ONLY_THE_APP);
  await end();
});

test("he types with the keyboard in the picture, and his own comes only when he asks for it", async ({ browser }) => {
  const phone = await PretendPhone.start(browser, "ios");
  const { page, start, end } = await visitor(browser, phone, PHONES[0]![2]);
  await start();
  const box = (await glass(page).boundingBox())!;
  const tap = (x: number, y: number) => page.touchscreen.tap(box.x + x * box.width, box.y + y * box.height);
  await tap(0.5, 0.15); // the field
  await page.waitForTimeout(600);
  await expect(page.getByRole("textbox"), "nothing of ours lies over the app").toHaveCount(0);
  for (const x of [0.65, 0.85, 0.25]) {
    await tap(x, 0.79);
    await page.waitForTimeout(150);
  }
  // Where an iPhone has the smiley and the microphone: they are the phone's, and not our button's.
  const touches = () => phone.said.filter((m) => m.t === "touch" && m.phase === "down").length;
  const before = touches();
  for (const x of [0.11, 0.87, 0.92]) await tap(x, 0.96);
  await expect.poll(touches).toBe(before + 3);
  await page.waitForTimeout(600);
  await keep(page, "keyboard-in-the-picture");
  await dot(page).tap();
  await page.getByRole("button", { name: "Keyboard", exact: true }).tap();
  const field = page.getByLabel("Type into the app");
  await expect(field).toBeFocused();
  await field.pressSequentially("hi");
  await expect.poll(() => phone.said.flatMap((m) => (m.t === "text" ? [m.text] : [])).join("")).toBe("hi");
  await keep(page, "his-own-keyboard");
  await accessible(page, "the field");
  await page.getByRole("button", { name: "Close the text field" }).tap();
  await expect(field).toHaveCount(0);
  await end();
});

test("he turns his phone, and the app turns with it", async ({ browser }) => {
  const phone = await PretendPhone.start(browser, "android");
  const { page, start, end } = await visitor(browser, phone, PHONES[3]![2]);
  await start();
  await page.setViewportSize({ width: 844, height: 390 });
  await expect.poll(() => phone.said.filter((m) => m.t === "rotate").map((m) => m.t === "rotate" && m.to)).toEqual(["landscape"]);
  await expect.poll(async () => { const b = (await glass(page).boundingBox())!; return b.width > b.height; }).toBe(true);
  await page.waitForTimeout(600);
  const box = (await glass(page).boundingBox())!;
  expect(Math.abs(box.height - 390), "as high as the screen").toBeLessThan(1);
  expect(await seen(page)).toEqual(ONLY_THE_APP);
  await keep(page, "android-sideways-844x390");
  await dot(page).tap();
  await page.waitForTimeout(400);
  await keep(page, "android-sideways-844x390-menu");
  await expect(page.getByRole("button", { name: "Close the menu" })).toBeInViewport({ ratio: 1 });
  await accessible(page, "the menu, sideways");
  await end();
});

test("an app that does not turn stays whole on a phone that lies on its side", async ({ browser }) => {
  const phone = await PretendPhone.start(browser, "ios");
  phone.turns = false;
  const { page, start, end } = await visitor(browser, phone, PHONES[0]![2]);
  await start();
  await page.setViewportSize({ width: 844, height: 390 });
  await expect.poll(async () => Math.round((await glass(page).boundingBox())!.height)).toBe(390);
  expect(await seen(page)).toEqual(ONLY_THE_APP);
  await keep(page, "iphone-sideways-844x390-app-stays-upright");
  await end();
});

test("the page is loaded again, and what his first touch opens can be seen", async ({ browser }) => {
  const phone = await PretendPhone.start(browser, "android");
  const { page, cdp, start, end } = await visitor(browser, phone, PHONES[3]![2]);
  await start();
  const again = async () => {
    await page.reload();
    await expect(glass(page)).toBeVisible();
    await expect.poll(() => shows(page)).toBe(EDGES.android[0]);
    expect(await wholeScreen(page)).toBe(false);
  };
  const onTheApp = async () => {
    const box = (await glass(page).boundingBox())!;
    await finger(cdp, "touchStart", { x: box.x + 50, y: box.y + 200 });
    await finger(cdp, "touchEnd");
  };

  await again();
  await dot(page).tap();
  await page.waitForTimeout(500);
  await keep(page, "android-loaded-again-menu-first");
  expect.soft(await onTop(page), "the menu, as the first touch").toBe(true);
  expect.soft(await wholeScreen(page), "a button opens what it says and nothing else").toBe(false);
  await page.getByRole("button", { name: "Close the menu" }).tap();
  await onTheApp();
  await expect.poll(() => wholeScreen(page), "his first touch on the app gives it the whole screen").toBe(true);
  await dot(page).tap();
  await page.waitForTimeout(500); // it slides in
  expect(await onTop(page), "the menu in the full screen").toBe(true);

  await again();
  await dot(page).tap();
  await page.getByRole("dialog").getByRole("heading").tap();
  await page.evaluate(() => document.documentElement.requestFullscreen());
  await page.waitForTimeout(500);
  expect(await wholeScreen(page)).toBe(true);
  expect(await onTop(page), "the menu, when the full screen comes for any other reason").toBe(true);
  await page.getByRole("button", { name: "End the demo" }).tap();
  expect(await onTop(page), "and the question").toBe(true);
  await end();
});

test("the page is loaded again while he waits, and the question can be seen", async ({ browser }) => {
  const phone = await PretendPhone.start(browser, "android");
  phone.steps = [[20_000, { ...phone.now, t: "demo" }]];
  const { page, end } = await visitor(browser, phone, PHONES[3]![2]);
  await page.getByRole("button", { name: "Open" }).tap();
  const stop = page.getByRole("button", { name: "Stop waiting" });
  await expect(stop).toBeVisible();
  await page.reload();
  await expect(stop).toBeVisible();
  expect(await wholeScreen(page)).toBe(false);
  await stop.tap();
  await page.waitForTimeout(500);
  await keep(page, "android-loaded-again-stop-waiting");
  expect(await onTop(page)).toBe(true);
  await end();
});

test("the way back of an Android phone is the app's, and a question to him is there to tap", async ({ browser }) => {
  const phone = await PretendPhone.start(browser, "android");
  const { page, cdp, start, end } = await visitor(browser, phone, PHONES[3]![2]);
  await start();
  const back = async () => {
    // Without waiting for a page to load: none does.
    await page.evaluate(() => window.history.back());
    await page.waitForTimeout(200);
  };
  const box = (await glass(page).boundingBox())!;
  await finger(cdp, "touchStart", { x: box.x + 50, y: box.y + 200 });
  await finger(cdp, "touchEnd");
  await back();
  expect(phone.said.at(-1)).toMatchObject({ t: "button", name: "back" });
  await dot(page).tap();
  const menu = page.getByRole("dialog", { name: "Corner shop" });
  await expect(menu).toBeVisible();
  await back();
  await expect(menu).toBeHidden();
  await expect(glass(page), "he is still there").toBeVisible();
  phone.tell({ t: "warning", reason: "idle", seconds: 30 });
  await expect(page.getByRole("button", { name: "I am still here" })).toBeInViewport({ ratio: 1 });
  await keep(page, "android-nobody-touches-it");
  await accessible(page, "the warning");
  phone.tell({ ...phone.now, t: "demo", state: "ended", reason: "idle", idle_seconds: 900 });
  await expect(page.getByRole("heading", { name: "The demo has ended." })).toBeVisible();
  await expect(page.getByText(/nobody touched it for 15 minutes/)).toBeVisible();
  await expect(page.getByRole("banner"), "the website is back").toBeVisible();
  expect(await page.evaluate(() => document.fullscreenElement), "without the full screen").toBeNull();
  await keep(page, "android-ended");
  await end();
});

test("the phone ends soon, and then there is credit again: a line over the app, that takes nothing from him", async ({ browser }) => {
  const phone = await PretendPhone.start(browser, "ios");
  const { page, cdp, start, end } = await visitor(browser, phone, PHONES[0]![2]);
  await start();
  const line = page.getByText(/^This phone ends/);
  const credit = "This phone ends in about 5 minutes: the credit behind this link is used up.";
  phone.tell({ t: "warning", reason: "no_credit", seconds: 300 });
  await expect(line).toHaveText(credit);
  await expect(line).toBeInViewport({ ratio: 1 });
  await keep(page, "iphone-ends-soon");
  await accessible(page, "the phone ends soon");
  const [screen, over] = [(await glass(page).boundingBox())!, (await line.locator("..").boundingBox())!];
  expect(over.height / screen.height, "what of the app lies under it").toBeLessThan(0.12);

  await finger(cdp, "touchStart", { x: screen.x + 50, y: over.y + over.height + 20 });
  await finger(cdp, "touchEnd");
  await expect.poll(() => phone.said.at(-1), "right under it the app has his finger").toMatchObject({ t: "touch", phase: "up" });
  await press(page, "Keyboard");
  await expect(page.getByRole("textbox")).toBeFocused();
  await expect(page.getByRole("textbox")).toBeInViewport({ ratio: 1 });
  await expect(line).toBeInViewport({ ratio: 1 });
  await keep(page, "iphone-ends-soon-typing");
  phone.tell({ t: "warning", reason: "none", seconds: 0 });
  await expect(line).toBeHidden();
  await expect(page.getByRole("textbox"), "and he goes on with what he wrote").toBeFocused();

  phone.tell({ t: "warning", reason: "no_credit", seconds: 300 });
  await expect(line).toHaveText(credit);
  await page.getByRole("button", { name: "Close this message" }).tap();
  await expect(line).toBeHidden();
  await expect(page.getByRole("textbox"), "nor does closing it take his keyboard").toBeFocused();
  await end();
});
