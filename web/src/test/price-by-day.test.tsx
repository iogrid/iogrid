/** What a phone costs, in the words of its owner: ADR 0004, section 5, and ADR 0008, section 3. */
import fs from "node:fs";
import path from "node:path";
import { cleanup, render, screen } from "@testing-library/react";
import "@testing-library/jest-dom/vitest";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { History } from "@/app/customer/billing/history";
import { enoughFor } from "@/app/customer/billing/words";
import { MyPhones } from "@/app/customer/phones/my-phones";
import { KEEPING_PRICE, KEPT_DAYS, LINK_PRICE, OWNER_PHONE, PHONE_EXAMPLES, PHONE_IS_CHEAPER, PRODUCTS } from "@/content/products";
import { enough, howLong, keepingCosts, lasts, minutePrice, newPrice, together, usedSoFar, type Phone, type PhoneCost, type Phones } from "@/lib/phones";
import type { BalanceLine, CustomerCredit } from "@/lib/types";

vi.mock("@/lib/use-workspace", () => ({ useWorkspace: () => ({ id: "18c9fd5d-0000-4000-8000-000000000001", error: null }), NOT_YOURS: "" }));

const NOW = new Date("2026-12-28T09:00:00");
beforeEach(() => vi.useFakeTimers({ now: NOW, toFake: ["Date"] }));
afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

const grid = (n: number) => String(Math.round(n * 1000) * 1_000_000);
const at = (h: number, m = 0) => new Date(2026, 11, 28, h, m).toISOString();
/** "14:05" as this machine writes it. */
const hour = (iso: string) => new Date(iso).toLocaleTimeString(undefined, { hour: "2-digit", minute: "2-digit" });

/** A phone that was not open today. */
const fresh: PhoneCost = {
  price_per_minute: grid(0.5),
  low_price_per_minute: grid(0.01),
  first_minutes: 20,
  first_minutes_left: 20,
  minutes: 20 + 9_000,
  storage_per_day: "0",
  storage_gb: 0,
  gb_day: grid(0.1),
};
const begun = (left: number, ends = at(14, 5)): PhoneCost => ({ ...fresh, first_minutes_left: left, day_ends_at: ends });
const credit = (balance: number, available = balance) => ({
  balance: grid(balance),
  available: grid(available),
  frozen: false,
  prices_per_minute: { android: grid(0.5), ios: grid(0.5) },
});
const phone = (part: Partial<Phone> = {}): Phone => ({ id: "a".repeat(32), name: "Shop", app: "Shop", platform: "android", stays: true, state: "paused", ...part });

describe("what a minute costs", () => {
  it("before the first minute of a day: both prices", () => {
    expect(minutePrice(fresh)).toBe("0.5 GRID a minute for the first 20 minutes of a day, then 0.01 GRID a minute");
  });
  it("while some of the first minutes are left: how many, and until when the low price stays", () => {
    expect(minutePrice(begun(7))).toBe(`0.5 GRID a minute for 7 more minutes, then 0.01 GRID a minute until ${hour(at(14, 5))}`);
    expect(minutePrice(begun(1))).toContain("for 1 more minute, then");
  });
  it("after them: the low price, and when the next day begins", () => {
    const tomorrow = at(32, 5);
    expect(minutePrice(begun(0, tomorrow))).toBe(
      `0.01 GRID a minute until tomorrow at ${hour(tomorrow)}. Then its next day begins, with 20 minutes at 0.5 GRID`,
    );
  });
  it("on his own Mac: nothing", () => {
    expect(minutePrice({ ...fresh, free: true })).toBe("It runs on your own Mac, so its minutes cost nothing");
  });
  it("with one price only, as from an older service: that one", () => {
    expect(minutePrice({ ...fresh, low_price_per_minute: grid(0.5) })).toBe("0.5 GRID for each started minute");
  });
});

describe("before a phone is made", () => {
  const costs = { android: fresh, ios: fresh };
  it("says both prices, two examples, and what a paused phone costs", () => {
    expect(newPrice(costs, ["android", "ios"], true)).toBe(
      "While it is open, it costs 0.5 GRID a minute for the first 20 minutes of a day, then 0.01 GRID a minute. " +
        "One hour a day is 10.4 GRID, and never closed it is 24.2 GRID a day. " +
        "What is saved in it costs 0.1 GRID a day for each started GB, open or paused.",
    );
  });
  it("promises no cost for saved data where nothing is saved", () => {
    expect(newPrice(costs, ["android"], false)).toMatch(/Paused, it costs nothing\.$/);
  });
  it("says nothing when the service does not say it", () => {
    expect(newPrice(undefined, ["android"], true)).toBeUndefined();
    expect(newPrice({ android: fresh }, ["android", "ios"], true)).toBeUndefined();
  });
});

describe("how long the tokens last", () => {
  it.each([
    [13, "13 minutes"],
    [1, "1 minute"],
    [119, "119 minutes"],
    [120, "2 hours"],
    [47 * 60 + 59, "47 hours"],
    [48 * 60, "2 days without a pause"],
    [90 * 24 * 60, "at least 90 days without a pause"],
  ])("%d minutes are %s", (minutes, words) => expect(howLong(minutes)).toBe(words));

  it("is what the service counts with both prices, never the balance through one of them", () => {
    expect(enough(credit(100), "android", fresh)).toBe("You have 100 GRID for phones, enough for 6 days without a pause.");
    expect(lasts(credit(100), "android", fresh)).toMatchObject({ price: grid(0.5), minutes: 9_020n, none: false, little: false });
  });
  it("has the price of the next minute, so that a little is enough for a phone whose first minutes are over", () => {
    expect(lasts(credit(0.3), "android", { ...begun(0), minutes: 30 })).toMatchObject({ price: grid(0.01), none: false, little: false });
    expect(lasts(credit(0.3), "android", { ...fresh, minutes: 0 })).toMatchObject({ none: true, held: false, little: true });
    expect(lasts(credit(5, 0.2), "android", { ...fresh, minutes: 10 })).toMatchObject({ none: true, held: true });
  });
  it("needs no tokens on his own Mac", () => {
    expect(lasts(credit(0), "android", { ...fresh, free: true, minutes: 0 })).toMatchObject({ none: false, little: false });
  });
  it("is one sentence for all open phones, as the service has counted them together", () => {
    const two = [phone({ state: "running" }), phone({ id: "b".repeat(32), state: "running" })];
    const sum = { phones: 2, price_per_minute: grid(0.51), minutes: 45 };
    expect(together(two, credit(10), sum)).toEqual({
      text: "Two phones are open: together 0.51 GRID a minute now. You have 10 GRID for phones, enough for 45 minutes.",
      little: false,
    });
    expect(together(two, credit(10), { ...sum, minutes: 12 })?.little).toBe(true);
    // One of the two is on his own Mac, or both.
    expect(together(two, credit(10), { ...sum, phones: 1 })).toBeUndefined();
    expect(together(two, credit(10), null)).toBeUndefined();
  });
  it("and what was used comes from the service, not from the clock of this device", () => {
    const open = phone({ state: "running", opening: { number: 1, state: "running", app: "Shop", waited_seconds: 1, picture_at: at(1) } });
    expect(usedSoFar({ ...open, cost: { ...begun(0), used_minutes: 60, used: grid(10.4) } }, credit(50))).toEqual({ minutes: 60n, tokens: grid(10.4) });
    expect(usedSoFar({ ...open, cost: { ...begun(0), free: true, used_minutes: 60, used: "0" } }, credit(50))).toBeUndefined();
  });
});

describe("keeping what is saved", () => {
  const kept = { ...fresh, storage_per_day: grid(0.2), storage_gb: 2 };
  it("costs for each started GB and day", () => {
    expect(keepingCosts(phone({ cost: kept }))).toBe("Keeping what is saved in it costs 0.2 GRID a day for 2 GB, also while it is paused.");
  });
  const DAY = 86_400_000;
  const unpaid = (days: number) => phone({ cost: kept, storage_unpaid_since: new Date(Date.now() - days * DAY).toISOString() });
  const until = (days: number) => new Date(Date.now() + days * DAY).toLocaleDateString(undefined, { day: "numeric", month: "long" });
  it("says without tokens that nothing is deleted, and until when at least", () => {
    expect(keepingCosts(unpaid(1), credit(0.1))).toBe(
      `You have too few tokens to keep what is saved in it (0.2 GRID a day for 2 GB). Nothing is deleted: we keep it at least until ${until(29)}.`,
    );
  });
  it("names no day that is over", () => {
    expect(keepingCosts(unpaid(31), credit(0))).toBe(
      "You have too few tokens to keep what is saved in it (0.2 GRID a day for 2 GB). It is still there: buy tokens to keep it.",
    );
  });
  it("does not say that he has too few when they are held for a phone that is open", () => {
    expect(keepingCosts(unpaid(1), credit(5, 0.1))).toBe(
      `Your tokens are held for what is open now, and none is left to keep what is saved in it (0.2 GRID a day for 2 GB). Nothing is deleted: we keep it at least until ${until(29)}.`,
    );
  });
  it("does not complain in the minutes between a purchase and the next charge", () => {
    expect(keepingCosts(unpaid(1), credit(10))).toBe("Keeping what is saved in it costs 0.2 GRID a day for 2 GB, also while it is paused.");
  });
  it("is not spoken of where nothing is saved, or the phone is deleted, or an older service answers", () => {
    expect(keepingCosts(phone({ cost: fresh }))).toBeUndefined();
    expect(keepingCosts(phone({ cost: kept, state: "deleted" }))).toBeUndefined();
    expect(keepingCosts(phone())).toBeUndefined();
  });
});

describe("the page with all phones", () => {
  let answer: Partial<Phones>;
  // One function for all tests: the client keeps the first one it gets.
  const fetched = async (url: string) =>
    Response.json(url.includes("/apps") ? { apps: [], most_bytes: 1 } : { platforms: ["android"], limit: 10, credit: credit(100), ...answer });
  const show = async (all: Partial<Phones>) => {
    answer = all;
    vi.stubGlobal("fetch", fetched);
    render(<MyPhones />);
    return screen.findByRole("article");
  };
  it("says the price before a phone is opened, and what keeping it costs", async () => {
    const card = await show({ phones: [phone({ keeps_data: true, cost: { ...fresh, storage_per_day: grid(0.1), storage_gb: 1 } })], together: null });
    expect(card).toHaveTextContent(
      "0.5 GRID a minute for the first 20 minutes of a day, then 0.01 GRID a minute, counted from the moment your phone is there. You have 100 GRID for phones, enough for 6 days without a pause.",
    );
    expect(card).toHaveTextContent("Keeping what is saved in it costs 0.1 GRID a day for 1 GB, also while it is paused.");
    expect(screen.getByRole("button", { name: "Open" })).toHaveAccessibleDescription(/^0\.5 GRID a minute for the first 20 minutes/);
  });
  it("lets him open a phone on its low price with less than a first minute costs", async () => {
    const card = await show({ phones: [phone({ cost: { ...begun(0), minutes: 40 } })], credit: credit(0.4) });
    expect(card).toHaveTextContent("You have 0.4 GRID for phones, enough for 40 minutes.");
    expect(screen.getByRole("button", { name: "Open" })).toBeEnabled();
  });
  it("still says the one price of an older service", async () => {
    const card = await show({ phones: [phone()] });
    expect(card).toHaveTextContent("0.5 GRID for each started minute, counted from the moment your phone is there. You have 100 GRID for phones, enough for 200 minutes.");
  });
});

describe("the page with the tokens", () => {
  const now = (minutes: CustomerCredit["minutes"], open = 0) =>
    ({ balance: "0", available: "0", frozen: false, minutes, runs: Array.from({ length: open }, () => ({ phone: true })) }) as unknown as CustomerCredit;
  const [has, price] = [BigInt(grid(20)), BigInt(grid(0.5))];

  it("says it for a phone and for a build, which has the one price", () => {
    expect(enoughFor(has, price, now({ phone: 1_020 }))).toBe("Enough for 17 hours of a phone of “My phones”, or for 40 minutes of an iPhone build.");
    expect(enoughFor(has, price, now({ open: 1_900, phone: 1_020 }, 1))).toBe("Enough for 31 hours of your open phone, or for 40 minutes of an iPhone build.");
    expect(enoughFor(has, price, now({ open: 40, phone: 20 }, 2))).toBe("Enough for 40 minutes of your 2 open phones, or for 40 minutes of an iPhone build.");
  });
  it("says it as before while nobody knows better", () => {
    expect(enoughFor(has, price, null)).toMatch(/^Enough for 40 minutes of an iPhone in your browser or of an iPhone build\.$/);
    expect(enoughFor(has, 0n, null)).toBeNull();
  });

  const line = (id: number, part: Partial<BalanceLine>): BalanceLine => ({ id, at: at(3), kind: "storage", amount: `-${grid(0.1)}`, phone: true, gb: 1, ...part });
  const lines = (all: BalanceLine[]) => {
    render(<History workspace="w" topups={[]} lines={all} runs={undefined} changed={() => {}} />);
    return screen.getAllByTestId("line");
  };
  it("has one line for the kept data of one day", () => {
    const [one] = lines([line(1, { gb: 2, amount: `-${grid(0.2)}` })]);
    expect(one).toHaveTextContent("What is saved in a phone, kept for a day, 2 GB");
    expect(one).toHaveTextContent("−0.2 GRID");
  });
  it("puts days with nothing between them into one line, with their sum", () => {
    const day = (n: number) => new Date(2026, 11, n, 12).toISOString();
    const all = lines([
      line(6, { at: day(27) }),
      line(5, { at: day(27), amount: `-${grid(0.3)}`, gb: 3 }),
      line(4, { at: day(26) }),
      line(3, { at: day(25) }),
      line(2, { at: day(24), kind: "close", amount: `-${grid(10.4)}`, minutes: 60, gb: undefined }),
      line(1, { at: day(23) }),
    ]);
    expect(all).toHaveLength(3);
    expect(all[0]).toHaveTextContent("What is saved in your phones, kept for 3 days");
    expect(all[0]).toHaveTextContent("−0.6 GRID");
    expect(all[1]).toHaveTextContent("Phone in the browser, 60 minutes");
    expect(all[1]).toHaveTextContent("−10.4 GRID");
    expect(all[2]).toHaveTextContent("What is saved in a phone, kept for a day, 1 GB");
  });
});

it("our public pages have the same prices", () => {
  // A phone behind a link has the first price for all its minutes (build-gateway names no phone for it).
  expect(PRODUCTS.phones.price).toBe(`${minutePrice(fresh)}; when others open it by a link, always 0.5 GRID a minute`);
  expect(LINK_PRICE).toBe("0.5 GRID a minute");
  expect(PRODUCTS.iosBuild.price).toBe("0.5 GRID per started minute");
  expect(PHONE_EXAMPLES).toBe(
    "One hour a day is 10.4 GRID a day, and a phone that is never closed is 24.2 GRID a day; when others open it by a link, each hour is 30 GRID.",
  );
  expect(PHONE_IS_CHEAPER).toBe("After the first 20 minutes of its day, a phone of “My phones” costs only 0.01 GRID a minute.");
  expect(KEEPING_PRICE).toBe("0.1 GRID a day for each started GB");
  expect(KEPT_DAYS).toBe(30);
  expect(OWNER_PHONE).toBe(
    "0.425 GRID a minute for the first 20 minutes of its day, then 0.0085 GRID a minute; when others open it by a link, always 0.425 GRID a minute",
  );
});

it("the guide for customers has the same prices", () => {
  const guide = fs.readFileSync(path.resolve(__dirname, "../../../docs/how-to/show-an-app-in-the-browser.md"), "utf8").replace(/\s+/g, " ");
  expect(guide).toContain(`It costs ${minutePrice(fresh).replace(" a day,", " its day,")}.`);
  expect(guide).toContain(`What is saved in the phone costs ${KEEPING_PRICE}, open or paused.`);
  expect(guide).toContain("It costs 0.5 GRID for each minute that has begun, however long it is open: only a phone of \"My phones\" gets cheaper");
  expect(guide).not.toContain("paused phone costs nothing");
});
