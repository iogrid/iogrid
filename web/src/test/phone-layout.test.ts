/** What stands around the picture of an open phone: on a mobile only what the picture leaves free. */
import { describe, expect, it } from "vitest";

import { inWords } from "@/app/phone/[id]/rise";
import { layoutOf } from "@/lib/phone-layout";

const [IPHONE, ANDROID] = [402 / 874, 360 / 640];
const [TURNED, ANDROID_TURNED] = [1 / IPHONE, 1 / ANDROID];
/** What it is used with, and whether it is a window for this phone alone. */
const [FINGER, MOUSE, WINDOW] = [{ touch: true, own: false }, { touch: false, own: false }, { touch: false, own: true }];

describe("around the picture of a phone", () => {
  it.each<[string, { width: number; height: number }, number, { touch: boolean; own: boolean }, string]>([
    ["a mobile held upright shows an iPhone and nothing else", { width: 390, height: 844 }, IPHONE, FINGER, "only"],
    ["also with the bars of its browser", { width: 390, height: 664 }, IPHONE, FINGER, "only"],
    ["an Android is lower: a line fits below it", { width: 390, height: 844 }, ANDROID, FINGER, "under"],
    ["a turned phone leaves much", { width: 390, height: 844 }, TURNED, FINGER, "under"],
    ["he holds his own one on its side as well", { width: 844, height: 390 }, TURNED, FINGER, "only"],
    ["his is on its side, and the other is not", { width: 844, height: 390 }, IPHONE, FINGER, "beside"],
    ["a large mobile is no tablet", { width: 440, height: 956 }, ANDROID, FINGER, "under"],
    ["a tablet has room for a phone and both columns", { width: 1180, height: 820 }, IPHONE, FINGER, "cols"],
    ["upright for a phone below its bar", { width: 820, height: 1180 }, IPHONE, FINGER, "bar"],
    ["and for one that is turned", { width: 1180, height: 820 }, TURNED, FINGER, "bar"],
    ["a tab on a computer", { width: 1280, height: 800 }, IPHONE, MOUSE, "cols"],
    ["also a small one", { width: 1280, height: 720 }, ANDROID, MOUSE, "cols"],
    ["turned the phone is the larger one there", { width: 1280, height: 800 }, TURNED, MOUSE, "bar"],
    ["of each kind", { width: 1440, height: 900 }, ANDROID_TURNED, MOUSE, "bar"],
    ["only a very wide screen has room beside that", { width: 3440, height: 1440 }, ANDROID_TURNED, MOUSE, "cols"],
    ["the phone does not get smaller for the columns", { width: 1000, height: 1100 }, ANDROID, MOUSE, "bar"],
    ["a narrow tab", { width: 700, height: 800 }, IPHONE, MOUSE, "bar"],
    ["a tab as small as a mobile is one of a computer all the same", { width: 390, height: 664 }, IPHONE, MOUSE, "bar"],
    ["a window of its own is the phone and its bar", { width: 390, height: 865 }, IPHONE, WINDOW, "bar"],
    ["also when somebody makes it wide", { width: 1280, height: 800 }, IPHONE, WINDOW, "bar"],
  ])("%s", (_, room, shape, where, is) => {
    expect(layoutOf(room, shape, shape === ANDROID || shape === ANDROID_TURNED ? "android" : "ios", where)).toBe(is);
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
