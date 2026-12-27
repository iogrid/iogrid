import { expect, it } from "vitest";

import { table } from "@/components/balance/file";
import { FULL, history, minutesOf, months, running } from "@/components/balance/lines";
import type { TopUp } from "@/components/balance/shop";
import type { BalanceLine, CustomerCredit } from "@/lib/types";

const at = (day: number, hour = 12) => new Date(2025, 11, day, hour, 5).toISOString();

it("a month as a file has every line of it, exact, with what was paid, and no name in it is reckoned with", () => {
  const lines = [
    { id: 5, at: at(5), kind: "earned", amount: "123456789", builds: 2 },
    { id: 4, at: at(4), kind: "close", amount: "-1500000000", minutes: 3, phone: true },
    { id: 3, at: at(3, 9), kind: "topup", amount: "50000000000", topup: "t-1" },
    { id: 2, at: at(2), kind: "storage", amount: "-100000000", gb: 1 },
  ] as BalanceLine[];
  const topups = [{ id: "t-1", amount: "50000000000", price: 400, currency: "usd", added: "50000000000", taken_back: "0", state: "added", created_at: at(3, 9) }] as TopUp[];
  const [month] = months(
    history({ lines, has: 48_523_456_789n, topups, names: { mac: '=Sam"s, Mac', receipt: String }, network: "devnet" }),
    lines,
  );
  // What is open now is in the page's sums, so it is here too.
  month.lines.unshift({ id: "run-1", kind: "run", at: at(6), amount: -1n, then: null, title: "A phone", when: "Now" });
  expect(table(month).split("\r\n")).toEqual([
    "Day,Time,What,About,GRID,GRID afterwards,Paid,Currency,Order",
    '2025-12-06,12:05,A phone,"It goes on, so this is not all of it yet.",-0.000000001,,,,',
    `2025-12-05,,"'=Sam""s, Mac",Worked for 2 apps.,0.123456789,48.523456789,,,`,
    "2025-12-04,12:05,A phone,Open for 3 minutes.,-1.5,48.4,,,",
    '2025-12-03,09:05,Bought,"4.00 dollars, paid with Ping.",50,49.9,4.00,USD,t-1',
    '2025-12-02,,A phone,"Kept for a day, 1 GB.",-0.1,-0.1,,,',
    "",
  ]);
});

it("a purchase from before the oldest line has the price of all its payments, or none where that is not known", () => {
  const top = (added: string, more: object = {}) =>
    ({ id: "t-1", amount: "50000000000", price: 400, currency: "usd", added, taken_back: "0", state: "added", created_at: at(3, 9), ...more }) as TopUp;
  const of = (t: TopUp, ...amounts: string[]) => {
    const lines = amounts.map((amount, id) => ({ id, at: at(3, 9), kind: "topup", amount, topup: t.id })) as BalanceLine[];
    const [month] = months(history({ lines, has: 0n, topups: [t], names: { mac: "", receipt: String }, network: "devnet" }), lines);
    return table(month).split("\r\n")[1];
  };
  expect(of(top("50000000000"))).toMatch(/,Bought,"4\.00 dollars, paid with Ping\.",50,,4\.00,USD,t-1$/);
  expect(of(top("100000000000", { twice: true }))).toMatch(/,Bought,"8\.00 dollars, paid with Ping\.",100,,8\.00,USD,t-1$/);
  expect(of(top("80000000000", { twice: true }))).toMatch(/,Bought,"Paid with Ping, more than once\.",80,,,,t-1$/);
  // The amount is what is left, and the price was for all of it.
  expect(of(top("50000000000", { twice: true, taken_back: "50000000000" }))).toMatch(/,Bought,"Paid with Ping, more than once\.",50,,,,t-1$/);
  expect(of(top("30000000000", { taken_back: "20000000000" }))).toMatch(/,Bought,Paid with Ping\.,30,,,,t-1$/);
  // One of us can book another amount by hand. What was paid for it is not known here.
  expect(of(top("30000000000"))).toMatch(/,Bought,Paid with Ping\.,30,,,,t-1$/);
  expect(of(top("30000000000"), "30000000000")).toMatch(/,Bought,Paid with Ping\.,30,0,,,t-1$/);
  expect(of(top("50000000000"), "50000000000")).toMatch(/,Bought,"4\.00 dollars, paid with Ping\.",50,0,4\.00,USD,t-1$/);
});

it("a line says 'paid late' only where the order has one payment: of two it is not known which one was late", () => {
  const order = { id: "t-1", amount: "50000000000", price: 400, currency: "usd", taken_back: "0", state: "added", created_at: at(3, 9), late: true };
  const says = (n: number) => {
    const lines = Array.from({ length: n }, (_, i) => ({ id: n - i, at: at(3, 9), kind: "topup", amount: order.amount, topup: "t-1" })) as BalanceLine[];
    const topups = [{ ...order, added: String(BigInt(order.amount) * BigInt(n)), twice: n > 1 }] as TopUp[];
    return history({ lines, has: 0n, topups, names: { mac: "", receipt: String }, network: "devnet" }).map((l) => l.more);
  };
  expect(says(1)).toEqual(["4.00 dollars, paid late with Ping."]);
  expect(says(2)).toEqual(["4.00 dollars, paid with Ping.", "4.00 dollars, paid with Ping."]);
});

it.each([[0n], [15n]])("the lines of a file come to what the page says of the month, also with %s GRID used by a phone that is open", (used) => {
  const GRID = 1_000_000_000n;
  const minutesAgo = (n: number) => new Date(Date.now() - n * 60_000).toISOString();
  const lines = [
    { id: 2, at: minutesAgo(31), kind: "close", amount: String(-10n * GRID), minutes: 20, phone: true },
    { id: 1, at: minutesAgo(32), kind: "topup", amount: String(100n * GRID), topup: "t-1" },
  ] as BalanceLine[];
  const now = {
    balance: String((90n - used) * GRID),
    available: String(60n * GRID),
    reserved: String(30n * GRID),
    used: String(used * GRID),
    frozen: false,
    runs: used ? [{ build_id: "b", phone: true, minutes: 30, since: minutesAgo(30), amount: String(used * GRID) }] : [],
  } as unknown as CustomerCredit;
  const names = { mac: "", receipt: String };
  const all = [...running(now, (90n - used) * GRID, 90n * GRID), ...history({ lines, has: 90n * GRID, topups: [], names, network: "devnet" })];
  const shown = months(all, lines);
  // On the first of a month the lines may stand in two of them.
  for (const month of shown) {
    const column = table(month).split("\r\n").slice(1, -1).map((row) => /,(-?\d+(?:\.\d+)?),(?:-?[\d.]*),[^,]*,[^,]*,[^,]*$/.exec(row)![1]!);
    const nano = column.map((n) => {
      const [whole, part = ""] = n.replace("-", "").split(".");
      return (n.startsWith("-") ? -1n : 1n) * BigInt(whole + part.padEnd(9, "0"));
    });
    expect(nano.reduce((a, b) => a + b, 0n)).toBe(month.sums!.came - month.sums!.went);
  }
  expect(shown.some((month) => table(month).includes("It goes on, so this is not all of it yet."))).toBe(used > 0n);
});

it("a month says for how long phones were open and apps were built, and says nothing where not every line of it is there", () => {
  const close = (id: number, on: string, minutes: number, phone: boolean) => ({ id, at: on, kind: "close", amount: String(-minutes), minutes, phone });
  const november = new Date(2025, 10, 20, 12).toISOString();
  const of = (lines: object[]) =>
    months(
      history({ lines: lines as BalanceLine[], has: 0n, topups: [], names: { mac: "", receipt: String }, network: "devnet" }),
      lines as BalanceLine[],
    ).map((m) => m.minutes);
  const all = [close(4, at(5), 20, true), close(3, at(4), 14, true), close(2, at(3), 12, false), close(1, november, 7, false)];
  expect(of(all)).toEqual([{ phones: 34, apps: 12 }, { phones: 0, apps: 7 }]);
  // The server gives so many lines of a kind at once; what is older is not all there yet.
  const full = Array.from({ length: FULL }, (_, i) => close(100 - i, at(5), 1, true));
  expect(of(full)).toEqual([undefined]);
  expect(of([...full.slice(1), close(2, november, 7, false)])).toEqual([{ phones: FULL - 1, apps: 0 }, undefined]);
  expect(of([{ id: 1, at: at(1), kind: "topup", amount: "5", topup: "t" }])).toEqual([undefined]);

  expect(minutesOf({ minutes: { phones: 34, apps: 12 } })).toBe("Phones were open for 34 minutes, and apps were built for 12 minutes.");
  expect(minutesOf({ minutes: { phones: 1, apps: 0 } })).toBe("Phones were open for one minute.");
  expect(minutesOf({ minutes: { phones: 0, apps: 7 } })).toBe("Apps were built for 7 minutes.");
  expect(minutesOf({ minutes: { phones: 0, apps: 0, programs: 90 } })).toBe("Programs ran for 90 minutes.");
  expect(minutesOf({ minutes: { phones: 34, apps: 12, programs: 1 } })).toBe(
    "Phones were open for 34 minutes, apps were built for 12 minutes, and programs ran for one minute.",
  );
});

it("a program and an AI model are called by their names, and what they have used so far is one line that adds up", () => {
  const lines = [
    { id: 6, at: at(6), kind: "earned", amount: "900", builds: 1, programs: 2, ai: true },
    { id: 5, at: at(5), kind: "refund", amount: "20", program: true },
    { id: 4, at: at(4), kind: "close", amount: "-30", program: true, minutes: 15 },
    { id: 3, at: at(3), kind: "close", amount: "-70", ai: true },
    { id: 2, at: at(2), kind: "close", amount: "-10", minutes: 2 },
    { id: 1, at: at(1), kind: "grant", amount: "1000" },
  ] as BalanceLine[];
  const books = history({ lines, has: 1810n, topups: [], names: { receipt: String }, network: "devnet" });
  expect(books.map((l) => [l.title, l.more])).toEqual([
    ["Your computer", "Worked for one app, 2 programs and AI models."],
    ["A program", "Given back to you."],
    ["A program", "Ran for 15 minutes."],
    ["AI models", "What they answered."],
    ["An app", "Built for 2 minutes."],
    ["A present", "From ioGrid."],
  ]);
  expect(months(books, lines)[0]!.minutes).toEqual({ phones: 0, apps: 2, programs: 15 });
  const phone = { build_id: "b", phone: true, minutes: 3, since: at(6), amount: "300" };
  const now = { balance: "1390", available: "1000", reserved: "810", used: "420", programs_used: "120", frozen: false, runs: [phone] } as CustomerCredit;
  expect(running(now, 1390n, 1810n).map((l) => [l.title, l.amount, l.then])).toEqual([
    ["A phone", -300n, 1390n],
    ["Programs and AI models", -120n, 1690n],
  ]);
  expect(running({ ...now, runs: undefined, used: "120" }, 1690n, 1810n).map((l) => [l.id, l.then])).toEqual([["run-programs", 1690n]]);
});
