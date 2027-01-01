/** The code of a month of the VPN, as every device and our server read it (docs/contracts/vpn-month-v1.md). */
import { beforeEach, describe, expect, it, vi } from "vitest";

import { forgetMonth, grouped, keepMonth, newCode, paidWith, pictured, readMonth, typed } from "@/lib/month";

const CODE = "0123456789ABCDEFGHJK";
const WORKSPACE = "22222222-2222-4222-8222-222222222222";

beforeEach(() => {
  vi.restoreAllMocks();
  window.localStorage.clear();
});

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

  it("stays in this browser, by balance, and never with fewer months", () => {
    expect(readMonth(WORKSPACE)).toBeNull();
    const month = { code: CODE, kept: true, paid: 2 };
    expect(keepMonth(WORKSPACE, month)).toEqual(month);
    expect(keepMonth(WORKSPACE, { code: CODE, kept: false, paid: 0 })).toEqual(month);
    expect(readMonth("33333333-3333-4333-8333-333333333333")).toBeNull();

    // Another tab has made another one: the one that is there may be paid.
    expect(keepMonth(WORKSPACE, { code: newCode(), kept: true, paid: 0 })).toEqual(month);
    forgetMonth(WORKSPACE);
    expect(readMonth(WORKSPACE)).toBeNull();
  });

  it("is not kept by a browser that keeps nothing, and then the page knows it", () => {
    vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => {
      throw new DOMException("no", "QuotaExceededError");
    });
    expect(keepMonth(WORKSPACE, { code: CODE, kept: false, paid: 0 })).toBeNull();
  });

  it("is none when something else stands in its place", () => {
    for (const text of ["", "x", "null", "{}", JSON.stringify({ code: "0123", kept: true, paid: 1 }), JSON.stringify({ code: CODE, kept: true })]) {
      window.localStorage.setItem(`iogrid.vpn-month.${WORKSPACE}`, text);
      expect(readMonth(WORKSPACE), text).toBeNull();
    }
  });
});
