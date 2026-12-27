/** The four sizes of a phone: the page and the machine mean the same with each word (docs/contracts/demo-v1/sizes.json). */
import { readFileSync } from "node:fs";
import path from "node:path";

import { describe, expect, it } from "vitest";

import { POINTS, sizeOf, type PhoneSize } from "@/lib/phone-size";

const { android, ios } = JSON.parse(readFileSync(path.resolve(__dirname, "../../../docs/contracts/demo-v1/sizes.json"), "utf8")) as {
  android: { size: PhoneSize; width: number; height: number; density: number }[];
  ios: { size: PhoneSize; points_wide: number; points_high: number }[];
};
/** What the machine of an iPhone says: its picture is made of whole blocks, so it is never quite the glass. */
const SAYS = { small: [736, 1312], normal: [800, 1744], large: [800, 1744], tablet: [1200, 1728] } as const;
const iphone = (size: PhoneSize) => {
  const [width, height] = SAYS[size];
  const [wide, high] = POINTS.ios[size];
  return { platform: "ios", width, height, scale: Math.sqrt((width * height) / (wide * high)) };
};

describe("the sizes of a phone", () => {
  it("are those of the contract", () => {
    expect(android.map(({ size }) => size)).toEqual(Object.keys(POINTS.android));
    for (const { size, width, height, density } of android) {
      const points = [width, height].map((n) => (n * 160) / density);
      expect(Math.abs(points[0]! - POINTS.android[size][0]), size).toBeLessThan(1);
      expect(Math.abs(points[1]! - POINTS.android[size][1]), size).toBeLessThan(1);
    }
    expect(ios.map(({ size }) => size)).toEqual(Object.keys(POINTS.ios));
    for (const { size, points_wide, points_high } of ios) expect([points_wide, points_high], size).toEqual(POINTS.ios[size]);
  });

  it("are known by what the machine says, upright and turned", () => {
    for (const { size, width, height, density } of android) {
      expect(sizeOf({ platform: "android", width, height, scale: density / 160 })).toBe(size);
      expect(sizeOf({ platform: "android", width: height, height: width, scale: density / 160 })).toBe(size);
    }
    for (const { size } of ios) {
      const says = iphone(size);
      expect(sizeOf(says)).toBe(size);
      expect(sizeOf({ ...says, width: says.height, height: says.width })).toBe(size);
    }
    expect(sizeOf({ width: 800, height: 1744, scale: 2 }), "a program from before there was a choice").toBe("normal");
    expect(sizeOf({ width: 720, height: 1280 }), "a machine that does not say it").toBeUndefined();
    expect(sizeOf({ platform: "watch", width: 720, height: 1280, scale: 2 }), "a phone that this page does not know").toBeUndefined();
  });
});
