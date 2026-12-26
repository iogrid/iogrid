/** What stands around the picture of an open phone: only what the picture leaves free. */
import { describe, expect, it } from "vitest";

import { inWords } from "@/app/phone/[id]/rise";
import { layoutOf } from "@/lib/phone-layout";

const [IPHONE, ANDROID] = [402 / 874, 360 / 640];
const [TURNED, ANDROID_TURNED] = [1 / IPHONE, 1 / ANDROID];
/** A window for this phone alone, or a page like each other. */
const [window, page] = [true, false];

describe("around the picture of a phone", () => {
  it.each<[string, { width: number; height: number }, number, boolean, string]>([
    ["a mobile held upright shows an iPhone and nothing else", { width: 390, height: 844 }, IPHONE, page, "only"],
    ["also with the bars of its browser", { width: 390, height: 664 }, IPHONE, page, "only"],
    ["an Android is lower: a line fits below it", { width: 390, height: 844 }, ANDROID, page, "under"],
    ["a turned phone leaves much", { width: 390, height: 844 }, TURNED, page, "under"],
    ["he holds his own one on its side as well", { width: 844, height: 390 }, TURNED, page, "only"],
    ["his is on its side, and the other is not", { width: 844, height: 390 }, IPHONE, page, "beside"],
    ["a tablet has room for both columns", { width: 1180, height: 820 }, IPHONE, page, "cols"],
    ["but not for a phone that is turned: then the picture is the larger one", { width: 1180, height: 820 }, TURNED, page, "under"],
    ["a tab on a computer", { width: 1280, height: 800 }, IPHONE, page, "cols"],
    ["also a small one", { width: 1280, height: 720 }, ANDROID, page, "cols"],
    ["turned the picture is the larger one there too", { width: 1280, height: 800 }, TURNED, page, "under"],
    ["and may need the whole page", { width: 1280, height: 720 }, ANDROID_TURNED, page, "only"],
    ["or nearly", { width: 1440, height: 900 }, ANDROID_TURNED, page, "only"],
    ["only a very wide screen has room beside that", { width: 3440, height: 1440 }, ANDROID_TURNED, page, "cols"],
    ["the picture does not get smaller for the columns", { width: 1000, height: 900 }, IPHONE, page, "beside"],
    ["a narrow tab", { width: 700, height: 800 }, IPHONE, page, "beside"],
    ["a window of its own has the shape of its phone", { width: 367, height: 800 }, IPHONE, window, "only"],
    ["and some systems make it a little wider", { width: 410, height: 800 }, IPHONE, window, "only"],
    ["turned it is wide, and still nothing but the phone", { width: 1000, height: 460 }, TURNED, window, "only"],
    ["he makes it wide himself", { width: 1280, height: 800 }, IPHONE, window, "cols"],
  ])("%s", (_, room, shape, own, is) => {
    expect(layoutOf(room, shape, own)).toBe(is);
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
