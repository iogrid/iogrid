/**
 * The direct way between a visitor and the machine of his demo (ADR 0006, section 12): the
 * built page in Chromium, with a stand-in for the relay and the device (other-side.ts). The
 * lines between the two browsers are real ones: WebRTC, over UDP on this machine.
 */
import path from "node:path";
import { setTimeout as sleep } from "node:timers/promises";

import AxeBuilder from "@axe-core/playwright";
import { devices, expect, test, type Browser, type BrowserContextOptions, type CDPSession, type Page } from "@playwright/test";

import { BARS, OtherSide } from "./other-side";
import { openPhone, press, starts } from "./pages";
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

let other: OtherSide;
test.beforeEach(async () => {
  other = await OtherSide.start();
});
test.afterEach(() => other.stop());

const glass = (page: Page) => page.getByRole("application", { name: "Screen of Shop" });
/** It stands in the menu, which can stay closed for this. */
const isOn = (page: Page, way: "direct" | "through iogrid") =>
  expect(page.locator("p", { hasText: "Connection:" }), "the page says which way it is").toContainText(`Connection: ${way}`);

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

/** Opens the page, and answers all that it asks outside. */
async function open(browser: Browser, options: BrowserContextOptions = {}) {
  const context = await browser.newContext(options);
  await followsTheDevice(context);
  const wrong: string[] = [];
  context.on("weberror", (e) => wrong.push(`error: ${e.error().message}`));
  context.on("console", (m) => {
    if (["error", "warning"].includes(m.type())) wrong.push(`${m.type()}: ${m.text()}`);
  });
  await context.route(`${OUTSIDE}/**`, (r) =>
    r.fulfill({
      status: 201,
      headers: { "access-control-allow-origin": web.site, "access-control-allow-headers": "content-type, authorization" },
      json: { id: "d1", viewer_key: "k".repeat(43), state: "starting", app: "Shop", waited_seconds: 1 },
    }),
  );
  await context.routeWebSocket(/\/v1\/demos\/d1\/view$/, (socket) => other.meet(socket));
  const page = await context.newPage();
  await page.goto(`${web.site}/demo#${REFERENCE}`);
  await expect(starts(page)).toBeEnabled();
  const end = async () => {
    await context.close();
    expect(wrong, "what the page must not do").toEqual([]);
  };
  /** Where the phone is then. `soon`: before anything has gone over its line. */
  const start = async (soon = async (_phone: Page) => {}) => {
    const phone = await openPhone(page);
    await soon(phone);
    await expect(glass(phone)).toBeVisible();
    return phone;
  };
  return { context, page, start, end };
}

/** A picture on its way loses a little of its colour. */
const same = (a: string, b: string) => {
  const [x, y] = [a, b].map((s) => s.split(",").map(Number));
  return x!.every((v, i) => Math.abs(v - y![i]!) < 25);
};

/** What the glass shows now: the colour of the bar at the top. */
const bar = (page: Page) =>
  glass(page).evaluate((canvas: HTMLCanvasElement) => {
    const video = canvas.parentElement!.querySelector("video")!;
    const direct = getComputedStyle(video).opacity === "1";
    const [from, w, h] = direct ? ([video, video.videoWidth, video.videoHeight] as const) : ([canvas, canvas.width, canvas.height] as const);
    const g = new OffscreenCanvas(1, 1).getContext("2d")!;
    g.drawImage(from, w * 0.1, h * 0.08, 1, 1, 0, 0, 1, 1);
    return [...g.getImageData(0, 0, 1, 1).data].slice(0, 3).join(",");
  });
const shows = (page: Page, way: keyof typeof BARS, tapped = false) =>
  expect
    .poll(async () => {
      const now = await bar(page);
      return same(now, BARS[way][tapped ? 1 : 0]) || now;
    }, `the picture has come by "${way}"`)
    .toBe(true);

interface Taken {
  at: number;
  from: string;
  bar: string;
}

/**
 * Films the page as a person sees it, and says afterwards by which way the picture on the
 * glass had come, all the time. "nowhere": the glass was black, or empty, or not there.
 * It begins when the menu, which darkens the glass, is closed and gone from the film too.
 */
async function film(page: Page) {
  const cdp = await page.context().newCDPSession(page);
  const taken: { at: number; data: string }[] = [];
  cdp.on("Page.screencastFrame", ({ data, metadata, sessionId }) => {
    taken.push({ at: (metadata.timestamp ?? 0) * 1000, data });
    void cdp.send("Page.screencastFrameAck", { sessionId }).catch(() => {});
  });
  const box = (await glass(page).boundingBox())!;
  const seen = await page.evaluate(() => ({ width: window.innerWidth, height: window.innerHeight }));
  const place = { x: (box.x + 0.1 * box.width) / seen.width, y: (box.y + 0.08 * box.height) / seen.height };
  await expect(page.locator("dialog[open]")).toHaveCount(0);
  await cdp.send("Page.startScreencast", { format: "jpeg", quality: 80, maxWidth: 640, maxHeight: 640 });
  await expect.poll(() => taken.length).toBeGreaterThan(0);
  // The film is a little behind the page. So its first pictures may be older than what the page shows now.
  // Nothing is lost with them: what the film is about begins only when this has come back.
  await page.evaluate(() => new Promise((drawn) => requestAnimationFrame(() => requestAnimationFrame(drawn))));
  taken.length = 0;
  await expect.poll(() => taken.length).toBeGreaterThan(0);
  return async (): Promise<Taken[]> => {
    // The film is a little behind the page: what is there now has to be in it.
    const now = Date.now();
    await expect.poll(() => taken.at(-1)!.at).toBeGreaterThan(now);
    await cdp.send("Page.stopScreencast");
    const helper = await page.context().browser()!.newPage();
    const bars = await helper.evaluate(
      async ([all, { x, y }]) => {
        const g = new OffscreenCanvas(640, 640).getContext("2d", { willReadFrequently: true })!;
        const bars: string[] = [];
        for (const data of all) {
          const picture = await createImageBitmap(new Blob([Uint8Array.from(atob(data), (c) => c.charCodeAt(0))]));
          g.drawImage(picture, 0, 0);
          bars.push([...g.getImageData(Math.round(x * picture.width), Math.round(y * picture.height), 1, 1).data].slice(0, 3).join(","));
          picture.close();
        }
        return bars;
      },
      [taken.map((t) => t.data), place] as const,
    );
    await helper.close();
    const ways = Object.keys(BARS) as (keyof typeof BARS)[];
    return taken.map(({ at }, i) => ({ at, bar: bars[i]!, from: ways.find((w) => BARS[w].some((b) => same(b, bars[i]!))) ?? "nowhere" }));
  };
}

/** One entry for each way, in the order in which they came. */
const changes = (all: Taken[]) => all.filter((t, i) => t.from !== all[i - 1]?.from);
const said = (all: Taken[]) => `${all.length} pictures: ${changes(all).map((t) => `${t.from} (${t.bar}) from ${Math.round(t.at - all[0]!.at)} ms`).join(", ")}`;

const ways = () => other.relayed.flatMap((m) => (m.t === "way" || m.t === "direct" ? [`${m.t === "way" ? m.way : "try"} ${m.try}`] : []));

/** All that he has done from `from` on has a number, and has come through the relay in its order. What came directly has the same words. */
function numbered(from = 0) {
  const done = other.relayed.slice(from).filter((m) => "n" in m);
  expect(done.map((m) => (m as { n: number }).n)).toEqual(done.map((_, i) => i + 1));
  for (const m of other.directly) expect(done).toContainEqual(m);
  return other.directly.length;
}

const noPictures = async () => {
  const before = other.pictures;
  await sleep(700);
  expect(other.pictures - before, "the relay has no pictures any more").toBe(0);
};

for (const [name, options] of Object.entries<BrowserContextOptions>({
  computer: { viewport: { width: 1280, height: 800 } },
  phone: devices["Pixel 7"],
})) {
  test(`on a ${name} the picture and the fingers go over to the direct way, and back when the machine is gone`, async ({ browser }) => {
    const { page: first, start, end } = await open(browser, options);
    await expect(first.getByText(/^Where .* can (then )?see your internet address \(IP address\)\.$/).filter({ visible: true })).toBeVisible();
    await accessible(first, "the start");
    await keep(first, `${name}-20-start`);
    other.ways = false;
    const page = await start();
    await shows(page, "relay");
    await isOn(page, "through iogrid");
    const goes = await film(page);
    other.allow(true);
    await shows(page, "direct");
    await noPictures();
    const count = () => page.locator("video").evaluate((v: HTMLVideoElement) => v.getVideoPlaybackQuality().totalVideoFrames);
    const seen = await count();
    await expect.poll(count, "the picture moves").toBeGreaterThan(seen + 10);

    // The fingers, and the keyboard.
    const tap = () => (options.hasTouch ? glass(page).tap() : glass(page).click());
    await expect(glass(page)).toBeFocused();
    await tap();
    await expect(glass(page)).toBeFocused();
    await shows(page, "direct", true);
    await page.keyboard.press("Enter");
    await expect.poll(() => numbered(), "down, up, and the key").toBe(3);
    const went = await goes();
    console.log(`${name}, over to the direct way: ${said(went)}`);
    expect(changes(went).map((t) => t.from), "no black glass").toEqual(["relay", "direct"]);
    await isOn(page, "direct");
    await accessible(page, "on the direct way");
    await keep(page, `${name}-21-direct`);

    // The machine is gone from one moment to the next.
    const comes = await film(page);
    await other.kill();
    const at = Date.now();
    await shows(page, "relay", true);
    const came = await comes();
    const back = changes(came).at(-1)!.at - at;
    console.log(`${name}, back: ${said(came)}; ${Math.round(back)} ms after the machine was gone`);
    expect(changes(came).map((t) => t.from), "no black glass").toEqual(["direct", "relay"]);
    expect(back).toBeLessThan(2_000);
    expect(ways()).toEqual(["try 1", "direct 1", "relay 1"]);
    await isOn(page, "through iogrid");

    // What he does now goes through the relay, without a number.
    await tap();
    await expect.poll(() => other.relayed.at(-1)).toMatchObject({ t: "touch", phase: "up" });
    expect(other.relayed.at(-1)).not.toHaveProperty("n");
    await end();
  });
}

test("the phone turns on the direct way", async ({ browser }) => {
  const { start, end } = await open(browser);
  const page = await start();
  await shows(page, "direct");
  const shape = () => glass(page).evaluate((c: HTMLCanvasElement) => `${c.width}x${c.height} ${c.offsetWidth > c.offsetHeight ? "wide" : "high"}`);
  expect(await shape()).toBe("402x874 high");
  await press(page, "Turn");
  await expect.poll(shape).toBe("874x402 wide");
  await keep(page, "computer-22-turned");
  await press(page, "Turn");
  await expect.poll(shape).toBe("402x874 high");
  expect(other.relayed.flatMap((m) => (m.t === "rotate" ? [m.to] : []))).toEqual(["landscape", "portrait"]);
  await end();
});

test("his network lets nothing through any more, and later it does", async ({ browser }) => {
  const { context, start, end } = await open(browser);
  // Chromium has this for WebRTC only, and for a line that begins after the first call.
  let cdp: CDPSession;
  const lose = (packetLoss: number) =>
    cdp.send("Network.emulateNetworkConditions", { offline: false, latency: 1, downloadThroughput: -1, uploadThroughput: -1, packetLoss });
  const page = await start(async (phone) => {
    cdp = await context.newCDPSession(phone);
    await cdp.send("Network.enable");
    await lose(0);
  });
  await shows(page, "direct");
  const comes = await film(page);
  await lose(100);
  const at = Date.now();
  await shows(page, "relay");
  // It had worked, so it is tried again after 5 s, and not before. To look at the film may take longer than that.
  const soon = sleep(3_000).then(ways);
  await lose(0);
  const came = await comes();
  const back = changes(came).at(-1)!.at - at;
  console.log(`the line is cut: ${said(came)}; ${Math.round(back)} ms after the cut`);
  expect(changes(came).map((t) => t.from), "no black glass").toEqual(["direct", "relay"]);
  expect(back).toBeLessThan(2_000);
  expect(await soon).toEqual(["try 1", "direct 1", "relay 1"]);
  const before = other.relayed.length;
  await shows(page, "direct");
  await isOn(page, "direct");
  await glass(page).click();
  await shows(page, "direct", true);
  numbered(before);
  expect(ways()).toEqual(["try 1", "direct 1", "relay 1", "try 2", "direct 2"]);
  await end();
});

test("a network that has no direct way at all costs the visitor nothing", async ({ browser }) => {
  const { start, end } = await open(browser);
  other.places = (c) => ({ ...c, port: 9 }); // nobody is there
  const page = await start();
  await shows(page, "relay");
  const all = await film(page);
  await glass(page).click();
  await shows(page, "relay", true);
  await expect.poll(ways, { timeout: 12_000 }).toEqual(["try 1", "relay 1"]);
  await sleep(6_000);
  const seen = await all();
  console.log(`no direct way: ${said(seen)}`);
  expect(changes(seen).map((t) => t.from)).toEqual(["relay"]);
  expect(ways(), "not again after 5 s").toEqual(["try 1", "relay 1"]);
  await isOn(page, "through iogrid");
  await end();
});

test("without the relay there is no direct way either", async ({ browser }) => {
  const { start, end } = await open(browser);
  const page = await start();
  await shows(page, "direct");
  const comes = await film(page);
  other.ways = false; // or it would be there again before anybody has looked
  other.cut();
  await shows(page, "relay");
  await isOn(page, "through iogrid");
  const came = await comes();
  other.allow(true);
  console.log(`the relay is cut: ${said(came)}`);
  expect(changes(came).map((t) => t.from), "the last picture stays").toEqual(["direct", "relay"]);
  expect(other.relayed.filter((m) => m.t === "view")).toHaveLength(2);
  await shows(page, "direct");
  expect(ways(), "nobody was there to hear of the end").toEqual(["try 1", "direct 1", "try 2", "direct 2"]);
  // It is switched off for all.
  other.allow(false);
  await shows(page, "relay");
  await sleep(6_000);
  expect(ways().at(-1)).toBe("relay 2");
  await end();
});

test("a browser without WebCodecs has H.264 on the direct way, and JPEG again after it", async ({ browser }) => {
  const { context, start, end } = await open(browser);
  await context.addInitScript(() => Reflect.deleteProperty(window, "VideoDecoder"));
  other.ways = false;
  const page = await start();
  await shows(page, "relay");
  const wants = () => other.relayed.flatMap((m) => (m.t === "codec" ? [m.want] : []));
  expect(wants()).toEqual(["jpeg"]);
  other.allow(true);
  await shows(page, "direct");
  const comes = await film(page);
  other.breaks();
  await shows(page, "relay");
  expect(changes(await comes()).map((t) => t.from)).toEqual(["direct", "relay"]);
  expect(wants(), "it has asked for nothing").toEqual(["jpeg"]);
  await end();
});

test("whoever wants to keep his address to himself stays on the relay", async ({ browser }) => {
  const { page: first, start, end } = await open(browser);
  const apart = first.getByRole("checkbox", { name: "Send everything through iogrid instead" });
  await expect(apart).not.toBeChecked();
  await apart.check();
  await keep(first, "computer-23-apart");
  await first.reload();
  await expect(apart, "the page remembers it").toBeChecked();
  const page = await start();
  await shows(page, "relay");
  await isOn(page, "through iogrid");
  await sleep(2_000);
  await page.reload();
  await shows(page, "relay");
  await sleep(2_000);
  expect(ways()).toEqual([]);
  await end();
});
