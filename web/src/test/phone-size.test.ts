/** The four sizes of a phone: the page and the machine mean the same with each word (docs/contracts/demo-v1/sizes.json). */
import { readFileSync } from "node:fs";
import path from "node:path";

import { describe, expect, it } from "vitest";

import { POINTS, sizeOf, type PhoneSize } from "@/lib/phone-size";

const { android } = JSON.parse(readFileSync(path.resolve(__dirname, "../../../docs/contracts/demo-v1/sizes.json"), "utf8")) as {
  android: { size: PhoneSize; width: number; height: number; density: number }[];
};

describe("the sizes of a phone", () => {
  it("are those of the contract", () => {
    expect(android.map(({ size }) => size)).toEqual(Object.keys(POINTS));
    for (const { size, width, height, density } of android) {
      const points = [width, height].map((n) => (n * 160) / density);
      expect(Math.abs(points[0]! - POINTS[size][0]), size).toBeLessThan(1);
      expect(Math.abs(points[1]! - POINTS[size][1]), size).toBeLessThan(1);
    }
  });

  it("are known by what the machine says, upright and turned", () => {
    for (const { size, width, height, density } of android) {
      expect(sizeOf({ width, height, scale: density / 160 })).toBe(size);
      expect(sizeOf({ width: height, height: width, scale: density / 160 })).toBe(size);
    }
    expect(sizeOf({ width: 1206, height: 2622, scale: 3 }), "an iPhone").toBeUndefined();
    expect(sizeOf({ width: 720, height: 1280 }), "a machine that does not say it").toBeUndefined();
  });
});
