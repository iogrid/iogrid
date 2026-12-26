import { expect, it } from "vitest";

import { table } from "@/components/balance/file";
import { history, months } from "@/components/balance/lines";
import type { TopUp } from "@/components/balance/shop";
import type { BalanceLine } from "@/lib/types";

const at = (day: number, hour = 12) => new Date(2025, 11, day, hour, 5).toISOString();

it("a month as a file has every line of it, exact, with what was paid, and no name in it is reckoned with", () => {
  const lines = [
    { id: 5, at: at(5), kind: "earned", amount: "123456789", builds: 2 },
    { id: 4, at: at(4), kind: "close", amount: "-1500000000", minutes: 3, phone: true },
    { id: 3, at: at(3, 9), kind: "topup", amount: "50000000000", topup: "t-1" },
    { id: 2, at: at(2), kind: "storage", amount: "-100000000", gb: 1 },
  ] as BalanceLine[];
  const topups = [{ id: "t-1", price: 400, currency: "usd", added: "50000000000", taken_back: "0", state: "added", created_at: at(3, 9) }] as TopUp[];
  const [month] = months(
    history({ lines, has: 48_523_456_789n, topups, names: { mac: '=Sam"s, Mac', receipt: String }, network: "devnet" }),
    lines,
  );
  // What runs now is not booked.
  month.lines.unshift({ id: "run-1", kind: "run", at: at(6), amount: -1n, then: null, title: "A phone", when: "Now" });
  expect(table(month).split("\r\n")).toEqual([
    "Day,Time,What,About,GRID,GRID afterwards,Paid,Currency,Order",
    `2025-12-05,,"'=Sam""s, Mac",Worked for 2 apps.,0.123456789,48.523456789,,,`,
    "2025-12-04,12:05,A phone,Open for 3 minutes.,-1.5,48.4,,,",
    '2025-12-03,09:05,Bought,"4.00 dollars, paid with Ping.",50,49.9,4.00,USD,t-1',
    '2025-12-02,,A phone,"Kept for a day, 1 GB.",-0.1,-0.1,,,',
    "",
  ]);
});
