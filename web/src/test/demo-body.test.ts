/** The body of a phone and the bar above it: one set of measures for the drawing, the window and the page. */
import { describe, expect, it } from "vitest";

import { inBar } from "@/app/demo/controls";
import { around, barOf, belowBar, BODIES, bodyOf, frameOf, largest, LEAST, oneRow, shortSide } from "@/lib/demo/body";

const REM = 16;
const [IPHONE, ANDROID] = [402 / 874, 720 / 1280];
const TABLET = 1000 / 1600;
/** The pictures of the machines: the small iPhone, and the iPad. */
const [SMALL, IPAD] = [736 / 1312, 1200 / 1728];
const PHONES = [["ios", IPHONE], ["ios", SMALL], ["ios", IPAD], ["android", ANDROID], ["android", 720 / 1600], ["android", TABLET]] as const;

describe("the body of a phone", () => {
  it.each(PHONES)("%s: turned it is the same body, on its side", (kind, shape) => {
    const [upright, turned] = [bodyOf(shape, kind), bodyOf(1 / shape, kind)];
    expect(turned.width).toBeCloseTo(upright.height);
    expect(turned.height).toBeCloseTo(upright.width);
    // So much of it is not the picture.
    expect(upright.width - 1).toBeCloseTo(2 * BODIES[frameOf(shape, kind)].side);
    expect(upright.height - 1 / shape).toBeCloseTo(BODIES[frameOf(shape, kind)].top + BODIES[frameOf(shape, kind)].bottom);
  });

  it("a tablet has a body of its own, upright and turned, and no phone has it", () => {
    for (const [shape, frame] of [[TABLET, "tablet"], [ANDROID, "android"], [720 / 1600, "android"], [784 / 1744, "android"]] as const)
      expect([frameOf(shape, "android"), frameOf(1 / shape, "android")]).toEqual([frame, frame]);
    for (const [shape, frame] of [[IPAD, "ios-tablet"], [SMALL, "ios-small"], [IPHONE, "ios"], [800 / 1744, "ios"]] as const)
      expect([frameOf(shape, "ios"), frameOf(1 / shape, "ios")]).toEqual([frame, frame]);
  });

  it("a large iPhone has the body of a usual one with other corners, and nothing else gets them", () => {
    expect(frameOf(800 / 1744, "ios", "large")).toBe("ios-large");
    expect([frameOf(IPAD, "ios", "tablet"), frameOf(SMALL, "ios", "small"), frameOf(IPHONE, "ios", "normal"), frameOf(ANDROID, "android", "large")]).toEqual(["ios-tablet", "ios-small", "ios", "android"]);
    const [usual, large] = [BODIES.ios, BODIES["ios-large"]];
    expect([large.side, large.top, large.bottom], "what counts with the shape alone is right for both").toEqual([usual.side, usual.top, usual.bottom]);
  });

  it.each(PHONES)("%s: it is as large as its room, and not larger", (kind, shape) => {
    for (const s of [shape, 1 / shape]) {
      for (const room of [{ width: 500, height: 2000 }, { width: 2000, height: 500 }]) {
        const side = shortSide(room, s, kind);
        const { width, height } = bodyOf(s, kind);
        expect(Math.max((side * width) / room.width, (side * height) / room.height)).toBeCloseTo(1);
      }
    }
    expect(shortSide({ width: -10, height: 40 }, shape, kind), "a window as low as its bar").toBe(0);
  });
});

describe("the window around it", () => {
  const SCREENS = [{ width: 1440, height: 815 }, { width: 1920, height: 995 }, { width: 1024, height: 600 }, { width: 560, height: 1000 }, { width: 700, height: 1400 }];
  it.each(PHONES)("%s: nothing is left over, and nothing is cut off", (kind, shape) => {
    for (const s of [shape, 1 / shape]) {
      for (const rem of [REM, 20]) {
        for (const room of SCREENS) {
          const size = largest(room, s, kind, rem);
          expect(size.width).toBeLessThanOrEqual(room.width);
          expect(size.height).toBeLessThanOrEqual(room.height);
          const free = belowBar(size, rem);
          const side = shortSide(free, s, kind);
          const { width, height } = bodyOf(s, kind);
          const what = `${s > 1 ? "turned" : "upright"} in ${room.width}x${room.height}, letters of ${rem}`;
          expect(free.height - side * height, `${what}: above and below`).toBeLessThan(2);
          // Only the bar may need more than the phone.
          if (size.width > LEAST * rem) expect(free.width - side * width, `${what}: beside`).toBeLessThan(2);
          // And it could not be larger: it has the whole width, or the whole height as far as the second row of the bar allows.
          expect(size.width >= room.width - 1 || size.height >= room.height - 1 || (!oneRow(size.width / rem) && oneRow(room.width / rem)), `${what}: as large as it can be`).toBe(true);
        }
      }
    }
  });

  it("a phone keeps its size when it is turned", () => {
    const upright = largest({ width: 1440, height: 815 }, IPHONE, "ios", REM);
    const side = shortSide(belowBar(upright, REM), IPHONE, "ios");
    const turned = largest({ width: 1440, height: 815 }, 1 / IPHONE, "ios", REM, side);
    expect(shortSide(belowBar(turned, REM), 1 / IPHONE, "ios")).toBeCloseTo(side, 0);
    const back = largest({ width: 1440, height: 815 }, IPHONE, "ios", REM, shortSide(belowBar(turned, REM), 1 / IPHONE, "ios"));
    expect(Math.abs(back.width - upright.width) + Math.abs(back.height - upright.height)).toBeLessThanOrEqual(4);
  });

  it("is never narrower than its bar needs", () => {
    expect(around(20, IPHONE, "ios", REM).width).toBe(LEAST * REM);
  });
});

describe("how much the bar holds", () => {
  const ALL = ["Home", "Back", "Turn", "Paste", "Open link", "Add app", "Full screen"];
  it("all of them above an upright phone on a laptop, in a row of their own", () => {
    for (const [kind, shape, height] of [["ios", IPHONE, 600], ["ios", IPHONE, 815], ["android", ANDROID, 800]] as const) {
      const names = kind === "ios" ? ALL.filter((n) => n !== "Back") : ALL;
      const rems = largest({ width: 1440, height }, shape, kind, REM).width / REM;
      expect(oneRow(rems)).toBe(false);
      expect(inBar(names, rems), `${kind}, ${height} high`).toBe(names.length);
    }
  });
  it("all of them in one row above a turned one", () => {
    expect(barOf(49)).toBe(3.5);
    expect(inBar(ALL, 49)).toBe(ALL.length);
  });
  it("the first ones where it is narrow, and the rest is in the menu", () => {
    expect(inBar(ALL, 20)).toBe(5);
    expect(inBar(ALL, 12)).toBe(3);
    expect(inBar(ALL, 3)).toBe(0);
  });
});
