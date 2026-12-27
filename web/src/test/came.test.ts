import { describe, expect, it } from "vitest";

import { addedThisMonth } from "@/lib/home/came";

const at = new Date("2026-12-27T10:00:00Z");
const line = (day: string, amount: string, kind = "earned") => ({ id: 1, at: `${day}T00:00:00Z`, kind, amount });

describe("what a month has added", () => {
  it("is the sum of its days in the books, whose days are those of UTC", () => {
    expect(addedThisMonth([line("2026-12-27", "3"), line("2026-12-01", "4"), line("2026-11-30", "9"), line("2026-12-27", "50", "topup")], at)).toBe(7n);
  });
  it("is nothing where nothing came, and never a 0", () => {
    expect(addedThisMonth([], at)).toBeUndefined();
    expect(addedThisMonth([line("2026-11-30", "9")], at)).toBeUndefined();
  });
  it("is not said while older lines of it can be missing", () => {
    const full = Array.from({ length: 50 }, () => line("2026-12-20", "1"));
    expect(addedThisMonth(full, at)).toBeUndefined();
    expect(addedThisMonth([...full, line("2026-11-30", "1")], at)).toBe(50n);
  });
});
