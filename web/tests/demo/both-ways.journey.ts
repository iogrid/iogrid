/**
 * Both ways to a demo, with everything real but the phone: the built page in Chromium, the
 * services, and the made-up device with the direct way of the program on the Mac (stage.ts).
 *
 * With DEMO_STUN=stun.cloudflare.com:3478 (up to four, with commas) nothing is made easy: programs as in the images and
 * the kit, and the two meet at the outer address of this machine. Its router has to let it reach itself there; many do not.
 */
import { setTimeout as sleep } from "node:timers/promises";

import { expect, test, type Browser, type BrowserContext, type Page } from "@playwright/test";

import { ends, openPhone, press } from "./pages";
import { startStage, type Stage } from "./stage";

/** The colour of the bar at the top of each part of the recording (record.mjs). */
const COLOURS = { start: "66,87,245", tapped: "18,128,92", typed: "138,75,0", home: "", wide: "109,40,217" };

let stage: Stage;
test.beforeAll(async () => {
  test.setTimeout(300_000);
  const stun = process.env.DEMO_STUN;
  stage = await startStage(stun ? { BUILD_GATEWAY_DEMO_STUN: stun } : {}, !stun);
});
test.afterAll(() => stage?.stop());
// eslint-disable-next-line no-empty-pattern
test.afterEach(({}, info) => {
  if (info.status !== info.expectedStatus) console.log(stage?.log());
});

const glass = (page: Page) => page.getByRole("application", { name: "Screen of Shop" });
const isOn = (page: Page, way: "direct" | "through iogrid", timeout = 15_000) =>
  expect(page.locator("p", { hasText: "Connection:" }), "the page says which way it is").toContainText(`Connection: ${way}`, { timeout });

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

interface Visit {
  /** Which phone the app is for. */
  platform?: "ios" | "android";
  /** What the owner of the Mac has set on it. */
  owner?: Record<string, string>;
  before?(context: BrowserContext): Promise<unknown>;
  /** So much in a hundred of WebRTC is lost from the start. */
  loses?: number;
}

/** A visitor of a new demo. */
async function visit(browser: Browser, { platform = "ios", owner = {}, before = async () => {}, loses = 0 }: Visit = {}) {
  const context = await browser.newContext();
  await before(context);
  const wrong: string[] = [];
  context.on("weberror", (e) => wrong.push(`error: ${e.error().message}`));
  context.on("console", (m) => {
    if (["error", "warning"].includes(m.type()) && !m.text().includes("willReadFrequently")) wrong.push(`${m.type()}: ${m.text()}`);
  });
  const first = await context.newPage();
  await first.goto(await stage.link(platform));
  const page = await openPhone(first);
  const cdp = await context.newCDPSession(page);
  await cdp.send("Network.enable");
  /** For WebRTC only, and for a line that begins after the first call. Without a delay it is none. */
  const lose = (packetLoss: number) =>
    cdp.send("Network.emulateNetworkConditions", { offline: false, latency: 1, downloadThroughput: -1, uploadThroughput: -1, packetLoss });
  await lose(loses);
  const mac = await stage.mac(owner);
  await expect(glass(page)).toBeVisible({ timeout: 30_000 });
  /** `did`: so many things he has done, and the machine has done each of them once. */
  const end = async (did?: number) => {
    await ends(page);
    await expect(first.getByRole("heading", { name: "You have ended the demo." })).toBeVisible();
    expect(await mac.ended, "the script on the Mac ends by itself").toBe(0);
    console.log(mac.said());
    expect(mac.said(), "no address in the log").not.toMatch(/\d+\.\d+\.\d+\.\d+|::/);
    expect(mac.said(), "his browser has said the time zone, and the relay has passed it on").toContain("the time zone of the visitor has come");
    if (did !== undefined) expect(Number(/ and (\d+) events/.exec(mac.said())?.[1]), "nothing is lost, and nothing is done twice").toBe(did);
    expect(wrong, "what the page must not do").toEqual([]);
    await context.close();
  };
  const tap = async (x: number, y: number) => {
    const box = (await glass(page).boundingBox())!;
    await page.mouse.click(box.x + x * box.width, box.y + y * box.height);
  };
  return { page, mac, lose, tap, end };
}

test("the picture and the fingers go over to the direct way, and back when the line is cut", async ({ browser }) => {
  const { page, lose, tap, end } = await visit(browser);
  const from = Date.now();
  await isOn(page, "direct");
  console.log(`direct ${Date.now() - from} ms after the glass was there`);
  await shows(page, "start", true);
  await isLive(page);
  const before = await byRelay();
  await sleep(1_500);
  expect((await byRelay()) - before, "the relay has no pictures any more").toBe(0);

  const at = Date.now();
  await tap(0.5, 0.45);
  await shows(page, "tapped", true);
  console.log(`a tap is seen after ${Date.now() - at} ms at most`);
  await tap(0.5, 0.8);
  await glass(page).press("h");
  await shows(page, "typed", true);
  await press(page, "Turn");
  await shows(page, "wide", true);
  expect((await look(page)).size).toBe("874x402");
  await press(page, "Turn");
  await shows(page, "start", true);
  await press(page, "Restart app");
  await expect(page.getByRole("status").first()).toHaveText("The app is opening.");
  await expect(page.getByRole("status").first()).toHaveText("Shop is running.");
  await shows(page, "start", true);

  await press(page, "Open link");
  await page.getByRole("dialog").getByRole("textbox").fill("example://connect");
  await page.getByRole("button", { name: "Open the link" }).click();
  await expect(page.getByText("The link is open.")).toBeVisible();
  await shows(page, "tapped", true);

  // His network lets nothing through any more.
  await lose(100);
  const cut = Date.now();
  await glass(page).press("ArrowDown"); // while nobody has noticed it
  await isOn(page, "through iogrid");
  await shows(page, "typed", false);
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
  // Down and up of three taps, three keys, two turns, a start and a link.
  await end(2 * 3 + 3 + 2 + 1 + 1);
  expect(await counts("demo_gateway_direct_pictures_total")).toBeGreaterThan(100);
});

test("a phone with Android goes over to the direct way too, with its own button, and back", async ({ browser }) => {
  const { page, lose, tap, end } = await visit(browser, { platform: "android" });
  await isOn(page, "direct");
  await shows(page, "start", true);
  await isLive(page);
  await tap(0.5, 0.45);
  await shows(page, "tapped", true);
  await press(page, "Back");
  await shows(page, "start", true);

  await lose(100);
  await isOn(page, "through iogrid");
  await isLive(page);
  await tap(0.5, 0.45);
  await shows(page, "tapped", false);
  await press(page, "Back");
  await shows(page, "start", false);
  // Down and up of two taps, and the button twice.
  await end(2 * 2 + 2);
});

test("taps while the ways change", async ({ browser }) => {
  const { page, lose, tap, end } = await visit(browser);
  let taps = 0;
  let next = 0;
  /**
   * He taps on, until the page goes another way: 50 times a second at most, which is 100 messages. The relay lets 120
   * through. What is more waits there, with the words about the ways behind it, and is lost when he ends the demo.
   */
  const until = async (way: "direct" | "through iogrid") => {
    const now = page.locator("p", { hasText: "Connection:" });
    for (const from = Date.now(); !(await now.textContent())?.includes(`Connection: ${way}`); taps++) {
      expect(Date.now() - from, `${way} at last`).toBeLessThan(20_000);
      await sleep(Math.max(0, next - Date.now()));
      next = Date.now() + 20;
      await tap(0.3 + (taps % 5) / 10, 0.45);
    }
  };
  await until("direct");
  for (let round = 0; round < 3; round++) {
    await lose(100);
    await until("through iogrid");
    await lose(0);
    await until("direct");
  }
  await shows(page, "tapped", true);
  await sleep(1_000); // the last ones
  console.log(`${taps} taps`);
  expect(taps).toBeGreaterThan(50);
  await end(2 * taps);
});

test("a network without a direct way costs the visitor nothing", async ({ browser }) => {
  const [direct, failed] = await Promise.all([tries("direct"), tries("failed")]);
  const { page, tap, end } = await visit(browser, { loses: 100 });
  await shows(page, "start", false);
  await tap(0.5, 0.45);
  await shows(page, "tapped", false);
  // While it is tried, at its end and after it: as many pictures as ever.
  for (const from = Date.now(); Date.now() - from < 13_000; ) {
    const before = await byRelay();
    await sleep(1_000);
    expect((await byRelay()) - before, "pictures in a second").toBeGreaterThan(15);
  }
  await isOn(page, "through iogrid");
  await isLive(page);
  await end(2);
  expect(await tries("failed")).toBe(failed + 1);
  expect(await tries("direct")).toBe(direct);
});

test("the operator switches the direct way off, and on again", async ({ browser }) => {
  const { page, tap, end } = await visit(browser);
  await isOn(page, "direct");
  const set = async (to: "on" | "off") => {
    await stage.builds.stop();
    await stage.builds.start({ BUILD_GATEWAY_DEMO_DIRECT: to });
  };
  await set("off");
  await isOn(page, "through iogrid");
  await tap(0.5, 0.45);
  await shows(page, "tapped", false);
  await isLive(page);
  await set("on");
  await isOn(page, "direct");
  await shows(page, "tapped", true);
  await end(2);
});

test("whoever leaves the relay loses the direct way, also when his page wants to keep it", async ({ browser }) => {
  // Its lines never close, and go on answering the machine.
  const { page, end } = await visit(browser, {
    before: (c) =>
      c.addInitScript(() => {
        const kept: RTCPeerConnection[] = [];
        const Real = RTCPeerConnection;
        class Kept extends Real {
          constructor(c?: RTCConfiguration) {
            super(c);
            kept.push(this);
          }
          override close() {}
        }
        Object.assign(window, { kept, RTCPeerConnection: Kept });
      }),
  });
  await isOn(page, "direct");
  const came = () =>
    page.evaluate(async () => {
      const [first] = (window as unknown as { kept: RTCPeerConnection[] }).kept;
      const all = [...((await first!.getStats()) as unknown as Map<string, RTCInboundRtpStreamStats>).values()];
      return all.find((s) => s.type === "inbound-rtp")!.packetsReceived!;
    });
  const before = await came();
  await sleep(500);
  expect(await came(), "pictures come").toBeGreaterThan(before);
  stage.lines.visitor(false);
  stage.lines.cut();
  await sleep(1_500);
  const last = await came();
  await sleep(3_000);
  expect(await came(), "nothing comes any more").toBe(last);
  // He is there again, and goes on with the same one.
  stage.lines.visitor(true);
  await isOn(page, "direct");
  await isLive(page);
  expect(await came()).toBeGreaterThan(last);
  expect(await page.evaluate(() => (window as unknown as { kept: unknown[] }).kept.length)).toBe(1);
  await end();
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
  const { page, lose, end } = await visit(browser, {
    before: (c) => c.addInitScript(() => Reflect.deleteProperty(window, "VideoDecoder")),
  });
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
  const { page, end } = await visit(browser, { owner: { DEMO_DIRECT: "off" } });
  await shows(page, "start", false);
  await sleep(4_000);
  await isOn(page, "through iogrid");
  await isLive(page);
  await end();
  expect(await tries("begun")).toBe(begun);
});
