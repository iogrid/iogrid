/** How the service does: what worked and how long it took, for the last 24 hours and the last 7 days. */
import "@testing-library/jest-dom/vitest";

import { cleanup, render, screen, within } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";

import { Service } from "@/components/network/service";

let answers: Record<string, unknown>;

beforeEach(() => {
  answers = {
    "/network/health": {
      spans: [
        { hours: 24, connected: 199, failed: 1, unknown: 0, timed: 3, half_ms: 1_400, nine_ms: 64_000, turned_away: { no_peer: 2 }, turned_since: "2026-12-30" },
        { hours: 168, connected: 1_500, failed: 300, unknown: 200, timed: 0, turned_away: { no_peer: 9, share_used: 4 }, turned_since: "2026-12-24" },
      ],
    },
    "/work/health": {
      spans: [
        { hours: 24, kinds: [] },
        {
          hours: 168,
          kinds: [{ kind: "ios_build", ordered: 10, succeeded: 6, failed_theirs: 1, failed_ours: 1, failed_unknown: 1, cancelled: 1, open: 0, wait_half_s: 12.4, wait_nine_s: 90, run_half_s: 340, run_nine_s: 4_000 }],
        },
      ],
    },
  };
  vi.stubGlobal("fetch", vi.fn(async (url: string) => {
    const answer = answers[url.replace(/^.*\/api\/v1\/admin/, "")];
    return answer ? Response.json(answer) : Response.json({ message: "nobody answers" }, { status: 503 });
  }));
});
afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

const lines = async (table: string) =>
  Object.fromEntries(within(await screen.findByRole("region", { name: table })).getAllByRole("row").map((r) => [r.children[0]!.textContent, [...r.children].slice(1).map((c) => c.textContent)]));

it("says how many connections came to stand, and how long that took", async () => {
  render(<Service />);
  expect(await lines("VPN")).toEqual({
    "VPN": ["24 hours", "7 days"],
    "Phones that got a computer": ["200", "2,000"],
    // One that did not connect: not everybody did.
    "Connected": ["199 (99 %)", "1,500 (75 %)"],
    "Did not connect": ["1 (1 %)", "300 (15 %)"],
    "The computer said nothing about it": ["0 (0 %)", "200 (10 %)"],
    "Half were connected within": ["1 s", "not known"],
    "Nine of ten were connected within": ["1 min", "not known"],
    "Connections whose time is known": ["3", "0"],
    "Turned away: no computer was there": ["2", "9"],
    "Turned away: the free share of the month was used up": ["0", "4"],
    "Turned away: a fault of ours": ["0", "0"],
  });
  expect(screen.getByText(/from the begin of 30 Dec and of 24 Dec on/)).toBeInTheDocument();
});

it("says whose fault it was when a build failed, and how long customers waited", async () => {
  render(<Service />);
  expect(await lines("iPhone builds")).toEqual({
    "iPhone builds": ["24 hours", "7 days"],
    "Ordered": ["0", "10"],
    "Went well": ["0", "6 (60 %)"],
    "Failed at the customer's own command, source or time limit": ["0", "1 (10 %)"],
    "Failed at a computer or at ioGrid": ["0", "1 (10 %)"],
    "Failed, and nobody said why": ["0", "1 (10 %)"],
    "Cancelled": ["0", "1 (10 %)"],
    "Waits or runs now": ["0", "0"],
    "Half waited for a computer no longer than": ["not known", "12 s"],
    "Nine of ten waited no longer than": ["not known", "1 min"],
    "Half of those that went well ran no longer than": ["not known", "5 min"],
    "Nine of ten of them ran no longer than": ["not known", "1 h 6 min"],
  });
  expect(screen.queryByRole("region", { name: "Android builds" })).toBeNull();
});

it("shows the one half when the other does not come, and says when nothing was ordered", async () => {
  delete answers["/network/health"];
  answers["/work/health"] = { spans: [{ hours: 24, kinds: [] }, { hours: 168, kinds: [] }] };
  render(<Service />);
  expect(await screen.findByText(/The connections could not be loaded/)).toBeInTheDocument();
  expect(await screen.findByText("Nobody ordered a build in this time.")).toBeInTheDocument();
});
