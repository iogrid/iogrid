import { describe, expect, it } from "vitest";

import { addedThisMonth } from "@/lib/home/came";
import { brief } from "@/lib/home/macs";

const at = new Date("2026-12-27T10:00:00Z");
const line = (day: string, amount: string, kind = "earned") => ({ id: 1, at: `${day}T00:00:00Z`, kind, amount });

describe("what a computer says on Home", () => {
  it.each([
    ["You paused it. It takes no work until you say so.", "You paused it. It takes no work until you say so."],
    ["Phones and app builds need 16 GB of memory, and this Mac has 8. Its turn comes with the VPN, by sharing a little of your internet. That is not open yet.", "Phones and app builds need 16 GB of memory, and this Mac has 8."],
    // How it goes on, and that nothing is lost, is never cut away.
    ["It was paused at the computer itself. It goes on only there: “iogridd resume” in its Terminal.", "It was paused at the computer itself. It goes on only there: “iogridd resume” in its Terminal."],
    ["No sign since 24 December, 09:12. It sleeps, is off, or has no internet. What it earned is safe.", "No sign since 24 December, 09:12. It sleeps, is off, or has no internet. What it earned is safe."],
    ["You paused it on 24 December, 09:12, and it was paused at the Mac itself too: that one ends only there, with “iogridd resume” in its Terminal.", "You paused it on 24 December, 09:12, and it was paused at the Mac itself too: that one ends only there, with “iogridd resume” in its Terminal."],
    ["It takes no work until it has version 0.1.9.", "It takes no work until it has version 0.1.9."],
    ["It says: no end", "It says: no end"],
    ["", ""],
  ])("%s", (text, says) => expect(brief(text)).toBe(says));
});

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
