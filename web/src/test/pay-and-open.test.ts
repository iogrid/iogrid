/** Pay, and then the phone opens. What the browser keeps of that, and what it does not believe. */
import { act, cleanup, renderHook } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import type { Shop, TopUp } from "@/components/balance/shop";
import { forgetPaid, goesToPay, inCents, markPaid, makeWish, offerOf, paidFor, payAndOpen, takeWish, useArrival } from "@/lib/pay-and-open";

const GRID = 1_000_000_000;
const PHONE = "a".repeat(32);
const WORKSPACE = "18c9fd5d-0000-4000-8000-000000000001";
const TOPUP = "77777777-7777-4777-8777-777777777777";
/** Where the browser keeps it. */
const WISH = "iogrid-pays-for-phone";
const shop = (more: Partial<Shop> = {}) =>
  ({ sells: true, broken: false, unit: String(GRID), unit_price: 8, currency: "USD", unit_minutes: 2, min_units: 10, max_units: 1000, label: "", test: true, topups: [], ...more }) as Shop;
const topup = (state: TopUp["state"], more: Partial<TopUp> = {}) => ({ id: TOPUP, units: 25, amount: String(25 * GRID), price: 200, currency: "USD", state, ...more }) as TopUp;

const assigned = vi.fn();
const fetched = vi.fn();
beforeEach(() => {
  localStorage.clear();
  sessionStorage.clear();
  assigned.mockReset();
  fetched.mockReset();
  vi.stubGlobal("fetch", fetched);
  vi.stubGlobal("location", { pathname: "/phones/new", search: "", assign: assigned, href: "http://localhost/phones/new", origin: "http://localhost" });
});
afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("what is offered", () => {
  it("is for about two dollars", () => {
    expect(offerOf(shop())).toMatchObject({ units: 25, price: "2 dollars", grid: "25" });
    expect(inCents(offerOf(shop())!, BigInt(GRID / 2))).toBe("4 cents");
  });
  it("is never less than one can buy, and nothing where nothing is sold", () => {
    expect(offerOf(shop({ min_units: 100 }))).toMatchObject({ units: 100, price: "8 dollars" });
    expect(offerOf(shop({ sells: false }))).toBeUndefined();
    expect(offerOf(shop({ broken: true }))).toBeUndefined();
    expect(offerOf(null)).toBeUndefined();
  });
});

describe("the wish to open a phone", () => {
  const pays = async () => {
    fetched.mockImplementation(async () => Response.json({ ...topup("waiting"), pay_at: "https://pay.example/1" }, { status: 201 }));
    await payAndOpen(offerOf(shop())!, WORKSPACE, PHONE, TOPUP);
  };
  it("goes along to the page of Ping and back, once, and only with its own purchase", async () => {
    await pays();
    expect(localStorage.getItem(WISH)).toContain(PHONE);
    expect(assigned).toHaveBeenCalledWith("https://pay.example/1");
    expect(takeWish("88888888-8888-4888-8888-888888888888")).toBeUndefined();
    expect(takeWish(TOPUP)).toMatchObject({ phone: PHONE, workspace: WORKSPACE });
    expect(takeWish(TOPUP)).toBeUndefined();
  });
  it("is over after an hour: nobody waits for that phone any more", async () => {
    vi.useFakeTimers({ toFake: ["Date"] });
    await pays();
    vi.setSystemTime(Date.now() + 61 * 60_000);
    expect(takeWish(TOPUP)).toBeUndefined();
  });
  it("is not taken from words that are no purchase and no phone", () => {
    localStorage.setItem(WISH, JSON.stringify({ topup: "../x", phone: "../../evil", workspace: WORKSPACE, at: Date.now() }));
    expect(takeWish("../x")).toBeUndefined();
    localStorage.setItem(WISH, "no words at all");
    expect(takeWish(TOPUP)).toBeUndefined();
  });
  it("comes along into a new tab: by the middle button, a long press, the menu or the keys", () => {
    const link = goesToPay({ topup: TOPUP, phone: PHONE, workspace: WORKSPACE });
    expect(takeWish(TOPUP), "whoever does not go has no wish").toBeUndefined();
    for (const begins of [link.onPointerDown, link.onContextMenu, link.onClick]) {
      begins();
      expect(takeWish(TOPUP)).toMatchObject({ phone: PHONE, workspace: WORKSPACE });
    }
  });
  it("belongs to one phone in one tab", () => {
    markPaid({ phone: PHONE, topup: TOPUP, workspace: WORKSPACE });
    expect(paidFor("b".repeat(32))).toBeUndefined();
    expect(paidFor(PHONE)).toMatchObject({ topup: TOPUP });
    forgetPaid();
    expect(paidFor(PHONE)).toBeUndefined();
  });
  it("is there once more for whoever goes on paying", async () => {
    await pays();
    takeWish(TOPUP);
    makeWish({ phone: PHONE, topup: TOPUP, workspace: WORKSPACE });
    expect(takeWish(TOPUP)).toMatchObject({ phone: PHONE, workspace: WORKSPACE });
  });
  it("is over after an hour also on the page of the phone, and in one from before", () => {
    vi.useFakeTimers({ toFake: ["Date"] });
    markPaid({ phone: PHONE, topup: TOPUP, workspace: WORKSPACE });
    vi.setSystemTime(Date.now() + 61 * 60_000);
    expect(paidFor(PHONE)).toBeUndefined();
    sessionStorage.setItem("iogrid-phone-is-paid", `${PHONE} ${TOPUP}`);
    expect(paidFor(PHONE)).toBeUndefined();
  });
});

describe("the payment on its way", () => {
  const told = vi.fn();
  const runs = async (...states: (TopUp["state"] | "gone" | "no answer" | number)[]) => {
    vi.useFakeTimers();
    told.mockReset();
    let i = 0;
    fetched.mockImplementation(async () => {
      const state = states[Math.min(i++, states.length - 1)]!;
      if (state === "no answer") return Response.json({ error: "busy" }, { status: 503 });
      if (typeof state === "number") return Response.json({ error: "no" }, { status: state });
      return Response.json(shop({ topups: state === "gone" ? [] : [topup(state)] }));
    });
    const at = Date.now();
    renderHook(() => useArrival(WORKSPACE, { topup: TOPUP, at }, told));
    await act(async () => void (await vi.advanceTimersByTimeAsync(3_000 * (states.length + 5))));
    return told.mock.calls.map(([is]) => is as string);
  };
  it.each<[string, Parameters<typeof runs>, string[]]>([
    ["has arrived", ["checking", "checking", "added"], ["here"]],
    ["arrives although our service was away for a moment", ["no answer", "checking", "added"], ["here"]],
    ["was given up", ["waiting", "given_up"], ["none"]],
    ["went back to him", ["checking", "taken_back"], ["other"]],
    ["was closed by one of us", ["closed"], ["other"]],
    ["was too late", ["expired"], ["none"]],
    ["is one that he never made", ["gone"], ["not_his"]],
    ["cannot be seen without a sign-in", ["checking", 401], ["signed_out"]],
    ["is of a workspace that is not his any more", [403], ["not_his"]],
    ["is nowhere", [404], ["not_his"]],
    ["is not paid, and the fifth look fails", ["waiting", "waiting", "waiting", "waiting", "no answer", "waiting", "added"], ["unpaid", "here"]],
    ["needs a person", ["checking", "help"], ["help"]],
    ["is still not paid after a while, and then it is", ["waiting", "waiting", "waiting", "waiting", "waiting", "waiting", "added"], ["unpaid", "here"]],
  ])("%s", async (_, states, says) => {
    expect(await runs(...states)).toEqual(says);
  });
  it("is waited for an hour and no longer: later nobody may be there, and an open phone costs", async () => {
    expect(await runs(...Array<"waiting">(1_201).fill("waiting"), "added")).toEqual(["unpaid", "late"]);
    expect(fetched.mock.calls.length).toBeLessThan(1_205);
  });
  it("is asked about no more once that is known", async () => {
    await runs("added");
    expect(fetched).toHaveBeenCalledTimes(1);
  });
});
