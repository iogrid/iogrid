/**
 * Both ways to a demo, with everything real but the phone: the built page in Chromium, the
 * services, and the made-up device with the direct way of the program on the Mac (stage.ts).
 */
import { setTimeout as sleep } from "node:timers/promises";

import { expect, test, type Browser, type Page } from "@playwright/test";

import { startStage, type Stage } from "./stage";

/** The colour of the bar at the top of each part of the recording (record.mjs). */
const COLOURS = { start: "66,87,245", tapped: "18,128,92", typed: "138,75,0", home: "", wide: "109,40,217" };

let stage: Stage;
test.beforeAll(async () => {
  test.setTimeout(300_000);
  stage = await startStage();
});
test.afterAll(() => stage?.stop());
// eslint-disable-next-line no-empty-pattern
test.afterEach(({}, info) => {
  if (info.status !== info.expectedStatus) console.log(stage?.log());
});

const glass = (page: Page) => page.getByRole("application", { name: "Screen of Shop" });
const isOn = (page: Page, way: "direct" | "through iogrid", timeout = 15_000) =>
  expect(page.locator("p", { has: page.getByRole("timer") }).first(), "the page says which way it is").toContainText(`Connection: ${way}`, { timeout });

/** What the glass shows now, and where that came from. */
const look = (page: Page) =>
  glass(page).evaluate((canvas: HTMLCanvasElement) => {
    const video = canvas.parentElement!.querySelector("video")!;
    const direct = getComputedStyle(video).opacity === "1";
    const [from, w, h] = direct ? ([video, video.videoWidth, video.videoHeight] as const) : ([canvas, canvas.width, canvas.height] as const);
    const g = new OffscreenCanvas(w || 1, h || 1).getContext("2d")!;
    g.drawImage(from, 0, 0);
    const all = g.getImageData(0, 0, w || 1, h || 1).data;
    let sum = 0;
    for (let i = 0; i < all.length; i += 4) sum = (sum * 31 + all[i]!) | 0;
    return { direct, size: `${w}x${h}`, bar: [...g.getImageData(8, 8, 1, 1).data].slice(0, 3), sum };
  });

const shows = (page: Page, part: keyof typeof COLOURS, direct: boolean) =>
  expect
    .poll(async () => {
      const now = await look(page);
      const want = COLOURS[part].split(",").map(Number);
      return (now.direct === direct && now.bar.every((v, i) => Math.abs(v - want[i]!) < 12)) || JSON.stringify(now);
    }, `the picture of "${part}", ${direct ? "directly" : "through the relay"}`)
    .toBe(true);

const isLive = async (page: Page) => {
  const { sum } = await look(page);
  await expect.poll(async () => (await look(page)).sum !== sum, "the picture moves").toBe(true);
};

/** One number of demo-gateway. */
const counts = async (name: string) => {
  const all = await (await fetch(`${stage.demos.url}/metrics`)).text();
  return Number(all.split("\n").find((l) => l.startsWith(`${name} `))?.split(" ")[1] ?? 0);
};
const byRelay = () => counts('demo_gateway_pictures_total{result="sent"}');
const tries = (result: string) => counts(`demo_gateway_direct_tries_total{result="${result}"}`);

/** A visitor of a new demo. */
async function visit(browser: Browser, owner: Record<string, string> = {}, before: (page: Page) => Promise<unknown> = async () => {}) {
  const context = await browser.newContext();
  const page = await context.newPage();
  await before(page);
  const wrong: string[] = [];
  page.on("pageerror", (e) => wrong.push(`error: ${e.message}`));
  page.on("console", (m) => {
    if (["error", "warning"].includes(m.type()) && !m.text().includes("willReadFrequently")) wrong.push(`${m.type()}: ${m.text()}`);
  });
  const cdp = await context.newCDPSession(page);
  await cdp.send("Network.enable");
  /** For WebRTC only, and for a line that begins after the first call. Without a delay it is none. */
  const lose = (packetLoss: number) =>
    cdp.send("Network.emulateNetworkConditions", { offline: false, latency: 1, downloadThroughput: -1, uploadThroughput: -1, packetLoss });
  await lose(0);
  await page.goto(await stage.link());
  await page.getByRole("button", { name: "Start" }).click();
  const mac = await stage.mac(owner);
  await expect(glass(page)).toBeVisible({ timeout: 30_000 });
  const end = async () => {
    await page.getByRole("button", { name: "End", exact: true }).click();
    await page.getByRole("button", { name: "End it" }).click();
    await expect(page.getByRole("heading", { name: "You have ended the demo." })).toBeVisible();
    expect(await mac.ended, "the script on the Mac ends by itself").toBe(0);
    console.log(mac.said());
    const own = /\b(10|127|172|192)\.\d+\.\d+\.\d+\b/;
    expect(mac.said(), "no address in the log").not.toMatch(own);
    expect(wrong, "what the page must not do").toEqual([]);
    await context.close();
  };
  return { page, mac, lose, end };
}

test("the picture and the fingers go over to the direct way, and back when the line is cut", async ({ browser }) => {
  const { page, lose, end } = await visit(browser);
  const from = Date.now();
  await isOn(page, "direct");
  console.log(`direct ${Date.now() - from} ms after the glass was there`);
  await shows(page, "start", true);
  await isLive(page);
  const before = await byRelay();
  await sleep(1_500);
  expect((await byRelay()) - before, "the relay has no pictures any more").toBe(0);

  const tap = async (x: number, y: number) => {
    const box = (await glass(page).boundingBox())!;
    await page.mouse.click(box.x + x * box.width, box.y + y * box.height);
  };
  const at = Date.now();
  await tap(0.5, 0.45);
  await shows(page, "tapped", true);
  console.log(`a tap is seen after ${Date.now() - at} ms at most`);
  await tap(0.5, 0.8);
  await expect(page.getByText("The app is waiting for text.")).toBeVisible();
  await glass(page).press("h");
  await shows(page, "typed", true);
  await page.getByRole("button", { name: "Turn" }).click();
  await shows(page, "wide", true);
  expect((await look(page)).size).toBe("874x402");
  await page.getByRole("button", { name: "Turn" }).click();
  await shows(page, "start", true);
  await page.getByRole("button", { name: "Start the app again" }).click();
  await expect(page.getByRole("status").first()).toHaveText("The app is opening.");
  await expect(page.getByRole("status").first()).toHaveText("Shop is running.");
  await shows(page, "start", true);

  // His network lets nothing through any more.
  await lose(100);
  const cut = Date.now();
  await isOn(page, "through iogrid");
  await shows(page, "start", false);
  await isLive(page);
  const took = Date.now() - cut;
  console.log(`on the relay again ${took} ms after the cut`);
  expect(took).toBeLessThan(2_500); // with the looks of this test
  await tap(0.5, 0.45);
  await shows(page, "tapped", false);

  // And later it does.
  await lose(0);
  await isOn(page, "direct");
  await shows(page, "tapped", true);
  await glass(page).press("h");
  await shows(page, "typed", true);

  // The connection to the relay breaks. Then there is no direct way either, until he is there again.
  const direct = await tries("direct");
  stage.lines.cut();
  await expect.poll(() => tries("direct")).toBe(direct + 1);
  await isOn(page, "direct");
  await shows(page, "typed", true);
  await isLive(page);
  await end();
  expect(await counts("demo_gateway_direct_pictures_total")).toBeGreaterThan(100);
});

test("the machine hangs, and comes back", async ({ browser }) => {
  const { page, mac, end } = await visit(browser);
  await isOn(page, "direct");
  await shows(page, "start", true);
  mac.signal("SIGSTOP");
  await isOn(page, "through iogrid", 3_000);
  await sleep(1_000);
  mac.signal("SIGCONT");
  await shows(page, "start", false);
  await isLive(page);
  await isOn(page, "direct");
  await isLive(page);
  await end();
});

test("a browser without WebCodecs has H.264 directly, and JPEG again after it", async ({ browser }) => {
  const { page, lose, end } = await visit(browser, {}, (p) => p.addInitScript(() => Reflect.deleteProperty(window, "VideoDecoder")));
  await isOn(page, "direct");
  await shows(page, "start", true);
  await glass(page).click();
  await shows(page, "tapped", true);
  await lose(100);
  await shows(page, "tapped", false);
  await isLive(page);
  await glass(page).press("h");
  await isLive(page);
  await lose(0);
  await isOn(page, "direct");
  await isLive(page);
  await end();
});

test("the owner of the machine wants no direct way", async ({ browser }) => {
  const begun = await tries("begun");
  const { page, end } = await visit(browser, { DEMO_DIRECT: "off" });
  await shows(page, "start", false);
  await sleep(4_000);
  await isOn(page, "through iogrid");
  await isLive(page);
  await end();
  expect(await tries("begun")).toBe(begun);
});
