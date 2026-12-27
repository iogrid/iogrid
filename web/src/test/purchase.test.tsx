/** One purchase stays one, also when its page is loaded again in the middle of it. */
import { cleanup, renderHook } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";

import type { Shop, TopUp } from "@/components/balance/shop";
import { ApiError } from "@/lib/api";
import { isRefused, usePurchase } from "@/lib/purchase";

const WORKSPACE = "22222222-2222-4222-8222-222222222222";
const OTHER = "33333333-3333-4333-8333-333333333333";
const order = (id: string, more: Partial<TopUp> = {}) => ({ id, units: 50, price: 400, state: "waiting", pay_at: "https://pay.example/1", ...more }) as TopUp;
const shop = (...topups: TopUp[]) => ({ unit_price: 8, topups }) as unknown as Shop;

/** The page is loaded: nothing is left of the one before but what the tab has kept. */
const load = (workspace = WORKSPACE, from: "balance" | "phone" = "balance") => {
  cleanup();
  return renderHook(() => usePurchase(workspace, from)).result.current;
};

beforeEach(() => sessionStorage.clear());
afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.restoreAllMocks();
});

it("is the same one for each press without an answer, before and after the page is loaded again", () => {
  const page = load();
  const id = page.id(50, shop());
  expect(page.id(50, shop())).toBe(id);
  expect(load().id(50, shop())).toBe(id);
});

it("is a new one for another number or price, also when nobody has answered for the first", () => {
  // Our service refuses an id that comes back with another number, and does not name an order without an answer.
  const page = load();
  const first = page.id(50, shop());
  const second = page.id(60, shop());
  expect(second).not.toBe(first);
  expect(load().id(60, shop())).toBe(second);
  expect(load().id(50, shop()), "after the page was loaded again").not.toBe(second);

  const third = load().id(50, shop());
  expect(load().id(50, { ...shop(), unit_price: 9 }), "the page has said another price").not.toBe(third);
});

it("goes on with an order that he can still pay when the page is loaded again before the one of Ping has come", () => {
  const page = load();
  const id = page.id(50, shop());
  page.answered(order(id));
  expect(load().id(50, shop(order(id)))).toBe(id);
});

it("is a new one on the same page after an answer", () => {
  const page = load();
  const id = page.id(50, shop());
  page.answered(order(id));
  expect(page.id(50, shop())).not.toBe(id);
});

it.each<[string, Partial<TopUp>, number]>([
  ["paid", { state: "added", pay_at: undefined }, 50],
  ["being looked at", { state: "checking", pay_at: undefined }, 50],
  ["cancelled", { state: "given_up", pay_at: undefined }, 50],
  ["without a page to pay it at", { pay_at: undefined }, 50],
  ["for another number", {}, 60],
  ["from before another price", { price: 300 }, 50],
])("is a new one when the one of before is %s", (_, more, units) => {
  const page = load();
  const id = page.id(50, shop());
  page.answered(order(id));
  expect(load().id(units, shop(order(id, more)))).not.toBe(id);
});

it("is a new one after a refusal, in another workspace, at the other button and after an hour", () => {
  let page = load();
  let id = page.id(50, shop());
  page.over();
  expect(page.id(50, shop())).not.toBe(id);

  page = load();
  id = page.id(50, shop());
  expect(load(WORKSPACE, "phone").id(50, shop())).not.toBe(id);
  expect(load(OTHER).id(50, shop())).not.toBe(id);

  vi.useFakeTimers({ toFake: ["Date"] });
  id = load().id(50, shop());
  vi.setSystemTime(Date.now() + 61 * 60_000);
  expect(load().id(50, shop())).not.toBe(id);
});

it("stays one on a page whose browser keeps nothing", () => {
  vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => {
    throw new Error("no room");
  });
  const page = load();
  expect(page.id(50, shop())).toBe(page.id(50, shop()));
});

it("knows an answer from none", () => {
  expect([new ApiError(409, "other_content", ""), new ApiError(0, "no_page_to_pay", "")].map(isRefused)).toEqual([true, true]);
  expect([new ApiError(503, "unavailable", ""), new TypeError("Failed to fetch")].map(isRefused)).toEqual([false, false]);
});
