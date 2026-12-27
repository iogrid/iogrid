import { describe, expect, it } from "vitest";
import { runningNow } from "@/lib/running";
import type { RunningNow } from "@/lib/types";

const GRID = 1_000_000_000;
/** One that runs for so many minutes, at 0.5 GRID each. */
const run = (id: string, minutes: number, more: Partial<RunningNow> = {}): RunningNow => ({
  build_id: id, provider_id: "m1", phone: true, minutes, charged: String(minutes * 0.5 * GRID), own: false, ...more,
});
const own = (id: string, minutes: number) => run(id, minutes, { own: true, charged: "0" });

describe("what runs now", () => {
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
      "Running now: 2 orders, 5 minutes together, 2.125 GRID so far. A build is booked when it ends, everything else every few minutes. What you order yourself is not counted.",
    );
    expect(runningNow([own("a", 9)], 85)).toBe("Running now: 9 minutes. What you order yourself earns nothing on your own computer.");
  });
});
