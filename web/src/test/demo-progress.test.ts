import { describe, expect, it } from "vitest";

import { STEPS, USUAL, goOn, isLate, secondsLeft, type Progress } from "@/lib/demo/progress";
import type { DemoState } from "@/lib/demo/protocol";
import { timeLeft } from "@/lib/demo/words";

const waiting = { state: "waiting", app: "Shop", waited_seconds: 0, place: 2 } satisfies DemoState;
const starting = { ...waiting, state: "starting" } satisfies DemoState;
const T = 1_766_700_000_000;

type Said = [seconds: number, device?: string];

/** What the page shows each second, when the device says each of these so many seconds after the Mac began. */
function walk(platform: string | undefined, said: Said[], until: number): Progress[] {
  const state = { ...starting, platform };
  const seen: Progress[] = [];
  let was: Progress | undefined;
  for (let s = 0; s <= until; s++) {
    const device = said.filter(([at]) => at <= s).at(-1)?.[1];
    was = goOn(was, T + s * 1000, state, device)!;
    seen.push(was);
  }
  return seen;
}

const IPHONE: Said[] = [[35, "booting"], [95, "installing"], [96, "launching"], [98, "running"]];
const ANDROID: Said[] = [[12, "booting"], [26, "installing"], [28, "launching"], [30, "running"]];
const percent = (seen: Progress[], ...seconds: number[]) => seconds.map((s) => Math.floor(seen[s]!.share * 100));

describe("the bar of a start", () => {
  it.each([
    ["ios", IPHONE, 99],
    ["android", ANDROID, 30],
  ] as const)("a usual start on %s fills it evenly", (platform, said, all) => {
    const seen = walk(platform, said, all);
    for (let s = 0; s <= all; s++) expect(Math.abs(seen[s]!.share - s / all), `after ${s} seconds`).toBeLessThan(0.09);
    expect(percent(seen, 0, all)).toEqual([0, 97]);
  });

  it.each([
    ["ios", IPHONE],
    ["android", ANDROID],
    ["ios", [[2, "booting"], [3, "running"]]],
    ["android", [[300, "booting"], [900, "installing"]]],
    ["ios", [[35, "booting"], [40, "launching"], [41, "installing"], [42, "booting"], [43, undefined]]],
  ] as [string, Said[]][])("never goes back and is never full before the picture: %s %j", (platform, said) => {
    const seen = walk(platform, said, 5000);
    seen.forEach((p, i) => expect(p.share).toBeGreaterThanOrEqual(seen[i - 1]?.share ?? 0));
    seen.forEach((p, i) => expect(STEPS.indexOf(p.step)).toBeGreaterThanOrEqual(STEPS.indexOf(seen[i - 1]?.step ?? "line")));
    expect(seen.at(-1)!.share).toBeLessThan(0.99);
  });

  it("a line that breaks during the start changes no step", () => {
    const seen = walk("ios", [[35, "booting"], [50, "reconnecting"], [55, "away"], [60, "booting"], [95, "installing"]], 96);
    expect(seen.slice(50, 61).map((p) => p.step)).toEqual(Array(11).fill("phone"));
    expect(seen[96]!.step).toBe("install");
    for (const cut of ["reconnecting", "away"]) expect(walk("ios", [[0, cut]], 1)[1]!.step, "nothing is known after a reload").toBe("machine");
  });

  it("slows down after the usual time, still moves, and never enters a step that has not begun", () => {
    const seen = walk("ios", [], 3600);
    const moved = (s: number) => seen[s + 10]!.share - seen[s]!.share;
    expect(moved(0)).toBeCloseTo(0.099, 3);
    expect(moved(35)).toBeLessThan(moved(0) / 4);
    expect(moved(100)).toBeLessThan(moved(35) / 4);
    expect(moved(100)).toBeGreaterThan(0);
    const begins = walk("ios", [[0, "booting"]], 0)[0]!.share;
    expect(begins).toBeCloseTo((0.98 * 35) / 99, 5);
    expect(seen.at(-1)!.share).toBeLessThan(begins);
  });

  it("has no time and no movement in the line, and begins when a Mac has the demo", () => {
    let p = goOn(undefined, T, waiting)!;
    p = goOn(p, T + 600_000, waiting)!;
    expect([p.step, p.share, secondsLeft(p), isLate(p)]).toEqual(["line", 0, undefined, false]);
    p = goOn(p, T + 601_000, starting)!;
    expect([p.step, p.share, secondsLeft(p)]).toEqual(["machine", 0, 99]);
  });

  it("another Mac begins anew, and the bar waits where it was", () => {
    let p = walk("ios", [], 20).at(-1)!;
    const { share } = p;
    p = goOn(p, T + 21_000, waiting)!;
    expect([p.step, p.share, secondsLeft(p)]).toEqual(["line", share, undefined]);
    p = goOn(p, T + 60_000, starting)!;
    expect([p.step, p.share, secondsLeft(p)]).toEqual(["machine", share, 99]);
    expect(goOn(p, T + 90_000, starting)!.share).toBeGreaterThan(share);
  });

  it("goes on after a reload as if there had been none", () => {
    const seen = walk("android", ANDROID, 20);
    const kept: Progress = JSON.parse(JSON.stringify(seen[12]));
    expect(kept.step).toBe("phone");
    // Before the first message nobody says for which phone it is.
    expect(goOn(kept, T + 20_000)).toEqual(seen[20]);
    expect(goOn(kept, T + 20_000, { ...starting, platform: "android" }, "booting")).toEqual(seen[20]);
    expect(goOn(undefined, T)).toBeUndefined();
  });

  it("without a memory a reload begins with the step that is on, and never at zero for a later one", () => {
    const p = goOn(undefined, T, { ...starting, waited_seconds: 70 }, "booting")!;
    expect(Math.floor(p.share * 100)).toBe(34);
    expect(secondsLeft(p), "rather too long than too short").toBe(64);
  });

  it("a clock that is set back does not move it back", () => {
    const p = walk("ios", [], 20).at(-1)!;
    const later = goOn(p, T - 3_600_000, starting)!;
    expect(later.share).toBe(p.share);
    expect(secondsLeft(later)).toBe(99);
  });

  it("a word that this page does not know is taken for the iPhone, and a new state for the last step", () => {
    expect(goOn(undefined, T, { ...starting, platform: "watch" })!.platform).toBe("ios");
    expect(goOn(undefined, T, starting, "polishing")!.step).toBe("open");
  });

  it("says the time that is usually left, and none when it takes longer", () => {
    const words = (seen: Progress[], ...at: number[]) => at.map((s) => { const n = secondsLeft(seen[s]!); return n === undefined ? "longer" : timeLeft(n); });
    expect(words(walk("ios", IPHONE, 99), 0, 30, 60, 80, 93, 99)).toEqual([
      "About 90 seconds left",
      "About 1 minute left",
      "About 40 seconds left",
      "About 20 seconds left",
      "About 10 seconds left",
      "Almost there",
    ]);
    expect(words(walk("android", ANDROID, 30), 0, 11, 20, 28)).toEqual([
      "About 30 seconds left",
      "About 20 seconds left",
      "About 10 seconds left",
      "Almost there",
    ]);
    // A late step does not eat up the time of the next ones, and after a while there is no time at all.
    expect(words(walk("ios", [], 60), 35, 43, 44, 60)).toEqual(["About 1 minute left", "About 1 minute left", "longer", "longer"]);
    expect(words(walk("ios", [[50, "booting"]], 60), 49, 50)).toEqual(["longer", "About 1 minute left"]);
    // The longest start that was measured is a usual one.
    expect(walk("ios", [[36, "booting"], [100, "installing"], [101, "launching"]], 105).some(isLate)).toBe(false);
    expect(walk("android", [[14, "booting"], [29, "installing"], [31, "launching"]], 35).some(isLate)).toBe(false);
  });

  it("has a time for each step but the line", () => {
    for (const usual of Object.values(USUAL)) expect(STEPS.filter((s) => usual[s] === 0)).toEqual(["line"]);
    expect([200, 105, 104, 76, 75, 51, 50, 41, 6, 5, 0].map(timeLeft)).toEqual([
      "About 3 minutes left",
      "About 2 minutes left",
      "About 90 seconds left",
      "About 90 seconds left",
      "About 1 minute left",
      "About 1 minute left",
      "About 50 seconds left",
      "About 50 seconds left",
      "About 10 seconds left",
      "Almost there",
      "Almost there",
    ]);
  });
});
