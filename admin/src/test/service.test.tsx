/** How the service does: what worked and how long it took, for the last 24 hours and the last 7 days. */
import "@testing-library/jest-dom/vitest";

import { cleanup, render, screen, within } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";

import { Service } from "@/components/network/service";

let answers: Record<string, unknown>;
const did = (kind: string, more: object) => ({ kind, asked: 0, answered: 0, none: 0, busy: 0, broken: 0, late: 0, left: 0, misses: [], ...more });

beforeEach(() => {
  answers = {
    "/network/health": {
      goals: [{ kind: "connection", answered_percent: 95, whole_ms: 5_000 }],
      spans: [
        { did: [did("connection", { asked: 203, answered: 199, none: 2, broken: 1, left: 1, whole_half_ms: 1_400, whole_nine_ms: 64_000, misses: ["whole"] })], hours: 24, connected: 199, failed: 1, unknown: 0, timed: 3, half_ms: 1_400, nine_ms: 64_000, turned_away: { no_peer: 2 }, turned_since: "2026-12-30" },
        { did: [did("connection", { asked: 2_009, answered: 1_400, none: 9, broken: 500, late: 100, misses: ["answered"] })], hours: 168, connected: 1_500, failed: 300, unknown: 200, timed: 0, turned_away: { no_peer: 9, share_used: 4 }, turned_since: "2026-12-24" },
      ],
    },
    "/work/health": {
      goals: [{ kind: "ios_build", answered_percent: 95, first_ms: 600_000 }, { kind: "android_build", answered_percent: 95, first_ms: 600_000 }],
      spans: [
        { hours: 24, kinds: [], did: [] },
        {
          hours: 168,
          did: [did("ios_build", { asked: 9, answered: 6, broken: 2, left: 1, first_half_ms: 12_400, first_nine_ms: 90_000, misses: ["answered"] })],
          kinds: [{ kind: "ios_build", ordered: 10, succeeded: 6, failed_theirs: 1, failed_ours: 1, failed_unknown: 1, cancelled: 1, open: 0, wait_half_s: 12.4, wait_nine_s: 90, run_half_s: 340, run_nine_s: 4_000 }],
        },
      ],
    },
    "/ai/health": {
      goals: [
        { kind: "chat", answered_percent: 95, first_ms: 5_000, whole_ms: 60_000 },
        { kind: "transcription", answered_percent: 95, whole_ms: 20_000 },
        { kind: "speech", answered_percent: 95, first_ms: 3_000, whole_ms: 30_000 },
      ],
      spans: [
        { begin: "2026-12-30T10:00:00Z", hours: 24, kinds: [did("chat", { asked: 11, answered: 8, none: 1, broken: 1, left: 1, first_half_ms: 500, first_nine_ms: 10_000, whole_half_ms: 5_000, whole_nine_ms: 60_000, misses: ["answered", "first"] })] },
        { begin: "2026-12-24T10:00:00Z", hours: 168, kinds: [did("chat", { asked: 1_000, answered: 949, broken: 51, whole_half_ms: 5_000, whole_nine_ms: 10_000, misses: ["answered"] }), did("transcription", { asked: 4, answered: 4, whole_half_ms: 2_000, whole_nine_ms: 3_000 })] },
      ],
      hours: [{ begin: "2026-12-31T08:00:00Z", hours: 1, kinds: [did("chat", { asked: 1, left: 1 })] }],
      days: [
        { begin: "2026-12-30T00:00:00Z", hours: 24, kinds: [did("chat", { asked: 9, answered: 9, first_nine_ms: 500, whole_nine_ms: 60_000 })] },
        { begin: "2026-12-31T00:00:00Z", hours: 24, kinds: [did("chat", { asked: 2, answered: 1, busy: 1, whole_nine_ms: 3_000 }), did("transcription", { asked: 4, answered: 4, whole_nine_ms: 3_000 })] },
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
    "Turned away: no computer of the kind that was asked for was there": ["0", "0"],
    "Turned away: the free share of the month was used up": ["0", "4"],
    "Turned away: the balance of somebody signed in was empty": ["0", "0"],
    "Turned away: we have stopped the account": ["0", "0"],
    "Turned away: too many new numbers came from the same network at once": ["0", "0"],
    "Turned away: we have stopped new free numbers from the network": ["0", "0"],
    "Turned away: a fault of ours": ["0", "0"],
  });
  expect(screen.getByText(/from the begin of 30 Dec and of 24 Dec on/)).toBeInTheDocument();
});

it("sets the connections and the builds against their goal", async () => {
  render(<Service />);
  expect(await lines("The VPN against its goal")).toEqual({
    "The VPN against its goal": ["24 hours", "7 days", "Goal"],
    "Phones that asked for a connection": ["203", "2,009", ""],
    "Were connected": ["199 (98 %)", "1,400 (69 %) too few", "95 %"],
    "Turned away, no computer was there": ["2 (1 %)", "9 (0 %)", ""],
    "Their computer did not answer them, or a fault of ours": ["1 (0 %)", "500 (25 %)", ""],
    "Were connected only after half a minute": ["0 (0 %)", "100 (5 %)", ""],
    "Went away at once": ["1", "0", ""],
    "Half were connected within": ["1 s", "not known", ""],
    "Nine of ten were connected within": ["1 min too slow", "not known", "5 s"],
  });
  expect(await lines("iPhone builds against their goal")).toEqual({
    "iPhone builds against their goal": ["24 hours", "7 days", "Goal"],
    "Ordered, and ended or late": ["0", "9", ""],
    "Went well": ["0", "6 (75 %) too few", "95 %"],
    "Failed at a computer or at ioGrid, or nobody said why": ["0", "2 (25 %)", ""],
    "Wait longer for a computer than the goal": ["0", "0 (0 %)", ""],
    "Cancelled by the customer": ["0", "1", ""],
    "Half began within": ["not known", "12 s", ""],
    "Nine of ten began within": ["not known", "1 min", "10 min"],
  });
  // Nobody ordered one.
  expect(screen.queryByRole("region", { name: /^Android builds/ })).toBeNull();
});

it("shows what an older service says, without a goal", async () => {
  answers["/network/health"] = { spans: [{ hours: 24, connected: 1, failed: 0, unknown: 0, timed: 0, turned_away: {}, turned_since: "2026-12-30" }] };
  render(<Service />);
  expect((await lines("VPN"))["Connected"]).toEqual(["1 (100 %)"]);
  expect(screen.queryByRole("region", { name: "The VPN against its goal" })).toBeNull();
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

it("sets the answers of the AI against their goal", async () => {
  render(<Service />);
  expect(await lines("Answers to questions")).toEqual({
    "Answers to questions": ["24 hours", "7 days", "Goal"],
    "Asked": ["11", "1,000", ""],
    // Who went away before the end is no failure. 94.9 % is not 95 %.
    "Answered": ["8 (80 %) too few", "949 (94 %) too few", "95 %"],
    "Refused, no computer was there": ["1 (10 %)", "0 (0 %)", ""],
    "Refused, all computers were at work": ["0 (0 %)", "0 (0 %)", ""],
    "Broke off at a computer or at ioGrid": ["1 (10 %)", "51 (5 %)", ""],
    "Took too long and was stopped": ["0 (0 %)", "0 (0 %)", ""],
    "The customer went away before the end": ["1", "0", ""],
    "Half began within (first word)": ["1 s", "not known", ""],
    "Nine of ten began within": ["10 s too slow", "not known", "5 s"],
    "Half were whole within": ["5 s", "5 s", ""],
    "Nine of ten were whole within": ["1 min", "10 s", "1 min"],
  });
  const heard = await lines("Speech to text");
  expect(heard["Asked"]).toEqual(["0", "4", ""]);
  expect(Object.keys(heard).filter((name) => /began/.test(name))).toEqual([]);
  // Nobody has asked for it, so there is nothing to say.
  expect(screen.queryByRole("region", { name: "Text to speech" })).toBeNull();
});

it("shows the AI by hour and by day, the newest on top", async () => {
  render(<Service />);
  const days = within(await screen.findByRole("region", { name: "The answers of the AI by day" })).getAllByRole("row").map((r) => [...r.children].map((c) => c.textContent));
  expect(days.slice(1)).toEqual([
    ["31 Dec", "Answers to questions", "2", "1 (50 %)", "", "3 s"],
    ["31 Dec", "Speech to text", "4", "4 (100 %)", "", "3 s"],
    ["30 Dec", "Answers to questions", "9", "9 (100 %)", "1 s", "1 min"],
  ]);
  expect(within(screen.getByRole("region", { name: "The answers of the AI by hour" })).getAllByRole("row")).toHaveLength(2);
});

it("says that nobody asked the AI, or that it could not be looked at", async () => {
  answers["/ai/health"] = { goals: [{ kind: "chat", answered_percent: 95, whole_ms: 60_000 }], spans: [{ hours: 24, kinds: [] }], hours: [], days: [] };
  render(<Service />);
  expect(await screen.findByText("Nobody asked the AI in the last 30 days.")).toBeInTheDocument();
  cleanup();
  delete answers["/ai/health"];
  render(<Service />);
  expect(await screen.findByText(/The answers of the AI could not be loaded/)).toBeInTheDocument();
});
