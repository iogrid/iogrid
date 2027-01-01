/** The code of a month of the VPN, as every device and our server read it (docs/contracts/vpn-month-v1.md). */
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { changeMonth, forgetMonth, grouped, keepMonth, monthPlace, newCode, paidWith, pictured, readMonth, running, typed } from "@/lib/month";

const CODE = "0123456789ABCDEFGHJK";
const PERSON = "11111111-1111-4111-8111-111111111111";
const WORKSPACE = "22222222-2222-4222-8222-222222222222";
const PLACE = monthPlace(PERSON, WORKSPACE);
const DAY = 86_400_000;

beforeEach(() => {
  vi.restoreAllMocks();
  window.localStorage.clear();
});
afterEach(() => void vi.useRealTimers());

describe("the code of a month", () => {
  it("is paid with the same fingerprint as on a device", async () => {
    expect(await paidWith(CODE, 1)).toBe("7c887656f2785f4cdca309d28cdbeba1259d3b8e72672884c2de6f456af8068f");
    const three = await Promise.all([1, 2, 3].map((n) => paidWith(CODE, n)));
    expect(new Set(three).size).toBe(3);
  });

  it("is a new one each time, from the letters that nobody mixes up", () => {
    const codes = Array.from({ length: 200 }, newCode);
    expect(new Set(codes).size).toBe(200);
    for (const code of codes) expect(code).toMatch(/^[0-9A-HJKMNP-TV-Z]{20}$/);
    expect(new Set(codes.join("")).size).toBe(32);
  });

  it("is read as somebody types, pastes or scans it", () => {
    expect(grouped(CODE)).toBe("0123-4567-89AB-CDEF-GHJK");
    for (const text of [CODE, grouped(CODE), pictured(CODE), " 0123 4567 89ab cdef ghjk\n", "oI23-4567-89AB-CDEF-GHJK", "0l23-4567-89ab-cdef-ghjk"])
      expect(typed(text), text).toBe(CODE);
    for (const text of ["", CODE.slice(1), `${CODE}0`, CODE.replace("0", "U"), CODE.replace("0", "!")]) expect(typed(text), text).toBeNull();
  });

  it("stays in this browser, by person and balance, and never with fewer months", () => {
    expect(readMonth(PLACE)).toBeNull();
    const month = { code: CODE, kept: true, paid: 2 };
    expect(keepMonth(PLACE, month)).toMatchObject(month);
    expect(keepMonth(PLACE, { code: CODE, kept: false, paid: 0 })).toMatchObject(month);
    for (const [person, workspace] of [[PERSON, PERSON], [WORKSPACE, WORKSPACE], [WORKSPACE, PERSON]] as const) {
      expect(readMonth(monthPlace(person, workspace))).toBeNull();
    }

    // Another tab has made another one: the one that is there may be paid.
    expect(keepMonth(PLACE, { code: newCode(), kept: true, paid: 0 })).toMatchObject(month);
    forgetMonth(PLACE);
    expect(readMonth(PLACE)).toBeNull();
  });

  it("changes only the code that is there, and never brings one back that was taken out", () => {
    expect(changeMonth(PLACE, CODE, { paid: 1 })).toBeNull();
    expect(window.localStorage).toHaveLength(0);
    const other = { code: newCode(), kept: false, paid: 0 };
    keepMonth(PLACE, other);
    expect(changeMonth(PLACE, CODE, { paid: 1, kept: true })).toMatchObject(other);
  });

  it("knows of a payment on its way until it has heard what became of it", () => {
    keepMonth(PLACE, { code: CODE, kept: true, paid: 0 });
    expect(changeMonth(PLACE, CODE, { sent: 5 })?.sent).toBe(5);
    expect(changeMonth(PLACE, CODE, { kept: true })?.sent).toBe(5);
    expect(changeMonth(PLACE, CODE, { paid: 1 })?.sent).toBeUndefined();
    changeMonth(PLACE, CODE, { sent: 6 });
    expect(changeMonth(PLACE, CODE, { sent: undefined })).toMatchObject({ paid: 1, sent: undefined });
  });

  it("knows until when not all that is paid can be over: 30 days for each month, and never counted twice", () => {
    vi.setSystemTime(1_000 * DAY);
    keepMonth(PLACE, { code: CODE, kept: true, paid: 0 });
    expect(readMonth(PLACE)?.until).toBeUndefined();
    expect(changeMonth(PLACE, CODE, { paid: 1 })?.until).toBe(1_030 * DAY);
    vi.setSystemTime(1_010 * DAY);
    expect(changeMonth(PLACE, CODE, { paid: 1 })?.until).toBe(1_030 * DAY);
    expect(changeMonth(PLACE, CODE, { paid: 2 })?.until).toBe(1_060 * DAY);
    vi.setSystemTime(1_100 * DAY);
    expect(changeMonth(PLACE, CODE, { paid: 3 })?.until).toBe(1_130 * DAY);
  });

  it("is not kept by a browser that keeps nothing, and then the page knows it", () => {
    vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => {
      throw new DOMException("no", "QuotaExceededError");
    });
    expect(keepMonth(PLACE, { code: CODE, kept: false, paid: 0 })).toBeNull();
  });

  it("is none when something else stands in its place", () => {
    for (const text of ["", "x", "null", "{}", JSON.stringify({ code: "0123", kept: true, paid: 1 }), JSON.stringify({ code: CODE, kept: true })]) {
      window.localStorage.setItem(PLACE, text);
      expect(readMonth(PLACE), text).toBeNull();
    }
  });
});

describe("what another page says of a paid month", () => {
  const NOW = Date.UTC(2027, 0, 2, 12);
  const at = (days: number) => new Date(NOW + days * DAY).toISOString();
  const month = (more: object) => ({ code: CODE, kept: true, paid: 1, ...more });
  const line = (days: number, kind = "vpn") => ({ kind, at: at(days) });
  it.each([
    ["nothing paid", null, [], null],
    ["a code that is not paid", month({ paid: 0 }), [], null],
    ["here, and it runs", month({ until: NOW + 5 * DAY }), [], { until: NOW + 5 * DAY, over: false, here: true }],
    ["here, and perhaps over", month({ until: NOW - DAY }), [line(-31)], { over: true, here: true }],
    ["here, from before the day was kept", month({}), [], { over: false, here: true }],
    ["paid in another browser", null, [line(-1), line(-20), line(0, "topup")], { until: NOW + 29 * DAY, over: false, here: false }],
    ["paid in another browser long ago", null, [line(-31)], null],
    ["another line of the balance", null, [line(-1, "topup")], null],
  ])("%s", (_, kept, lines, says) => {
    vi.useFakeTimers({ now: NOW });
    expect(running(kept, lines)).toEqual(says);
  });
});
