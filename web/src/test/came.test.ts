import { describe, expect, it } from "vitest";

import { cameIn } from "@/lib/home/came";

const at = new Date("2026-12-27T10:00:00Z");
const line = (day: string, amount: string, kind = "earned") => ({ id: 1, at: `${day}T00:00:00Z`, kind, amount });

describe("what came in", () => {
  it("is the sum of a day and of a month of the books, whose days are those of UTC", () => {
    expect(cameIn([line("2026-12-27", "3"), line("2026-12-01", "4"), line("2026-11-30", "9"), line("2026-12-27", "50", "topup")], at)).toEqual({ today: 3n, month: 7n });
  });
  it("is nothing where nothing came, and never a 0", () => {
    expect(cameIn([], at)).toEqual({ today: undefined, month: undefined });
    expect(cameIn([line("2026-11-30", "9")], at)).toEqual({ today: undefined, month: undefined });
  });
  it("has no month while older lines of it can be missing", () => {
    const full = Array.from({ length: 50 }, () => line("2026-12-20", "1"));
    expect(cameIn(full, at).month).toBeUndefined();
    expect(cameIn([...full, line("2026-11-30", "1")], at).month).toBe(50n);
  });
});
