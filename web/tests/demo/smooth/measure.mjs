/**
 * Drives the measuring stand (demo-device/lab.sh, demo-device/smooth_lab_test.go): one visit after the other, each over a pretended line,
 * and a row of numbers for each. LAB_ONLY takes the visits whose names have this word, and LAB_ALL prints each picture: when it was seen,
 * how old it was, and whether it came directly.
 */
import { setTimeout as sleep } from "node:timers/promises";

import { chromium } from "@playwright/test";

const { LAB_SITE: site, LAB_EDGE: edge, LAB_ID: id, LAB_ONLY: only = "", LAB_ALL } = process.env;

/** `delay` is one way, in ms. `queue`: so many ms wait in the router at the narrow place before it drops. */
const both = (kbps, delay, loss = 0, queue = 200) => ({ down: { kbps, delay, loss, queue }, up: { kbps: kbps && Math.max(500, kbps / 4), delay, loss, queue } });

const good = both(20_000, 20);
const visits = [
  { name: "good line, 40 ms", line: good, for: 10 },
  { name: "good line, 40 ms, no UDP", line: good, for: 10, noUDP: true },
  { name: "2 % loss, 40 ms", line: both(20_000, 20, 0.02), for: 20 },
  { name: "5 % loss, 40 ms", line: both(20_000, 20, 0.05), for: 20 },
  { name: "2 % loss, 100 ms", line: both(20_000, 50, 0.02), for: 20 },
  { name: "2 % loss, 40 ms, no UDP", line: both(20_000, 20, 0.02), for: 20, noUDP: true },
  { name: "1 Mbit/s, 60 ms", line: both(1_000, 30, 0, 300), for: 15 },
  { name: "1 Mbit/s, 60 ms, no UDP", line: both(1_000, 30, 0, 300), for: 15, noUDP: true },
  { name: "falls to 700 kbit/s and back", line: both(6_000, 25, 0, 300), for: 24, then: [[7, both(700, 25, 0, 300)], [14, both(6_000, 25, 0, 300)]] },
  { name: "falls to 700 kbit/s and back, no UDP", line: both(6_000, 25, 0, 300), for: 24, noUDP: true, then: [[7, both(700, 25, 0, 300)], [14, both(6_000, 25, 0, 300)]] },
  { name: "Wi-Fi to mobile", line: good, for: 18, then: [[7, { ...both(5_000, 45), change: true }]] },
  { name: "Wi-Fi to mobile, no UDP", line: good, for: 18, noUDP: true, then: [[7, { ...both(5_000, 45), change: true }]] },
  { name: "a glass that stands still, 2 % loss", line: both(20_000, 20, 0.02), for: 20, still: true },
  { name: "the direct way dies", line: good, for: 16, then: [[7, { ...good, noUDP: true }]] },
];

const set = (line, noUDP = false) => fetch(`${site}/lab/line`, { method: "POST", body: JSON.stringify({ noUDP, ...line }) });
const now = async () => (await fetch(`${site}/lab/now`)).json();
const part = (all, p) => (all.length ? [...all].sort((a, b) => a - b)[Math.min(all.length - 1, Math.floor(all.length * p))] : "-");

const browser = await chromium.launch({ channel: "chromium" });
for (const v of visits.filter((v) => v.name.includes(only))) {
  await set(v.line, v.noUDP);
  await fetch(`${site}/lab/moves?yes=${v.still ? 0 : 1}`, { method: "POST" });
  const context = await browser.newContext({ viewport: { width: 420, height: 900 } });
  const page = await context.newPage();
  page.on("pageerror", (e) => console.log("page:", e.message));
  const before = await now();
  await page.goto(`${site}/?id=${id}&edge=${encodeURIComponent(edge)}`);
  const from = Date.now() - (await page.evaluate(() => Date.now() - window.lab.begun));
  await page.evaluate(() => setTimeout(() => window.lab.tap(570), 2_500));
  const rates = [];
  const next = [...(v.then ?? [])];
  const turns = [];
  while (Date.now() - from < v.for * 1000) {
    if (next.length && Date.now() - from >= next[0][0] * 1000) {
      const [, line] = next.shift();
      await set(line, v.noUDP || line.noUDP);
      turns.push(Date.now() - from);
    }
    rates.push([Date.now() - from, (await now()).kbps]);
    await sleep(200);
  }
  const after = await now();
  const { pictures, routes, touches, links } = await page.evaluate(() => window.lab);
  await context.close();
  await set({ down: {}, up: {} });

  const row = { visit: v.name, first_picture: pictures[0]?.[0], direct_after: routes.find(([, r]) => r === "direct")?.[0] ?? "never" };
  const steady = pictures.filter(([t]) => t > 3_000);
  row.direct_share = Math.round((100 * steady.filter((p) => p[3]).length) / Math.max(1, steady.length)) + " %";
  row.age_half = part(steady.map((p) => p[1]), 0.5);
  row.age_95 = part(steady.map((p) => p[1]), 0.95);
  const c0 = pictures[0]?.[2] ?? 0;
  const seen = touches.filter((t) => t < v.for * 1000 - 1_500).map((t, i) => {
    const p = pictures.find((p) => p[0] >= t && ((p[2] - c0 + 256) % 256) >= i + 1);
    return p ? p[0] - t : 99_999;
  });
  row.finger_half = part(seen, 0.5);
  row.finger_95 = part(seen, 0.95);
  row.finger_worst = part(seen, 1);
  if (!v.still) {
    const gaps = steady.slice(1).map((p, i) => [p[0] - steady[i][0], steady[i][0]]);
    row.longest_gap = Math.max(0, ...gaps.map((g) => g[0]));
    row.stalls_200ms = gaps.filter((g) => g[0] > 200).length;
    row.pictures_a_second = Math.round((10 * steady.length) / (v.for - 3)) / 10;
  }
  const usual = rates.filter(([t]) => t > 3_000).map((r) => r[1]);
  row.kbps_half = part(usual, 0.5);
  row.key_frames = after.keys - before.keys;
  row.cpu = `${Math.round((after.cpu_ms - before.cpu_ms) / (10 * v.for))} %`;
  turns.forEach((t, i) => {
    const till = turns[i + 1] ?? v.for * 1000;
    const inside = pictures.filter((p) => p[0] > t && p[0] < till);
    const late = inside.filter((p) => p[1] > 300).at(-1);
    row[`turn${i + 1}_late_until`] = late ? late[0] - t : 0;
    const all = pictures.filter((p) => p[0] > t - 200 && p[0] < till);
    const then = inside.filter((p) => p[0] > t + 1_000);
    row[`turn${i + 1}_late_after_1s`] = Math.round((100 * then.filter((p) => p[1] > 300).length) / Math.max(1, then.length)) + " %";
    row[`turn${i + 1}_longest_gap`] = Math.max(0, ...all.slice(1).map((p, j) => p[0] - all[j][0]));
    row[`turn${i + 1}_oldest`] = Math.max(0, ...inside.map((p) => p[1]));
    row[`turn${i + 1}_direct_again`] = routes.find(([r, to]) => r > t && to === "direct")?.[0] - t || "-";
  });
  console.log("ROW " + JSON.stringify(row));
  if (LAB_ALL) console.log("  all " + pictures.map(([t, age, , direct]) => `${t}:${age}${direct ? "d" : "r"}`).join(" "));
  if (turns.length) {
    console.log("  routes " + JSON.stringify(routes) + " links " + JSON.stringify(links) + " turns " + JSON.stringify(turns));
    console.log("  kbps " + rates.filter((_, i) => i % 5 === 0).map(([t, k]) => `${(t / 1000).toFixed(0)}:${k}`).join(" "));
  }
}
await browser.close();
