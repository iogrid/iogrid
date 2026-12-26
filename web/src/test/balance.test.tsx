/** The tokens of a workspace on /balance. */
import { act, cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import "@testing-library/jest-dom/vitest";
import { useEffect } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { Balance } from "@/app/customer/billing/balance";
import { History } from "@/app/customer/billing/history";
import * as api from "@/lib/api";
import { type ApiClient } from "@/lib/api";
import { formatChange, formatGrid, formatPrice } from "@/lib/grid";
import { useWallet, WalletProvider } from "@/lib/wallet";
import { withHome } from "./home-answer";

const WORKSPACE = "22222222-2222-4222-8222-222222222222";
vi.mock("@/lib/use-workspace", () => ({ useWorkspace: () => ({ id: WORKSPACE, error: null, all: [] }) }));
const BOOKS = `/api/v1/customer/billing/balance?workspace_id=${WORKSPACE}`;
const NOW = `/api/v1/customer/credit?workspace_id=${WORKSPACE}`;
const books = vi.fn();
const now = vi.fn();
const get = vi.fn(async (path: string) => (path === BOOKS ? books() : path === NOW ? now() : Promise.reject(new Error(path))));
const at = "2026-12-25T10:00:00Z";
const GRID = 1_000_000_000n;
const balance = (more: object = {}) => ({
  available: "49500000000",
  reserved: "0",
  frozen: false,
  price_per_minute: "500000000",
  low: false,
  lines: [{ id: 1, at, kind: "grant", amount: "50000000000" }],
  ...more,
});
/** 30 GRID are held, and so many minutes of them are used. */
const running = (available: bigint, used: number) => ({
  balance: String(available + 30n * GRID - (BigInt(used) * GRID) / 2n),
  available: String(available),
  reserved: String(30n * GRID),
  used: String((BigInt(used) * GRID) / 2n),
  frozen: false,
});
function Page({ sells, moved }: { sells: boolean; moved: string }) {
  const read = useWallet();
  const { setMoved } = read;
  useEffect(() => setMoved(moved), [setMoved, moved]);
  return (
    <>
      <Balance workspace={WORKSPACE} read={read} sells={sells} label="ioGrid balance 2222-2222" />
      <History workspace={WORKSPACE} topups={[]} lines={read.balance?.books.lines ?? []} runs={read.balance?.now?.runs} changed={() => {}} />
    </>
  );
}
const show = (sells = true, moved = "") => (
  <WalletProvider>
    <Page moved={moved} sells={sells} />
  </WalletProvider>
);
const passes = (ms: number) => act(() => vi.advanceTimersByTimeAsync(ms));

beforeEach(() => {
  vi.spyOn(api, "browserApi").mockReturnValue({ get: withHome(get) } as unknown as ApiClient);
  now.mockRejectedValue(new Error("503"));
});
afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.restoreAllMocks();
  get.mockClear();
  books.mockReset();
  now.mockReset();
});

describe("the balance", () => {
  it("shows the tokens, and what came in and went out in plain words", async () => {
    books.mockResolvedValue(
      balance({
        lines: [
          { id: 8, at, kind: "close", amount: "-1500000000", minutes: 3, phone: true },
          { id: 7, at, kind: "refund", amount: "500000000", phone: true },
          { id: 6, at, kind: "close", amount: "-500000000", minutes: 1 },
          { id: 5, at, kind: "close", amount: "-10000000000", minutes: 20 },
          { id: 4, at, kind: "refund", amount: "2000000000" },
          { id: 3, at, kind: "takeback", amount: "-1000000000" },
          { id: 2, at, kind: "topup", amount: "10000000000", test: true },
          { id: 1, at, kind: "topup", amount: "49000000000" },
          { id: 0, at, kind: "grant", amount: "1000000000" },
        ],
      }),
    );
    render(show());
    expect(await screen.findByTestId("available")).toHaveTextContent("49.5 GRID");
    expect(screen.getByTestId("balance")).toHaveTextContent(
      "Enough for 99 minutes of an iPhone in your browser or of an iPhone build.",
    );
    expect(screen.getByTestId("sign")).toHaveTextContent("ioGrid balance 2222-2222");
    expect(screen.queryByTestId("held")).toBeNull();
    const lines = screen.getAllByTestId("line");
    for (const [i, name, amount] of [
      [0, "Phone in the browser, 3 minutes", "−1.5 GRID"],
      [1, "Given back for a phone in the browser", "+0.5 GRID"],
      [2, "Build, 1 minute", "−0.5 GRID"],
      [3, "Build, 20 minutes", "−10 GRID"],
      [4, "Given back for a build", "+2 GRID"],
      [5, "Payment given back to you", "−1 GRID"],
      [6, "Tokens bought with a test payment", "+10 GRID"],
      [7, "Tokens bought", "+49 GRID"],
      [8, "Credit from ioGrid", "+1 GRID"],
    ] as const) {
      expect(lines[i]).toHaveTextContent(name);
      expect(lines[i]).toHaveTextContent(amount);
    }
    expect(lines[7]).not.toHaveTextContent("test");
    expect(screen.queryByTestId("low")).toBeNull();
    expect(screen.queryByRole("alert")).toBeNull();
    expect(screen.getByRole("link", { name: "Open a phone" })).toHaveAttribute("href", `/phones?workspace=${WORKSPACE}`);
    expect(screen.queryByRole("link", { name: "Buy tokens" })).toBeNull();
  });

  it("goes down by itself while a phone runs", async () => {
    vi.useFakeTimers();
    books.mockResolvedValue(balance({ available: "20000000000", reserved: "30000000000" }));
    now
      .mockResolvedValueOnce(running(20n * GRID, 1))
      .mockResolvedValueOnce(running(20n * GRID, 2))
      .mockResolvedValue(running(20n * GRID, 60));
    render(show());
    await passes(0);
    expect(screen.getByTestId("available")).toHaveTextContent("49.5 GRID");
    expect(screen.getByTestId("balance")).toHaveTextContent("Enough for 99 minutes");
    expect(screen.getByTestId("held")).toHaveTextContent("29.5 GRID of them are set aside for a phone or a build. They are still yours");
    expect(screen.getByTestId("held")).not.toHaveTextContent("cannot be read");
    await passes(20_000);
    expect(screen.getByTestId("available")).toHaveTextContent("49 GRID");
    expect(screen.getByTestId("held")).toHaveTextContent("29 GRID of them");
    await passes(20_000);
    expect(screen.getByTestId("available")).toHaveTextContent("20 GRID");
    expect(screen.queryByTestId("held")).toBeNull();
  });

  it("is read again at once when the page is seen again", async () => {
    vi.useFakeTimers();
    books.mockResolvedValue(balance({ available: "20000000000", reserved: "30000000000" }));
    now.mockResolvedValue(running(20n * GRID, 1));
    render(show());
    await passes(0);
    expect(screen.getByTestId("held")).toHaveTextContent("29.5 GRID");
    // His phone has ended, and both services say so.
    const rest = String((99n * GRID) / 2n);
    books.mockResolvedValue(balance({ available: rest }));
    now.mockResolvedValue({ balance: rest, available: rest, reserved: "0", used: "0", frozen: false });
    fireEvent(document, new Event("visibilitychange"));
    await passes(0);
    expect(screen.queryByTestId("held")).toBeNull();
    // And from here on once every 20 seconds, not twice.
    const asked = now.mock.calls.length;
    await passes(20_000);
    expect(now.mock.calls.length).toBe(asked + 1);
  });

  it("has a line for each that runs, so that the lines come to the balance", async () => {
    const today = new Date();
    today.setHours(11, 31, 0, 0);
    books.mockResolvedValue(balance({ available: "20000000000", reserved: "30000000000" }));
    now.mockResolvedValue({
      ...running(20n * GRID, 5),
      runs: [
        { build_id: "a", phone: true, since: today.toISOString(), minutes: 3, amount: "1500000000" },
        { build_id: "b", since: "2026-01-02T10:00:00Z", minutes: 2, amount: "1000000000" },
      ],
    });
    render(show());
    expect(await screen.findByTestId("available")).toHaveTextContent("47.5 GRID");
    const runs = screen.getAllByTestId("runs");
    expect(runs.map((r) => r.textContent!.replace(/\s/g, " "))).toEqual([
      "Phone in the browser, runs since 11:31 AM3 minutes so far−1.5 GRID",
      expect.stringMatching(/^Build, runs since Jan 2, 2026, .*2 minutes so far−1 GRID$/),
    ]);
    // Above what is booked: +50, and 50 less 1.5 less 1 is what the balance says.
    expect(runs[1]!.compareDocumentPosition(screen.getByTestId("line")) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(screen.getByTestId("line")).toHaveTextContent("+50 GRID");
  });

  it("has that line also when nothing was booked yet", async () => {
    books.mockResolvedValue(balance({ available: "20000000000", reserved: "30000000000", lines: [] }));
    now.mockResolvedValue({ ...running(20n * GRID, 1), runs: [{ build_id: "a", phone: true, since: at, minutes: 1, amount: "500000000" }] });
    render(show());
    expect(await screen.findByTestId("runs")).toHaveTextContent("1 minute so far");
    expect(screen.queryByTestId("line")).toBeNull();
  });

  it("asks again at once when something was booked between the two answers, and only once", async () => {
    const before = balance({ available: "20000000000", reserved: "30000000000" });
    const run = { build_id: "a", phone: true, since: at, minutes: 5, amount: "2500000000" };
    const ended = { id: 2, at, kind: "close", amount: "-2500000000", minutes: 5, phone: true };
    books.mockResolvedValueOnce(balance({ available: "47500000000", lines: [ended, ...before.lines] })).mockResolvedValue(
      balance({ available: "47500000000", lines: [ended, ...before.lines] }),
    );
    now.mockResolvedValueOnce({ ...running(20n * GRID, 5), runs: [run] }).mockResolvedValue({ balance: "47500000000", available: "47500000000", reserved: "0", used: "0", frozen: false });
    const first = render(show());
    expect(await screen.findByTestId("available")).toHaveTextContent("47.5 GRID");
    expect(screen.queryByTestId("runs")).toBeNull();
    expect(screen.getAllByTestId("line")).toHaveLength(2);
    expect(now).toHaveBeenCalledTimes(2);
    first.unmount();

    now.mockResolvedValue({ ...running(20n * GRID, 5), runs: [run] });
    render(show());
    expect(await screen.findByTestId("runs")).toBeVisible();
    expect(now).toHaveBeenCalledTimes(4);
  });

  it("says so when the minutes of what runs now cannot be read", async () => {
    books.mockResolvedValue(balance({ reserved: "30000000000" }));
    for (const no of [null, {}, { ...running(20n * GRID, 1), balance: "much" }, { ...running(20n * GRID, 1), available: undefined }]) {
      now.mockResolvedValue(no);
      const { unmount } = render(show());
      expect(await screen.findByTestId("available")).toHaveTextContent("79.5 GRID");
      expect(screen.getByTestId("held")).toHaveTextContent("30 GRID of them are set aside for a phone or a build.");
      expect(screen.getByTestId("held")).toHaveTextContent("Its minutes are not taken off yet");
      unmount();
    }
  });

  it("warns only while something runs that soon has no tokens left", async () => {
    // A small first purchase, nothing runs: what he has and for how long, and no warning.
    books.mockResolvedValue(balance({ available: "10000000000", low: true }));
    const first = render(show());
    expect(await screen.findByTestId("available")).toHaveTextContent("10 GRID");
    expect(screen.getByTestId("balance")).toHaveTextContent("Enough for 20 minutes");
    expect(screen.queryByTestId("low")).toBeNull();
    first.unmount();

    // A phone runs with everything he has. Then it is nearly over.
    for (const [has, says] of [
      ["15000000000", null],
      ["14500000000", "Your tokens are enough for 29 minutes more."],
      ["500000000", "Your tokens are enough for 1 minute more."],
      ["400000000", "Your tokens are nearly used up."],
    ] as const) {
      books.mockResolvedValue(balance({ available: "0", reserved: has, low: true }));
      const { unmount } = render(show());
      await screen.findByTestId("available");
      if (says) {
        expect(screen.getByTestId("low")).toHaveTextContent(`${says} A phone is paused when they are used up`);
        expect(screen.getByTestId("low").querySelector("a")).toHaveAttribute("href", "#buy");
      } else {
        expect(screen.queryByTestId("low")).toBeNull();
      }
      unmount();
    }

    // Too little for one minute, and nothing is sold here: no way that leads nowhere.
    books.mockResolvedValue(balance({ available: "400000000", low: true }));
    const nothing = render(show(false));
    expect(await screen.findByTestId("available")).toHaveTextContent("0.4 GRID");
    expect(screen.queryByRole("link")).toBeNull();
    nothing.unmount();
  });

  it("says when nothing can be used", async () => {

    books.mockResolvedValue(balance({ frozen: true, low: true }));
    render(show());
    expect(await screen.findByRole("alert")).toHaveTextContent("These tokens cannot be used right now");
    expect(screen.queryByTestId("low")).toBeNull();
    expect(screen.queryByRole("link")).toBeNull();
  });

  it("shows less than nothing after a payment was given back", async () => {
    books.mockResolvedValue(balance({ available: "-10500000000", low: true }));
    render(show());
    expect(await screen.findByTestId("available")).toHaveTextContent("−10.5 GRID");
    expect(screen.getByTestId("balance")).toHaveTextContent("The next tokens you buy fill this up first.");
    expect(screen.queryByTestId("low")).toBeNull();
  });

  it("is friendly to somebody who has never had a token", async () => {
    books.mockResolvedValue(balance({ available: "0", low: true, lines: [] }));
    render(show());
    expect(await screen.findByTestId("available")).toHaveTextContent("0 GRID");
    expect(screen.getByTestId("balance")).toHaveTextContent("There are no tokens here yet.");
    expect(screen.getByRole("link", { name: "Buy tokens" })).toHaveAttribute("href", "#buy");
    expect(screen.queryByTestId("low")).toBeNull();
    expect(screen.queryByRole("list")).toBeNull();
  });

  it("never shows a wrong number for an answer that is no balance", async () => {
    for (const no of [null, {}, balance({ available: undefined }), balance({ reserved: "-1" }), balance({ lines: null })]) {
      books.mockResolvedValue(no);
      const { unmount } = render(show());
      expect(await screen.findByRole("alert")).toHaveTextContent("Your balance cannot be read right now.");
      expect(screen.queryByTestId("available")).toBeNull();
      unmount();
    }
    books.mockRejectedValueOnce(new Error("Failed to fetch")).mockResolvedValue(balance());
    render(show());
    fireEvent.click(await screen.findByRole("button", { name: "Try again" }));
    expect(await screen.findByTestId("available")).toHaveTextContent("49.5 GRID");
  });

  it("follows what a build has used, and a purchase at once", async () => {
    vi.useFakeTimers();
    books
      .mockResolvedValueOnce(balance())
      .mockResolvedValueOnce(balance({ available: "49000000000" }))
      .mockRejectedValueOnce(new Error("Failed to fetch"))
      .mockResolvedValue(balance({ available: "99000000000" }));
    const { rerender } = render(show());
    await passes(0);
    expect(screen.getByTestId("available")).toHaveTextContent("49.5 GRID");
    await passes(20_000);
    expect(screen.getByTestId("available")).toHaveTextContent("49 GRID");
    await passes(20_000);
    expect(screen.getByTestId("available")).toHaveTextContent("49 GRID");
    expect(screen.getByText(/These numbers are not the newest/)).toBeInTheDocument();
    rerender(show(true, "b"));
    await passes(0);
    expect(screen.getByTestId("available")).toHaveTextContent("99 GRID");
    expect(screen.queryByText(/not the newest/)).toBeNull();
    expect(books).toHaveBeenCalledTimes(4);

    // Nobody looks at it: nothing is asked.
    vi.spyOn(document, "visibilityState", "get").mockReturnValue("hidden");
    await passes(200_000);
    expect(books).toHaveBeenCalledTimes(4);
    expect(now).toHaveBeenCalledTimes(4);
  });
});

it("amounts are exact", async () => {
  await waitFor(() => expect(formatGrid("999999999999999999")).toBe("999,999,999.999999999 GRID"));
  expect(formatGrid("0")).toBe("0 GRID");
  expect(formatGrid("-500000000")).toBe("−0.5 GRID");
  expect(formatChange("10000000000")).toBe("+10 GRID");
  expect(formatChange("-1")).toBe("−0.000000001 GRID");
  expect(formatPrice(80, "USD")).toBe("$0.80");
  expect(formatPrice(8000, "USD")).toBe("$80.00");
});
