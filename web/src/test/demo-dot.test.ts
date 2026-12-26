import { describe, expect, it, vi } from "vitest";

import { aboveKeys, restsAt, snaps } from "@/lib/demo/dot";
import { Edges } from "@/lib/demo/edges";

const IPHONE = 800 / 1744;
const ANDROID = 720 / 1280;

describe("the place of the menu button", () => {
  /** What the picture covers of the screen. */
  const picture = (width: number, height: number, shape: number) => {
    const w = Math.min(width, height * shape);
    const h = w / shape;
    return { left: (width - w) / 2, right: (width + w) / 2, top: (height - h) / 2, bottom: (height + h) / 2 };
  };

  it.each([
    ["Android on a high phone", 390, 844, ANDROID],
    ["Android on a wider one", 360, 740, ANDROID],
    ["iPhone in Safari with its bars", 390, 664, IPHONE],
    ["iPhone sideways, and an app that does not turn", 844, 390, IPHONE],
    ["iPhone sideways, and an app that turns", 932, 430, 1 / ANDROID],
    ["a computer that opens no window", 1920, 1000, IPHONE],
  ])("is beside the picture where there is a stripe: %s", (_, width, height, shape) => {
    const { x, y } = restsAt({ width, height }, shape);
    const p = picture(width, height, shape);
    const beside = x - 14 >= p.right || y - 14 >= p.bottom;
    expect(beside, `${x} ${y} in ${JSON.stringify(p)}`).toBe(true);
    expect(Math.min(Math.abs(x - p.right), Math.abs(y - p.bottom)), "near to it").toBeLessThan(41);
    expect([x <= width - 14, y <= height - 14]).toEqual([true, true]);
  });

  it("is in the lowest line where the picture fills the screen: no app has a button there", () => {
    const { x, y } = restsAt({ width: 390, height: 844 }, IPHONE);
    const point = 844 / 874; // of the simulated phone
    expect(y - 12).toBeGreaterThanOrEqual(844 - 34 * point);
    expect(x + 12, "and not in the round corner").toBeLessThan(390 - 47);
  });

  it("lies on no key of the phone's keyboard, and stays where it is when it does not", () => {
    const high = { width: 390, height: 844 };
    const moved = aboveKeys(restsAt(high, IPHONE), high, IPHONE);
    expect(Math.abs(moved.x - 370), "at the edge of the picture").toBeLessThan(2);
    expect(moved.y + 18, "above the keys").toBeLessThan(844 * 0.55);
    expect(aboveKeys({ x: 20, y: 700 }, high, IPHONE).x, "on the side where it was").toBeLessThan(23);
    expect(aboveKeys({ x: 370, y: 300 }, high, IPHONE)).toEqual({ x: 370, y: 300 });
    for (const [room, shape] of [[high, ANDROID], [{ width: 390, height: 664 }, IPHONE], [{ width: 1920, height: 1000 }, IPHONE]] as const) {
      const at = restsAt(room, shape);
      expect(aboveKeys(at, room, shape), "beside the picture").toBe(at);
    }
    const flat = { width: 844, height: 390 };
    expect(aboveKeys({ x: 700, y: 373 }, flat, 1 / IPHONE).y, "a phone on its side").toBeLessThan(390 * 0.4 - 18);
  });

  it("goes to the nearest edge, and stays whole", () => {
    const room = { width: 400, height: 800 };
    expect(snaps({ x: 90, y: 300 }, room)).toEqual({ x: 20, y: 300 });
    expect(snaps({ x: 350, y: 300 }, room)).toEqual({ x: 380, y: 300 });
    expect(snaps({ x: 200, y: 700 }, room)).toEqual({ x: 200, y: 780 });
    expect(snaps({ x: 200, y: 60 }, room)).toEqual({ x: 200, y: 20 });
    expect(snaps({ x: -50, y: 2000 }, room)).toEqual({ x: 20, y: 780 });
  });
});

describe("the stripes beside the picture", () => {
  it("are black where they are larger than the picture: one sees where the phone ends", () => {
    for (const [width, height, seen] of [[1440, 813, false], [844, 390, false], [700, 813, true], [390, 844, true]] as const) {
      const { edges, from, glass, drawImage } = setup(width, height);
      edges.changed(from);
      expect([drawImage.mock.calls.length > 0, glass.width > 0], `${width}x${height}`).toEqual([seen, seen]);
      edges.close();
    }
  });

  const setup = (width: number, height: number) => {
    const glass = document.createElement("canvas");
    Object.defineProperties(glass, { clientWidth: { value: width }, clientHeight: { value: height } });
    const drawImage = vi.fn();
    vi.spyOn(glass, "getContext").mockReturnValue({ drawImage } as unknown as null);
    const from = Object.assign(document.createElement("canvas"), { width: 800, height: 1744 });
    const box = document.createElement("div");
    return { glass, drawImage, from, box, edges: new Edges(glass, box) };
  };
  const taken = (f: ReturnType<typeof vi.fn>) => f.mock.calls.map((c) => c.slice(1, 5));

  it("take the colours of the left and right edge, or of the upper and lower one", () => {
    const wide = setup(390, 664);
    wide.edges.shape(800, 1744);
    expect(wide.box.style.getPropertyValue("--shape")).toBe(String(800 / 1744));
    wide.edges.changed(wide.from);
    expect(taken(wide.drawImage)).toEqual([[0, 0, 2, 1744], [798, 0, 2, 1744]]);
    const high = setup(390, 900);
    high.edges.changed(high.from);
    expect(taken(high.drawImage)).toEqual([[0, 0, 800, 2], [0, 1742, 800, 2]]);
  });

  it("not with each picture, and the last one is never left out", () => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "performance"] });
    vi.advanceTimersByTime(1000);
    const { edges, from, drawImage } = setup(390, 664);
    for (let i = 0; i < 6; i++) {
      edges.changed(from);
      vi.advanceTimersByTime(10);
    }
    expect(drawImage).toHaveBeenCalledTimes(2);
    vi.advanceTimersByTime(100);
    expect(drawImage).toHaveBeenCalledTimes(4);
    edges.changed(from);
    edges.close();
    vi.advanceTimersByTime(1000);
    window.dispatchEvent(new Event("resize"));
    expect(drawImage).toHaveBeenCalledTimes(4);
    vi.useRealTimers();
  });
});
