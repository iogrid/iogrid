import { describe, expect, it } from "vitest";
import { inUse, notBooked, runningNow } from "@/lib/running";
import type { EarningBuild, RunningNow } from "@/lib/types";

const GRID = 1_000_000_000;
/** One that runs for so many minutes, at 0.5 GRID each. */
const run = (id: string, minutes: number, more: Partial<RunningNow> = {}): RunningNow => ({
  build_id: id, provider_id: "m1", phone: true, minutes, charged: String(minutes * 0.5 * GRID), own: false, ...more,
});
const own = (id: string, minutes: number) => run(id, minutes, { own: true, charged: "0" });
const booked = (id: string, minutes: number) => ({ build_id: id, amount: String(minutes * 0.425 * GRID) }) as EarningBuild;

describe("what runs now", () => {
  it("is said on the card of the machine", () => {
    expect(inUse([])).toBeUndefined();
    expect(inUse([run("a", 1)])).toBe("In use now: a phone in the browser, for 1 minute.");
    expect(inUse([run("a", 3), run("b", 12, { phone: false })])).toBe(
      "In use now: a phone in the browser, for 3 minutes and a build, for 12 minutes.",
    );
    expect(inUse([own("a", 3)])).toBe("In use now: your own phone in the browser, for 3 minutes, earns nothing.");
    expect(inUse([run("a", 0)])).toBe("In use now: a phone in the browser, which is just starting.");
  });

  it("is one line with what it has earned so far, and when that is booked", () => {
    expect(runningNow([], 85)).toBeUndefined();
    expect(runningNow([run("a", 1)], 85)).toBe("Running now: 1 minute, 0.425 GRID so far. It is booked every few minutes.");
    expect(runningNow([run("a", 3)], 85)).toBe("Running now: 3 minutes, 1.275 GRID so far. It is booked every few minutes.");
    expect(runningNow([run("a", 3)])).toBe("Running now: 3 minutes. It is booked every few minutes.");
    expect(runningNow([run("a", 3, { phone: false })], 85)).toBe("Running now: 3 minutes, 1.275 GRID so far. It is booked when it ends.");
    expect(runningNow([run("a", 3), run("b", 2)], 85)).toBe(
      "Running now: 2 orders, 5 minutes together, 2.125 GRID so far. They are booked every few minutes.",
    );
    expect(runningNow([run("a", 3), run("b", 2, { phone: false }), own("c", 9)], 85)).toBe(
      "Running now: 2 orders, 5 minutes together, 2.125 GRID so far. A phone is booked every few minutes, a build when it ends. What you order yourself is not counted.",
    );
    expect(runningNow([own("a", 9)], 85)).toBe("Running now: 9 minutes. What you order yourself earns nothing on your own Mac.");
  });

  it("counts of each order only what the ledger does not have", () => {
    const left = (running: RunningNow[], builds: EarningBuild[]) => notBooked(running, 85, builds) / GRID;
    expect(left([run("a", 5)], [])).toBe(2.125);
    expect(left([run("a", 6)], [booked("a", 5), booked("b", 40)])).toBeCloseTo(0.425);
    // The ledger was asked later, and has a minute more.
    expect(left([run("a", 6)], [booked("a", 7)])).toBe(0);
    expect(left([run("a", 6), run("c", 2), own("d", 30)], [booked("a", 5)])).toBeCloseTo(1.275);
  });
});
