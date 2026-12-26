/** What stands around the picture of an open phone: only what the picture leaves free. */
import { describe, expect, it } from "vitest";

import { inWords } from "@/app/phone/[id]/rise";
import { layoutOf } from "@/lib/phone-layout";

const [IPHONE, ANDROID, TURNED] = [402 / 874, 360 / 640, 874 / 402];
const mobile = { touch: true, own: false };
const computer = { touch: false, own: false };
const window = { touch: false, own: true };

describe("around the picture of a phone", () => {
  it.each<[string, { width: number; height: number }, number, typeof mobile, string]>([
    ["a mobile held upright shows an iPhone and nothing else", { width: 390, height: 844 }, IPHONE, mobile, "only"],
    ["also with the bars of its browser", { width: 390, height: 664 }, IPHONE, mobile, "only"],
    ["an Android is lower: a line fits below it", { width: 390, height: 844 }, ANDROID, mobile, "under"],
    ["a turned phone leaves much", { width: 390, height: 844 }, TURNED, mobile, "under"],
    ["he holds his own one on its side as well", { width: 844, height: 390 }, TURNED, mobile, "only"],
    ["his is on its side, and the other is not", { width: 844, height: 390 }, IPHONE, mobile, "beside"],
    ["a tablet has room for both columns", { width: 1180, height: 820 }, IPHONE, mobile, "cols"],
    ["but not for a phone that is turned: then the picture is the larger one", { width: 1180, height: 820 }, TURNED, mobile, "under"],
    ["a tab on a computer", { width: 1280, height: 800 }, IPHONE, computer, "cols"],
    ["a tab on a computer, turned", { width: 1280, height: 800 }, TURNED, computer, "cols"],
    ["a narrow tab", { width: 700, height: 800 }, IPHONE, computer, "beside"],
    ["a window of its own has the shape of its phone", { width: 367, height: 800 }, IPHONE, window, "only"],
    ["and some systems make it a little wider", { width: 410, height: 800 }, IPHONE, window, "only"],
    ["turned it is wide, and still nothing but the phone", { width: 1000, height: 460 }, TURNED, window, "only"],
    ["he makes it wide himself", { width: 1280, height: 800 }, IPHONE, window, "cols"],
  ])("%s", (_, room, shape, where, is) => {
    expect(layoutOf(room, shape, where)).toBe(is);
  });
});

describe("how long it still takes", () => {
  it.each([
    [0.2, "1 second"],
    [27.4, "28 seconds"],
    [90, "90 seconds"],
    [100, "1½ minutes"],
    [121, "2 minutes"],
    [150, "2½ minutes"],
  ])("%d s is %s", (seconds, words) => {
    expect(inWords(seconds).join(" ")).toBe(words);
  });
});
