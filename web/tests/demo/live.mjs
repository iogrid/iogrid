/**
 * A visitor of one real demo, in Chromium: which way the picture takes, how soon a touch is answered on each way, how
 * many pictures come, and how long it takes back to the relay when nothing gets through directly any more.
 *
 *   DEMO_LINK='https://…/demo#…' node tests/demo/live.mjs     in web/, after `pnpm install`
 *   AT=0.5,0.5   where he taps, as parts of the picture. A tap there has to change the picture, and nothing else may.
 *
 * It uses one start of the link and up to six minutes of the demo. The link is a key: make one for this, and delete it
 * afterwards. The first picture is up to twenty minutes away. Prints neither the link nor an address.
 */
import { setTimeout as sleep } from "node:timers/promises";

import { chromium } from "@playwright/test";

const { DEMO_LINK: link, AT = "0.5,0.5" } = process.env;
if (!link) throw new Error("DEMO_LINK is not set");
const [left, top] = AT.split(",").map(Number);
const TOUCHES = 20;
const begun = Date.now();
const say = (what) => console.log(`+${((Date.now() - begun) / 1000).toFixed(1)} s ${what}`);

const browser = await chromium.launch({ channel: "chromium" });
const context = await browser.newContext();
context.on("weberror", (e) => say(`the page: ${e.error().message}`));
const first = await context.newPage();
/** The window with the phone, as soon as it is open. */
let page;
let cdp;

// When the pictures arrive, on either way, and when he touches: all by the clock of the page.
await context.addInitScript(() => {
  const seen = { relay: [], direct: [], touched: 0, lines: [] };
  window.seen = seen;
  window.WebSocket = class extends WebSocket {
    constructor(...a) {
      super(...a);
      this.addEventListener("message", (e) => typeof e.data === "string" || seen.relay.push(performance.now()));
    }
  };
  window.RTCPeerConnection = class extends RTCPeerConnection {
    constructor(...a) {
      super(...a);
      seen.lines.push(this);
    }
  };
  addEventListener("pointerdown", () => (seen.touched = performance.now()), true);
  const { play } = HTMLVideoElement.prototype;
  const followed = new WeakSet();
  HTMLVideoElement.prototype.play = function () {
    if (!followed.has(this)) {
      followed.add(this);
      const next = (now, about) => {
        seen.direct.push(about?.receiveTime ?? now);
        this.requestVideoFrameCallback(next);
      };
      this.requestVideoFrameCallback(next);
    }
    return play.call(this);
  };
});
/** So much in a hundred of what goes directly is lost. It holds for a line that begins after the first call. */
const lose = (packetLoss) =>
  cdp.send("Network.emulateNetworkConditions", { offline: false, latency: 1, downloadThroughput: -1, uploadThroughput: -1, packetLoss });

const middle = (all) => {
  const s = [...all].sort((a, b) => a - b).map(Math.round);
  return s.length ? { of: s.length, p50: s[s.length >> 1], p95: s[Math.floor(s.length * 0.95)], most: s.at(-1) } : { of: 0 };
};
const now = () => page.evaluate(() => performance.now());
const way = async () => /Connection: (direct|through iogrid)/.exec((await page.locator("p", { hasText: "Connection:" }).first().textContent()) ?? "")?.[1];
async function until(want, most) {
  for (const end = Date.now() + most; Date.now() < end; await sleep(20)) if ((await way()) === want) return true;
  return false;
}
const place = async (x, y) => {
  const box = await page.getByRole("application").boundingBox();
  return [box.x + x * box.width, box.y + y * box.height];
};

/** From a touch to the arrival of the next picture; then so many pictures while a finger moves all the time. */
async function measure(name) {
  const late = [];
  let restless = 0;
  for (let i = 0; i < TOUCHES; i++) {
    await page.mouse.move(...(await place(left, top)));
    restless += await page.evaluate(async (name) => {
      for (const end = performance.now() + 3_000; performance.now() < end; await new Promise((r) => setTimeout(r, 20))) {
        if (performance.now() - (window.seen[name].at(-1) ?? 0) > 700) return 0;
      }
      return 1;
    }, name);
    await page.mouse.down();
    const took = await page.evaluate(async (name) => {
      const { touched } = window.seen;
      for (const end = touched + 2_000; performance.now() < end; await new Promise((r) => setTimeout(r, 4))) {
        const first = window.seen[name].find((t) => t > touched);
        if (first) return first - touched;
      }
      return undefined;
    }, name);
    await page.mouse.up();
    if (took !== undefined) late.push(took);
  }
  const from = await now();
  await page.mouse.move(...(await place(0.5, 0.75)));
  await page.mouse.down();
  for (let i = 0; (await now()) - from < 10_000; i++) {
    await page.mouse.move(...(await place(0.5, 0.5 + 0.25 * Math.cos(i / 15))));
    await sleep(8);
  }
  await page.mouse.up();
  const pictures = await page.evaluate(([name, from]) => window.seen[name].filter((t) => t > from).length, [name, from]);
  const long = ((await now()) - from) / 1000;
  return { touch_to_picture_ms: middle(late), touches_without_a_picture: TOUCHES - late.length, never_still_before: restless, pictures_a_second: Math.round((pictures / long) * 10) / 10 };
}

/** How the two have found each other, without an address. */
const line = () =>
  page.evaluate(async () => {
    const all = [...(await window.seen.lines.at(-1).getStats()).values()];
    const pair = all.find((s) => s.type === "candidate-pair" && s.nominated && s.state === "succeeded");
    const kind = (id) => all.find((s) => s.id === id)?.candidateType;
    const film = all.find((s) => s.type === "inbound-rtp");
    return {
      his_end: kind(pair?.localCandidateId),
      the_machines_end: kind(pair?.remoteCandidateId),
      round_trip_ms: pair && Math.round(pair.currentRoundTripTime * 1000),
      packets: film?.packetsReceived,
      packets_lost: film?.packetsLost,
      decoder: film?.decoderImplementation,
      size: film && `${film.frameWidth}x${film.frameHeight}`,
    };
  });

const report = { chromium: browser.version() };
try {
  await first.goto(link);
  [page] = await Promise.all([first.waitForEvent("popup"), first.getByRole("button", { name: "Open", exact: true }).click()]);
  cdp = await context.newCDPSession(page);
  await cdp.send("Network.enable");
  await lose(0);
  const glass = page.getByRole("application");
  const waits = page.getByRole("button", { name: "Stop waiting" });
  let before = "";
  let waited = Date.now(); // the last time that the page did
  for (const end = Date.now() + 20 * 60_000; !(await glass.isVisible()); await sleep(100)) {
    const says = (await page.locator("h1").first().textContent()) ?? "";
    if (says !== before) say((before = says));
    if (Date.now() > end) throw new Error("no picture after 20 minutes");
    if (await waits.isVisible()) waited = Date.now();
    else if (Date.now() - waited > 15_000) throw new Error(`the page waits no more: ${(await page.locator("main").innerText()).slice(0, 300)}`);
  }
  report.seconds_until_the_picture = Math.round((Date.now() - begun) / 1000);
  const there = Date.now();
  say("the picture is there");
  report.direct = await until("direct", 15_000);
  if (report.direct) {
    report.direct_after_ms = Date.now() - there;
    say("it comes directly");
    const relayed = await page.evaluate(() => window.seen.relay.length);
    report.directly = await measure("direct");
    report.pictures_of_the_relay_meanwhile = (await page.evaluate(() => window.seen.relay.length)) - relayed;
    report.line = await line();
    say("now nothing gets through directly");
    await lose(100);
    const cut = await now();
    report.back_after_ms = await page.evaluate(async (cut) => {
      for (const end = cut + 10_000; performance.now() < end; await new Promise((r) => setTimeout(r, 10))) {
        const first = window.seen.relay.find((t) => t > cut);
        if (first) return Math.round(first - cut);
      }
      return undefined;
    }, cut);
    await until("through iogrid", 5_000);
  }
  report.through_the_relay = await measure("relay");
  if (report.direct) {
    await lose(0);
    say("and now it does again"); // the last try has just come to nothing: the next one is a minute later
    report.direct_again = await until("direct", 90_000);
  }
  // On a computer it stands above the phone, on a mobile in its menu.
  const ends = page.getByRole("button", { name: "End the demo" });
  if (!(await ends.isVisible())) await page.getByRole("button", { name: /Menu$/ }).click();
  await ends.click();
  await page.getByRole("button", { name: "End it" }).click();
  await sleep(3_000);
} catch (e) {
  report.wrong = e.message.replaceAll(link, "<link>");
  process.exitCode = 1;
} finally {
  console.log(JSON.stringify(report, null, 1));
  await browser.close();
}
